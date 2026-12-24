package rest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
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

	mu                sync.Mutex
	loaded            bool
	accountID         string
	accessToken       string
	accessExpiresAt   time.Time
	accessRefreshAt   time.Time
	refreshToken      string
	pendingRotationID string
	persistDirty      bool
	inflight          *authFlight
	onJoinFlight      func()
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

func generateRotationID() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate rotation id: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func (m *authManager) loadLocked() error {
	if m.loaded {
		return nil
	}
	creds, err := m.store.Load()
	if err != nil {
		if errors.Is(err, ErrCredentialsNotFound) {
			m.loaded = true
			return nil
		}
		return err
	}
	m.accountID = creds.AccountID
	m.refreshToken = creds.RefreshToken
	m.pendingRotationID = creds.PendingRotationID
	m.loaded = true
	return nil
}

func (m *authManager) AccountID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = m.loadLocked()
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
	if err := m.loadLocked(); err != nil {
		m.mu.Unlock()
		return "", err
	}
	if m.inflight != nil {
		f := m.inflight
		hook := m.onJoinFlight
		m.mu.Unlock()
		if hook != nil {
			hook()
		}
		return m.waitFlight(ctx, f)
	}
	if m.persistDirty {
		creds := &AccountCredentials{
			AccountID:         m.accountID,
			RefreshToken:      m.refreshToken,
			PendingRotationID: m.pendingRotationID,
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
	accountID := m.accountID
	refreshTok := m.refreshToken
	pendingRotID := m.pendingRotationID
	m.mu.Unlock()

	go m.runFetchAndStore(f, accountID, refreshTok, pendingRotID)
	return m.waitFlight(ctx, f)
}

func (m *authManager) RefreshAfterUnauthorized(ctx context.Context, rejectedToken string) (string, error) {
	m.mu.Lock()
	if err := m.loadLocked(); err != nil {
		m.mu.Unlock()
		return "", err
	}
	if m.inflight != nil {
		f := m.inflight
		hook := m.onJoinFlight
		m.mu.Unlock()
		if hook != nil {
			hook()
		}
		return m.waitFlight(ctx, f)
	}
	if m.persistDirty {
		if m.accessToken == rejectedToken {
			m.accessToken = ""
			m.accessExpiresAt = time.Time{}
			m.accessRefreshAt = time.Time{}
		}
		creds := &AccountCredentials{
			AccountID:         m.accountID,
			RefreshToken:      m.refreshToken,
			PendingRotationID: m.pendingRotationID,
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
	accountID := m.accountID
	refreshTok := m.refreshToken
	pendingRotID := m.pendingRotationID
	m.mu.Unlock()

	go m.runFetchAndStore(f, accountID, refreshTok, pendingRotID)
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
	accountID := m.accountID
	refreshTok := m.refreshToken
	pendingRotID := m.pendingRotationID
	m.mu.Unlock()

	m.runFetchAndStore(f, accountID, refreshTok, pendingRotID)
}

func (m *authManager) runFetchAndStore(f *authFlight, accountID, refreshTok, pendingRotID string) {
	// Detach from caller ctx so cancelling the leader does not cancel waiters sharing this flight.
	bgCtx, cancel := context.WithTimeout(context.Background(), m.effectiveTimeout())
	defer cancel()

	var (
		resp          *commonrest.AuthTokenResponse
		err           error
		clearedOnAuth bool
	)
	if refreshTok != "" {
		if pendingRotID == "" {
			rotID, genErr := generateRotationID()
			if genErr != nil {
				m.mu.Lock()
				f.err = genErr
				m.inflight = nil
				close(f.done)
				m.mu.Unlock()
				return
			}
			// Persist rotation_id before rotating so a dropped response or crash can recover idempotently.
			if saveErr := m.store.Save(&AccountCredentials{
				AccountID:         accountID,
				RefreshToken:      refreshTok,
				PendingRotationID: rotID,
			}); saveErr != nil {
				slog.Warn("Failed to persist pending rotation id", "error", saveErr)
				m.mu.Lock()
				f.err = saveErr
				m.inflight = nil
				close(f.done)
				m.mu.Unlock()
				return
			}
			pendingRotID = rotID
			m.mu.Lock()
			m.pendingRotationID = rotID
			m.mu.Unlock()
		}

		resp, err = m.postRefresh(bgCtx, refreshTok, pendingRotID)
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
				// Network / 5xx / 429 / insecure transport error: keep stored refresh token and pending rotation_id intact.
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
			m.pendingRotationID = ""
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
	m.pendingRotationID = ""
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

func (m *authManager) postRefresh(ctx context.Context, refreshToken, rotationID string) (*commonrest.AuthTokenResponse, error) {
	var rs commonrest.AuthTokenResponse
	err := m.postJSON(ctx, commonrest.EndpointAuthRefresh.Compile(nil), commonrest.AuthRefreshRequest{
		RefreshToken:  refreshToken,
		RotationID:    rotationID,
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
