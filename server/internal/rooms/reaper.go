package rooms

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/discordapi"
)

// StartReaper starts the background loop that evicts stale room members and closes expired rooms.
func (s *Service) StartReaper() {
	s.reaperOnce.Do(func() {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			ticker := time.NewTicker(s.reaperInterval)
			defer ticker.Stop()
			for {
				select {
				case <-s.stopCh:
					return
				case <-ticker.C:
					ctx, cancel := context.WithTimeout(context.Background(), s.reaperInterval)
					if err := s.ReapOnce(ctx); err != nil {
						slog.WarnContext(ctx, "v3 rooms reaper pass failed", "error", err)
					}
					cancel()
				}
			}
		}()
	})
}

// Close stops the background reaper goroutine idempotently.
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		close(s.stopCh)
	})
	s.wg.Wait()
}

// ReapOnce executes a single sweep over rooms whose next check deadline is <= now
// and retries any pending orphan Discord lobby deletions.
func (s *Service) ReapOnce(ctx context.Context) error {
	now := s.now().UTC()
	dueIDs, err := s.store.listDueRooms(ctx, now.Unix())
	if err != nil {
		return err
	}
	for _, roomID := range dueIDs {
		s.reapRoom(ctx, roomID, now)
	}
	s.reapPendingDeleteLobbies(ctx, now)
	return nil
}

func (s *Service) reapPendingDeleteLobbies(ctx context.Context, now time.Time) {
	if s.discord == nil {
		return
	}
	dueIDs, err := s.store.listDuePendingDeleteLobbies(ctx, now.Unix())
	if err != nil {
		slog.WarnContext(ctx, "Failed to list pending delete Discord lobbies", "error", err)
		return
	}
	for _, lobbyID := range dueIDs {
		meta, hit, metaErr := s.store.getPendingDeleteLobbyMeta(ctx, lobbyID)
		if metaErr != nil {
			slog.WarnContext(ctx, "Failed to load pending delete Discord lobby metadata; deferring retry", "lobby_id", lobbyID, "error", metaErr)
			continue
		}
		if !hit {
			// Metadata may be missing after a partial enqueue or TTL expiration; avoid resetting to 0.
			meta = pendingDeleteLobbyMeta{Attempts: 1, CreatedAt: now}
		}
		dCtx, cancel := context.WithTimeout(ctx, discordOpTimeout)
		delErr := s.discord.DeleteLobby(dCtx, lobbyID)
		cancel()
		if delErr == nil || errors.Is(delErr, discordapi.ErrNotFound) {
			if rmErr := s.store.removePendingDeleteLobby(ctx, lobbyID); rmErr != nil {
				slog.WarnContext(ctx, "Failed to remove deleted lobby from pending_delete", "lobby_id", lobbyID, "error", rmErr)
			}
			continue
		}
		meta.Attempts++
		meta.LastError = delErr.Error()
		if meta.CreatedAt.IsZero() {
			meta.CreatedAt = now
		}
		if meta.Attempts >= MaxPendingDeleteAttempts || now.Sub(meta.CreatedAt) >= DefaultPendingDeleteTTL {
			slog.ErrorContext(ctx, "Giving up pending Discord lobby delete after max attempts", "lobby_id", lobbyID, "attempts", meta.Attempts, "error", delErr)
			_ = s.store.removePendingDeleteLobby(ctx, lobbyID)
			continue
		}
		delay := min(15*time.Second<<min(meta.Attempts-1, 6), 10*time.Minute)
		if enqErr := s.store.enqueuePendingDeleteLobby(ctx, lobbyID, meta, now.Add(delay)); enqErr != nil {
			slog.WarnContext(ctx, "Failed to re-enqueue pending Discord lobby delete", "lobby_id", lobbyID, "error", enqErr)
		}
	}
}

