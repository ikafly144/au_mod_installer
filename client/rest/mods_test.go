package rest

import (
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/common/rest/model"
)

func TestClientImpl_CheckForUpdates(t *testing.T) {
	// モックサーバーのセットアップ
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Logf("Received request: %s %s", r.Method, r.URL.Path)
		switch r.URL.Path {
		case "/mod/mod-1":
			// Mod 1 の詳細（最新バージョンは v1.1.0）
			mod := model.ModDetails{ID: "mod-1", LatestVersionID: "v1.1.0"}
			if err := json.MarshalWrite(w, mod); err != nil {
				t.Errorf("Failed to encode response: %v", err)
			}
		case "/mod/mod-1/version/v1.1.0":
			// Mod 1 の最新バージョンの詳細
			version := model.ModVersionDetails{VersionID: "v1.1.0", ModID: "mod-1"}
			if err := json.MarshalWrite(w, version); err != nil {
				t.Errorf("Failed to encode response: %v", err)
			}
		case "/mod/mod-2":
			// Mod 2 の詳細（最新バージョンは v2.0.0）
			mod := model.ModDetails{ID: "mod-2", LatestVersionID: "v2.0.0"}
			if err := json.MarshalWrite(w, mod); err != nil {
				t.Errorf("Failed to encode response: %v", err)
			}
		case "/mod/mod-2/version/v2.0.0":
			// Mod 2 の最新バージョンの詳細
			version := model.ModVersionDetails{VersionID: "v2.0.0", ModID: "mod-2"}
			if err := json.MarshalWrite(w, version); err != nil {
				t.Errorf("Failed to encode response: %v", err)
			}
		default:
			t.Errorf("Unexpected request path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := NewClient(server.URL)

	installed := map[string]string{
		"mod-1": "v1.0.0", // アップデートあり
		"mod-2": "v2.0.0", // 最新
	}

	updates, err := client.CheckForUpdates(installed)
	require.NoError(t, err)

	assert.Len(t, updates, 1)
	assert.Contains(t, updates, "mod-1")
	assert.Equal(t, "v1.1.0", updates["mod-1"].VersionID)
	assert.NotContains(t, updates, "mod-2")
}

func TestClientImpl_ValidateAuthBaseURL(t *testing.T) {
	assert.NoError(t, validateAuthBaseURL("https://example.com/api/v3"))
	assert.NoError(t, validateAuthBaseURL("http://localhost:8180"))
	assert.NoError(t, validateAuthBaseURL("http://127.0.0.1:8180"))
	assert.NoError(t, validateAuthBaseURL("http://[::1]:8180"))
	assert.ErrorIs(t, validateAuthBaseURL("http://192.0.2.10:8180"), ErrAuthInsecureTransport)
	assert.ErrorIs(t, validateAuthBaseURL("ftp://example.com"), ErrAuthInsecureTransport)
}

func TestClientImpl_APIVersionDeprecatedAndStalledErrorBody(t *testing.T) {
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"error":"deprecated","code":"api_version_deprecated","deprecated_version":"v1","latest_version":"v2"}`))
		case "/stalled":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
		case "/deprecated":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"error":"deprecated","code":"api_version_deprecated","deprecated_version":"v1","latest_version":"v2"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer func() {
		close(release)
		ts.Close()
	}()

	client := NewClient(ts.URL)
	_, err := client.GetHealthStatus()
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrAPIVersionDeprecated)

	stalledClient := NewClient(ts.URL, WithHTTPClient(&http.Client{}))
	stalledClient.defaultTimeout = 100 * time.Millisecond

	start := time.Now()
	ep := restcommon.Endpoint{Method: http.MethodGet, Route: "/stalled"}
	err = stalledClient.do(ep.Compile(nil), nil, nil, 1)
	require.Error(t, err)
	assert.Less(t, time.Since(start), 2*time.Second)
	var statusErr *HTTPStatusError
	require.True(t, errors.As(err, &statusErr))
	assert.Equal(t, http.StatusServiceUnavailable, statusErr.StatusCode)

	depEp := restcommon.Endpoint{Method: http.MethodGet, Route: "/deprecated"}
	err = stalledClient.do(depEp.Compile(nil), nil, nil, 1)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrAPIVersionDeprecated)
}
