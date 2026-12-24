package rest

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/url"
	"strings"
	"sync"
)

// NormalizeServerURL canonicalizes a server base URL for credential scoping.
func NormalizeServerURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(trimmed, "/")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" || (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		if strings.Contains(host, ":") {
			u.Host = "[" + host + "]"
		} else {
			u.Host = host
		}
	} else {
		u.Host = net.JoinHostPort(host, port)
	}
	u.Scheme = scheme
	u.RawQuery = ""
	u.Fragment = ""
	u.RawFragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = strings.TrimRight(u.RawPath, "/")
	return u.String()
}

// CredentialStoreKey derives a stable per-server Credential Manager target key.
func CredentialStoreKey(serverURL string) string {
	sum := sha256.Sum256([]byte(NormalizeServerURL(serverURL)))
	return "au_mod_installer_account_" + hex.EncodeToString(sum[:])[:16]
}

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
