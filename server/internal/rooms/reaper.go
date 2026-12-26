package rooms

import (
	"context"
	"log/slog"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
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

// ReapOnce executes a single sweep over rooms whose next check deadline is <= now.
func (s *Service) ReapOnce(ctx context.Context) error {
	now := s.now().UTC()
	dueIDs, err := s.store.listDueRooms(ctx, now.Unix())
	if err != nil {
		return err
	}
	for _, roomID := range dueIDs {
		s.reapRoom(ctx, roomID, now)
	}
	return nil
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
	if len(removed) == 0 {
		_ = s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout)
		return
	}

	if len(room.Members) == 0 {
		s.closeRoomLocked(ctx, room, "", now)
		return
	}

	lobbyID := room.Voice.DiscordLobbyID
	_, hostStillHere := room.Members[room.HostAccountID]
	evType := rest.RoomEventMemberLeft
	targetID := removed[0].AccountID
	if !hostStillHere {
		targetID = promoteOldestMember(room)
		evType = rest.RoomEventHostChanged
	}

	room.Version++
	room.UpdatedAt = now
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		slog.WarnContext(ctx, "Failed to save reaped v3 room", "room_id", roomID, "error", err)
		return
	}
	if lobbyID != "" {
		for _, m := range removed {
			if m.InVoice {
				s.bestEffortRemoveLobbyMember(ctx, lobbyID, m.DiscordUserID)
			}
		}
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(evType, room, "", targetID, now))
}
