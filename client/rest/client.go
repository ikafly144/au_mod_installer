package rest

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const (
	defaultHTTPTimeout      = 30 * time.Second
	roomVoiceRequestTimeout = 10 * time.Second
	roomVoiceAuthBudget     = 2 * time.Second
	roomVoiceSSEIdleTimeout = 45 * time.Second
)

type HTTPStatusError struct {
	StatusCode    int
	Code          string
	Message       string
	LatestVersion string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("request failed with status code %d", e.StatusCode)
}

func (e *HTTPStatusError) HTTPStatus() int {
	if e == nil {
		return 0
	}
	return e.StatusCode
}

func (e *HTTPStatusError) Unwrap() error {
	if e != nil && e.StatusCode == http.StatusGone && e.Code == rest.ErrorCodeAPIVersionDeprecated {
		return ErrAPIVersionDeprecated
	}
	return nil
}

func parseHTTPStatusError(statusCode int, body io.Reader) *HTTPStatusError {
	statusErr := &HTTPStatusError{StatusCode: statusCode}
	if body == nil {
		return statusErr
	}
	raw, err := io.ReadAll(io.LimitReader(body, 4096))
	if err != nil || len(raw) == 0 {
		return statusErr
	}
	var payload rest.APIErrorResponse
	if err := json.Unmarshal(raw, &payload); err == nil {
		statusErr.Code = payload.Code
		statusErr.Message = payload.Error
		statusErr.LatestVersion = payload.LatestVersion
	}
	return statusErr
}

type clientImpl struct {
	BaseURL              string
	UserAgent            string
	HTTPClient           *http.Client
	defaultTimeout       time.Duration
	roomVoiceTimeout     time.Duration
	roomVoiceAuthTimeout time.Duration
	sseIdleTimeout       time.Duration
	auth                 *authManager
	authStore            AccountCredentialStore
	authClientVer        string
	authEnabled          bool
}

func (c *clientImpl) effectiveDefaultTimeout() time.Duration {
	if c.defaultTimeout > 0 {
		return c.defaultTimeout
	}
	return defaultHTTPTimeout
}

func (c *clientImpl) effectiveRoomVoiceTimeout() time.Duration {
	if c.roomVoiceTimeout > 0 {
		return c.roomVoiceTimeout
	}
	return roomVoiceRequestTimeout
}

func (c *clientImpl) effectiveRoomVoiceAuthBudget(totalTimeout time.Duration) time.Duration {
	budget := c.roomVoiceAuthTimeout
	if budget <= 0 {
		budget = roomVoiceAuthBudget
	}
	if half := totalTimeout / 2; half > 0 && budget > half {
		budget = half
	}
	return budget
}

func (c *clientImpl) effectiveSSEIdleTimeout() time.Duration {
	if c.sseIdleTimeout > 0 {
		return c.sseIdleTimeout
	}
	return roomVoiceSSEIdleTimeout
}

type encodedRequestBody struct {
	ContentType string
	Body        []byte
}

var _ Client = (*clientImpl)(nil)

type config func(*clientImpl)

func WithHTTPClient(httpClient *http.Client) config {
	return func(c *clientImpl) {
		c.HTTPClient = httpClient
	}
}

// WithAccountAuth enables automatic anonymous account bootstrap, wincred persistence,
// Bearer token injection, and singleflight 401 refresh-and-retry.
func WithAccountAuth(store AccountCredentialStore, clientVersion string) config {
	return func(c *clientImpl) {
		c.authEnabled = true
		c.authStore = store
		c.authClientVer = clientVersion
	}
}

func NewClient(baseURL string, configs ...config) *clientImpl {
	client := &clientImpl{
		BaseURL:    baseURL,
		HTTPClient: &http.Client{Timeout: defaultHTTPTimeout},
	}
	for _, config := range configs {
		config(client)
	}
	if client.authEnabled {
		client.auth = newAuthManager(client.BaseURL, client.UserAgent, client.authClientVer, client.HTTPClient, client.authStore)
	}
	return client
}

func (c *clientImpl) ServerBaseURL() string {
	return c.BaseURL
}

func (c *clientImpl) EnsureAccount(ctx context.Context) (string, error) {
	if c.auth == nil {
		return "", nil
	}
	if _, err := c.auth.EnsureAccessToken(ctx); err != nil {
		return "", err
	}
	return c.auth.AccountID(), nil
}

