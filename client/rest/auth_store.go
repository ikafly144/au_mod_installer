package rest

import "sync"

// AccountCredentials stores the persisted anonymous/linked Mod of Us account identity.
type AccountCredentials struct {
	AccountID    string `json:"account_id"`
	RefreshToken string `json:"refresh_token"`
}

// AccountCredentialStore persists account credentials across launcher restarts.
type AccountCredentialStore interface {
	Load() (*AccountCredentials, bool)
	Save(creds *AccountCredentials) error
	Clear() error
}

// MemoryCredentialStore is an in-memory AccountCredentialStore for tests and non-Windows platforms.
type MemoryCredentialStore struct {
	mu    sync.Mutex
	creds *AccountCredentials
}

// NewMemoryCredentialStore creates an empty in-memory credential store.
func NewMemoryCredentialStore() *MemoryCredentialStore {
	return &MemoryCredentialStore{}
}

func (m *MemoryCredentialStore) Load() (*AccountCredentials, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.creds == nil || m.creds.RefreshToken == "" {
		return nil, false
	}
	cp := *m.creds
	return &cp, true
}

func (m *MemoryCredentialStore) Save(creds *AccountCredentials) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if creds == nil {
		m.creds = nil
		return nil
	}
	cp := *creds
	m.creds = &cp
	return nil
}

func (m *MemoryCredentialStore) Clear() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.creds = nil
	return nil
}
