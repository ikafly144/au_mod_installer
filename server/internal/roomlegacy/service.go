package roomlegacy

import (
	"context"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

type RoomPool string

const (
	RoomPoolV1 RoomPool = "v1"
	RoomPoolV2 RoomPool = "v2"
)

// Service coordinates legacy v1/v2 share_game and v2 room_voice state.
type Service struct {
	shareGame *shareGameManager
	roomVoice *roomVoiceManager
}

// NewService creates a legacy room service and starts the background voice session reaper.
func NewService() *Service {
	rv := newRoomVoiceManager()
	rv.startReaper()
	return &Service{
		shareGame: newShareGameManager(),
		roomVoice: rv,
	}
}

func normalizeRoomPool(pool RoomPool) RoomPool {
	if pool == RoomPoolV1 {
		return RoomPoolV1
	}
	return RoomPoolV2
}

// SetVoicePolicy configures optional feature-flag and global VC room capacity enforcement.
func (s *Service) SetVoicePolicy(policy RoomVoicePolicy) {
	if s != nil && s.roomVoice != nil {
		s.roomVoice.setPolicy(policy)
	}
}

// Close terminates background goroutines and closes active SSE subscriptions.
func (s *Service) Close() {
	if s != nil && s.roomVoice != nil {
		s.roomVoice.close()
	}
}

func (s *Service) CreateSharedGame(pool RoomPool, ip string, req restcommon.ShareGameRequest) (*restcommon.ShareGameResponse, error) {
	return s.shareGame.create(normalizeRoomPool(pool), ip, req)
}

func (s *Service) DeleteSharedGame(pool RoomPool, sessionID, hostKey string) error {
	return s.shareGame.delete(normalizeRoomPool(pool), sessionID, hostKey)
}

func (s *Service) UpdateSharedGameExpiration(pool RoomPool, sessionID, hostKey string) (*restcommon.ShareGameResponse, error) {
	return s.shareGame.updateExpiration(normalizeRoomPool(pool), sessionID, hostKey)
}

func (s *Service) GetJoinGameDownload(pool RoomPool, sessionID string) (*restcommon.JoinGameDownloadResponse, error) {
	p := normalizeRoomPool(pool)
	rs, err := s.shareGame.getDownload(p, sessionID)
	if err != nil {
		return nil, err
	}
	if rs != nil && p == RoomPoolV2 && s.roomVoice != nil {
		roomKey := restcommon.ComputeRoomVoiceKey(
			rs.Room.MatchMakerIp,
			int(rs.Room.MatchMakerPort),
			rs.Room.ServerIP,
			int(rs.Room.ServerPort),
			rs.Room.LobbyCode,
		)
		rs.VoiceEnabled = s.roomVoice.isRoomEnabled(roomKey)
	}
	return rs, nil
}

func (s *Service) GetJoinGameMeta(pool RoomPool, sessionID string) (*restcommon.RoomInfo, error) {
	session, err := s.shareGame.getSessionMeta(normalizeRoomPool(pool), sessionID)
	if err != nil {
		return nil, err
	}
	room := session.Room
	return &room, nil
}

func (s *Service) JoinRoomVoiceSession(ip string, req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return s.JoinRoomVoiceSessionWithContext(context.Background(), ip, "", "", req)
}

func (s *Service) JoinRoomVoiceSessionWithContext(ctx context.Context, ip, accountID, clientVersion string, req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return s.roomVoice.joinSession(ctx, ip, accountID, clientVersion, req)
}

func (s *Service) UpdateRoomVoiceSession(ip, token string, req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return s.UpdateRoomVoiceSessionWithContext(context.Background(), ip, token, "", req)
}

func (s *Service) UpdateRoomVoiceSessionWithContext(ctx context.Context, ip, token, accountID string, req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return s.roomVoice.updateSession(ctx, ip, token, accountID, req)
}

func (s *Service) LeaveRoomVoiceSession(roomKey, token string) error {
	return s.roomVoice.leaveSession(roomKey, token)
}

func (s *Service) SetRoomVoiceState(ip, token string, req restcommon.SetRoomVoiceStateRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return s.SetRoomVoiceStateWithContext(context.Background(), ip, token, "", "", req)
}

func (s *Service) SetRoomVoiceStateWithContext(ctx context.Context, ip, token, accountID, clientVersion string, req restcommon.SetRoomVoiceStateRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return s.roomVoice.setState(ctx, ip, token, accountID, clientVersion, req)
}

func (s *Service) SubscribeRoomVoiceEvents(roomKey, token string) (*RoomVoiceSubscription, error) {
	return s.roomVoice.subscribeEvents(roomKey, token)
}