func (s *Service) reapRoom(ctx context.Context, roomID string, now time.Time) {
	unlock := s.lockRoom(roomID)
	defer unlock()

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		slog.WarnContext(ctx, "Failed to load v3 room during reap", "room_id", roomID, "error", err)
		return
	}
	if !hit || room.State == rest.RoomStateClosed {
		_ = s.store.removeActiveIndex(ctx, roomID)
		return
	}

	if !now.Before(room.ExpiresAt) {
		s.closeRoomLocked(ctx, room, "", now)
		return
	}

	var removed []RoomMember
	for id, m := range room.Members {
		if !now.Before(m.LastSeenAt.Add(s.memberTimeout)) {
			removed = append(removed, m)
			delete(room.Members, id)
		}
	}
	if len(removed) > 0 && len(room.Members) == 0 {
		s.closeRoomLocked(ctx, room, "", now)
		return
	}

	evType := ""
	targetID := ""
	if len(removed) > 0 {
		_, hostStillHere := room.Members[room.HostAccountID]
		evType = rest.RoomEventMemberLeft
		targetID = removed[0].AccountID
		if !hostStillHere {
			s.revokeDiscordTokenLocked(ctx, room)
			targetID = promoteOldestMember(room)
			evType = rest.RoomEventHostChanged
		}
	}

	// Prune expired manual temporary join link without extending its fixed TTL.
	if room.Share != nil && room.Share.ActiveLink != nil && !now.Before(room.Share.ActiveLink.ExpiresAt) {
		_ = s.store.revokeJoinToken(ctx, room.Share.ActiveLink.Token)
		room.Share.ActiveLink = nil
		if evType == "" {
			evType = rest.RoomEventUpdated
		}
	}

	// Recover stalled creating leases (e.g. server crash during POST /lobbies).
	if room.Voice.Lobby.Status == rest.VoiceLobbyStatusCreating &&
		!room.Voice.Lobby.CreatingLeaseUntil.IsZero() &&
		!now.Before(room.Voice.Lobby.CreatingLeaseUntil) {
		room.Voice.Lobby.Generation++
		room.Voice.DesiredEnabled = false
		room.Voice.Enabled = false
		room.Voice.Entitled = false
		room.Voice.Lobby.Status = rest.VoiceLobbyStatusFailed
		room.Voice.Lobby.CreatingLeaseUntil = time.Time{}
		room.Voice.Lobby.AttemptCount++
		room.Voice.Lobby.ErrorCode = rest.VoiceLobbyErrorUpstream
		room.Voice.Lobby.ErrorMessage = "lobby creation timed out"
		room.Voice.Lobby.ErrorPermanent = false
		room.Voice.Lobby.RetryAfter = now.Add(lobbyRetryBackoff(room.Voice.Lobby.AttemptCount))
		room.Voice.Lobby.UpdatedAt = now
		resetMembersVoice(room)
		s.bestEffortReleaseVCSlot(ctx, room.ID)
		evType = rest.RoomEventVoiceUpdated
	}

	// Reconcile pending or retry-due failed members for active lobbies.
	var recreatedLobbyID string
	if room.Voice.Enabled && room.Voice.Entitled && room.Voice.Lobby.Status == rest.VoiceLobbyStatusActive && s.discord != nil && s.identity != nil {
		reconciled := false
		for accID, m := range room.Members {
			needSync := m.VoiceStatus == rest.MemberVoiceStatusPending ||
				(m.VoiceStatus == rest.MemberVoiceStatusFailed && (m.VoiceRetryAfter.IsZero() || !now.Before(m.VoiceRetryAfter)))
			if !needSync {
				continue
			}
			if accID != room.HostAccountID && s.policy != nil {
				allowed, pErr := s.policy.CheckGuestJoin(ctx, accID, m.ClientVersion)
				if pErr != nil {
					slog.WarnContext(ctx, "Guest join policy check failed during reaper voice retry", "room_id", room.ID, "account_id", accID, "error", pErr)
					continue
				}
				if !allowed {
					m.VoiceStatus = rest.MemberVoiceStatusNone
					m.VoiceError = ""
					m.VoiceRetryAfter = time.Time{}
					m.VoiceAttempts = 0
					room.Members[accID] = m
					reconciled = true
					continue
				}
			}
			syncEv, newLobbyID := s.syncMemberIntoActiveLobbyLocked(ctx, room, accID, now)
			if newLobbyID != "" {
				recreatedLobbyID = newLobbyID
			}
			if syncEv != "" {
				reconciled = true
				if syncEv == rest.RoomEventVoiceUpdated {
					evType = rest.RoomEventVoiceUpdated
					break
				}
			}
		}
		if reconciled && evType == "" {
			evType = rest.RoomEventUpdated
		}
	}

	if evType == "" && len(removed) == 0 {
		_ = s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout)
		return
	}

	lobbyID := room.Voice.Lobby.ID
	room.Version++
	room.UpdatedAt = now
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		slog.WarnContext(ctx, "Failed to save reaped v3 room", "room_id", roomID, "error", err)
		s.reconcileSaveAfterLobbyCreate(ctx, room.ID, recreatedLobbyID)
		return
	}
	if lobbyID != "" {
		for _, m := range removed {
			if m.VoiceStatus == rest.MemberVoiceStatusJoined {
				s.bestEffortRemoveLobbyMember(ctx, lobbyID, m.DiscordUserID)
			}
		}
	}
	if evType != "" {
		s.store.publishEvent(ctx, room.ID, s.newEvent(evType, room, "", targetID, now))
	}
}
