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

const maxAccessTokenRefreshLead = 30 * time.Second

type authFlight struct {
	done  chan struct{}
	token string
	err   error
}

type authManager struct {
	baseURL        string
	userAgent      string
	clientVersion  string
	httpClient     *http.Client
	defaultTimeout time.Duration
	store          AccountCredentialStore
	now            func() time.Time

	mu              sync.Mutex
	loaded          bool
	accountID       string
	accessToken     string
	accessExpiresAt time.Time
	accessRefreshAt time.Time
	refreshToken    string
	persistDirty    bool
	inflight        *authFlight
}

func newAuthManager(baseURL, userAgent, clientVersion string, httpClient *http.Client, store AccountCredentialStore) *authManager {
	if store == nil {
		store = NewMemoryCredentialStore()
	}
	return &authManager{
		baseURL:        baseURL,
		userAgent:      userAgent,
		clientVersion:  clientVersion,
		httpClient:     httpClient,
		defaultTimeout: defaultHTTPTimeout,
		store:          store,
		now:            time.Now,
	}
}

func computeRefreshLead(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return 0
	}
	lead := ttl / 4
	if lead > maxAccessTokenRefreshLead {
		lead = maxAccessTokenRefreshLead
	}
	return lead
}

func (m *authManager) effectiveTimeout() time.Duration {
	if m.httpClient != nil && m.httpClient.Timeout > 0 {
		return m.httpClient.Timeout
	}
	if m.defaultTimeout > 0 {
		return m.defaultTimeout
	}
	return defaultHTTPTimeout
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

func (m *authManager) setAccessTokenLocked(token string, expiresAt time.Time) {
	m.accessToken = token
	m.accessExpiresAt = expiresAt
	ttl := expiresAt.Sub(m.now())
	m.accessRefreshAt = expiresAt.Add(-computeRefreshLead(ttl))
}

func (m *authManager) accessTokenValidLocked() bool {
	return m.accessToken != "" && m.now().Before(m.accessRefreshAt)
}

func (m *authManager) waitFlight(ctx context.Context, f *authFlight) (string, error) {
	select {
	case <-f.done:
		return f.token, f.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (m *authManager) EnsureAccessToken(ctx context.Context) (string, error) {
	m.mu.Lock()
	m.loadLocked()
	if m.inflight != nil {
		f := m.inflight
		m.mu.Unlock()
		return m.waitFlight(ctx, f)
	}
	if m.persistDirty {
		creds := &AccountCredentials{
			AccountID:    m.accountID,
			RefreshToken: m.refreshToken,
		}
		f := &authFlight{done: make(chan struct{})}
		m.inflight = f
		m.mu.Unlock()
		go m.runRetryPersist(f, creds)
		return m.waitFlight(ctx, f)
	}
	if m.accessTokenValidLocked() {
		tok := m.accessToken
		m.mu.Unlock()
		return tok, nil
	}
	f := &authFlight{done: make(chan struct{})}
	m.inflight = f
	refreshTok := m.refreshToken
	m.mu.Unlock()

	go m.runFetchAndStore(f, refreshTok)
	return m.waitFlight(ctx, f)
}

func (m *authManager) RefreshAfterUnauthorized(ctx context.Context, rejectedToken string) (string, error) {
	m.mu.Lock()
	m.loadLocked()
	if m.inflight != nil {
		f := m.inflight
		m.mu.Unlock()
		return m.waitFlight(ctx, f)
	}
	if m.persistDirty {
		if m.accessToken == rejectedToken {
			m.accessToken = ""
			m.accessExpiresAt = time.Time{}
			m.accessRefreshAt = time.Time{}
		}
		creds := &AccountCredentials{
			AccountID:    m.accountID,
			RefreshToken: m.refreshToken,
		}
		f := &authFlight{done: make(chan struct{})}
		m.inflight = f
		m.mu.Unlock()
		go m.runRetryPersist(f, creds)
		return m.waitFlight(ctx, f)
	}
	if m.accessToken != "" && m.accessToken != rejectedToken && m.accessTokenValidLocked() {
		tok := m.accessToken
		m.mu.Unlock()
		return tok, nil
	}
	m.accessToken = ""
	m.accessExpiresAt = time.Time{}
	m.accessRefreshAt = time.Time{}
	f := &authFlight{done: make(chan struct{})}
	m.inflight = f
	refreshTok := m.refreshToken
	m.mu.Unlock()

	go m.runFetchAndStore(f, refreshTok)
	return m.waitFlight(ctx, f)
}

func (m *authManager) runRetryPersist(f *authFlight, creds *AccountCredentials) {
	if saveErr := m.store.Save(creds); saveErr != nil {
		slog.Warn("Failed to persist pending account credentials", "error", saveErr)
		m.mu.Lock()
		f.err = saveErr
		m.inflight = nil
		close(f.done)
		m.mu.Unlock()
		return
	}

	m.mu.Lock()
	m.persistDirty = false
	if m.accessTokenValidLocked() {
		f.token = m.accessToken
		m.inflight = nil
		close(f.done)
		m.mu.Unlock()
		return
	}
	refreshTok := m.refreshToken
	m.mu.Unlock()

	m.runFetchAndStore(f, refreshTok)
}

func (m *authManager) runFetchAndStore(f *authFlight, refreshTok string) {
	// Detach from caller ctx so cancelling the leader does not cancel waiters sharing this flight.
	bgCtx, cancel := context.WithTimeout(context.Background(), m.effectiveTimeout())
	defer cancel()

	var (
		resp          *commonrest.AuthTokenResponse
		err           error
		clearedOnAuth bool
	)
	if refreshTok != "" {
		resp, err = m.postRefresh(bgCtx, refreshTok)
		if err != nil {
			var statusErr *HTTPStatusError
			if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusUnauthorized {
				// Stored refresh token is revoked, expired, or reused; clear and bootstrap fresh.
				clearedOnAuth = true
				if clearErr := m.store.Clear(); clearErr != nil {
					slog.Warn("Failed to clear invalidated account credentials", "error", clearErr)
				}
				resp, err = m.postAnonymous(bgCtx)
			} else {
				// Network / 5xx / 429 / insecure transport error: keep stored refresh token intact for retry.
				m.mu.Lock()
				f.err = err
				m.inflight = nil
				close(f.done)
				m.mu.Unlock()
				return
			}
		}
	} else {
		resp, err = m.postAnonymous(bgCtx)
	}

	if err != nil {
		m.mu.Lock()
		if clearedOnAuth {
			m.accountID = ""
			m.refreshToken = ""
			m.accessToken = ""
			m.accessExpiresAt = time.Time{}
			m.accessRefreshAt = time.Time{}
			m.persistDirty = false
		}
		f.err = err
		m.inflight = nil
		close(f.done)
		m.mu.Unlock()
		return
	}

	saveErr := m.store.Save(&AccountCredentials{
		AccountID:    resp.AccountID,
		RefreshToken: resp.RefreshToken,
	})
	if saveErr != nil {
		slog.Warn("Failed to persist account credentials", "error", saveErr)
	}

	m.mu.Lock()
	m.accountID = resp.AccountID
	m.refreshToken = resp.RefreshToken
	m.setAccessTokenLocked(resp.AccessToken, resp.AccessExpiresAt)
	m.loaded = true
	if saveErr != nil {
		m.persistDirty = true
		f.err = saveErr
	} else {
		m.persistDirty = false
		f.token = resp.AccessToken
	}
	m.inflight = nil
	close(f.done)
	m.mu.Unlock()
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
	if err := validateAuthBaseURL(m.baseURL); err != nil {
		return err
	}
	httpClient := authHTTPClient(m.httpClient, m.effectiveTimeout())
	if httpClient.Timeout == 0 {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, m.effectiveTimeout())
			defer cancel()
		}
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
