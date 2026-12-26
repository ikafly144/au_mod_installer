package musmgr

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func TestValidateAdminAPIURL(t *testing.T) {
	okURLs := []string{
		"https://admin.example.com/api",
		"https://admin.example.com/api/v2/admin",
		"http://localhost:8181/api",
		"http://127.0.0.1:8181/api",
		"http://[::1]:8181/api",
	}
	for _, u := range okURLs {
		got, err := validateAdminAPIURL(u)
		assert.NoError(t, err, u)
		assert.NotContains(t, got, adminBasePath, u)
	}

	badURLs := []string{
		"",
		"http://admin.example.com/api",
		"ftp://admin.example.com/api",
		"https://user:pass@admin.example.com/api",
	}
	for _, u := range badURLs {
		_, err := validateAdminAPIURL(u)
		assert.ErrorIs(t, err, ErrInsecureAPIURL, u)
	}
}

func TestAPIClient_RejectsRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example/steal", http.StatusFound)
	}))
	defer srv.Close()

	client, err := newAPIClient(srv.URL, "mus_pat_test")
	require.NoError(t, err)
	_, err = client.listFlags(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redirect")
}

func TestCLI_ModVersionFlagAPIKeyAuditCommands(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	var seenAuth string
	var seenPaths []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenPaths = append(seenPaths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/admin/mods":
			w.WriteHeader(http.StatusCreated)
			_ = json.MarshalWrite(w, rest.AdminMod{ID: "mod-1", Name: "Mod One", Author: "Alice", Status: "published", CreatedAt: now, UpdatedAt: now})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/admin/mods/mod-1/approve":
			_ = json.MarshalWrite(w, rest.AdminMod{ID: "mod-1", Name: "Mod One", Author: "Alice", Status: "published", CreatedAt: now, UpdatedAt: now})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/admin/mods/mod-1/suspend":
			_ = json.MarshalWrite(w, rest.AdminMod{ID: "mod-1", Name: "Mod One", Author: "Alice", Status: "suspended", CreatedAt: now, UpdatedAt: now})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/admin/mods/mod-1/versions":
			w.WriteHeader(http.StatusCreated)
			_ = json.MarshalWrite(w, rest.AdminModVersion{ID: "v-1", VersionID: "1.0.0", ModID: "mod-1", Status: "published", CreatedAt: now, UpdatedAt: now})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/admin/mods/mod-1/versions/1.0.0/yank":
			_ = json.MarshalWrite(w, rest.AdminModVersion{ID: "v-1", VersionID: "1.0.0", ModID: "mod-1", Status: "yanked", CreatedAt: now, UpdatedAt: now})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v2/admin/flags/test.flag":
			_ = json.MarshalWrite(w, rest.AdminFeatureFlag{Key: "test.flag", Enabled: true, DefaultVariant: "on", UpdatedAt: now})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/admin/flags/test.flag/overrides":
			w.WriteHeader(http.StatusCreated)
			_ = json.MarshalWrite(w, rest.AdminFlagOverride{ID: "ov-1", FlagKey: "test.flag", TargetType: "account_id", TargetID: "acc-1", Variant: "on", CreatedAt: now})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/admin/api-keys":
			w.WriteHeader(http.StatusCreated)
			_ = json.MarshalWrite(w, rest.AdminCreateAPIKeyResponse{
				APIKey: rest.AdminAPIKey{ID: "k-1", AccountID: "acc-1", Name: "ci", KeyPrefix: "mus_pat_1234", Scopes: []string{"mods:write"}, CreatedAt: now},
				Token:  "mus_pat_1234567890",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/admin/audit-logs":
			_ = json.MarshalWrite(w, rest.AdminAuditLogsResponse{
				Entries: []rest.AdminAuditEntry{{ID: "a-1", ActorType: "api_key", Action: "mod.create", TargetType: "mod", TargetID: "mod-1", CreatedAt: now}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.MarshalWrite(w, rest.APIErrorResponse{Error: "not found", Code: "not_found"})
		}
	}))
	defer srv.Close()

	baseArgs := []string{"mus-mgr", "--api-url", srv.URL + "/api", "--token", "mus_pat_secret"}

	run := func(args ...string) {
		t.Helper()
		app := NewApp()
		require.NoError(t, app.Run(context.Background(), append(baseArgs, args...)))
	}

	run("mod", "add", "--id", "mod-1", "--name", "Mod One", "--author", "Alice")
	run("mod", "approve", "--source-repo", "owner/mod-1", "--ref-pattern", "refs/tags/v*", "mod-1")
	run("mod", "suspend", "--reason", "review", "mod-1")
	run("version", "add", "--mod-id", "mod-1", "--version-id", "1.0.0", "--set-latest", "--file", "https://github.com/org/repo/releases/download/v1/mod.zip")
	run("version", "yank", "mod-1", "1.0.0")

	flagFile := filepath.Join(t.TempDir(), "flag.json")
	require.NoError(t, os.WriteFile(flagFile, []byte(`{"enabled":true,"salt":"s","default_variant":"on","variants":{"on":{"enabled":true}},"rules":[]}`), 0o600))
	run("flag", "set", "test.flag", "--file", flagFile)
	run("flag", "override-add", "test.flag", "--target-id", "acc-1", "--variant", "on")
	run("api-key", "create", "--name", "ci", "--scope", "mods:write")
	run("audit", "list", "--limit", "10", "--before", "2026-12-25T10:00:00.123456789Z", "--before-id", "01950000-0000-7000-8000-000000000001")

	// Unknown JSON field in flag set must be rejected rather than silently dropped.
	badFlagFile := filepath.Join(t.TempDir(), "bad_flag.json")
	require.NoError(t, os.WriteFile(badFlagFile, []byte(`{"enabled":true,"salt":"s","default_variant":"on","variants":{"on":{"enabled":true}},"rules":[{"min_client_verison":"v2.0.0"}]}`), 0o600))
	require.Error(t, NewApp().Run(context.Background(), append(baseArgs, "flag", "set", "test.flag", "--file", badFlagFile)))

	// Expired API key status must be reported as expired rather than active.
	past := now.Add(-time.Hour)
	assert.Equal(t, "expired", apiKeyStatus(rest.AdminAPIKey{ExpiresAt: &past}, now))
	assert.Equal(t, "active", apiKeyStatus(rest.AdminAPIKey{}, now))
	assert.Equal(t, "revoked", apiKeyStatus(rest.AdminAPIKey{RevokedAt: &past}, now))

	assert.Equal(t, "Bearer mus_pat_secret", seenAuth)
	assert.Contains(t, seenPaths, "POST /api/v2/admin/mods")
	assert.Contains(t, seenPaths, "POST /api/v2/admin/mods/mod-1/approve")
	assert.Contains(t, seenPaths, "POST /api/v2/admin/mods/mod-1/suspend")
	assert.Contains(t, seenPaths, "POST /api/v2/admin/mods/mod-1/versions")
	assert.Contains(t, seenPaths, "POST /api/v2/admin/mods/mod-1/versions/1.0.0/yank")
	assert.Contains(t, seenPaths, "PUT /api/v2/admin/flags/test.flag")
	assert.Contains(t, seenPaths, "POST /api/v2/admin/flags/test.flag/overrides")
	assert.Contains(t, seenPaths, "POST /api/v2/admin/api-keys")
	assert.Contains(t, seenPaths, "GET /api/v2/admin/audit-logs")
}

func TestDeriveLocalAdminAPIURL(t *testing.T) {
	tests := []struct {
		name       string
		adminAddr  string
		pathPrefix string
		wantURL    string
		wantOK     bool
	}{
		{name: "loopback default prefix", adminAddr: "127.0.0.1:8181", pathPrefix: "", wantURL: "http://127.0.0.1:8181/api", wantOK: true},
		{name: "wildcard port only", adminAddr: ":8181", pathPrefix: "/api", wantURL: "http://127.0.0.1:8181/api", wantOK: true},
		{name: "wildcard ipv4", adminAddr: "0.0.0.0:8181", pathPrefix: "/custom/", wantURL: "http://127.0.0.1:8181/custom", wantOK: true},
		{name: "localhost", adminAddr: "localhost:8181", pathPrefix: "custom", wantURL: "http://127.0.0.1:8181/custom", wantOK: true},
		{name: "root slash prefix", adminAddr: "127.0.0.1:8181", pathPrefix: "/", wantURL: "http://127.0.0.1:8181", wantOK: true},
		{name: "ipv6 loopback", adminAddr: "[::1]:8181", pathPrefix: "/api", wantURL: "http://[::1]:8181/api", wantOK: true},
		{name: "ipv6 wildcard", adminAddr: "[::]:8181", pathPrefix: "/api", wantURL: "http://[::1]:8181/api", wantOK: true},
		{name: "alternate loopback ip", adminAddr: "127.0.0.2:8181", pathPrefix: "/api", wantURL: "http://127.0.0.2:8181/api", wantOK: true},
		{name: "empty addr", adminAddr: "", pathPrefix: "/api", wantOK: false},
		{name: "missing port", adminAddr: "127.0.0.1", pathPrefix: "/api", wantOK: false},
		{name: "empty port", adminAddr: "127.0.0.1:", pathPrefix: "/api", wantOK: false},
		{name: "invalid port", adminAddr: "127.0.0.1:99999", pathPrefix: "/api", wantOK: false},
		{name: "non-loopback ip rejected", adminAddr: "10.0.0.5:8181", pathPrefix: "/api", wantOK: false},
		{name: "non-loopback hostname rejected", adminAddr: "admin.example.com:8181", pathPrefix: "/api", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := deriveLocalAdminAPIURL(tt.adminAddr, tt.pathPrefix)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.wantURL, got)
			if ok {
				_, err := validateAdminAPIURL(got)
				assert.NoError(t, err)
			}
		})
	}
}

