package rooms

import (
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

const (
	roomKeyPrefix           = "v3:room:"
	roomKeyIndexPrefix      = "v3:room_key:"
	roomShareSuffix         = ":aupack"
	roomEventsPrefix        = "v3:room_events:"
	activeIndexKey          = "v3:rooms:active_index"
	pendingDeleteLobbiesKey = "v3:lobbies:pending_delete"
	pendingDeleteMetaPrefix = "v3:lobby_delete:"
	joinTokenKeyPrefix      = "v3:join_token:"
)

type pendingDeleteLobbyMeta struct {
	Attempts  int       `json:"attempts"`
	LastError string    `json:"last_error,omitempty"`
	CreatedAt time.Time `json:"created_at,omitzero"`
}

type store struct {
	vk valkey.Store
}

func roomRedisKey(roomID string) string          { return roomKeyPrefix + roomID }
func roomIndexKey(roomKey string) string         { return roomKeyIndexPrefix + roomKey }
func roomShareKey(roomID string) string          { return roomKeyPrefix + roomID + roomShareSuffix }
func roomEventChannel(roomID string) string      { return roomEventsPrefix + roomID }
func vcCapacityRoomKey(roomID string) string     { return "v3:" + roomID }
func pendingDeleteMetaKey(lobbyID string) string { return pendingDeleteMetaPrefix + lobbyID }
func joinTokenKey(token string) string           { return joinTokenKeyPrefix + token }

func (st *store) saveRoom(ctx context.Context, room *Room, ttl time.Duration, memberTimeout time.Duration) error {
	raw, err := json.Marshal(room)
	if err != nil {
		return fmt.Errorf("marshal room: %w", err)
	}
	effTTL := max(ttl, time.Second)
	if err := st.vk.Set(ctx, roomRedisKey(room.ID), string(raw), effTTL); err != nil {
		return fmt.Errorf("save room: %w", err)
	}
	if room.RoomKey != "" {
		if err := st.vk.Set(ctx, roomIndexKey(room.RoomKey), room.ID, effTTL); err != nil {
			slog.WarnContext(ctx, "Failed to refresh room_key index TTL", "room_id", room.ID, "error", err)
		}
	}
	if err := st.vk.ZAdd(ctx, activeIndexKey, room.ID, room.nextCheckScore(memberTimeout)); err != nil {
		return fmt.Errorf("update active room index: %w", err)
	}
	return nil
}

func (st *store) loadRoom(ctx context.Context, roomID string) (*Room, bool, error) {
	raw, hit, err := st.vk.Get(ctx, roomRedisKey(roomID))
	if err != nil {
		return nil, false, err
	}
	if !hit {
		return nil, false, nil
	}
	var room Room
	if err := json.Unmarshal([]byte(raw), &room); err != nil {
		return nil, false, fmt.Errorf("decode room %s: %w", roomID, err)
	}
	if room.Members == nil {
		room.Members = make(map[string]RoomMember)
	}
	room.migrateLegacyFields()
	return &room, true, nil
}

func (st *store) deleteRoom(ctx context.Context, room *Room) error {
	keys := []string{roomRedisKey(room.ID), roomShareKey(room.ID)}
	if room.RoomKey != "" {
		keys = append(keys, roomIndexKey(room.RoomKey))
	}
	if room.Share != nil {
		if room.Share.DiscordToken != "" {
			if err := st.revokeJoinToken(ctx, room.Share.DiscordToken); err != nil {
				slog.WarnContext(ctx, "Failed to revoke Discord join token on room delete", "room_id", room.ID, "error", err)
			}
		}
		if room.Share.ActiveLink != nil && room.Share.ActiveLink.Token != "" {
			if err := st.revokeJoinToken(ctx, room.Share.ActiveLink.Token); err != nil {
				slog.WarnContext(ctx, "Failed to revoke active join link on room delete", "room_id", room.ID, "error", err)
			}
		}
	}
	if err := st.vk.Del(ctx, keys...); err != nil {
		return err
	}
	return st.vk.ZRem(ctx, activeIndexKey, room.ID)
}

func (st *store) removeActiveIndex(ctx context.Context, roomID string) error {
	return st.vk.ZRem(ctx, activeIndexKey, roomID)
}

func (st *store) setRoomKeyNX(ctx context.Context, roomKey, roomID string, ttl time.Duration) (bool, error) {
	return st.vk.SetNX(ctx, roomIndexKey(roomKey), roomID, max(ttl, time.Second))
}

func (st *store) getRoomIDByKey(ctx context.Context, roomKey string) (string, bool, error) {
	return st.vk.Get(ctx, roomIndexKey(roomKey))
}

func (st *store) delRoomKey(ctx context.Context, roomKey string) error {
	return st.vk.Del(ctx, roomIndexKey(roomKey))
}

func (st *store) saveShareAupack(ctx context.Context, roomID string, data []byte, ttl time.Duration) error {
	encoded := base64.StdEncoding.EncodeToString(data)
	return st.vk.Set(ctx, roomShareKey(roomID), encoded, max(ttl, time.Second))
}

func (st *store) loadShareAupack(ctx context.Context, roomID string) ([]byte, bool, error) {
	encoded, hit, err := st.vk.Get(ctx, roomShareKey(roomID))
	if err != nil || !hit {
		return nil, hit, err
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, false, fmt.Errorf("decode share aupack: %w", err)
	}
	return data, true, nil
}

func (st *store) deleteShareAupack(ctx context.Context, roomID string) error {
	return st.vk.Del(ctx, roomShareKey(roomID))
}

func (st *store) refreshShareAupackTTL(ctx context.Context, roomID string, ttl time.Duration) (bool, error) {
	return st.vk.Expire(ctx, roomShareKey(roomID), max(ttl, time.Second))
}

func (st *store) listDueRooms(ctx context.Context, maxScoreUnix int64) ([]string, error) {
	return st.vk.ZRangeByScore(ctx, activeIndexKey, 0, maxScoreUnix)
}

func (st *store) publishEvent(ctx context.Context, roomID string, ev rest.RoomEvent) {
	payload, err := json.Marshal(ev)
	if err != nil {
		slog.WarnContext(ctx, "Failed to marshal v3 room event", "room_id", roomID, "type", ev.Type, "error", err)
		return
	}
	if err := st.vk.Publish(ctx, roomEventChannel(roomID), string(payload)); err != nil {
		slog.WarnContext(ctx, "Failed to publish v3 room event", "room_id", roomID, "type", ev.Type, "error", err)
	}
}

func (st *store) subscribeEvents(ctx context.Context, roomID string) (<-chan valkey.PubSubMessage, func(), error) {
	return st.vk.Subscribe(ctx, roomEventChannel(roomID))
}

func (st *store) enqueuePendingDeleteLobby(ctx context.Context, lobbyID string, meta pendingDeleteLobbyMeta, nextRetryAt time.Time) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("marshal pending delete lobby meta: %w", err)
	}
	// Register in the Reaper ZSET first so a partial failure writing metadata never orphans the delete request.
	if err := st.vk.ZAdd(ctx, pendingDeleteLobbiesKey, lobbyID, nextRetryAt.Unix()); err != nil {
		return fmt.Errorf("enqueue pending delete lobby: %w", err)
	}
	if err := st.vk.Set(ctx, pendingDeleteMetaKey(lobbyID), string(raw), DefaultPendingDeleteTTL); err != nil {
		return fmt.Errorf("save pending delete lobby meta: %w", err)
	}
	return nil
}

