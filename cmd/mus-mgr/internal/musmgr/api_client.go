package musmgr

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const (
	adminBasePath        = "/v2/admin"
	defaultPathPrefix    = "/api"
	defaultAPITimeout    = 90 * time.Second
	maxVersionAPITimeout = 15 * time.Minute
	maxTokenFileBytes    = 64 << 10
)

var ErrInsecureAPIURL = errors.New("admin API URL must use https:// (or http://localhost / loopback for local development)")

type apiClient struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

// deriveLocalAdminAPIURL builds a loopback Admin API base URL from a server
// listen address (ADMIN_ADDR) and path prefix (PATH_PREFIX). Non-loopback
// explicit hosts are rejected so plaintext HTTP is never auto-targeted outside loopback.
func deriveLocalAdminAPIURL(adminAddr, pathPrefix string) (string, bool) {
	addr := strings.TrimSpace(adminAddr)
	if addr == "" {
		return "", false
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || strings.TrimSpace(port) == "" {
		return "", false
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return "", false
	}

	var targetHost string
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "", "0.0.0.0", "127.0.0.1", "localhost":
		targetHost = "127.0.0.1"
	case "::", "::1":
		targetHost = "::1"
	default:
		parsed, err := netip.ParseAddr(host)
		if err != nil || !parsed.IsLoopback() {
			return "", false
		}
		targetHost = parsed.String()
	}

	prefix := strings.TrimSpace(pathPrefix)
	switch prefix {
	case "":
		prefix = defaultPathPrefix
	case "/":
		prefix = ""
	default:
		if !strings.HasPrefix(prefix, "/") {
			prefix = "/" + prefix
		}
		prefix = strings.TrimRight(prefix, "/")
	}

	return "http://" + net.JoinHostPort(targetHost, port) + prefix, true
}

// readTokenFile reads a single-line Admin PAT from a file path or stdin ("-").
func readTokenFile(filePath string, stdin io.Reader) (string, error) {
	cleanPath := strings.TrimSpace(filePath)
	if cleanPath == "" {
		return "", fmt.Errorf("token file path is empty")
	}

	var r io.Reader
	if cleanPath == "-" {
		if stdin == nil {
			stdin = os.Stdin
		}
		r = stdin
	} else {
		f, err := os.Open(cleanPath)
		if err != nil {
			return "", fmt.Errorf("open token file: %w", err)
		}
		defer f.Close()
		r = f
	}

	raw, err := io.ReadAll(io.LimitReader(r, maxTokenFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("read token file: %w", err)
	}
	if len(raw) > maxTokenFileBytes {
		return "", fmt.Errorf("token file exceeds maximum size (%d bytes)", maxTokenFileBytes)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", fmt.Errorf("token file is empty")
	}
	if strings.ContainsAny(token, "\r\n") {
		return "", fmt.Errorf("token file must contain a single-line token")
	}
	return token, nil
}

func validateAdminAPIURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	trimmed = strings.TrimSuffix(trimmed, adminBasePath)
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%w: %q", ErrInsecureAPIURL, raw)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: embedded credentials are not allowed", ErrInsecureAPIURL)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return trimmed, nil
	case "http":
		host := strings.ToLower(u.Hostname())
		if host == "localhost" {
			return trimmed, nil
		}
		if addr, err := netip.ParseAddr(host); err == nil && addr.IsLoopback() {
			return trimmed, nil
		}
		return "", fmt.Errorf("%w: refusing plaintext HTTP to %s", ErrInsecureAPIURL, host)
	default:
		return "", fmt.Errorf("%w: unsupported scheme %q", ErrInsecureAPIURL, u.Scheme)
	}
}

