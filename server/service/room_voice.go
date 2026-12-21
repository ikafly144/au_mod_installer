package service

import (
	"errors"
	"strings"
	"sync"
	"time"

	restcommon "github.com/ikafly144/au_mod_installer/common/rest"
)

const (
	roomVoiceTTL          = 15 * time.Minute
	roomVoiceRateWindow   = 10 * time.Minute
	roomVoiceMaxPerWindow = 30
)

var (
	ErrRoomVoiceInvalidKey   = errors.New("invalid room key")
	ErrRoomVoiceUnauthorized = errors.New("invalid host key")
	ErrRoomVoiceRateLimited  = errors.New("room voice rate limited")
)

type roomVoiceEntry struct {
	RoomKey   string
	HostKey   string
	ExpiresAt time.Time
}

type roomVoiceManager struct {
	mu       sync.Mutex
	now      func() time.Time
	entries  map[string]*roomVoiceEntry
	rateByIP map[string]*ipRateState
}

func newRoomVoiceManager() *roomVoiceManager {
	return &roomVoiceManager{
		now:      time.Now,
		entries:  make(map[string]*roomVoiceEntry),
		rateByIP: make(map[string]*ipRateState),
	}
}

func isValidRoomKey(key string) bool {
	if len(key) != 64 {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func isValidHostKey(key string) bool {
	if len(key) < 16 || len(key) > 128 {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func (m *roomVoiceManager) get(roomKey string) (*restcommon.RoomVoiceStateResponse, error) {
	key := strings.TrimSpace(roomKey)
	if !isValidRoomKey(key) {
		return nil, ErrRoomVoiceInvalidKey
	}

	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cleanupLocked(now)

	entry, ok := m.entries[key]
	if !ok {
		return &restcommon.RoomVoiceStateResponse{
			RoomKey: key,
			Enabled: false,
		}, nil
	}
	return &restcommon.RoomVoiceStateResponse{
		RoomKey:   entry.RoomKey,
		Enabled:   true,
		ExpiresAt: entry.ExpiresAt,
	}, nil
}

func (m *roomVoiceManager) set(ip string, req restcommon.SetRoomVoiceStateRequest) (*restcommon.RoomVoiceStateResponse, error) {
	key := strings.TrimSpace(req.RoomKey)
	if !isValidRoomKey(key) {
		return nil, ErrRoomVoiceInvalidKey
	}
	hostKey := strings.TrimSpace(req.HostKey)

	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cleanupLocked(now)

	if err := m.allowRateLocked(ip, now); err != nil {
		return nil, err
	}

	existing, exists := m.entries[key]
	if !req.Enabled {
		if !exists {
			return &restcommon.RoomVoiceStateResponse{
				RoomKey: key,
				Enabled: false,
			}, nil
		}
		if hostKey == "" || existing.HostKey != hostKey {
			return nil, ErrRoomVoiceUnauthorized
		}
		delete(m.entries, key)
		return &restcommon.RoomVoiceStateResponse{
			RoomKey: key,
			Enabled: false,
		}, nil
	}

	if exists {
		if hostKey == "" || existing.HostKey != hostKey {
			return nil, ErrRoomVoiceUnauthorized
		}
		existing.ExpiresAt = now.Add(roomVoiceTTL)
		return &restcommon.RoomVoiceStateResponse{
			RoomKey:   existing.RoomKey,
			Enabled:   true,
			HostKey:   existing.HostKey,
			ExpiresAt: existing.ExpiresAt,
		}, nil
	}

	newHostKey := hostKey
	if newHostKey != "" {
		if !isValidHostKey(newHostKey) {
			return nil, ErrRoomVoiceInvalidKey
		}
	} else {
		var err error
		newHostKey, err = randomURLToken(32)
		if err != nil {
			return nil, err
		}
	}
	entry := &roomVoiceEntry{
		RoomKey:   key,
		HostKey:   newHostKey,
		ExpiresAt: now.Add(roomVoiceTTL),
	}
	m.entries[key] = entry
	return &restcommon.RoomVoiceStateResponse{
		RoomKey:   entry.RoomKey,
		Enabled:   true,
		HostKey:   entry.HostKey,
		ExpiresAt: entry.ExpiresAt,
	}, nil
}

func (m *roomVoiceManager) allowRateLocked(ip string, now time.Time) error {
	state, ok := m.rateByIP[ip]
	if !ok || now.Sub(state.WindowStart) >= roomVoiceRateWindow {
		m.rateByIP[ip] = &ipRateState{
			WindowStart: now,
			Count:       1,
		}
		return nil
	}
	if state.Count >= roomVoiceMaxPerWindow {
		return ErrRoomVoiceRateLimited
	}
	state.Count++
	return nil
}

func (m *roomVoiceManager) cleanupLocked(now time.Time) {
	for key, entry := range m.entries {
		if !entry.ExpiresAt.After(now) {
			delete(m.entries, key)
		}
	}
	for ip, state := range m.rateByIP {
		if now.Sub(state.WindowStart) >= roomVoiceRateWindow {
			delete(m.rateByIP, ip)
		}
	}
}
