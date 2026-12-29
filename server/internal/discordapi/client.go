package discordapi

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultHTTPTimeout   = 15 * time.Second
	maxResponseBodyBytes = 1 << 20 // 1 MiB
	userAgent            = "ModOfUsServer/2.1 (+https://github.com/ikafly144/au_mod_installer)"
)

// HTTPClient is a net/http implementation of Client targeting Discord REST API v10.
type HTTPClient struct {
	appID        uint64
	botToken     string
	clientSecret string
	baseURL      string
	httpClient   *http.Client
}

var _ Client = (*HTTPClient)(nil)

// NewHTTPClient creates a new Discord REST API v10 HTTPClient.
func NewHTTPClient(cfg Config) *HTTPClient {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &HTTPClient{
		appID:        cfg.AppID,
		botToken:     strings.TrimSpace(cfg.BotToken),
		clientSecret: strings.TrimSpace(cfg.ClientSecret),
		baseURL:      baseURL,
		httpClient:   hc,
	}
}

// HasBotCredentials reports whether Bot Token endpoint credentials are configured.
func (c *HTTPClient) HasBotCredentials() bool {
	return c != nil && c.appID > 0 && c.botToken != ""
}

// HasOAuthCredentials reports whether Confidential OAuth2 credentials are configured.
func (c *HTTPClient) HasOAuthCredentials() bool {
	return c != nil && c.appID > 0 && c.clientSecret != ""
}

type discordErrorPayload struct {
	Code             int     `json:"code"`
	Message          string  `json:"message"`
	Error            string  `json:"error"`
	ErrorDescription string  `json:"error_description"`
	RetryAfter       float64 `json:"retry_after"`
}

func parseDiscordError(statusCode int, body []byte) error {
	apiErr := &APIError{
		StatusCode: statusCode,
		Message:    http.StatusText(statusCode),
	}
	var payload discordErrorPayload
	if len(body) > 0 && json.Unmarshal(body, &payload) == nil {
		apiErr.Code = payload.Code
		apiErr.RetryAfter = payload.RetryAfter
		switch {
		case payload.Message != "":
			apiErr.Message = payload.Message
		case payload.ErrorDescription != "":
			apiErr.Message = payload.ErrorDescription
		case payload.Error != "":
			apiErr.Message = payload.Error
		}
	}
	return apiErr
}

func (c *HTTPClient) doJSON(ctx context.Context, method, path, authHeader string, reqBody any, dst any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal discord request: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("build discord request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	return c.execute(req, dst)
}

func (c *HTTPClient) doForm(ctx context.Context, path string, form url.Values, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build discord form request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.execute(req, dst)
}

func (c *HTTPClient) execute(req *http.Request, dst any) error {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUpstream, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes+1))
	if err != nil {
		return fmt.Errorf("%w: read response body: %v", ErrUpstream, err)
	}
	if len(body) > maxResponseBodyBytes {
		return fmt.Errorf("%w: response body exceeded limit", ErrUpstream)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseDiscordError(resp.StatusCode, body)
	}
	if dst == nil || len(body) == 0 || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("%w: decode response: %v", ErrUpstream, err)
	}
	return nil
}

func (c *HTTPClient) IssueProvisionalToken(ctx context.Context, externalUserID string) (*ProvisionalTokenResponse, error) {
	if !c.HasBotCredentials() {
		return nil, ErrNotConfigured
	}
	externalUserID = strings.TrimSpace(externalUserID)
	if externalUserID == "" {
		return nil, fmt.Errorf("%w: external_user_id is required", ErrBadRequest)
	}
	payload := struct {
		ApplicationID  string `json:"application_id"`
		ExternalUserID string `json:"external_user_id"`
	}{
		ApplicationID:  strconv.FormatUint(c.appID, 10),
		ExternalUserID: externalUserID,
	}
	var out ProvisionalTokenResponse
	if err := c.doJSON(ctx, http.MethodPost, "/partner-sdk/token/bot", "Bot "+c.botToken, payload, &out); err != nil {
		return nil, err
	}
	if out.AccessToken == "" {
		return nil, fmt.Errorf("%w: empty provisional access_token", ErrUpstream)
	}
	return &out, nil
}

func (c *HTTPClient) ExchangeAuthorizationCode(ctx context.Context, req ExchangeCodeRequest) (*OAuthTokenResponse, error) {
	if !c.HasOAuthCredentials() {
		return nil, ErrNotConfigured
	}
	if strings.TrimSpace(req.Code) == "" || strings.TrimSpace(req.CodeVerifier) == "" || strings.TrimSpace(req.RedirectURI) == "" {
		return nil, fmt.Errorf("%w: code, code_verifier, and redirect_uri are required", ErrBadRequest)
	}
	form := url.Values{}
	form.Set("client_id", strconv.FormatUint(c.appID, 10))
	form.Set("client_secret", c.clientSecret)
	form.Set("grant_type", "authorization_code")
	form.Set("code", req.Code)
	form.Set("code_verifier", req.CodeVerifier)
	form.Set("redirect_uri", req.RedirectURI)
	if req.ExternalAuthToken != "" {
		authType := req.ExternalAuthType
		if authType == "" {
			authType = ExternalAuthTypeDiscordBotIssuedAccessToken
		}
		form.Set("external_auth_type", authType)
		form.Set("external_auth_token", req.ExternalAuthToken)
	}

	var out OAuthTokenResponse
	if err := c.doForm(ctx, "/oauth2/token", form, &out); err != nil {
		return nil, err
	}
	if out.AccessToken == "" {
		return nil, fmt.Errorf("%w: empty oauth access_token", ErrUpstream)
	}
	return &out, nil
}