func TestReadTokenFile(t *testing.T) {
	dir := t.TempDir()

	validFile := filepath.Join(dir, "pat.txt")
	require.NoError(t, os.WriteFile(validFile, []byte("  mus_pat_from_file \n"), 0o600))
	tok, err := readTokenFile(validFile, nil)
	require.NoError(t, err)
	assert.Equal(t, "mus_pat_from_file", tok)

	// Stdin "-"
	tok, err = readTokenFile("-", strings.NewReader("mus_pat_from_stdin\r\n"))
	require.NoError(t, err)
	assert.Equal(t, "mus_pat_from_stdin", tok)

	// Empty file rejected
	emptyFile := filepath.Join(dir, "empty.txt")
	require.NoError(t, os.WriteFile(emptyFile, []byte("  \n\t "), 0o600))
	_, err = readTokenFile(emptyFile, nil)
	require.Error(t, err)

	// Multi-line file rejected
	multiFile := filepath.Join(dir, "multi.txt")
	require.NoError(t, os.WriteFile(multiFile, []byte("mus_pat_one\nmus_pat_two\n"), 0o600))
	_, err = readTokenFile(multiFile, nil)
	require.Error(t, err)

	// Oversized input rejected
	_, err = readTokenFile("-", strings.NewReader(strings.Repeat("a", maxTokenFileBytes+1)))
	require.Error(t, err)

	// Missing file rejected
	_, err = readTokenFile(filepath.Join(dir, "missing.txt"), nil)
	require.Error(t, err)
}