func (c *clientImpl) AccountID() string {
	if c.auth == nil {
		return ""
	}
	return c.auth.AccountID()
}

func (c *clientImpl) GetAuthMe(ctx context.Context) (*rest.AuthMeResponse, error) {
	var me rest.AuthMeResponse
	if err := c.doAuthenticated(ctx, c.HTTPClient, rest.EndpointAuthMe.Compile(nil), nil, nil, &me); err != nil {
		return nil, err
	}
	return &me, nil
}

func mapDiscordBrokerError(err error) error {
	if err == nil {
		return nil
	}
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Code {
		case rest.ErrorCodeDiscordNotConfigured:
			return fmt.Errorf("%w: %w", ErrDiscordNotConfigured, err)
		case rest.ErrorCodeDiscordUserNonProvisional:
			return fmt.Errorf("%w: %w", ErrDiscordUserNonProvisional, err)
		case rest.ErrorCodeDiscordAlreadyLinked:
			return fmt.Errorf("%w: %w", ErrDiscordAlreadyLinked, err)
		}
	}
	return err
}

func (c *clientImpl) IssueDiscordProvisionalToken(ctx context.Context) (*rest.AuthDiscordProvisionalTokenResponse, error) {
	if c.auth == nil {
		return nil, ErrDiscordNotConfigured
	}
	var out rest.AuthDiscordProvisionalTokenResponse
	if err := c.doAuthenticated(ctx, c.HTTPClient, rest.EndpointAuthDiscordProvisionalToken.Compile(nil), nil, nil, &out); err != nil {
		return nil, mapDiscordBrokerError(err)
	}
	return &out, nil
}

func (c *clientImpl) ExchangeDiscordCode(ctx context.Context, req rest.AuthDiscordTokenRequest) (*rest.AuthDiscordTokenResponse, error) {
	if c.auth == nil {
		return nil, ErrDiscordNotConfigured
	}
	var out rest.AuthDiscordTokenResponse
	if err := c.doAuthenticated(ctx, c.HTTPClient, rest.EndpointAuthDiscordToken.Compile(nil), nil, req, &out); err != nil {
		return nil, mapDiscordBrokerError(err)
	}
	return &out, nil
}

func (c *clientImpl) RefreshDiscordToken(ctx context.Context, refreshToken string) (*rest.AuthDiscordTokenResponse, error) {
	if c.auth == nil {
		return nil, ErrDiscordNotConfigured
	}
	var out rest.AuthDiscordTokenResponse
	if err := c.doAuthenticated(ctx, c.HTTPClient, rest.EndpointAuthDiscordRefresh.Compile(nil), nil, rest.AuthDiscordRefreshRequest{
		RefreshToken: refreshToken,
	}, &out); err != nil {
		return nil, mapDiscordBrokerError(err)
	}
	return &out, nil
}

func (c *clientImpl) RevokeDiscordToken(ctx context.Context, token string) error {
	if c.auth == nil {
		return ErrDiscordNotConfigured
	}
	if err := c.doAuthenticated(ctx, c.HTTPClient, rest.EndpointAuthDiscordRevoke.Compile(nil), nil, rest.AuthDiscordRevokeRequest{
		Token: token,
	}, nil); err != nil {
		return mapDiscordBrokerError(err)
	}
	return nil
}

// GetFlags fetches evaluated feature flags for the authenticated account.
// When the server returns 304 Not Modified, notModified is true and flags is nil.
func (c *clientImpl) GetFlags(ctx context.Context, etag string) (*rest.FlagsResponse, string, bool, error) {
	if err := validateAuthBaseURL(c.BaseURL); err != nil {
		return nil, "", false, err
	}
	if c.auth == nil {
		return nil, "", false, fmt.Errorf("account auth is not configured")
	}
	secureClient := authHTTPClient(c.HTTPClient, c.effectiveDefaultTimeout())
	token, err := c.auth.EnsureAccessToken(ctx)
	if err != nil {
		return nil, "", false, err
	}

	flags, respETag, notModified, statusErr, err := c.fetchFlagsOnce(ctx, secureClient, token, etag)
	if err == nil {
		return flags, respETag, notModified, nil
	}
	if statusErr != nil && statusErr.StatusCode == http.StatusUnauthorized {
		newToken, refreshErr := c.auth.RefreshAfterUnauthorized(ctx, token)
		if refreshErr != nil {
			return nil, "", false, err
		}
		flags, respETag, notModified, _, retryErr := c.fetchFlagsOnce(ctx, secureClient, newToken, etag)
		return flags, respETag, notModified, retryErr
	}
	return nil, "", false, err
}