func (c *HTTPClient) RefreshOAuthToken(ctx context.Context, refreshToken string) (*OAuthTokenResponse, error) {
	if !c.HasOAuthCredentials() {
		return nil, ErrNotConfigured
	}
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil, fmt.Errorf("%w: refresh_token is required", ErrBadRequest)
	}
	form := url.Values{}
	form.Set("client_id", strconv.FormatUint(c.appID, 10))
	form.Set("client_secret", c.clientSecret)
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)

	var out OAuthTokenResponse
	if err := c.doForm(ctx, "/oauth2/token", form, &out); err != nil {
		return nil, err
	}
	if out.AccessToken == "" {
		return nil, fmt.Errorf("%w: empty refreshed access_token", ErrUpstream)
	}
	return &out, nil
}

func (c *HTTPClient) RevokeOAuthToken(ctx context.Context, token string) error {
	if !c.HasOAuthCredentials() {
		return ErrNotConfigured
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("%w: token is required", ErrBadRequest)
	}
	form := url.Values{}
	form.Set("client_id", strconv.FormatUint(c.appID, 10))
	form.Set("client_secret", c.clientSecret)
	form.Set("token", token)
	return c.doForm(ctx, "/oauth2/token/revoke", form, nil)
}

func (c *HTTPClient) GetCurrentUser(ctx context.Context, bearerAccessToken string) (*User, error) {
	bearerAccessToken = strings.TrimSpace(bearerAccessToken)
	if bearerAccessToken == "" {
		return nil, fmt.Errorf("%w: bearer access token is required", ErrBadRequest)
	}
	var out User
	if err := c.doJSON(ctx, http.MethodGet, "/users/@me", "Bearer "+bearerAccessToken, nil, &out); err != nil {
		return nil, err
	}
	if out.ID == "" {
		return nil, fmt.Errorf("%w: missing user id in /users/@me response", ErrUpstream)
	}
	return &out, nil
}

func (c *HTTPClient) CreateLobby(ctx context.Context, req CreateLobbyRequest) (*Lobby, error) {
	if !c.HasBotCredentials() {
		return nil, ErrNotConfigured
	}
	var out Lobby
	if err := c.doJSON(ctx, http.MethodPost, "/lobbies", "Bot "+c.botToken, req, &out); err != nil {
		return nil, err
	}
	if out.ID == "" {
		return nil, fmt.Errorf("%w: missing lobby id", ErrUpstream)
	}
	return &out, nil
}

func (c *HTTPClient) UpdateLobby(ctx context.Context, lobbyID string, req UpdateLobbyRequest) (*Lobby, error) {
	if !c.HasBotCredentials() {
		return nil, ErrNotConfigured
	}
	lobbyID = strings.TrimSpace(lobbyID)
	if lobbyID == "" {
		return nil, fmt.Errorf("%w: lobby_id is required", ErrBadRequest)
	}
	path := fmt.Sprintf("/lobbies/%s", url.PathEscape(lobbyID))
	var out Lobby
	if err := c.doJSON(ctx, http.MethodPatch, path, "Bot "+c.botToken, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *HTTPClient) AddLobbyMember(ctx context.Context, lobbyID, userID string, metadata map[string]string, flags int) (*LobbyMember, error) {
	if !c.HasBotCredentials() {
		return nil, ErrNotConfigured
	}
	lobbyID = strings.TrimSpace(lobbyID)
	userID = strings.TrimSpace(userID)
	if lobbyID == "" || userID == "" {
		return nil, fmt.Errorf("%w: lobby_id and user_id are required", ErrBadRequest)
	}
	payload := struct {
		Metadata map[string]string `json:"metadata,omitempty"`
		Flags    int               `json:"flags,omitempty"`
	}{
		Metadata: metadata,
		Flags:    flags,
	}
	path := fmt.Sprintf("/lobbies/%s/members/%s", url.PathEscape(lobbyID), url.PathEscape(userID))
	var out LobbyMember
	if err := c.doJSON(ctx, http.MethodPut, path, "Bot "+c.botToken, payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *HTTPClient) RemoveLobbyMember(ctx context.Context, lobbyID, userID string) error {
	if !c.HasBotCredentials() {
		return ErrNotConfigured
	}
	lobbyID = strings.TrimSpace(lobbyID)
	userID = strings.TrimSpace(userID)
	if lobbyID == "" || userID == "" {
		return fmt.Errorf("%w: lobby_id and user_id are required", ErrBadRequest)
	}
	path := fmt.Sprintf("/lobbies/%s/members/%s", url.PathEscape(lobbyID), url.PathEscape(userID))
	return c.doJSON(ctx, http.MethodDelete, path, "Bot "+c.botToken, nil, nil)
}

func (c *HTTPClient) DeleteLobby(ctx context.Context, lobbyID string) error {
	if !c.HasBotCredentials() {
		return ErrNotConfigured
	}
	lobbyID = strings.TrimSpace(lobbyID)
	if lobbyID == "" {
		return fmt.Errorf("%w: lobby_id is required", ErrBadRequest)
	}
	path := fmt.Sprintf("/lobbies/%s", url.PathEscape(lobbyID))
	return c.doJSON(ctx, http.MethodDelete, path, "Bot "+c.botToken, nil, nil)
}