func TestCLI_AutoLocalAdminAddrAndTokenFile(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, rest.AdminFlagsListResponse{})
	}))
	defer srv.Close()

	t.Setenv("MUS_API_URL", "")
	t.Setenv("MUS_API_TOKEN", "")
	t.Setenv("MUS_API_TOKEN_FILE", "")
	t.Setenv("ADMIN_ADDR", srv.Listener.Addr().String())
	t.Setenv("PATH_PREFIX", "/custom")

	// 1. Token from file, API URL auto-derived from ADMIN_ADDR + PATH_PREFIX.
	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("mus_pat_local_file\n"), 0o600))

	app := NewApp()
	require.NoError(t, app.Run(context.Background(), []string{"mus-mgr", "--token-file", tokenFile, "flag", "list"}))
	assert.Equal(t, "Bearer mus_pat_local_file", gotAuth)
	assert.Equal(t, "/custom/v2/admin/flags", gotPath)

	// 2. Token from stdin ("-"), API URL still auto-derived.
	gotAuth, gotPath = "", ""
	appStdin := NewApp()
	appStdin.Reader = strings.NewReader("mus_pat_local_stdin\n")
	require.NoError(t, appStdin.Run(context.Background(), []string{"mus-mgr", "--token-file", "-", "flag", "list"}))
	assert.Equal(t, "Bearer mus_pat_local_stdin", gotAuth)
	assert.Equal(t, "/custom/v2/admin/flags", gotPath)

	// 3. Explicit --api-url fails when ADMIN_ADDR is disabled and --api-url omitted.
	t.Setenv("ADMIN_ADDR", "")
	err := NewApp().Run(context.Background(), []string{"mus-mgr", "--token-file", tokenFile, "flag", "list"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "api-url required")
}