func (c *clientImpl) fetchFlagsOnce(ctx context.Context, httpClient *http.Client, token, etag string) (*rest.FlagsResponse, string, bool, *HTTPStatusError, error) {
	if httpClient.Timeout == 0 {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, c.effectiveDefaultTimeout())
			defer cancel()
		}
	}
	endpoint := rest.EndpointGetFlags.Compile(nil)
	rq, err := http.NewRequestWithContext(ctx, endpoint.Endpoint.Method, c.BaseURL+endpoint.URL, nil)
	if err != nil {
		return nil, "", false, nil, err
	}
	rq.Header.Set("User-Agent", c.UserAgent)
	rq.Header.Set("Authorization", "Bearer "+token)
	if c.authClientVer != "" {
		rq.Header.Set(rest.HeaderClientVersion, c.authClientVer)
	}
	if etag != "" {
		rq.Header.Set("If-None-Match", etag)
	}

	resp, err := httpClient.Do(rq)
	if err != nil {
		return nil, "", false, nil, err
	}
	defer resp.Body.Close()

	respETag := resp.Header.Get("ETag")
	if resp.StatusCode == http.StatusNotModified {
		if respETag == "" {
			respETag = etag
		}
		return nil, respETag, true, nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		statusErr := parseHTTPStatusError(resp.StatusCode, resp.Body)
		return nil, "", false, statusErr, statusErr
	}
	var out rest.FlagsResponse
	if err := json.UnmarshalRead(resp.Body, &out); err != nil {
		return nil, "", false, nil, err
	}
	return &out, respETag, false, nil, nil
}

func authHTTPClient(base *http.Client, fallbackTimeout time.Duration) *http.Client {
	var cp http.Client
	if base != nil {
		cp = *base
	} else {
		cp.Timeout = fallbackTimeout
	}
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return ErrAuthInsecureTransport
	}
	return &cp
}

func (c *clientImpl) doAuthenticated(ctx context.Context, httpClient *http.Client, endpoint *rest.CompiledEndpoint, headers map[string]string, rqBody any, rsBody any) error {
	if c.auth == nil {
		return c.doWithClientContextAndHeaders(ctx, httpClient, endpoint, headers, rqBody, rsBody)
	}
	if err := validateAuthBaseURL(c.BaseURL); err != nil {
		return err
	}
	secureClient := authHTTPClient(httpClient, c.effectiveDefaultTimeout())
	token, err := c.auth.EnsureAccessToken(ctx)
	if err != nil {
		return err
	}
	reqHeaders := cloneHeaders(headers)
	reqHeaders["Authorization"] = "Bearer " + token

	err = c.doWithClientContextAndHeaders(ctx, secureClient, endpoint, reqHeaders, rqBody, rsBody)
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusUnauthorized {
		newToken, refreshErr := c.auth.RefreshAfterUnauthorized(ctx, token)
		if refreshErr != nil {
			return err
		}
		retryHeaders := cloneHeaders(headers)
		retryHeaders["Authorization"] = "Bearer " + newToken
		return c.doWithClientContextAndHeaders(ctx, secureClient, endpoint, retryHeaders, rqBody, rsBody)
	}
	return err
}

func cloneHeaders(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src)+1)
	maps.Copy(dst, src)
	return dst
}

func (c *clientImpl) do(endpoint *rest.CompiledEndpoint, rqBody any, rsBody any, tries int) error {
	return c.doWithContext(context.Background(), endpoint, rqBody, rsBody, tries)
}

func (c *clientImpl) roomVoiceHTTPClient(streaming bool) *http.Client {
	var cp http.Client
	if c.HTTPClient != nil {
		cp = *c.HTTPClient
	}
	if streaming && cp.Timeout > 0 {
		cp.Timeout = 0
	}
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return ErrRoomVoiceInsecureTransport
	}
	return &cp
}