func newAPIClient(baseURL, token string) (*apiClient, error) {
	cleanURL, err := validateAdminAPIURL(baseURL)
	if err != nil {
		return nil, err
	}
	cleanToken := strings.TrimSpace(token)
	if cleanToken == "" {
		return nil, fmt.Errorf("API token not set (use --token or MUS_API_TOKEN)")
	}
	return &apiClient{
		baseURL: cleanURL,
		token:   cleanToken,
		httpClient: &http.Client{
			// Apply per-request deadlines via context so slow multi-file version verification can extend timeout.
			Timeout: 0,
			// Never follow redirects to prevent leaking Authorization Bearer PATs.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func (c *apiClient) do(ctx context.Context, method, path string, query url.Values, reqBody, respBody any) error {
	return c.doWithTimeout(ctx, defaultAPITimeout, method, path, query, reqBody, respBody)
}

func (c *apiClient) doWithTimeout(ctx context.Context, timeout time.Duration, method, path string, query url.Values, reqBody, respBody any) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	fullURL := c.baseURL + adminBasePath + path
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}
	var bodyReader io.Reader
	if reqBody != nil {
		var buf bytes.Buffer
		if err := json.MarshalWrite(&buf, reqBody); err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = &buf
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "mus-mgr/2.0")
	req.Header.Set("Authorization", "Bearer "+c.token)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("unexpected redirect %d from admin API", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr rest.APIErrorResponse
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.Error != "" {
			if apiErr.Code != "" {
				return fmt.Errorf("HTTP %d (%s): %s", resp.StatusCode, apiErr.Code, apiErr.Error)
			}
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, apiErr.Error)
		}
		msg := strings.TrimSpace(string(raw))
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	if respBody != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, respBody); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// --- Mods ---

