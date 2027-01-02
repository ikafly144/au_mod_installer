package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/discordapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/flags"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/friends"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/ratelimit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/roomlegacy"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/rooms"
)

type staticVersionInfoProvider struct{}

func (staticVersionInfoProvider) GetVersionInfo(ctx context.Context) (*restcommon.VersionInfo, error) {
	return &restcommon.VersionInfo{
		Branches: []restcommon.BranchInfo{{Name: "stable", Version: "v2.0.0"}},
	}, nil
}

func mustNewRouter(t *testing.T, rooms *roomlegacy.Service, vp catalog.VersionInfoProvider, pathPrefix string, spec string, trustedProxies ...string) http.Handler {
	t.Helper()
	mounts, err := ParseAPISchemas(spec)
	require.NoError(t, err)
	h, err := newRouter(RouterDeps{
		Catalog:     catalog.NewService(nil),
		Rooms:       rooms,
		VersionInfo: vp,
	}, RouterConfig{
		PathPrefix:     pathPrefix,
		Mounts:         mounts,
		TrustedProxies: trustedProxies,
	})
	require.NoError(t, err)
	return h
}

func postShareGameMultipart(t *testing.T, handler http.Handler, path string, fields map[string]string, aupack []byte) *httptest.ResponseRecorder {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	if aupack != nil {
		part, err := writer.CreateFormFile("aupack", "test.aupack")
		require.NoError(t, err)
		_, err = part.Write(aupack)
		require.NoError(t, err)
	}
	for k, v := range fields {
		require.NoError(t, writer.WriteField(k, v))
	}
	require.NoError(t, writer.Close())
	req := httptest.NewRequest(http.MethodPost, path, body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Host = "example.com"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestParseAPISchemas(t *testing.T) {
	validCases := []struct {
		spec string
		want []APISchemaMount
	}{
		{
			spec: "v1,v2",
			want: []APISchemaMount{
				{MountPath: "v1", Target: APISchemaTargetV1},
				{MountPath: "v2", Target: APISchemaTargetV2},
			},
		},
		{
			spec: "v1:deprecated,v2,staging:latest",
			want: []APISchemaMount{
				{MountPath: "v1", Target: APISchemaTargetDeprecated},
				{MountPath: "v2", Target: APISchemaTargetV2},
				{MountPath: "staging", Target: APISchemaTargetLatest},
			},
		},
		{
			spec: "v1,v2,v3",
			want: []APISchemaMount{
				{MountPath: "v1", Target: APISchemaTargetV1},
				{MountPath: "v2", Target: APISchemaTargetV2},
				{MountPath: "v3", Target: APISchemaTargetV3},
			},
		},
		{
			spec: "v2:deprecated,v3,staging:v3",
			want: []APISchemaMount{
				{MountPath: "v2", Target: APISchemaTargetDeprecated},
				{MountPath: "v3", Target: APISchemaTargetV3},
				{MountPath: "staging", Target: APISchemaTargetV3},
			},
		},
		{
			spec: "latest, /beta/:v2",
			want: []APISchemaMount{
				{MountPath: "latest", Target: APISchemaTargetLatest},
				{MountPath: "beta", Target: APISchemaTargetV2},
			},
		},
	}
	for _, tc := range validCases {
		got, err := ParseAPISchemas(tc.spec)
		require.NoError(t, err, tc.spec)
		assert.Equal(t, tc.want, got, tc.spec)
	}

	invalidCases := []string{
		"",
		"   ",
		"v1,,v2",
		"staging",
		"v4",
		"staging:v4",
		"v1,v1:deprecated",
		"v1,V1:v2",
		"health:latest",
		"a/b:latest",
		"..:latest",
		"foo:bar:baz",
	}
	for _, spec := range invalidCases {
		_, err := ParseAPISchemas(spec)
		assert.Error(t, err, "expected error for %q", spec)
	}
}

func TestRouter_ShareGame_AcceptsMultipartFormData(t *testing.T) {
	srv := roomlegacy.NewService()
	defer srv.Close()
	handler := mustNewRouter(t, srv, staticVersionInfoProvider{}, "/api", "v1,v2")

	rec := postShareGameMultipart(t, handler, "/api/v2/share_game", map[string]string{
		"lobby_code":       "ABCD",
		"server_ip":        "127.0.0.1",
		"server_port":      "22023",
		"game_version":     "2024.3.5",
		"launcher_version": "v1.6.0",
	}, []byte("pack-data"))
	require.Equal(t, http.StatusOK, rec.Code)

	var rs struct {
		SessionID string `json:"session_id"`
		HostKey   string `json:"host_key"`
		URL       string `json:"url"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rs))
	assert.NotEmpty(t, rs.SessionID)
	assert.NotEmpty(t, rs.HostKey)
	assert.Contains(t, rs.URL, "/api/v2/join_game?session_id="+rs.SessionID)

	// Verify /api/v2/join_game returns game_version and launcher_version
	joinReq := httptest.NewRequest(http.MethodGet, "/api/v2/join_game?session_id="+rs.SessionID+"&download=1", nil)
	joinRec := httptest.NewRecorder()
	handler.ServeHTTP(joinRec, joinReq)
	require.Equal(t, http.StatusOK, joinRec.Code)
	var downloadRs restcommon.JoinGameDownloadResponse
	require.NoError(t, json.Unmarshal(joinRec.Body.Bytes(), &downloadRs))
	assert.Equal(t, "2024.3.5", downloadRs.Room.GameVersion)
	assert.Equal(t, "v1.6.0", downloadRs.Room.LauncherVersion)
}

func TestRouter_MultiVersion_IsolatedRoomPoolsAndAliases(t *testing.T) {
	srv := roomlegacy.NewService()
	defer srv.Close()
	handler := mustNewRouter(t, srv, staticVersionInfoProvider{}, "/api", "v1,v2,staging:v2")

	// Health check works at root and on every active mount.
	for _, p := range []string{"/api/health", "/api/v1/health", "/api/v2/health", "/api/staging/health"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		assert.Equal(t, http.StatusOK, rec.Code, p)
	}

	// Create session on v1; launcher_version must be ignored on v1.
	v1Rec := postShareGameMultipart(t, handler, "/api/v1/share_game", map[string]string{
		"lobby_code":       "V1AA",
		"game_version":     "2024.3.5",
		"launcher_version": "v1.6.0",
	}, []byte("v1-pack"))
	require.Equal(t, http.StatusOK, v1Rec.Code)
	var v1Rs restcommon.ShareGameResponse
	require.NoError(t, json.Unmarshal(v1Rec.Body.Bytes(), &v1Rs))
	assert.Equal(t, "http://example.com/api/v1/join_game?session_id="+v1Rs.SessionID, v1Rs.URL)

	// Download from v1 succeeds without launcher_version; v2 and staging return 404.
	v1Dl := httptest.NewRecorder()
	handler.ServeHTTP(v1Dl, httptest.NewRequest(http.MethodGet, "/api/v1/join_game?session_id="+v1Rs.SessionID+"&download=1", nil))
	require.Equal(t, http.StatusOK, v1Dl.Code)
	var v1Data restcommon.JoinGameDownloadResponse
	require.NoError(t, json.Unmarshal(v1Dl.Body.Bytes(), &v1Data))
	assert.Empty(t, v1Data.Room.LauncherVersion)

	for _, p := range []string{"/api/v2/join_game", "/api/staging/join_game"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p+"?session_id="+v1Rs.SessionID+"&download=1", nil))
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
	}

	// v1 join HTML emits join_game/v1 deep link pointing at /api/v1.
	v1HTML := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/join_game?session_id="+v1Rs.SessionID, nil)
	req.Host = "example.com"
	handler.ServeHTTP(v1HTML, req)
	require.Equal(t, http.StatusOK, v1HTML.Code)
	assert.Contains(t, v1HTML.Body.String(), "mod-of-us://join_game/v1/"+v1Rs.SessionID+"?server=http%3A%2F%2Fexample.com%2Fapi%2Fv1")

	// Create session on v2; shared with staging alias, isolated from v1.
	v2Rec := postShareGameMultipart(t, handler, "/api/v2/share_game", map[string]string{
		"lobby_code":       "V2BB",
		"game_version":     "2026.9.29",
		"launcher_version": "v2.0.0",
	}, []byte("v2-pack"))
	require.Equal(t, http.StatusOK, v2Rec.Code)
	var v2Rs restcommon.ShareGameResponse
	require.NoError(t, json.Unmarshal(v2Rec.Body.Bytes(), &v2Rs))
	assert.Equal(t, "http://example.com/api/v2/join_game?session_id="+v2Rs.SessionID, v2Rs.URL)

	v1Miss := httptest.NewRecorder()
	handler.ServeHTTP(v1Miss, httptest.NewRequest(http.MethodGet, "/api/v1/join_game?session_id="+v2Rs.SessionID+"&download=1", nil))
	assert.Equal(t, http.StatusNotFound, v1Miss.Code)

	stagingDl := httptest.NewRecorder()
	handler.ServeHTTP(stagingDl, httptest.NewRequest(http.MethodGet, "/api/staging/join_game?session_id="+v2Rs.SessionID+"&download=1", nil))
	require.Equal(t, http.StatusOK, stagingDl.Code)
	var stagingData restcommon.JoinGameDownloadResponse
	require.NoError(t, json.Unmarshal(stagingDl.Body.Bytes(), &stagingData))
	assert.Equal(t, "v2.0.0", stagingData.Room.LauncherVersion)

	stagingHTML := httptest.NewRecorder()
	sReq := httptest.NewRequest(http.MethodGet, "/api/staging/join_game?session_id="+v2Rs.SessionID, nil)
	sReq.Host = "example.com"
	handler.ServeHTTP(stagingHTML, sReq)
	require.Equal(t, http.StatusOK, stagingHTML.Code)
	assert.Contains(t, stagingHTML.Body.String(), "mod-of-us://join_game/v2/"+v2Rs.SessionID+"?server=http%3A%2F%2Fexample.com%2Fapi%2Fstaging")

	// Updating expiration on v2 and staging preserves mount-scoped absolute URLs.
	for _, tc := range []struct {
		mount string
		want  string
	}{
		{"/api/v2", "http://example.com/api/v2/join_game?session_id=" + v2Rs.SessionID},
		{"/api/staging", "http://example.com/api/staging/join_game?session_id=" + v2Rs.SessionID},
	} {
		putRec := httptest.NewRecorder()
		putURL := tc.mount + "/share_game?session_id=" + v2Rs.SessionID + "&host_key=" + v2Rs.HostKey
		putReq := httptest.NewRequest(http.MethodPut, putURL, nil)
		putReq.Host = "example.com"
		handler.ServeHTTP(putRec, putReq)
		require.Equal(t, http.StatusOK, putRec.Code, tc.mount)
		var putRs restcommon.ShareGameResponse
		require.NoError(t, json.Unmarshal(putRec.Body.Bytes(), &putRs))
		assert.Equal(t, tc.want, putRs.URL, tc.mount)
	}

	// room_voice is absent on v1 (404) and shared between v2 and staging.
	roomKey := strings.Repeat("1234567890abcdef", 4)
	rvBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)

	v1RV := httptest.NewRecorder()
	handler.ServeHTTP(v1RV, httptest.NewRequest(http.MethodPost, "/api/v1/room_voice/sessions", bytes.NewReader(rvBody)))
	assert.Equal(t, http.StatusNotFound, v1RV.Code)

	v2RV := httptest.NewRecorder()
	handler.ServeHTTP(v2RV, httptest.NewRequest(http.MethodPost, "/api/v2/room_voice/sessions", bytes.NewReader(rvBody)))
	require.Equal(t, http.StatusOK, v2RV.Code)

	// Same client_id on staging hits the shared v2 room pool -> 409 Conflict.
	stagingRV := httptest.NewRecorder()
	handler.ServeHTTP(stagingRV, httptest.NewRequest(http.MethodPost, "/api/staging/room_voice/sessions", bytes.NewReader(rvBody)))
	assert.Equal(t, http.StatusConflict, stagingRV.Code)

	// Join download reports voice_enabled=true on v2 only after host enables room voice.
	voiceRec := postShareGameMultipart(t, handler, "/api/v2/share_game", map[string]string{
		"lobby_code":       "V2VC",
		"server_ip":        "10.0.0.2",
		"server_port":      "22023",
		"game_version":     "2026.9.29",
		"launcher_version": "v2.0.0",
	}, []byte("v2-vc-pack"))
	require.Equal(t, http.StatusOK, voiceRec.Code)
	var voiceShare restcommon.ShareGameResponse
	require.NoError(t, json.Unmarshal(voiceRec.Body.Bytes(), &voiceShare))

	dlBefore := httptest.NewRecorder()
	handler.ServeHTTP(dlBefore, httptest.NewRequest(http.MethodGet, "/api/v2/join_game?session_id="+voiceShare.SessionID+"&download=1", nil))
	require.Equal(t, http.StatusOK, dlBefore.Code)
	var dataBefore restcommon.JoinGameDownloadResponse
	require.NoError(t, json.Unmarshal(dlBefore.Body.Bytes(), &dataBefore))
	assert.False(t, dataBefore.VoiceEnabled)

	v2VoiceKey := restcommon.ComputeRoomVoiceKey("", 0, "10.0.0.2", 22023, "V2VC")
	rvJoinBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: v2VoiceKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	rvJoinRec := httptest.NewRecorder()
	handler.ServeHTTP(rvJoinRec, httptest.NewRequest(http.MethodPost, "/api/v2/room_voice/sessions", bytes.NewReader(rvJoinBody)))
	require.Equal(t, http.StatusOK, rvJoinRec.Code)
	var rvJoinRs restcommon.RoomVoiceSessionResponse
	require.NoError(t, json.Unmarshal(rvJoinRec.Body.Bytes(), &rvJoinRs))

	rvStateBody, err := json.Marshal(restcommon.SetRoomVoiceStateRequest{RoomKey: v2VoiceKey, Enabled: true})
	require.NoError(t, err)
	rvStateReq := httptest.NewRequest(http.MethodPut, "/api/v2/room_voice/state", bytes.NewReader(rvStateBody))
	rvStateReq.Header.Set(restcommon.HeaderRoomVoiceToken, rvJoinRs.SessionToken)
	rvStateRec := httptest.NewRecorder()
	handler.ServeHTTP(rvStateRec, rvStateReq)
	require.Equal(t, http.StatusOK, rvStateRec.Code)

	dlAfter := httptest.NewRecorder()
	handler.ServeHTTP(dlAfter, httptest.NewRequest(http.MethodGet, "/api/v2/join_game?session_id="+voiceShare.SessionID+"&download=1", nil))
	require.Equal(t, http.StatusOK, dlAfter.Code)
	var dataAfter restcommon.JoinGameDownloadResponse
	require.NoError(t, json.Unmarshal(dlAfter.Body.Bytes(), &dataAfter))
	assert.True(t, dataAfter.VoiceEnabled)
}

func TestRouter_DeprecatedSchema(t *testing.T) {
	srv := roomlegacy.NewService()
	defer srv.Close()
	handler := mustNewRouter(t, srv, staticVersionInfoProvider{}, "/api", "v1:deprecated,v2")

	// Root health and v2 remain operational.
	for _, p := range []string{"/api/health", "/api/v2/health", "/api/v2/version_info"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		assert.Equal(t, http.StatusOK, rec.Code, p)
	}

	// Deprecated v1 keeps GET /version_info at 200 OK for legacy auto-updates.
	verRec := httptest.NewRecorder()
	handler.ServeHTTP(verRec, httptest.NewRequest(http.MethodGet, "/api/v1/version_info", nil))
	require.Equal(t, http.StatusOK, verRec.Code)
	var ver restcommon.VersionInfo
	require.NoError(t, json.Unmarshal(verRec.Body.Bytes(), &ver))
	require.Len(t, ver.Branches, 1)
	assert.Equal(t, "v2.0.0", ver.Branches[0].Version)

	// All other endpoints under deprecated v1 return 410 Gone JSON with deprecation headers.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/health"},
		{http.MethodGet, "/api/v1/mods"},
		{http.MethodPost, "/api/v1/share_game"},
		{http.MethodGet, "/api/v1/join_game?session_id=abc&download=1"},
		{http.MethodPost, "/api/v1/room_voice/sessions"},
		{http.MethodGet, "/api/v1"},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		assert.Equal(t, http.StatusGone, rec.Code, tc.method+" "+tc.path)
		assert.Equal(t, "true", rec.Header().Get(restcommon.HeaderDeprecation))
		assert.Equal(t, restcommon.APIVersionLatest, rec.Header().Get(restcommon.HeaderAPILatestVersion))

		var errBody restcommon.APIErrorResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &errBody), tc.path)
		assert.Equal(t, restcommon.ErrorCodeAPIVersionDeprecated, errBody.Code)
		assert.Equal(t, "v1", errBody.DeprecatedVersion)
		assert.Equal(t, restcommon.APIVersionLatest, errBody.LatestVersion)
	}

	// Browser GET /api/v1/join_game returns 410 HTML update page without deep link redirect.
	htmlRec := httptest.NewRecorder()
	handler.ServeHTTP(htmlRec, httptest.NewRequest(http.MethodGet, "/api/v1/join_game?session_id=abc", nil))
	assert.Equal(t, http.StatusGone, htmlRec.Code)
	assert.Equal(t, "true", htmlRec.Header().Get(restcommon.HeaderDeprecation))
	assert.Equal(t, "text/html; charset=utf-8", htmlRec.Header().Get("Content-Type"))
	assert.Contains(t, htmlRec.Body.String(), "最新版をダウンロード")
	assert.Contains(t, htmlRec.Body.String(), "新しい参加リンク")
	assert.Contains(t, htmlRec.Body.String(), launcherReleaseURL)
	assert.NotContains(t, htmlRec.Body.String(), "mod-of-us://join_game/")
}

func TestRouter_ShareGame_RejectsInvalidServerPort(t *testing.T) {
	srv := roomlegacy.NewService()
	defer srv.Close()
	handler := mustNewRouter(t, srv, staticVersionInfoProvider{}, "", "v2")

	rec := postShareGameMultipart(t, handler, "/v2/share_game", map[string]string{
		"server_port": "not-a-number",
	}, []byte("pack-data"))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestJoinGameHTML(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		html := joinGameHTML("", "mod-of-us://join_game/v2/test-session?server=http%3A%2F%2Flocalhost%3A8080", true)
		assert.Contains(t, html, "参加リンクを開いています...")
		assert.NotContains(t, html, `class="error"`)
		assert.Contains(t, html, `href="mod-of-us://join_game/v2/test-session?server=http%3A%2F%2Flocalhost%3A8080"`)
		assert.Contains(t, html, `const link="mod-of-us:\/\/join_game\/v2\/test-session?server=http%3A%2F%2Flocalhost%3A8080";`)
		assert.Contains(t, html, launcherReleaseURL)
	})

	t.Run("failure with error message", func(t *testing.T) {
		html := joinGameHTML("エラーが発生しました & <script>", "mod-of-us://join_game/v1/test-session?error_type=invalid_session&server=http%3A%2F%2Flocalhost%3A8080", false)
		assert.Contains(t, html, "参加リンクを開けませんでした。")
		assert.Contains(t, html, `<p class="error">エラーが発生しました &amp; &lt;script&gt;</p>`)
		assert.Contains(t, html, `href="mod-of-us://join_game/v1/test-session?error_type=invalid_session&amp;server=http%3A%2F%2Flocalhost%3A8080"`)
		assert.Contains(t, html, launcherReleaseURL)
	})

	t.Run("deprecated version HTML omits deep link", func(t *testing.T) {
		html := joinGameHTML("サポートが終了しました。", "", false)
		assert.Contains(t, html, "サポートが終了しました。")
		assert.Contains(t, html, "最新版をダウンロード")
		assert.Contains(t, html, "新しい参加リンク")
		assert.NotContains(t, html, "window.location.href")
		assert.Contains(t, html, launcherReleaseURL)
	})
}

func TestBuildJoinGameDeepLink(t *testing.T) {
	assert.Equal(
		t,
		"mod-of-us://join_game/v2/test-session?server=http%3A%2F%2Flocalhost%3A8080%2Fapi%2Fv2",
		buildJoinGameDeepLink("v2", "http://localhost:8080/api/v2", "test-session", ""),
	)
	assert.Equal(
		t,
		"mod-of-us://join_game/v1/test-session?error_type=invalid_session&server=http%3A%2F%2Flocalhost%3A8080",
		buildJoinGameDeepLink("v1", "http://localhost:8080", "test-session", restcommon.JoinGameErrorInvalidSession),
	)
	assert.Equal(
		t,
		"mod-of-us://join_game/v1/test-session?error_type=session_not_found&server=http%3A%2F%2Flocalhost%3A8080",
		buildJoinGameDeepLink("v1", "http://localhost:8080", "test-session", restcommon.JoinGameErrorSessionNotFound),
	)
	assert.Equal(
		t,
		"mod-of-us://join_game/v2/test-session?error_type=session_expired&server=http%3A%2F%2Flocalhost%3A8080",
		buildJoinGameDeepLink("v2", "http://localhost:8080", "test-session", restcommon.JoinGameErrorSessionExpired),
	)
}

func TestRouter_JoinGame_HTML(t *testing.T) {
	srv := roomlegacy.NewService()
	defer srv.Close()
	handler := mustNewRouter(t, srv, staticVersionInfoProvider{}, "", "v1,v2")

	t.Run("valid session returns HTML", func(t *testing.T) {
		createRec := postShareGameMultipart(t, handler, "/v2/share_game", nil, []byte("pack-data"))
		require.Equal(t, http.StatusOK, createRec.Code)

		var rs struct {
			SessionID string `json:"session_id"`
		}
		require.NoError(t, json.Unmarshal(createRec.Body.Bytes(), &rs))

		joinReq := httptest.NewRequest(http.MethodGet, "/v2/join_game?session_id="+rs.SessionID, nil)
		joinRec := httptest.NewRecorder()
		handler.ServeHTTP(joinRec, joinReq)

		assert.Equal(t, http.StatusOK, joinRec.Code)
		assert.Equal(t, "text/html; charset=utf-8", joinRec.Header().Get("Content-Type"))
		assert.Contains(t, joinRec.Body.String(), "参加リンクを開いています...")
		assert.Contains(t, joinRec.Body.String(), "mod-of-us://join_game/v2/"+rs.SessionID+"?server=")
	})

	t.Run("non-existent session returns 404 HTML", func(t *testing.T) {
		joinReq := httptest.NewRequest(http.MethodGet, "/v2/join_game?session_id=nonexistent", nil)
		joinRec := httptest.NewRecorder()
		handler.ServeHTTP(joinRec, joinReq)

		assert.Equal(t, http.StatusNotFound, joinRec.Code)
		assert.Equal(t, "text/html; charset=utf-8", joinRec.Header().Get("Content-Type"))
		assert.Contains(t, joinRec.Body.String(), "この参加リンクは見つかりません。")
		assert.Contains(t, joinRec.Body.String(), "参加リンクを開けませんでした。")
		assert.Contains(t, joinRec.Body.String(), "error_type=session_not_found")
	})
}

func readNextSSEStateEvent(t *testing.T, scanner *bufio.Scanner) restcommon.RoomVoiceEvent {
	t.Helper()
	var eventName string
	var dataLines []string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if len(dataLines) > 0 && (eventName == "" || eventName == "state") {
				var ev restcommon.RoomVoiceEvent
				require.NoError(t, json.Unmarshal([]byte(strings.Join(dataLines, "\n")), &ev))
				return ev
			}
			eventName = ""
			dataLines = nil
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if after, ok := strings.CutPrefix(line, "event:"); ok {
			eventName = strings.TrimSpace(after)
		} else if after, ok := strings.CutPrefix(line, "data:"); ok {
			dataLines = append(dataLines, strings.TrimPrefix(after, " "))
		}
	}
	t.Fatalf("SSE stream ended before event (err=%v)", scanner.Err())
	return restcommon.RoomVoiceEvent{}
}

func TestRouter_RoomVoice_SessionAndSSEFlow(t *testing.T) {
	srv := roomlegacy.NewService()
	defer srv.Close()
	handler := mustNewRouter(t, srv, staticVersionInfoProvider{}, "", "v2", "127.0.0.1", "::1")
	ts := httptest.NewServer(handler)
	defer ts.Close()
	client := ts.Client()
	roomKey := strings.Repeat("0123456789abcdef", 4)

	// Invalid room key -> 400
	badBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: "invalid", ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	resp, err := client.Post(ts.URL+"/v2/room_voice/sessions", "application/json", bytes.NewReader(badBody))
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// Missing token -> 401
	req, err := http.NewRequest(http.MethodPut, ts.URL+"/v2/room_voice/state", bytes.NewBufferString(`{"room_key":"`+roomKey+`","enabled":true}`))
	require.NoError(t, err)
	resp, err = client.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// Host joins.
	hostJoinBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	req, err = http.NewRequest(http.MethodPost, ts.URL+"/v2/room_voice/sessions", bytes.NewReader(hostJoinBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "203.0.113.1")
	resp, err = client.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var hostRs restcommon.RoomVoiceSessionResponse
	require.NoError(t, json.UnmarshalRead(resp.Body, &hostRs))
	resp.Body.Close()
	assert.NotEmpty(t, hostRs.SessionToken)
	assert.True(t, hostRs.IsAuthorizedHost)
	assert.False(t, hostRs.Enabled)

	// Duplicate client_id -> 409
	req, err = http.NewRequest(http.MethodPost, ts.URL+"/v2/room_voice/sessions", bytes.NewReader(hostJoinBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "203.0.113.2")
	resp, err = client.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusConflict, resp.StatusCode)

	// Guest joins.
	guestJoinBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 2, HostClientID: 1})
	require.NoError(t, err)
	req, err = http.NewRequest(http.MethodPost, ts.URL+"/v2/room_voice/sessions", bytes.NewReader(guestJoinBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "203.0.113.2")
	resp, err = client.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var guestRs restcommon.RoomVoiceSessionResponse
	require.NoError(t, json.UnmarshalRead(resp.Body, &guestRs))
	resp.Body.Close()
	assert.NotEmpty(t, guestRs.SessionToken)
	assert.False(t, guestRs.IsAuthorizedHost)

	// Guest cannot enable VC -> 403
	enableBody, err := json.Marshal(restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	require.NoError(t, err)
	req, err = http.NewRequest(http.MethodPut, ts.URL+"/v2/room_voice/state", bytes.NewReader(enableBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(restcommon.HeaderRoomVoiceToken, guestRs.SessionToken)
	req.Header.Set("X-Forwarded-For", "203.0.113.2")
	resp, err = client.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// Guest subscribes to SSE events.
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	defer cancelSSE()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/v2/room_voice/events?room_key="+roomKey, nil)
	require.NoError(t, err)
	sseReq.Header.Set(restcommon.HeaderRoomVoiceToken, guestRs.SessionToken)
	sseResp, err := client.Do(sseReq)
	require.NoError(t, err)
	defer sseResp.Body.Close()
	require.Equal(t, http.StatusOK, sseResp.StatusCode)
	assert.Equal(t, "no", sseResp.Header.Get("X-Accel-Buffering"))
	assert.Contains(t, sseResp.Header.Get("Content-Type"), "text/event-stream")

	scanner := bufio.NewScanner(sseResp.Body)
	initEv := readNextSSEStateEvent(t, scanner)
	assert.False(t, initEv.Enabled)
	assert.False(t, initEv.IsAuthorizedHost)

	// Host enables VC -> guest receives SSE event immediately.
	req, err = http.NewRequest(http.MethodPut, ts.URL+"/v2/room_voice/state", bytes.NewReader(enableBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(restcommon.HeaderRoomVoiceToken, hostRs.SessionToken)
	req.Header.Set("X-Forwarded-For", "203.0.113.1")
	resp, err = client.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	enabledEv := readNextSSEStateEvent(t, scanner)
	assert.True(t, enabledEv.Enabled)
	assert.False(t, enabledEv.IsAuthorizedHost)

	// Host leaves and guest reports itself as new host -> guest receives IsAuthorizedHost=true.
	delReq, err := http.NewRequest(http.MethodDelete, ts.URL+"/v2/room_voice/sessions?room_key="+roomKey, nil)
	require.NoError(t, err)
	delReq.Header.Set(restcommon.HeaderRoomVoiceToken, hostRs.SessionToken)
	resp, err = client.Do(delReq)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	updBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 2, HostClientID: 2})
	require.NoError(t, err)
	updReq, err := http.NewRequest(http.MethodPut, ts.URL+"/v2/room_voice/sessions", bytes.NewReader(updBody))
	require.NoError(t, err)
	updReq.Header.Set("Content-Type", "application/json")
	updReq.Header.Set(restcommon.HeaderRoomVoiceToken, guestRs.SessionToken)
	updReq.Header.Set("X-Forwarded-For", "203.0.113.2")
	resp, err = client.Do(updReq)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	migratedEv := readNextSSEStateEvent(t, scanner)
	assert.True(t, migratedEv.Enabled)
	assert.Equal(t, 2, migratedEv.EffectiveHostID)
	assert.True(t, migratedEv.IsAuthorizedHost)
}

func TestRouter_RoomVoice_TrustedProxyRateLimit(t *testing.T) {
	srv := roomlegacy.NewService()
	defer srv.Close()
	handler := mustNewRouter(t, srv, staticVersionInfoProvider{}, "", "v2", "192.0.2.10")

	// Untrusted peer rotating X-Forwarded-For shares a single join bucket and gets rate limited.
	for i := 0; i < 60; i++ {
		rk := fmt.Sprintf("%064x", i+1)
		body, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: rk, ClientID: 1, HostClientID: 1})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/v2/room_voice/sessions", bytes.NewReader(body))
		req.RemoteAddr = "198.51.100.5:1234"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}
	spoofBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: fmt.Sprintf("%064x", 999), ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	spoofReq := httptest.NewRequest(http.MethodPost, "/v2/room_voice/sessions", bytes.NewReader(spoofBody))
	spoofReq.RemoteAddr = "198.51.100.5:1234"
	spoofReq.Header.Set("X-Forwarded-For", "203.0.113.250")
	spoofRec := httptest.NewRecorder()
	handler.ServeHTTP(spoofRec, spoofReq)
	assert.Equal(t, http.StatusTooManyRequests, spoofRec.Code)

	// Trusted proxy separates buckets by X-Forwarded-For client IP.
	for i := 0; i < 60; i++ {
		rk := fmt.Sprintf("%064x", 1000+i)
		body, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: rk, ClientID: 1, HostClientID: 1})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/v2/room_voice/sessions", bytes.NewReader(body))
		req.RemoteAddr = "192.0.2.10:1234"
		req.Header.Set("X-Forwarded-For", "203.0.113.50")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}
	otherBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: fmt.Sprintf("%064x", 2000), ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	otherClientReq := httptest.NewRequest(http.MethodPost, "/v2/room_voice/sessions", bytes.NewReader(otherBody))
	otherClientReq.RemoteAddr = "192.0.2.10:1234"
	otherClientReq.Header.Set("X-Forwarded-For", "203.0.113.51")
	otherClientRec := httptest.NewRecorder()
	handler.ServeHTTP(otherClientRec, otherClientReq)
	assert.Equal(t, http.StatusOK, otherClientRec.Code)
}

func TestRouter_RoomVoice_CloseTerminatesSSE(t *testing.T) {
	srv := roomlegacy.NewService()
	handler := mustNewRouter(t, srv, staticVersionInfoProvider{}, "", "v2")
	ts := httptest.NewServer(handler)
	defer ts.Close()
	roomKey := strings.Repeat("abcdef0123456789", 4)

	body, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	resp, err := ts.Client().Post(ts.URL+"/v2/room_voice/sessions", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	var rs restcommon.RoomVoiceSessionResponse
	require.NoError(t, json.UnmarshalRead(resp.Body, &rs))
	resp.Body.Close()

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/v2/room_voice/events?room_key="+roomKey, nil)
	require.NoError(t, err)
	req.Header.Set(restcommon.HeaderRoomVoiceToken, rs.SessionToken)
	sseResp, err := ts.Client().Do(req)
	require.NoError(t, err)
	defer sseResp.Body.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 256)
		for {
			if _, err := sseResp.Body.Read(buf); err != nil {
				return
			}
		}
	}()

	srv.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("expected SSE stream to terminate after ModService.Close()")
	}
}

func TestRouter_ShareGame_RejectsOversizedAupack(t *testing.T) {
	srv := roomlegacy.NewService()
	defer srv.Close()
	handler := mustNewRouter(t, srv, staticVersionInfoProvider{}, "", "v2")

	rec := postShareGameMultipart(t, handler, "/v2/share_game", nil, bytes.Repeat([]byte("a"), maxShareGameAupackBytes+1))
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestRouter_AbsoluteURL_RespectsTrustedProxiesAndScheme(t *testing.T) {
	srv := roomlegacy.NewService()
	defer srv.Close()

	// Without trusted proxies, X-Forwarded-Proto is ignored.
	untrusted := mustNewRouter(t, srv, staticVersionInfoProvider{}, "", "v2")
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("aupack", "ok.aupack")
	require.NoError(t, err)
	_, err = part.Write([]byte("ok"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/v2/share_game", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Host = "example.com"
	rec := httptest.NewRecorder()
	untrusted.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var rs1 restcommon.ShareGameResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rs1))
	assert.True(t, strings.HasPrefix(rs1.URL, "http://example.com/v2/join_game"))

	// With trusted proxies, valid https is accepted and invalid schemes are ignored.
	trusted := mustNewRouter(t, srv, staticVersionInfoProvider{}, "", "v2", "192.0.2.10")
	for _, tc := range []struct {
		proto string
		want  string
	}{
		{"https", "https://example.com/v2/join_game"},
		{"javascript", "http://example.com/v2/join_game"},
	} {
		b := &bytes.Buffer{}
		w := multipart.NewWriter(b)
		p, err := w.CreateFormFile("aupack", "ok.aupack")
		require.NoError(t, err)
		_, err = p.Write([]byte("ok"))
		require.NoError(t, err)
		require.NoError(t, w.Close())

		r := httptest.NewRequest(http.MethodPost, "/v2/share_game", b)
		r.RemoteAddr = "192.0.2.10:1234"
		r.Header.Set("Content-Type", w.FormDataContentType())
		r.Header.Set("X-Forwarded-Proto", tc.proto)
		r.Host = "example.com"
		rc := httptest.NewRecorder()
		trusted.ServeHTTP(rc, r)
		require.Equal(t, http.StatusOK, rc.Code)
		var rs restcommon.ShareGameResponse
		require.NoError(t, json.Unmarshal(rc.Body.Bytes(), &rs))
		assert.True(t, strings.HasPrefix(rs.URL, tc.want))
	}
}

func TestRouter_SharedGamePerIPCapAndRateLimitAcrossPools(t *testing.T) {
	srv := roomlegacy.NewService()
	defer srv.Close()
	handler := mustNewRouter(t, srv, staticVersionInfoProvider{}, "/api", "v1,v2")

	postFromIP := func(path, remoteAddr, lobbyCode string, payload []byte) *httptest.ResponseRecorder {
		b := &bytes.Buffer{}
		w := multipart.NewWriter(b)
		require.NoError(t, w.WriteField("lobby_code", lobbyCode))
		p, err := w.CreateFormFile("aupack", "test.aupack")
		require.NoError(t, err)
		_, err = p.Write(payload)
		require.NoError(t, err)
		require.NoError(t, w.Close())
		req := httptest.NewRequest(http.MethodPost, path, b)
		req.RemoteAddr = remoteAddr
		req.Host = "example.com"
		req.Header.Set("Content-Type", w.FormDataContentType())
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// IP1 creates on v1; IP2 creates on v1.
	ip1V1Rec := postFromIP("/api/v1/share_game", "198.51.100.1:1000", "CODE1A", []byte("pack-1"))
	require.Equal(t, http.StatusOK, ip1V1Rec.Code)
	var ip1V1 restcommon.ShareGameResponse
	require.NoError(t, json.Unmarshal(ip1V1Rec.Body.Bytes(), &ip1V1))

	ip2V1Rec := postFromIP("/api/v1/share_game", "198.51.100.2:1000", "CODE2A", []byte("pack-2"))
	require.Equal(t, http.StatusOK, ip2V1Rec.Code)
	var ip2V1 restcommon.ShareGameResponse
	require.NoError(t, json.Unmarshal(ip2V1Rec.Body.Bytes(), &ip2V1))

	// IP1 creating on v2 evicts IP1's v1 session (shared per-IP cap across pools),
	// while IP2's v1 session remains active and isolated from v2.
	ip1V2Rec := postFromIP("/api/v2/share_game", "198.51.100.1:1000", "CODE1B", []byte("pack-3"))
	require.Equal(t, http.StatusOK, ip1V2Rec.Code)
	var ip1V2 restcommon.ShareGameResponse
	require.NoError(t, json.Unmarshal(ip1V2Rec.Body.Bytes(), &ip1V2))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/join_game?session_id="+ip1V1.SessionID+"&download=1", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code, "IP1 v1 session must be evicted when IP1 creates a v2 session")

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/join_game?session_id="+ip1V2.SessionID+"&download=1", nil))
	assert.Equal(t, http.StatusOK, rec.Code)

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/join_game?session_id="+ip2V1.SessionID+"&download=1", nil))
	assert.Equal(t, http.StatusOK, rec.Code, "IP2 v1 session must remain unaffected")

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/join_game?session_id="+ip2V1.SessionID+"&download=1", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code, "IP2 v1 session must remain isolated from v2")

	// Rate limit is shared across v1 and v2 for the same IP (2 already used above; 8 more succeed, 11th -> 429).
	for i := 0; i < 8; i++ {
		path := "/api/v1/share_game"
		if i%2 == 1 {
			path = "/api/v2/share_game"
		}
		r := postFromIP(path, "198.51.100.1:1000", fmt.Sprintf("RATE%02d", i), []byte("pack-r"))
		require.Equal(t, http.StatusOK, r.Code, "request %d", i+3)
	}
	limited := postFromIP("/api/v2/share_game", "198.51.100.1:1000", "RATE99", []byte("pack-r"))
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
}

func TestInternalRouter_HealthAndReady(t *testing.T) {
	okHandler := newInternalRouter(func(*gin.Context) error { return nil })

	rec := httptest.NewRecorder()
	okHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/internal/health", nil))
	assert.Equal(t, http.StatusOK, rec.Code)

	rec = httptest.NewRecorder()
	okHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/internal/ready", nil))
	assert.Equal(t, http.StatusOK, rec.Code)

	failHandler := newInternalRouter(func(*gin.Context) error { return errors.New("valkey down") })
	rec = httptest.NewRecorder()
	failHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/internal/ready", nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), "not_ready")
	assert.NotContains(t, rec.Body.String(), "valkey down")
}

func TestRouter_AuthRoutesMountedOnlyOnV2(t *testing.T) {
	rooms := roomlegacy.NewService()
	defer rooms.Close()

	tokens, err := auth.NewTokenManager(bytes.Repeat([]byte{0x55}, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:      auth.NewMemoryStoreWithAudit(audit.NewMemoryStore()),
		Tokens:     tokens,
		Limiter:    ratelimit.New(valkey.NewMemoryStore()),
		IPHashSalt: "test-salt",
	})
	require.NoError(t, err)

	mounts, err := ParseAPISchemas("v1,v2,staging:v2")
	require.NoError(t, err)
	handler, err := newRouter(RouterDeps{
		Catalog:     catalog.NewService(nil),
		Rooms:       rooms,
		VersionInfo: staticVersionInfoProvider{},
		Auth:        authSvc,
	}, RouterConfig{
		PathPrefix: "/api",
		Mounts:     mounts,
	})
	require.NoError(t, err)

	// v1 must NOT mount auth routes.
	v1Rec := httptest.NewRecorder()
	handler.ServeHTTP(v1Rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/anonymous", nil))
	assert.Equal(t, http.StatusNotFound, v1Rec.Code)

	// v2 creates anonymous account; staging alias shares the auth service.
	v2Rec := httptest.NewRecorder()
	handler.ServeHTTP(v2Rec, httptest.NewRequest(http.MethodPost, "/api/v2/auth/anonymous", nil))
	require.Equal(t, http.StatusOK, v2Rec.Code)

	var tok restcommon.AuthTokenResponse
	require.NoError(t, json.Unmarshal(v2Rec.Body.Bytes(), &tok))
	assert.NotEmpty(t, tok.AccessToken)

	meReq := httptest.NewRequest(http.MethodGet, "/api/staging/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	meRec := httptest.NewRecorder()
	handler.ServeHTTP(meRec, meReq)
	require.Equal(t, http.StatusOK, meRec.Code)

	var me restcommon.AuthMeResponse
	require.NoError(t, json.Unmarshal(meRec.Body.Bytes(), &me))
	assert.Equal(t, tok.AccountID, me.AccountID)

	refBody, err := json.Marshal(restcommon.AuthRefreshRequest{RefreshToken: tok.RefreshToken})
	require.NoError(t, err)
	refRec := httptest.NewRecorder()
	handler.ServeHTTP(refRec, httptest.NewRequest(http.MethodPost, "/api/v2/auth/refresh", bytes.NewReader(refBody)))
	require.Equal(t, http.StatusOK, refRec.Code)
}

func TestRouter_FlagsAndRoomVoiceRolloutEnforcement(t *testing.T) {
	vk := valkey.NewMemoryStore()
	rooms := roomlegacy.NewService()
	defer rooms.Close()

	tokens, err := auth.NewTokenManager(bytes.Repeat([]byte{0x66}, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:      auth.NewMemoryStoreWithAudit(audit.NewMemoryStore()),
		Tokens:     tokens,
		Limiter:    ratelimit.New(vk),
		IPHashSalt: "test-salt",
	})
	require.NoError(t, err)

	flagsStore := flags.NewMemoryStore()
	flagsStore.SeedDefaults()
	// Enable the flag with max_active_vc_rooms=1 and default off (only explicitly overridden accounts can host VC).
	hostFlag, err := flagsStore.GetFlag(context.Background(), restcommon.FlagProximityVoiceHostEnabled)
	require.NoError(t, err)
	hostFlag.Enabled = true
	hostFlag.Variants["on"] = flags.VariantDefinition{
		Enabled: true,
		Payload: map[string]any{"max_active_vc_rooms": float64(1)},
	}
	require.NoError(t, flagsStore.UpsertFlag(context.Background(), *hostFlag))

	flagsSvc := flags.NewService(flagsStore, vk)
	rooms.SetVoicePolicy(flags.NewRoomVoicePolicy(authSvc, flagsSvc))

	mounts, err := ParseAPISchemas("v1,v2")
	require.NoError(t, err)
	handler, err := newRouter(RouterDeps{
		Catalog:     catalog.NewService(nil),
		Rooms:       rooms,
		VersionInfo: staticVersionInfoProvider{},
		Auth:        authSvc,
		Flags:       flagsSvc,
	}, RouterConfig{
		PathPrefix: "/api",
		Mounts:     mounts,
	})
	require.NoError(t, err)

	// /flags is not mounted on v1 (404) and requires auth on v2 (401).
	v1Flags := httptest.NewRecorder()
	handler.ServeHTTP(v1Flags, httptest.NewRequest(http.MethodGet, "/api/v1/flags", nil))
	assert.Equal(t, http.StatusNotFound, v1Flags.Code)
	v2UnauthFlags := httptest.NewRecorder()
	handler.ServeHTTP(v2UnauthFlags, httptest.NewRequest(http.MethodGet, "/api/v2/flags", nil))
	assert.Equal(t, http.StatusUnauthorized, v2UnauthFlags.Code)

	allowedHost, err := authSvc.CreateAnonymous(context.Background(), "v2.0.0", "198.51.100.1")
	require.NoError(t, err)
	disallowedHost, err := authSvc.CreateAnonymous(context.Background(), "v2.0.0", "198.51.100.2")
	require.NoError(t, err)
	guest, err := authSvc.CreateAnonymous(context.Background(), "v2.0.0", "198.51.100.3")
	require.NoError(t, err)
	secondAllowedHost, err := authSvc.CreateAnonymous(context.Background(), "v2.0.0", "198.51.100.4")
	require.NoError(t, err)

	for _, id := range []string{allowedHost.AccountID, secondAllowedHost.AccountID} {
		require.NoError(t, flagsStore.UpsertOverride(context.Background(), flags.Override{
			FlagKey:    restcommon.FlagProximityVoiceHostEnabled,
			TargetType: flags.TargetTypeAccountID,
			TargetID:   id,
			Variant:    "on",
		}))
	}

	// GET /v2/flags returns evaluated flags + ETag and 304 Not Modified on matching If-None-Match.
	fReq := httptest.NewRequest(http.MethodGet, "/api/v2/flags", nil)
	fReq.Header.Set("Authorization", "Bearer "+allowedHost.AccessToken)
	fRec := httptest.NewRecorder()
	handler.ServeHTTP(fRec, fReq)
	require.Equal(t, http.StatusOK, fRec.Code)
	etag := fRec.Header().Get("ETag")
	require.NotEmpty(t, etag)
	var fBody restcommon.FlagsResponse
	require.NoError(t, json.Unmarshal(fRec.Body.Bytes(), &fBody))
	assert.True(t, fBody.Flags[restcommon.FlagProximityVoiceHostEnabled].Enabled)

	fReq304 := httptest.NewRequest(http.MethodGet, "/api/v2/flags", nil)
	fReq304.Header.Set("Authorization", "Bearer "+allowedHost.AccessToken)
	fReq304.Header.Set("If-None-Match", etag)
	fRec304 := httptest.NewRecorder()
	handler.ServeHTTP(fRec304, fReq304)
	assert.Equal(t, http.StatusNotModified, fRec304.Code)

	joinRoom := func(rk string, cid, hcid int, accessTok string) (int, restcommon.RoomVoiceSessionResponse, restcommon.APIErrorResponse) {
		body, marshalErr := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: rk, ClientID: cid, HostClientID: hcid})
		require.NoError(t, marshalErr)
		req := httptest.NewRequest(http.MethodPost, "/api/v2/room_voice/sessions", bytes.NewReader(body))
		if accessTok != "" {
			req.Header.Set("Authorization", "Bearer "+accessTok)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var rs restcommon.RoomVoiceSessionResponse
		var apiErr restcommon.APIErrorResponse
		if rec.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rs))
		} else {
			_ = json.Unmarshal(rec.Body.Bytes(), &apiErr)
		}
		return rec.Code, rs, apiErr
	}

	setState := func(rk, roomTok string, enabled bool, accessTok string) (int, restcommon.APIErrorResponse) {
		body, marshalErr := json.Marshal(restcommon.SetRoomVoiceStateRequest{RoomKey: rk, Enabled: enabled})
		require.NoError(t, marshalErr)
		req := httptest.NewRequest(http.MethodPut, "/api/v2/room_voice/state", bytes.NewReader(body))
		req.Header.Set(restcommon.HeaderRoomVoiceToken, roomTok)
		if accessTok != "" {
			req.Header.Set("Authorization", "Bearer "+accessTok)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var apiErr restcommon.APIErrorResponse
		if rec.Code != http.StatusOK {
			_ = json.Unmarshal(rec.Body.Bytes(), &apiErr)
		}
		return rec.Code, apiErr
	}

	room1 := strings.Repeat("1", 64)
	room2 := strings.Repeat("2", 64)

	// Unauthenticated enable -> 401 unauthorized.
	code, h1, _ := joinRoom(room1, 1, 1, disallowedHost.AccessToken)
	require.Equal(t, http.StatusOK, code)
	stCode, apiErr := setState(room1, h1.SessionToken, true, "")
	assert.Equal(t, http.StatusUnauthorized, stCode)
	assert.Equal(t, restcommon.ErrorCodeUnauthorized, apiErr.Code)

	// Disallowed host enable -> 403 feature_not_enabled.
	stCode, apiErr = setState(room1, h1.SessionToken, true, disallowedHost.AccessToken)
	assert.Equal(t, http.StatusForbidden, stCode)
	assert.Equal(t, restcommon.ErrorCodeFeatureNotEnabled, apiErr.Code)

	// Allowed host enables VC on room2 -> 200; disallowed guest joins room2 -> 200 (host-in-room propagation).
	code, h2, _ := joinRoom(room2, 1, 1, allowedHost.AccessToken)
	require.Equal(t, http.StatusOK, code)
	stCode, _ = setState(room2, h2.SessionToken, true, allowedHost.AccessToken)
	require.Equal(t, http.StatusOK, stCode)

	code, _, _ = joinRoom(room2, 2, 1, guest.AccessToken)
	assert.Equal(t, http.StatusOK, code)

	// Global capacity (max_active_vc_rooms=1) rejects room1 for another allowed host -> 503 vc_capacity_reached.
	room3 := strings.Repeat("3", 64)
	code, h3, _ := joinRoom(room3, 1, 1, secondAllowedHost.AccessToken)
	require.Equal(t, http.StatusOK, code)
	stCode, apiErr = setState(room3, h3.SessionToken, true, secondAllowedHost.AccessToken)
	assert.Equal(t, http.StatusServiceUnavailable, stCode)
	assert.Equal(t, restcommon.ErrorCodeVCCapacityReached, apiErr.Code)

	// Existing active room2 re-enable succeeds while at capacity.
	stCode, _ = setState(room2, h2.SessionToken, true, allowedHost.AccessToken)
	assert.Equal(t, http.StatusOK, stCode)

	// Disabling room2 releases capacity so room3 can now enable VC.
	stCode, _ = setState(room2, h2.SessionToken, false, allowedHost.AccessToken)
	require.Equal(t, http.StatusOK, stCode)
	stCode, _ = setState(room3, h3.SessionToken, true, secondAllowedHost.AccessToken)
	assert.Equal(t, http.StatusOK, stCode)

	// Global guest_join_enabled kill switch blocks new guest joins with 403 feature_not_enabled,
	// while allowing idempotent join_nonce retries and authorized hosts to create sessions.
	guestFlag, err := flagsStore.GetFlag(context.Background(), restcommon.FlagProximityVoiceGuestJoinEnabled)
	require.NoError(t, err)
	guestFlag.Enabled = false
	require.NoError(t, flagsStore.UpsertFlag(context.Background(), *guestFlag))
	require.NoError(t, flagsSvc.InvalidateDefinitionsCache(context.Background()))

	code, _, apiErr = joinRoom(room3, 3, 1, guest.AccessToken)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, restcommon.ErrorCodeFeatureNotEnabled, apiErr.Code)

	// Authorized host can still create a new room session while guest_join_enabled is false.
	room4 := strings.Repeat("4", 64)
	hostNonce := "host_nonce_0123456789abcdef"
	h4Body, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: room4, ClientID: 1, HostClientID: 1, JoinNonce: hostNonce})
	require.NoError(t, err)
	h4Req := httptest.NewRequest(http.MethodPost, "/api/v2/room_voice/sessions", bytes.NewReader(h4Body))
	h4Req.Header.Set("Authorization", "Bearer "+allowedHost.AccessToken)
	h4Rec := httptest.NewRecorder()
	handler.ServeHTTP(h4Rec, h4Req)
	require.Equal(t, http.StatusOK, h4Rec.Code)
	var h4 restcommon.RoomVoiceSessionResponse
	require.NoError(t, json.Unmarshal(h4Rec.Body.Bytes(), &h4))

	// Idempotent retry with matching join_nonce succeeds even when guest_join_enabled is false.
	retryReq := httptest.NewRequest(http.MethodPost, "/api/v2/room_voice/sessions", bytes.NewReader(h4Body))
	retryRec := httptest.NewRecorder()
	handler.ServeHTTP(retryRec, retryReq)
	require.Equal(t, http.StatusOK, retryRec.Code)
	var h4Retry restcommon.RoomVoiceSessionResponse
	require.NoError(t, json.Unmarshal(retryRec.Body.Bytes(), &h4Retry))
	assert.Equal(t, h4.SessionToken, h4Retry.SessionToken)

	// Re-enable guest_join_enabled and verify lost Valkey slot detection on heartbeat:
	// room3 is enabled (cap=1). Simulate Valkey losing room3's slot.
	guestFlag.Enabled = true
	require.NoError(t, flagsStore.UpsertFlag(context.Background(), *guestFlag))
	require.NoError(t, flagsSvc.InvalidateDefinitionsCache(context.Background()))
	require.NoError(t, flagsSvc.ReleaseActiveVCRoom(context.Background(), room3))

	// When capacity is available, heartbeat re-acquires room3's slot and keeps it enabled.
	hbBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: room3, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	hbReq := httptest.NewRequest(http.MethodPut, "/api/v2/room_voice/sessions", bytes.NewReader(hbBody))
	hbReq.Header.Set(restcommon.HeaderRoomVoiceToken, h3.SessionToken)
	hbRec := httptest.NewRecorder()
	handler.ServeHTTP(hbRec, hbReq)
	require.Equal(t, http.StatusOK, hbRec.Code)
	var hbRS restcommon.RoomVoiceSessionResponse
	require.NoError(t, json.Unmarshal(hbRec.Body.Bytes(), &hbRS))
	assert.True(t, hbRS.Enabled)

	// Simulate Valkey losing room3 again AND another room taking the sole slot (cap=1).
	require.NoError(t, flagsSvc.ReleaseActiveVCRoom(context.Background(), room3))
	ok, err := flagsSvc.AcquireActiveVCRoom(context.Background(), room4, 1)
	require.NoError(t, err)
	require.True(t, ok)

	hbReq2 := httptest.NewRequest(http.MethodPut, "/api/v2/room_voice/sessions", bytes.NewReader(hbBody))
	hbReq2.Header.Set(restcommon.HeaderRoomVoiceToken, h3.SessionToken)
	hbRec2 := httptest.NewRecorder()
	handler.ServeHTTP(hbRec2, hbReq2)
	require.Equal(t, http.StatusOK, hbRec2.Code)
	var hbRS2 restcommon.RoomVoiceSessionResponse
	require.NoError(t, json.Unmarshal(hbRec2.Body.Bytes(), &hbRS2))
	assert.False(t, hbRS2.Enabled, "room with lost slot must stop when global cap is full")
}

func TestRouter_V3MountIsolation(t *testing.T) {
	vk := valkey.NewMemoryStore()
	rooms := roomlegacy.NewService()
	defer rooms.Close()

	tokens, err := auth.NewTokenManager(bytes.Repeat([]byte{0x77}, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:      auth.NewMemoryStoreWithAudit(audit.NewMemoryStore()),
		Tokens:     tokens,
		Limiter:    ratelimit.New(vk),
		IPHashSalt: "test-salt",
	})
	require.NoError(t, err)
	flagsStore := flags.NewMemoryStore()
	flagsStore.SeedDefaults()
	flagsSvc := flags.NewService(flagsStore, vk)

	mounts, err := ParseAPISchemas("v1,v2,v3")
	require.NoError(t, err)
	handler, err := newRouter(RouterDeps{
		Catalog:     catalog.NewService(nil),
		Rooms:       rooms,
		VersionInfo: staticVersionInfoProvider{},
		Auth:        authSvc,
		Flags:       flagsSvc,
	}, RouterConfig{
		PathPrefix: "/api",
		Mounts:     mounts,
	})
	require.NoError(t, err)

	// v3 serves /health, /version_info, and catalog routes.
	for _, p := range []string{"/api/v3/health", "/api/v3/version_info"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		assert.Equal(t, http.StatusOK, rec.Code, p)
	}
	catRec := httptest.NewRecorder()
	handler.ServeHTTP(catRec, httptest.NewRequest(http.MethodGet, "/api/v3/mods?limit=invalid", nil))
	assert.Equal(t, http.StatusBadRequest, catRec.Code)

	// v3 serves /auth/* and /flags.
	anonRec := httptest.NewRecorder()
	handler.ServeHTTP(anonRec, httptest.NewRequest(http.MethodPost, "/api/v3/auth/anonymous", nil))
	require.Equal(t, http.StatusOK, anonRec.Code)
	var tok restcommon.AuthTokenResponse
	require.NoError(t, json.Unmarshal(anonRec.Body.Bytes(), &tok))
	assert.NotEmpty(t, tok.AccessToken)

	flagsReq := httptest.NewRequest(http.MethodGet, "/api/v3/flags", nil)
	flagsReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	flagsRec := httptest.NewRecorder()
	handler.ServeHTTP(flagsRec, flagsReq)
	assert.Equal(t, http.StatusOK, flagsRec.Code)

	// v3 must NOT mount legacy share_game / join_game / room_voice endpoints.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v3/share_game"},
		{http.MethodPut, "/api/v3/share_game?session_id=x&host_key=y"},
		{http.MethodDelete, "/api/v3/share_game?session_id=x&host_key=y"},
		{http.MethodGet, "/api/v3/join_game?session_id=x"},
		{http.MethodPost, "/api/v3/room_voice/sessions"},
		{http.MethodPut, "/api/v3/room_voice/state"},
		{http.MethodGet, "/api/v3/room_voice/events?room_key=abc"},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		assert.Equal(t, http.StatusNotFound, rec.Code, tc.method+" "+tc.path)
	}

	// v2 continues serving legacy share_game alongside v3.
	v2Share := postShareGameMultipart(t, handler, "/api/v2/share_game", map[string]string{
		"lobby_code": "V2OK",
	}, []byte("pack"))
	assert.Equal(t, http.StatusOK, v2Share.Code)
}

func TestRouter_DiscordV3AuthRoutes(t *testing.T) {
	discordSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/partner-sdk/token/bot":
			_, _ = w.Write([]byte(`{"access_token":"prov-tok","token_type":"Bearer","expires_in":604800,"scope":"sdk.social_layer"}`))
		case "/oauth2/token":
			require.NoError(t, r.ParseForm())
			if r.Form.Get("grant_type") == "authorization_code" {
				assert.Equal(t, discordapi.ExternalAuthTypeDiscordBotIssuedAccessToken, r.Form.Get("external_auth_type"))
				assert.Equal(t, "prov-tok", r.Form.Get("external_auth_token"))
				_, _ = w.Write([]byte(`{"access_token":"real-tok","refresh_token":"ref-tok","token_type":"Bearer","expires_in":3600,"scope":"identify"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"real-tok-2","refresh_token":"ref-tok-2","token_type":"Bearer","expires_in":3600,"scope":"identify"}`))
		case "/users/@me":
			_, _ = w.Write([]byte(`{"id":"123456789012345678","username":"crew"}`))
		case "/oauth2/token/revoke":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer discordSrv.Close()

	vk := valkey.NewMemoryStore()
	rooms := roomlegacy.NewService()
	defer rooms.Close()

	tokens, err := auth.NewTokenManager(bytes.Repeat([]byte{0x88}, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:              auth.NewMemoryStoreWithAudit(audit.NewMemoryStore()),
		Tokens:             tokens,
		Limiter:            ratelimit.New(vk),
		IPHashSalt:         "test-salt",
		Discord:            discordapi.NewHTTPClient(discordapi.Config{AppID: 12345, BotToken: "bot", ClientSecret: "sec", BaseURL: discordSrv.URL}),
		DiscordAppID:       12345,
		DiscordRedirectURI: "http://127.0.0.1/callback",
	})
	require.NoError(t, err)

	mounts, err := ParseAPISchemas("v1,v2,v3")
	require.NoError(t, err)
	handler, err := newRouter(RouterDeps{
		Catalog:     catalog.NewService(nil),
		Rooms:       rooms,
		VersionInfo: staticVersionInfoProvider{},
		Auth:        authSvc,
	}, RouterConfig{
		PathPrefix: "/api",
		Mounts:     mounts,
	})
	require.NoError(t, err)

	// v1 and v2 must NOT mount /auth/discord/*.
	for _, p := range []string{
		"/api/v1/auth/discord/provisional-token",
		"/api/v2/auth/discord/provisional-token",
		"/api/v2/auth/discord/token",
		"/api/v2/auth/discord/refresh",
		"/api/v2/auth/discord/revoke",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, p, nil))
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
	}

	// Unauthenticated call on v3 returns 401.
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodPost, "/api/v3/auth/discord/provisional-token", nil))
	assert.Equal(t, http.StatusUnauthorized, unauthRec.Code)

	acc, err := authSvc.CreateAnonymous(context.Background(), "v2.1.0", "198.51.100.1")
	require.NoError(t, err)

	// Read-only PAT must NOT access Discord auth endpoints (403 Forbidden).
	_, patToken, err := authSvc.CreateAPIKey(context.Background(), acc.AccountID, "ro-key", []string{"mods:read"}, nil, nil)
	require.NoError(t, err)
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/api/v3/auth/discord/provisional-token", ""},
		{"/api/v3/auth/discord/token", `{"code":"a","code_verifier":"b","redirect_uri":"http://127.0.0.1/callback"}`},
		{"/api/v3/auth/discord/refresh", `{"refresh_token":"ref"}`},
		{"/api/v3/auth/discord/revoke", `{"token":"tok"}`},
	} {
		patReq := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		patReq.Header.Set("Authorization", "Bearer "+patToken)
		patRec := httptest.NewRecorder()
		handler.ServeHTTP(patRec, patReq)
		assert.Equal(t, http.StatusForbidden, patRec.Code, tc.path)
	}

	// Provisional token endpoint.
	provReq := httptest.NewRequest(http.MethodPost, "/api/v3/auth/discord/provisional-token", nil)
	provReq.Header.Set("Authorization", "Bearer "+acc.AccessToken)
	provRec := httptest.NewRecorder()
	handler.ServeHTTP(provRec, provReq)
	require.Equal(t, http.StatusOK, provRec.Code)
	var provRes restcommon.AuthDiscordProvisionalTokenResponse
	require.NoError(t, json.Unmarshal(provRec.Body.Bytes(), &provRes))
	assert.Equal(t, "prov-tok", provRes.AccessToken)

	// Code exchange with merge_provisional.
	tokBody, err := json.Marshal(restcommon.AuthDiscordTokenRequest{
		Code:             "abc",
		CodeVerifier:     "ver",
		RedirectURI:      "http://127.0.0.1:50000/callback",
		MergeProvisional: true,
	})
	require.NoError(t, err)
	tokReq := httptest.NewRequest(http.MethodPost, "/api/v3/auth/discord/token", bytes.NewReader(tokBody))
	tokReq.Header.Set("Authorization", "Bearer "+acc.AccessToken)
	tokRec := httptest.NewRecorder()
	handler.ServeHTTP(tokRec, tokReq)
	require.Equal(t, http.StatusOK, tokRec.Code)
	var tokRes restcommon.AuthDiscordTokenResponse
	require.NoError(t, json.Unmarshal(tokRec.Body.Bytes(), &tokRes))
	assert.Equal(t, "123456789012345678", tokRes.DiscordUserID)
	assert.True(t, tokRes.Merged)

	// /v3/auth/me exposes verified discord_user_id.
	meReq := httptest.NewRequest(http.MethodGet, "/api/v3/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+acc.AccessToken)
	meRec := httptest.NewRecorder()
	handler.ServeHTTP(meRec, meReq)
	require.Equal(t, http.StatusOK, meRec.Code)
	var meRes restcommon.AuthMeResponse
	require.NoError(t, json.Unmarshal(meRec.Body.Bytes(), &meRes))
	assert.Equal(t, "123456789012345678", meRes.DiscordUserID)

	// Refresh endpoint.
	refBody, err := json.Marshal(restcommon.AuthDiscordRefreshRequest{RefreshToken: "ref-tok"})
	require.NoError(t, err)
	refReq := httptest.NewRequest(http.MethodPost, "/api/v3/auth/discord/refresh", bytes.NewReader(refBody))
	refReq.Header.Set("Authorization", "Bearer "+acc.AccessToken)
	refRec := httptest.NewRecorder()
	handler.ServeHTTP(refRec, refReq)
	require.Equal(t, http.StatusOK, refRec.Code)

	// Revoke endpoint returns 204.
	revBody, err := json.Marshal(restcommon.AuthDiscordRevokeRequest{Token: "real-tok"})
	require.NoError(t, err)
	revReq := httptest.NewRequest(http.MethodPost, "/api/v3/auth/discord/revoke", bytes.NewReader(revBody))
	revReq.Header.Set("Authorization", "Bearer "+acc.AccessToken)
	revRec := httptest.NewRecorder()
	handler.ServeHTTP(revRec, revReq)
	assert.Equal(t, http.StatusNoContent, revRec.Code)
}

func TestRouter_RoomsV3RoutesAndSSE(t *testing.T) {
	vk := valkey.NewMemoryStore()
	defer vk.Close()
	legacyRooms := roomlegacy.NewService()
	defer legacyRooms.Close()

	tokens, err := auth.NewTokenManager(bytes.Repeat([]byte{0x99}, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:      auth.NewMemoryStoreWithAudit(audit.NewMemoryStore()),
		Tokens:     tokens,
		Limiter:    ratelimit.New(vk),
		Valkey:     vk,
		IPHashSalt: "test-salt",
	})
	require.NoError(t, err)

	roomsV3, err := rooms.NewService(rooms.ServiceOptions{
		Valkey:  vk,
		Limiter: ratelimit.New(vk),
	})
	require.NoError(t, err)
	defer roomsV3.Close()

	mounts, err := ParseAPISchemas("v1,v2,v3")
	require.NoError(t, err)
	handler, err := newRouter(RouterDeps{
		Catalog:     catalog.NewService(nil),
		Rooms:       legacyRooms,
		RoomsV3:     roomsV3,
		VersionInfo: staticVersionInfoProvider{},
		Auth:        authSvc,
	}, RouterConfig{
		PathPrefix: "/api",
		Mounts:     mounts,
	})
	require.NoError(t, err)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	// v1 and v2 must NOT mount /rooms.
	for _, p := range []string{"/api/v1/rooms", "/api/v2/rooms"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, p, strings.NewReader(`{}`)))
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
	}

	hostAcc, err := authSvc.CreateAnonymous(context.Background(), "v2.1.0", "198.51.100.1")
	require.NoError(t, err)

	// PAT must be rejected on v3 room routes (403 Forbidden).
	_, patTok, err := authSvc.CreateAPIKey(context.Background(), hostAcc.AccountID, "ro-key", []string{"mods:read"}, nil, nil)
	require.NoError(t, err)
	patReq := httptest.NewRequest(http.MethodPost, "/api/v3/rooms", strings.NewReader(`{}`))
	patReq.Header.Set("Authorization", "Bearer "+patTok)
	patRec := httptest.NewRecorder()
	handler.ServeHTTP(patRec, patReq)
	assert.Equal(t, http.StatusForbidden, patRec.Code)

	// Host creates room via POST /api/v3/rooms.
	createReq, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v3/rooms", strings.NewReader(`{"client_id":1,"host_client_id":1,"room":{"lobby_code":"V3OK"}}`))
	require.NoError(t, err)
	createReq.Header.Set("Authorization", "Bearer "+hostAcc.AccessToken)
	createReq.Header.Set("Content-Type", "application/json")
	createResp, err := ts.Client().Do(createReq)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, createResp.StatusCode)
	var snap restcommon.RoomSnapshotResponse
	require.NoError(t, json.UnmarshalRead(createResp.Body, &snap))
	createResp.Body.Close()
	roomID := snap.Room.RoomID
	require.NotEmpty(t, roomID)

	// Upload .aupack via PUT /api/v3/rooms/:id/share.
	b := &bytes.Buffer{}
	mw := multipart.NewWriter(b)
	part, err := mw.CreateFormFile("aupack", "room.aupack")
	require.NoError(t, err)
	_, err = part.Write([]byte("v3-pack"))
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	shareReq, err := http.NewRequest(http.MethodPut, ts.URL+"/api/v3/rooms/"+roomID+"/share", b)
	require.NoError(t, err)
	shareReq.Header.Set("Authorization", "Bearer "+hostAcc.AccessToken)
	shareReq.Header.Set("Content-Type", mw.FormDataContentType())
	shareResp, err := ts.Client().Do(shareReq)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, shareResp.StatusCode)
	var shareOut restcommon.RoomShareResponse
	require.NoError(t, json.UnmarshalRead(shareResp.Body, &shareOut))
	shareResp.Body.Close()
	assert.True(t, shareOut.FriendsOpen)
	assert.Contains(t, shareOut.DiscordJoinURL, "/api/v3/join/")
	assert.Nil(t, shareOut.JoinLink)

	// Old room-ID-based GET /api/v3/rooms/:id/join is removed (404).
	oldJoinResp, err := ts.Client().Get(ts.URL + "/api/v3/rooms/" + roomID + "/join")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, oldJoinResp.StatusCode)
	oldJoinResp.Body.Close()

	// Create manual temporary join link via POST /api/v3/rooms/:id/join-link.
	linkReq, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v3/rooms/"+roomID+"/join-link", nil)
	require.NoError(t, err)
	linkReq.Header.Set("Authorization", "Bearer "+hostAcc.AccessToken)
	linkResp, err := ts.Client().Do(linkReq)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, linkResp.StatusCode)
	var linkOut restcommon.RoomJoinLinkResponse
	require.NoError(t, json.UnmarshalRead(linkResp.Body, &linkOut))
	linkResp.Body.Close()
	require.Contains(t, linkOut.URL, "/api/v3/join/")
	_, joinToken, ok := strings.Cut(linkOut.URL, "/api/v3/join/")
	require.True(t, ok)
	require.NotEmpty(t, joinToken)

	// Public HTML join link emits mod-of-us://join_game/v3/<token>.
	htmlResp, err := ts.Client().Get(linkOut.URL)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, htmlResp.StatusCode)
	var htmlBuf bytes.Buffer
	_, _ = htmlBuf.ReadFrom(htmlResp.Body)
	htmlResp.Body.Close()
	assert.Contains(t, htmlBuf.String(), "mod-of-us://join_game/v3/"+joinToken)

	// Public download returns .aupack.
	dlResp, err := ts.Client().Get(linkOut.URL + "?download=1")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, dlResp.StatusCode)
	var dlOut restcommon.RoomJoinDownloadResponse
	require.NoError(t, json.UnmarshalRead(dlResp.Body, &dlOut))
	dlResp.Body.Close()
	assert.Equal(t, []byte("v3-pack"), dlOut.Aupack)

	// Revoke temporary link: external link returns 410 Gone while DiscordJoinURL still downloads.
	delLinkReq, err := http.NewRequest(http.MethodDelete, ts.URL+"/api/v3/rooms/"+roomID+"/join-link", nil)
	require.NoError(t, err)
	delLinkReq.Header.Set("Authorization", "Bearer "+hostAcc.AccessToken)
	delLinkResp, err := ts.Client().Do(delLinkReq)
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, delLinkResp.StatusCode)
	delLinkResp.Body.Close()

	revokedResp, err := ts.Client().Get(linkOut.URL + "?download=1")
	require.NoError(t, err)
	assert.Equal(t, http.StatusGone, revokedResp.StatusCode)
	revokedResp.Body.Close()

	unknownResp, err := ts.Client().Get(ts.URL + "/api/v3/join/AAAAAAAAAAAAAAAAAAAAAAAA?download=1")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, unknownResp.StatusCode)
	unknownResp.Body.Close()

	discordDlResp, err := ts.Client().Get(shareOut.DiscordJoinURL + "?download=1")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, discordDlResp.StatusCode)
	discordDlResp.Body.Close()

	// Subscribe to SSE and verify snapshot + room.closed event terminates stream cleanly.
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/v3/rooms/"+roomID+"/events", nil)
	require.NoError(t, err)
	sseReq.Header.Set("Authorization", "Bearer "+hostAcc.AccessToken)
	sseResp, err := ts.Client().Do(sseReq)
	require.NoError(t, err)
	defer sseResp.Body.Close()
	require.Equal(t, http.StatusOK, sseResp.StatusCode)

	scanner := bufio.NewScanner(sseResp.Body)
	readEvent := func() string {
		for scanner.Scan() {
			if after, ok := strings.CutPrefix(scanner.Text(), "event:"); ok {
				return strings.TrimSpace(after)
			}
		}
		return ""
	}
	assert.Equal(t, restcommon.RoomEventSnapshot, readEvent())

	delReq, err := http.NewRequest(http.MethodDelete, ts.URL+"/api/v3/rooms/"+roomID, nil)
	require.NoError(t, err)
	delReq.Header.Set("Authorization", "Bearer "+hostAcc.AccessToken)
	delResp, err := ts.Client().Do(delReq)
	require.NoError(t, err)
	delResp.Body.Close()
	assert.Equal(t, http.StatusNoContent, delResp.StatusCode)

	assert.Equal(t, restcommon.RoomEventClosed, readEvent())
}

func TestRouter_LatestAliasResolvesToV3(t *testing.T) {
	vk := valkey.NewMemoryStore()
	defer vk.Close()

	authStore := auth.NewMemoryStore()
	tokenMgr, err := auth.NewTokenManager(bytes.Repeat([]byte{0x42}, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:      authStore,
		Tokens:     tokenMgr,
		Valkey:     vk,
		IPHashSalt: "test-salt",
	})
	require.NoError(t, err)
	roomsV3, err := rooms.NewService(rooms.ServiceOptions{
		Valkey: vk,
	})
	require.NoError(t, err)
	defer roomsV3.Close()
	friendsSvc, err := friends.NewService(friends.ServiceOptions{
		Store:  friends.NewMemoryStore(),
		Valkey: vk,
	})
	require.NoError(t, err)

	legacyRooms := roomlegacy.NewService()
	defer legacyRooms.Close()

	mounts, err := ParseAPISchemas("v1:deprecated,v2,v3,staging:latest")
	require.NoError(t, err)
	handler, err := newRouter(RouterDeps{
		Catalog:     catalog.NewService(catalog.NewMemoryRepository()),
		Rooms:       legacyRooms,
		RoomsV3:     roomsV3,
		Friends:     friendsSvc,
		VersionInfo: staticVersionInfoProvider{},
		Auth:        authSvc,
	}, RouterConfig{
		PathPrefix: "/api",
		Mounts:     mounts,
	})
	require.NoError(t, err)

	// Deprecated v1 advertises latest_version == v3.
	depRec := httptest.NewRecorder()
	handler.ServeHTTP(depRec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	require.Equal(t, http.StatusGone, depRec.Code)
	assert.Equal(t, restcommon.APIVersionV3, depRec.Header().Get(restcommon.HeaderAPILatestVersion))

	// staging:latest mounts v3 endpoints (401 without JWT, NOT 404).
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/staging/auth/discord/provisional-token"},
		{http.MethodPost, "/api/staging/rooms"},
		{http.MethodGet, "/api/staging/me/profile"},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		assert.Equal(t, http.StatusUnauthorized, rec.Code, tc.method+" "+tc.path)
	}

	// v2 must NOT mount v3-only Discord auth endpoints.
	v2Rec := httptest.NewRecorder()
	handler.ServeHTTP(v2Rec, httptest.NewRequest(http.MethodPost, "/api/v2/auth/discord/provisional-token", nil))
	assert.Equal(t, http.StatusNotFound, v2Rec.Code)
}

func TestRouter_PathPrefixTrailingSlashRedirectAndBoundary(t *testing.T) {
	tokenMgr, err := auth.NewTokenManager(bytes.Repeat([]byte{0x51}, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:      auth.NewMemoryStore(),
		Tokens:     tokenMgr,
		IPHashSalt: "test-salt",
	})
	require.NoError(t, err)
	legacyRooms := roomlegacy.NewService()
	defer legacyRooms.Close()

	mounts, err := ParseAPISchemas("v1:deprecated,v2,v3")
	require.NoError(t, err)

	newHandler := func(pathPrefix string, trustedProxies []string) http.Handler {
		t.Helper()
		h, rErr := newRouter(RouterDeps{
			Catalog:     catalog.NewService(catalog.NewMemoryRepository()),
			Rooms:       legacyRooms,
			VersionInfo: staticVersionInfoProvider{},
			Auth:        authSvc,
		}, RouterConfig{
			PathPrefix:     pathPrefix,
			Mounts:         mounts,
			TrustedProxies: trustedProxies,
		})
		require.NoError(t, rErr)
		return h
	}

	handler := newHandler("/api", nil)

	// Trailing slash redirects must preserve PathPrefix and query string.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/mods/?limit=10", nil))
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/api/v2/mods?limit=10", rec.Header().Get("Location"))

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/auth/anonymous/", nil))
	assert.Equal(t, http.StatusTemporaryRedirect, rec.Code)
	assert.Equal(t, "/api/v2/auth/anonymous", rec.Header().Get("Location"))

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health/", nil))
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/api/health", rec.Header().Get("Location"))

	// Requests without or with partial PathPrefix must not match.
	for _, p := range []string{"/health", "/api2/health", "/v1/health", "/api2/v1/health"} {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
	}

	// Deprecated mounts still honor PathPrefix boundaries.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	assert.Equal(t, http.StatusGone, rec.Code)

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/version_info", nil))
	assert.Equal(t, http.StatusOK, rec.Code)

	// Untrusted X-Forwarded-Prefix must be stripped when TRUSTED_PROXIES is empty.
	req := httptest.NewRequest(http.MethodGet, "/api/v2/mods/", nil)
	req.Header.Set("X-Forwarded-Prefix", "/evil")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/api/v2/mods", rec.Header().Get("Location"))

	// With TRUSTED_PROXIES configured, only trusted remote IPs may supply X-Forwarded-Prefix.
	trustedHandler := newHandler("/api", []string{"10.0.0.0/8"})

	untrustedReq := httptest.NewRequest(http.MethodGet, "/api/v2/mods/", nil)
	untrustedReq.RemoteAddr = "203.0.113.5:12345"
	untrustedReq.Header.Set("X-Forwarded-Prefix", "/evil")
	rec = httptest.NewRecorder()
	trustedHandler.ServeHTTP(rec, untrustedReq)
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/api/v2/mods", rec.Header().Get("Location"))

	trustedReq := httptest.NewRequest(http.MethodGet, "/api/v2/mods/", nil)
	trustedReq.RemoteAddr = "10.1.2.3:12345"
	trustedReq.Header.Set("X-Forwarded-Prefix", "/proxy")
	rec = httptest.NewRecorder()
	trustedHandler.ServeHTTP(rec, trustedReq)
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/proxy/api/v2/mods", rec.Header().Get("Location"))

	// Empty and "/" PathPrefix still redirect cleanly without leading double slashes.
	for _, pfx := range []string{"", "/"} {
		rootHandler := newHandler(pfx, nil)
		rec = httptest.NewRecorder()
		rootHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v2/mods/", nil))
		assert.Equal(t, http.StatusMovedPermanently, rec.Code, "prefix=%q", pfx)
		assert.Equal(t, "/v2/mods", rec.Header().Get("Location"), "prefix=%q", pfx)
	}

	// IPv4-mapped IPv6 CIDR in TRUSTED_PROXIES matches normalized IPv4 client address.
	mappedHandler := newHandler("/api", []string{"::ffff:10.0.0.0/104"})
	mappedReq := httptest.NewRequest(http.MethodGet, "/api/v2/mods/", nil)
	mappedReq.RemoteAddr = "10.1.2.3:12345"
	mappedReq.Header.Set("X-Forwarded-Prefix", "/proxy")
	rec = httptest.NewRecorder()
	mappedHandler.ServeHTTP(rec, mappedReq)
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/proxy/api/v2/mods", rec.Header().Get("Location"))

	// Non-canonical prefixes match Gin's normalized registration path and deprecated boundaries.
	for _, pfx := range []string{"/api//x", "/api/./x"} {
		normHandler := newHandler(pfx, nil)
		rec = httptest.NewRecorder()
		normHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/x/v1/health", nil))
		assert.Equal(t, http.StatusGone, rec.Code, "prefix=%q", pfx)
		rec = httptest.NewRecorder()
		normHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/x/v2/mods/", nil))
		assert.Equal(t, http.StatusMovedPermanently, rec.Code, "prefix=%q", pfx)
		assert.Equal(t, "/api/x/v2/mods", rec.Header().Get("Location"), "prefix=%q", pfx)
	}

	// Gin route metacharacters are rejected in PATH_PREFIX.
	for _, badPfx := range []string{"/api/:tenant", "/api/*rest"} {
		_, rErr := newRouter(RouterDeps{
			Catalog:     catalog.NewService(catalog.NewMemoryRepository()),
			Rooms:       legacyRooms,
			VersionInfo: staticVersionInfoProvider{},
			Auth:        authSvc,
		}, RouterConfig{
			PathPrefix: badPfx,
			Mounts:     mounts,
		})
		assert.Error(t, rErr, "prefix=%q", badPfx)
	}
}