func (c *clientImpl) doRoomVoiceWithHeaders(timeout time.Duration, endpoint *rest.CompiledEndpoint, headers map[string]string, rqBody any, rsBody any) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	baseHeaders := cloneHeaders(headers)
	if c.authClientVer != "" {
		baseHeaders[rest.HeaderClientVersion] = c.authClientVer
	}
	if c.auth != nil {
		authBudget := c.effectiveRoomVoiceAuthBudget(timeout)
		authCtx, authCancel := context.WithTimeout(ctx, authBudget)
		token, err := c.auth.EnsureAccessToken(authCtx)
		authCancel()
		if err == nil && token != "" {
			reqHeaders := cloneHeaders(baseHeaders)
			reqHeaders["Authorization"] = "Bearer " + token
			err = c.doWithClientContextAndHeaders(ctx, c.roomVoiceHTTPClient(false), endpoint, reqHeaders, rqBody, rsBody)
			var statusErr *HTTPStatusError
			if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusUnauthorized && statusErr.Code == rest.ErrorCodeUnauthorized {
				retryAuthCtx, retryAuthCancel := context.WithTimeout(ctx, authBudget)
				newToken, refreshErr := c.auth.RefreshAfterUnauthorized(retryAuthCtx, token)
				retryAuthCancel()
				if refreshErr == nil && newToken != "" {
					retryHeaders := cloneHeaders(baseHeaders)
					retryHeaders["Authorization"] = "Bearer " + newToken
					return c.doWithClientContextAndHeaders(ctx, c.roomVoiceHTTPClient(false), endpoint, retryHeaders, rqBody, rsBody)
				}
			}
			return err
		}
	}
	return c.doWithClientContextAndHeaders(ctx, c.roomVoiceHTTPClient(false), endpoint, baseHeaders, rqBody, rsBody)
}

func (c *clientImpl) doWithContext(ctx context.Context, endpoint *rest.CompiledEndpoint, rqBody any, rsBody any, tries int) error {
	return c.doWithContextAndHeaders(ctx, endpoint, nil, rqBody, rsBody)
}

func (c *clientImpl) doWithContextAndHeaders(ctx context.Context, endpoint *rest.CompiledEndpoint, headers map[string]string, rqBody any, rsBody any) error {
	return c.doWithClientContextAndHeaders(ctx, c.HTTPClient, endpoint, headers, rqBody, rsBody)
}

func (c *clientImpl) doWithClientContextAndHeaders(ctx context.Context, httpClient *http.Client, endpoint *rest.CompiledEndpoint, headers map[string]string, rqBody any, rsBody any) error {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: c.effectiveDefaultTimeout()}
	}
	if httpClient.Timeout == 0 {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, c.effectiveDefaultTimeout())
			defer cancel()
		}
	}
	var (
		rawRequestBody []byte
		err            error
		contentType    string
	)
	if rqBody != nil {
		switch v := rqBody.(type) {
		case []byte:
			contentType = "application/octet-stream"
			rawRequestBody = v
		case encodedRequestBody:
			contentType = v.ContentType
			rawRequestBody = v.Body
		case *encodedRequestBody:
			if v != nil {
				contentType = v.ContentType
				rawRequestBody = v.Body
			}
		default:
			contentType = "application/json"
			if rawRequestBody, err = json.Marshal(rqBody); err != nil {
				return err
			}
		}
	}

	rq, err := http.NewRequestWithContext(ctx, endpoint.Endpoint.Method, c.BaseURL+endpoint.URL, bytes.NewReader(rawRequestBody))
	if err != nil {
		return err
	}

	rq.Header.Set("User-Agent", c.UserAgent)
	if contentType != "" {
		rq.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		if v != "" {
			rq.Header.Set(k, v)
		}
	}

	resp, err := httpClient.Do(rq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseHTTPStatusError(resp.StatusCode, resp.Body)
	}
	if rsBody != nil {
		switch v := rsBody.(type) {
		case *[]byte:
			var err error
			*v, err = io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
		default:
			if err := json.UnmarshalRead(resp.Body, rsBody); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *clientImpl) GetHealthStatus() (*rest.HealthStatus, error) {
	var status rest.HealthStatus
	err := c.do(rest.EndpointHealth.Compile(nil), nil, &status, 1)
	if err != nil {
		return nil, err
	}
	return &status, nil
}

func (c *clientImpl) GetVersionInfo() (*rest.VersionInfo, error) {
	var info rest.VersionInfo
	if err := c.do(rest.EndpointGetVersionInfo.Compile(nil), nil, &info, 1); err != nil {
		return nil, err
	}
	return &info, nil
}
