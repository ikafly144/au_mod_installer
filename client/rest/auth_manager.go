package rest

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const accessTokenRefreshLead = 60 * time.Second

type authManager struct {
	baseURL       string
	userAgent     string
	clientVersion string
	httpClient    *http.Client
	store         AccountCredentialStore
	now           func() time.Time

	mu              sync.Mutex
	loaded          bool
	accountID       string
	accessToken     string
	accessExpiresAt time.Time
	refreshToken    string
	inflight        chan struct{}
}

func newAuthManager(baseURL, userAgent, clientVersion string, httpClient *http.Client, store AccountCredentialStore) *authManager {
	if store == nil {
		store = NewMemoryCredentialStore()
	}
	return &authManager{
		baseURL:       baseURL,
		userAgent:     userAgent,
		clientVersion: clientVersion,
		httpClient:    httpClient,
		store:         store,
		now:           time.Now,
	}
}

func (m *authManager) loadLocked() {
	if m.loaded {
		return
	}
	if creds, ok := m.store.Load(); ok {
		m.accountID = creds.AccountID
		m.refreshToken = creds.RefreshToken
	}
	m.loaded = true
}

func (m *authManager) AccountID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadLocked()
	return m.accountID
}

func (m *authManager) accessTokenValidLocked() bool {
	return m.accessToken != "" && m.now().Add(accessTokenRefreshLead).Before(m.accessExpiresAt)
}

func (m *authManager) EnsureAccessToken(ctx context.Context) (string, error) {
	for {
		m.mu.Lock()
		m.loadLocked()
		if m.accessTokenValidLocked() {
			tok := m.accessToken
			m.mu.Unlock()
			return tok, nil
		}
		if m.inflight != nil {
			ch := m.inflight
			m.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		ch := make(chan struct{})
		m.inflight = ch
		refreshTok := m.refreshToken
		m.mu.Unlock()

		return m.fetchAndStore(ctx, ch, refreshTok)
	}
}

func (m *authManager) RefreshAfterUnauthorized(ctx context.Context, rejectedToken string) (string, error) {
	for {
		m.mu.Lock()
		m.loadLocked()
		if m.accessToken != "" && m.accessToken != rejectedToken && m.accessTokenValidLocked() {
			tok := m.accessToken
			m.mu.Unlock()
			return tok, nil
		}
		if m.inflight != nil {
			ch := m.inflight
			m.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		m.accessToken = ""
		m.accessExpiresAt = time.Time{}
		ch := make(chan struct{})
		m.inflight = ch
		refreshTok := m.refreshToken
		m.mu.Unlock()

		return m.fetchAndStore(ctx, ch, refreshTok)
	}
}

func (m *authManager) fetchAndStore(ctx context.Context, ch chan struct{}, refreshTok string) (string, error) {
	var (
		resp          *commonrest.AuthTokenResponse
		err           error
		clearedOnAuth bool
	)
	if refreshTok != "" {
		resp, err = m.postRefresh(ctx, refreshTok)
		if err != nil {
			var statusErr *HTTPStatusError
			if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusUnauthorized {
				// Stored refresh token is revoked, expired, or reused; clear and bootstrap fresh.
				clearedOnAuth = true
				if clearErr := m.store.Clear(); clearErr != nil {
					slog.Warn("Failed to clear invalidated account credentials", "error", clearErr)
				}
				resp, err = m.postAnonymous(ctx)
			} else {
				// Network / 5xx / 429 error: keep stored refresh token intact for retry.
				m.mu.Lock()
				m.inflight = nil
				close(ch)
				m.mu.Unlock()
				return "", err
			}
		}
	} else {
		resp, err = m.postAnonymous(ctx)
	}

	if err != nil {
		m.mu.Lock()
		if clearedOnAuth {
			m.accountID = ""
			m.refreshToken = ""
			m.accessToken = ""
			m.accessExpiresAt = time.Time{}
		}
		m.inflight = nil
		close(ch)
		m.mu.Unlock()
		return "", err
	}

	if saveErr := m.store.Save(&AccountCredentials{
		AccountID:    resp.AccountID,
		RefreshToken: resp.RefreshToken,
	}); saveErr != nil {
		slog.Warn("Failed to persist account credentials", "error", saveErr)
	}

	m.mu.Lock()
	m.accountID = resp.AccountID
	m.accessToken = resp.AccessToken
	m.accessExpiresAt = resp.AccessExpiresAt
	m.refreshToken = resp.RefreshToken
	m.loaded = true
	m.inflight = nil
	close(ch)
	m.mu.Unlock()
	return resp.AccessToken, nil
}

func (m *authManager) postAnonymous(ctx context.Context) (*commonrest.AuthTokenResponse, error) {
	var rs commonrest.AuthTokenResponse
	err := m.postJSON(ctx, commonrest.EndpointAuthAnonymous.Compile(nil), commonrest.AuthAnonymousRequest{
		ClientVersion: m.clientVersion,
	}, &rs)
	if err != nil {
		return nil, err
	}
	return &rs, nil
}

func (m *authManager) postRefresh(ctx context.Context, refreshToken string) (*commonrest.AuthTokenResponse, error) {
	var rs commonrest.AuthTokenResponse
	err := m.postJSON(ctx, commonrest.EndpointAuthRefresh.Compile(nil), commonrest.AuthRefreshRequest{
		RefreshToken:  refreshToken,
		ClientVersion: m.clientVersion,
	}, &rs)
	if err != nil {
		return nil, err
	}
	return &rs, nil
}

func (m *authManager) postJSON(ctx context.Context, endpoint *commonrest.CompiledEndpoint, rqBody any, rsBody any) error {
	httpClient := m.httpClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	raw, err := json.Marshal(rqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, endpoint.Endpoint.Method, m.baseURL+endpoint.URL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	if m.userAgent != "" {
		req.Header.Set("User-Agent", m.userAgent)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseHTTPStatusError(resp.StatusCode, resp.Body)
	}
	return json.UnmarshalRead(resp.Body, rsBody)
}