func (st *store) listDuePendingDeleteLobbies(ctx context.Context, maxScoreUnix int64) ([]string, error) {
	return st.vk.ZRangeByScore(ctx, pendingDeleteLobbiesKey, 0, maxScoreUnix)
}

func (st *store) getPendingDeleteLobbyMeta(ctx context.Context, lobbyID string) (pendingDeleteLobbyMeta, bool, error) {
	raw, hit, err := st.vk.Get(ctx, pendingDeleteMetaKey(lobbyID))
	if err != nil || !hit {
		return pendingDeleteLobbyMeta{}, hit, err
	}
	var meta pendingDeleteLobbyMeta
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		return pendingDeleteLobbyMeta{}, false, fmt.Errorf("decode pending delete lobby meta %s: %w", lobbyID, err)
	}
	return meta, true, nil
}

func (st *store) removePendingDeleteLobby(ctx context.Context, lobbyID string) error {
	if err := st.vk.ZRem(ctx, pendingDeleteLobbiesKey, lobbyID); err != nil {
		return err
	}
	return st.vk.Del(ctx, pendingDeleteMetaKey(lobbyID))
}

func (st *store) saveJoinToken(ctx context.Context, rec JoinTokenRecord, ttl time.Duration) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("marshal join token: %w", err)
	}
	storageTTL := max(ttl, time.Second) + DefaultJoinTokenRetention
	return st.vk.Set(ctx, joinTokenKey(rec.Token), string(raw), storageTTL)
}

func (st *store) revokeJoinToken(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	raw, err := json.Marshal(JoinTokenRecord{
		Token:   token,
		Revoked: true,
	})
	if err != nil {
		return fmt.Errorf("marshal revoked join token: %w", err)
	}
	return st.vk.Set(ctx, joinTokenKey(token), string(raw), DefaultJoinTokenRetention)
}

func (st *store) loadJoinToken(ctx context.Context, token string) (*JoinTokenRecord, bool, error) {
	raw, hit, err := st.vk.Get(ctx, joinTokenKey(token))
	if err != nil || !hit {
		return nil, hit, err
	}
	var rec JoinTokenRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, false, fmt.Errorf("decode join token: %w", err)
	}
	return &rec, true, nil
}

func (st *store) deleteJoinToken(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return st.vk.Del(ctx, joinTokenKey(token))
}
