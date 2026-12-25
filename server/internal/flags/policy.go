package flags

import (
	"context"
	"errors"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
)

// RoomVoicePolicyAdapter adapts auth.Service and flags.Service to roomlegacy.RoomVoicePolicy.
type RoomVoicePolicyAdapter struct {
	auth  *auth.Service
	flags *Service
}

// NewRoomVoicePolicy creates a RoomVoicePolicyAdapter.
func NewRoomVoicePolicy(authSvc *auth.Service, flagsSvc *Service) *RoomVoicePolicyAdapter {
	return &RoomVoicePolicyAdapter{
		auth:  authSvc,
		flags: flagsSvc,
	}
}

func (p *RoomVoicePolicyAdapter) CheckHostEnable(ctx context.Context, accountID, clientVersion string) (bool, int64, error) {
	if p == nil || p.flags == nil {
		return true, DefaultMaxActiveVCRooms, nil
	}
	var acc *auth.Account
	if p.auth != nil && accountID != "" {
		var err error
		acc, err = p.auth.GetAccount(ctx, accountID)
		if err != nil {
			return false, 0, err
		}
	}
	ev, err := p.flags.EvaluateOne(ctx, acc, rest.FlagProximityVoiceHostEnabled, clientVersion)
	if err != nil {
		return false, 0, err
	}
	maxRooms, err := p.flags.GlobalMaxActiveVCRooms(ctx)
	if err != nil {
		return false, 0, err
	}
	return ev.Enabled, maxRooms, nil
}

func (p *RoomVoicePolicyAdapter) GlobalMaxActiveVCRooms(ctx context.Context) (int64, error) {
	if p == nil || p.flags == nil {
		return DefaultMaxActiveVCRooms, nil
	}
	return p.flags.GlobalMaxActiveVCRooms(ctx)
}

func (p *RoomVoicePolicyAdapter) CheckGuestJoin(ctx context.Context, accountID, clientVersion string) (bool, error) {
	if p == nil || p.flags == nil {
		return true, nil
	}
	var acc *auth.Account
	if p.auth != nil && accountID != "" {
		var err error
		acc, err = p.auth.GetAccount(ctx, accountID)
		if err != nil {
			if errors.Is(err, auth.ErrAccountSuspended) {
				return false, err
			}
			if !errors.Is(err, auth.ErrAccountNotFound) {
				return false, err
			}
			acc = nil
		}
	}
	ev, err := p.flags.EvaluateOne(ctx, acc, rest.FlagProximityVoiceGuestJoinEnabled, clientVersion)
	if err != nil {
		return false, err
	}
	return ev.Enabled, nil
}

func (p *RoomVoicePolicyAdapter) AcquireActiveVCRoom(ctx context.Context, roomKey string, maxRooms int64) (bool, error) {
	if p == nil || p.flags == nil {
		return true, nil
	}
	return p.flags.AcquireActiveVCRoom(ctx, roomKey, maxRooms)
}

func (p *RoomVoicePolicyAdapter) TouchActiveVCRoom(ctx context.Context, roomKey string) (bool, error) {
	if p == nil || p.flags == nil {
		return true, nil
	}
	return p.flags.TouchActiveVCRoom(ctx, roomKey)
}

func (p *RoomVoicePolicyAdapter) ReleaseActiveVCRoom(ctx context.Context, roomKey string) error {
	if p == nil || p.flags == nil {
		return nil
	}
	return p.flags.ReleaseActiveVCRoom(ctx, roomKey)
}
