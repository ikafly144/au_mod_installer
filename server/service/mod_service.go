package service

import (
	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/model"
	"github.com/ikafly144/au_mod_installer/v2/server/repository"
)

type RoomPool string

const (
	RoomPoolV1 RoomPool = "v1"
	RoomPoolV2 RoomPool = "v2"
)

type ModService struct {
	repo      repository.ModRepository
	shareGame *shareGameManager
	roomVoice *roomVoiceManager
}

func NewModService(repo repository.ModRepository) *ModService {
	rv := newRoomVoiceManager()
	rv.startReaper()
	return &ModService{
		repo:      repo,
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

func (s *ModService) Close() {
	if s.roomVoice != nil {
		s.roomVoice.close()
	}
}

func (s *ModService) GetModIds(after string, limit int) ([]string, string, error) {
	switch {
	case limit <= 0:
		limit = 20
	case limit > 100:
		limit = 100
	}
	return s.repo.GetModIds(after, limit)
}

func (s *ModService) GetModDetails(modID string) (*model.ModDetails, error) {
	return s.repo.GetModDetails(modID)
}

func (s *ModService) GetModVersionIds(modID string) ([]string, error) {
	return s.repo.GetModVersionIds(modID)
}

func (s *ModService) GetModVersionDetails(modID, versionID string) (*model.ModVersionDetails, error) {
	return s.repo.GetModVersionDetails(modID, versionID)
}

func (s *ModService) CreateSharedGame(pool RoomPool, ip string, req restcommon.ShareGameRequest) (*restcommon.ShareGameResponse, error) {
	return s.shareGame.create(normalizeRoomPool(pool), ip, req)
}

func (s *ModService) DeleteSharedGame(pool RoomPool, sessionID, hostKey string) error {
	return s.shareGame.delete(normalizeRoomPool(pool), sessionID, hostKey)
}

func (s *ModService) UpdateSharedGameExpiration(pool RoomPool, sessionID, hostKey string) (*restcommon.ShareGameResponse, error) {
	return s.shareGame.updateExpiration(normalizeRoomPool(pool), sessionID, hostKey)
}

func (s *ModService) GetJoinGameDownload(pool RoomPool, sessionID string) (*restcommon.JoinGameDownloadResponse, error) {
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

func (s *ModService) GetJoinGameMeta(pool RoomPool, sessionID string) (*restcommon.RoomInfo, error) {
	session, err := s.shareGame.getSessionMeta(normalizeRoomPool(pool), sessionID)
	if err != nil {
		return nil, err
	}
	room := session.Room
	return &room, nil
}

func (s *ModService) JoinRoomVoiceSession(ip string, req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return s.roomVoice.joinSession(ip, req)
}

func (s *ModService) UpdateRoomVoiceSession(ip, token string, req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return s.roomVoice.updateSession(ip, token, req)
}

func (s *ModService) LeaveRoomVoiceSession(roomKey, token string) error {
	return s.roomVoice.leaveSession(roomKey, token)
}

func (s *ModService) SetRoomVoiceState(ip, token string, req restcommon.SetRoomVoiceStateRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return s.roomVoice.setState(ip, token, req)
}

func (s *ModService) SubscribeRoomVoiceEvents(roomKey, token string) (*RoomVoiceSubscription, error) {
	return s.roomVoice.subscribeEvents(roomKey, token)
}