func (c *apiClient) listMods(ctx context.Context, after string, limit int) (*rest.AdminModListResponse, error) {
	q := url.Values{}
	if after != "" {
		q.Set("after", after)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out rest.AdminModListResponse
	if err := c.do(ctx, http.MethodGet, "/mods", q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) getMod(ctx context.Context, modID string) (*rest.AdminMod, error) {
	var out rest.AdminMod
	if err := c.do(ctx, http.MethodGet, "/mods/"+url.PathEscape(modID), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) createMod(ctx context.Context, req rest.AdminCreateModRequest) (*rest.AdminMod, error) {
	var out rest.AdminMod
	if err := c.do(ctx, http.MethodPost, "/mods", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) updateMod(ctx context.Context, modID string, req rest.AdminUpdateModRequest) (*rest.AdminMod, error) {
	var out rest.AdminMod
	if err := c.do(ctx, http.MethodPatch, "/mods/"+url.PathEscape(modID), nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) deleteMod(ctx context.Context, modID string) error {
	return c.do(ctx, http.MethodDelete, "/mods/"+url.PathEscape(modID), nil, nil, nil)
}

func (c *apiClient) approveMod(ctx context.Context, modID string, req rest.AdminApproveModRequest) (*rest.AdminMod, error) {
	var out rest.AdminMod
	if err := c.do(ctx, http.MethodPost, "/mods/"+url.PathEscape(modID)+"/approve", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) suspendMod(ctx context.Context, modID string, req rest.AdminSuspendModRequest) (*rest.AdminMod, error) {
	var out rest.AdminMod
	if err := c.do(ctx, http.MethodPost, "/mods/"+url.PathEscape(modID)+"/suspend", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Versions ---

func (c *apiClient) listVersions(ctx context.Context, modID string) (*rest.AdminModVersionListResponse, error) {
	var out rest.AdminModVersionListResponse
	if err := c.do(ctx, http.MethodGet, "/mods/"+url.PathEscape(modID)+"/versions", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) getVersion(ctx context.Context, modID, versionID string) (*rest.AdminModVersion, error) {
	var out rest.AdminModVersion
	path := "/mods/" + url.PathEscape(modID) + "/versions/" + url.PathEscape(versionID)
	if err := c.do(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func versionVerifyTimeout(req rest.AdminCreateModVersionRequest) time.Duration {
	urlCount := 0
	for _, f := range req.Files {
		urlCount += len(f.Downloads)
	}
	d := max(defaultAPITimeout, time.Duration(urlCount)*65*time.Second+30*time.Second)
	return min(d, maxVersionAPITimeout)
}

func (c *apiClient) createVersion(ctx context.Context, modID string, req rest.AdminCreateModVersionRequest) (*rest.AdminModVersion, error) {
	var out rest.AdminModVersion
	if err := c.doWithTimeout(ctx, versionVerifyTimeout(req), http.MethodPost, "/mods/"+url.PathEscape(modID)+"/versions", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) updateVersion(ctx context.Context, modID, versionID string, req rest.AdminUpdateModVersionRequest) (*rest.AdminModVersion, error) {
	var out rest.AdminModVersion
	path := "/mods/" + url.PathEscape(modID) + "/versions/" + url.PathEscape(versionID)
	if err := c.do(ctx, http.MethodPatch, path, nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) yankVersion(ctx context.Context, modID, versionID string) (*rest.AdminModVersion, error) {
	var out rest.AdminModVersion
	path := "/mods/" + url.PathEscape(modID) + "/versions/" + url.PathEscape(versionID) + "/yank"
	if err := c.do(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) deleteVersion(ctx context.Context, modID, versionID string) error {
	path := "/mods/" + url.PathEscape(modID) + "/versions/" + url.PathEscape(versionID)
	return c.do(ctx, http.MethodDelete, path, nil, nil, nil)
}

// --- Flags ---

func (c *apiClient) listFlags(ctx context.Context) (*rest.AdminFlagsListResponse, error) {
	var out rest.AdminFlagsListResponse
	if err := c.do(ctx, http.MethodGet, "/flags", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) getFlag(ctx context.Context, key string) (*rest.AdminFeatureFlag, error) {
	var out rest.AdminFeatureFlag
	if err := c.do(ctx, http.MethodGet, "/flags/"+url.PathEscape(key), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) upsertFlag(ctx context.Context, key string, req rest.AdminUpsertFlagRequest) (*rest.AdminFeatureFlag, error) {
	var out rest.AdminFeatureFlag
	if err := c.do(ctx, http.MethodPut, "/flags/"+url.PathEscape(key), nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) deleteFlag(ctx context.Context, key string) error {
	return c.do(ctx, http.MethodDelete, "/flags/"+url.PathEscape(key), nil, nil, nil)
}

func (c *apiClient) listFlagOverrides(ctx context.Context, key string) (*rest.AdminFlagOverridesListResponse, error) {
	var out rest.AdminFlagOverridesListResponse
	if err := c.do(ctx, http.MethodGet, "/flags/"+url.PathEscape(key)+"/overrides", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) upsertFlagOverride(ctx context.Context, key string, req rest.AdminUpsertFlagOverrideRequest) (*rest.AdminFlagOverride, error) {
	var out rest.AdminFlagOverride
	if err := c.do(ctx, http.MethodPost, "/flags/"+url.PathEscape(key)+"/overrides", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) deleteFlagOverride(ctx context.Context, key, overrideID string) error {
	path := "/flags/" + url.PathEscape(key) + "/overrides/" + url.PathEscape(overrideID)
	return c.do(ctx, http.MethodDelete, path, nil, nil, nil)
}

// --- API Keys ---

func (c *apiClient) listAPIKeys(ctx context.Context) (*rest.AdminAPIKeysListResponse, error) {
	var out rest.AdminAPIKeysListResponse
	if err := c.do(ctx, http.MethodGet, "/api-keys", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) createAPIKey(ctx context.Context, req rest.AdminCreateAPIKeyRequest) (*rest.AdminCreateAPIKeyResponse, error) {
	var out rest.AdminCreateAPIKeyResponse
	if err := c.do(ctx, http.MethodPost, "/api-keys", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *apiClient) revokeAPIKey(ctx context.Context, keyID string) error {
	return c.do(ctx, http.MethodDelete, "/api-keys/"+url.PathEscape(keyID), nil, nil, nil)
}

// --- Audit Logs ---

func (c *apiClient) listAuditLogs(ctx context.Context, action, targetType, before, beforeID string, limit int) (*rest.AdminAuditLogsResponse, error) {
	q := url.Values{}
	if action != "" {
		q.Set("action", action)
	}
	if targetType != "" {
		q.Set("target_type", targetType)
	}
	if before != "" {
		q.Set("before", before)
	}
	if beforeID != "" {
		q.Set("before_id", beforeID)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out rest.AdminAuditLogsResponse
	if err := c.do(ctx, http.MethodGet, "/audit-logs", q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
