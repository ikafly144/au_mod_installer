package rest

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestClientImpl_ShareGame_UsesMultipartFormData(t *testing.T) {
	expectedAupack := []byte("test-aupack-bytes")
	expectedRoom := restcommon.RoomInfo{
		LobbyCode:       "ABCD",
		ServerIP:        "127.0.0.1",
		ServerPort:      22023,
		GameVersion:     "2024.3.5",
		LauncherVersion: "v1.6.0",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/share_game", r.URL.Path)
		require.True(t, strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;"))

		require.NoError(t, r.ParseMultipartForm(1<<20))
		file, _, err := r.FormFile("aupack")
		require.NoError(t, err)
		defer file.Close()

		gotAupack, err := io.ReadAll(file)
		require.NoError(t, err)
		assert.Equal(t, expectedAupack, gotAupack)
		assert.Equal(t, expectedRoom.LobbyCode, r.FormValue("lobby_code"))
		assert.Equal(t, expectedRoom.ServerIP, r.FormValue("server_ip"))
		assert.Equal(t, "22023", r.FormValue("server_port"))
		assert.Equal(t, "2024.3.5", r.FormValue("game_version"))
		assert.Equal(t, "v1.6.0", r.FormValue("launcher_version"))

		require.NoError(t, json.MarshalWrite(w, restcommon.ShareGameResponse{
			URL:       "/join_game?session_id=s1",
			SessionID: "s1",
			HostKey:   "h1",
		}))
	}))
	defer server.Close()

	client := NewClient(server.URL)
	rs, err := client.ShareGame(expectedAupack, expectedRoom)
	require.NoError(t, err)
	require.NotNil(t, rs)
	assert.Equal(t, "s1", rs.SessionID)
	assert.Equal(t, "h1", rs.HostKey)
}

func TestClientImpl_RoomVoice(t *testing.T) {
	roomKey := strings.Repeat("a", 64)
	statusOverride := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if statusOverride != 0 {
			w.WriteHeader(statusOverride)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case http.MethodPost + " /room_voice/sessions":
			var req restcommon.RoomVoiceSessionRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, roomKey, req.RoomKey)
			assert.Equal(t, 1, req.ClientID)
			assert.Equal(t, 1, req.HostClientID)
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomVoiceSessionResponse{
				RoomKey:          roomKey,
				SessionToken:     "tok-1",
				EffectiveHostID:  1,
				IsAuthorizedHost: true,
				Version:          1,
			}))
		case http.MethodPut + " /room_voice/sessions":
			assert.Equal(t, "tok-1", r.Header.Get(restcommon.HeaderRoomVoiceToken))
			var req restcommon.RoomVoiceSessionRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, 2, req.HostClientID)
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomVoiceSessionResponse{
				RoomKey:         roomKey,
				EffectiveHostID: 2,
				Version:         2,
			}))
		case http.MethodDelete + " /room_voice/sessions":
			assert.Equal(t, "tok-1", r.Header.Get(restcommon.HeaderRoomVoiceToken))
			assert.Equal(t, roomKey, r.URL.Query().Get("room_key"))
			w.WriteHeader(http.StatusOK)
		case http.MethodPut + " /room_voice/state":
			assert.Equal(t, "tok-1", r.Header.Get(restcommon.HeaderRoomVoiceToken))
			var req restcommon.SetRoomVoiceStateRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.True(t, req.Enabled)
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomVoiceSessionResponse{
				RoomKey:          roomKey,
				Enabled:          true,
				EffectiveHostID:  1,
				IsAuthorizedHost: true,
				Version:          3,
			}))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := NewClient(server.URL)
	joined, err := client.JoinRoomVoiceSession(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	assert.Equal(t, "tok-1", joined.SessionToken)
	assert.True(t, joined.IsAuthorizedHost)

	updated, err := client.UpdateRoomVoiceSession("tok-1", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 2})
	require.NoError(t, err)
	assert.Equal(t, 2, updated.EffectiveHostID)

	st, err := client.SetRoomVoiceState("tok-1", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	require.NoError(t, err)
	assert.True(t, st.Enabled)

	require.NoError(t, client.LeaveRoomVoiceSession(roomKey, "tok-1"))

	// Sentinel error mappings
	for code, want := range map[int]error{
		http.StatusUnauthorized:    ErrRoomVoiceUnauthorized,
		http.StatusForbidden:       ErrRoomVoiceForbidden,
		http.StatusConflict:        ErrRoomVoiceConflict,
		http.StatusTooManyRequests: ErrRoomVoiceRateLimited,
	} {
		statusOverride = code
		_, err = client.SetRoomVoiceState("tok-1", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
		assert.ErrorIs(t, err, want)
	}
	statusOverride = 0

	// FileClient returns ErrRoomVoiceUnavailable for all 5 methods.
	fc, err := NewFileClient("unused.json")
	require.NoError(t, err)
	_, err = fc.JoinRoomVoiceSession(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	_, err = fc.UpdateRoomVoiceSession("tok-1", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	assert.ErrorIs(t, fc.LeaveRoomVoiceSession(roomKey, "tok-1"), ErrRoomVoiceUnavailable)
	_, err = fc.SetRoomVoiceState("tok-1", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	assert.ErrorIs(t, fc.SubscribeRoomVoiceEvents(context.Background(), roomKey, "tok-1", nil), ErrRoomVoiceUnavailable)
}

func TestClientImpl_RoomVoice_SSEAndIdleTimeout(t *testing.T) {
	roomKey := strings.Repeat("e", 64)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/room_voice/events", r.URL.Path)
		assert.Equal(t, roomKey, r.URL.Query().Get("room_key"))
		assert.Equal(t, "tok-sse", r.Header.Get(restcommon.HeaderRoomVoiceToken))
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		_, _ = w.Write([]byte(": ping\n\nevent: state\ndata: {\"room_key\":\"" + roomKey + "\",\"enabled\":false,\"effective_host_id\":1,\"is_authorized_host\":false,\"version\":1}\n\n"))
		flusher.Flush()
		_, _ = w.Write([]byte("event: state\ndata: {\"room_key\":\"" + roomKey + "\",\"enabled\":true,\"effective_host_id\":2,\"is_authorized_host\":true,\"version\":2}\n\n"))
		flusher.Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	client := NewClient(server.URL)
	client.sseIdleTimeout = 150 * time.Millisecond

	var events []restcommon.RoomVoiceEvent
	start := time.Now()
	err := client.SubscribeRoomVoiceEvents(context.Background(), roomKey, "tok-sse", func(ev restcommon.RoomVoiceEvent) {
		events = append(events, ev)
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second)
	require.Len(t, events, 2)
	assert.False(t, events[0].Enabled)
	assert.Equal(t, uint64(1), events[0].Version)
	assert.True(t, events[1].Enabled)
	assert.True(t, events[1].IsAuthorizedHost)
	assert.Equal(t, uint64(2), events[1].Version)

	// Cancelling context terminates stream cleanly.
	ctx, cancel := context.WithCancel(context.Background())
	err = client.SubscribeRoomVoiceEvents(ctx, roomKey, "tok-sse", func(ev restcommon.RoomVoiceEvent) {
		cancel()
	})
	assert.ErrorIs(t, err, context.Canceled)
}

func TestClientImpl_RoomVoice_TimeoutOnHangingBody(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"room_key":`))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-release
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	client := NewClient(server.URL)
	client.roomVoiceTimeout = 100 * time.Millisecond
	roomKey := strings.Repeat("d", 64)

	start := time.Now()
	_, err := client.JoinRoomVoiceSession(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second)

	start = time.Now()
	_, err = client.SetRoomVoiceState("tok-1", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestClientImpl_RoomVoice_RejectsInsecureExternalHTTP(t *testing.T) {
	roomKey := strings.Repeat("f", 64)
	client := NewClient("http://example.com")

	_, err := client.JoinRoomVoiceSession(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	assert.ErrorIs(t, err, ErrRoomVoiceInsecureTransport)
	_, err = client.UpdateRoomVoiceSession("tok-1", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	assert.ErrorIs(t, err, ErrRoomVoiceInsecureTransport)
	assert.ErrorIs(t, client.LeaveRoomVoiceSession(roomKey, "tok-1"), ErrRoomVoiceInsecureTransport)
	_, err = client.SetRoomVoiceState("tok-1", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	assert.ErrorIs(t, err, ErrRoomVoiceInsecureTransport)
	assert.ErrorIs(t, client.SubscribeRoomVoiceEvents(context.Background(), roomKey, "tok-1", nil), ErrRoomVoiceInsecureTransport)

	assert.NoError(t, validateRoomVoiceURL("https://example.com/api/v1"))
	assert.NoError(t, validateRoomVoiceURL("http://localhost:8180"))
	assert.NoError(t, validateRoomVoiceURL("http://127.0.0.1:8180"))
	assert.NoError(t, validateRoomVoiceURL("http://[::1]:8180"))
	assert.ErrorIs(t, validateRoomVoiceURL("http://192.0.2.10:8180"), ErrRoomVoiceInsecureTransport)
	assert.ErrorIs(t, validateRoomVoiceURL("ftp://example.com"), ErrRoomVoiceInsecureTransport)
}

func TestClientImpl_RoomVoice_RejectsRedirects(t *testing.T) {
	roomKey := strings.Repeat("c", 64)
	var targetHits int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	defer redirector.Close()

	client := NewClient(redirector.URL)
	_, err := client.JoinRoomVoiceSession(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	assert.ErrorIs(t, err, ErrRoomVoiceInsecureTransport)
	_, err = client.UpdateRoomVoiceSession("tok-secret", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	assert.ErrorIs(t, err, ErrRoomVoiceInsecureTransport)
	assert.ErrorIs(t, client.LeaveRoomVoiceSession(roomKey, "tok-secret"), ErrRoomVoiceInsecureTransport)
	_, err = client.SetRoomVoiceState("tok-secret", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	assert.ErrorIs(t, err, ErrRoomVoiceInsecureTransport)
	assert.ErrorIs(t, client.SubscribeRoomVoiceEvents(context.Background(), roomKey, "tok-secret", nil), ErrRoomVoiceInsecureTransport)
	assert.Zero(t, targetHits)
}

func TestClientImpl_APIVersionDeprecatedAndRoomVoiceUnavailable(t *testing.T) {
	roomKey := strings.Repeat("d", 64)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"error":"deprecated","code":"api_version_deprecated","deprecated_version":"v1","latest_version":"v2"}`))
		case "/join_game":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"error":"session expired"}`))
		case "/room_voice/sessions":
			w.WriteHeader(http.StatusNotFound)
		case "/room_voice/events":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"error":"deprecated","code":"api_version_deprecated","deprecated_version":"v1","latest_version":"v2"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	client := NewClient(ts.URL)

	_, err := client.GetHealthStatus()
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrAPIVersionDeprecated)

	_, err = client.GetJoinGameDownload("expired-session")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrAPIVersionDeprecated)

	_, err = client.JoinRoomVoiceSession(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)

	err = client.SubscribeRoomVoiceEvents(context.Background(), roomKey, "tok-1", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	assert.ErrorIs(t, err, ErrAPIVersionDeprecated)
}

func TestClientImpl_StalledErrorBodyTimesOut(t *testing.T) {
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health", "/room_voice/events":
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

	client := NewClient(ts.URL, WithHTTPClient(&http.Client{}))
	client.defaultTimeout = 100 * time.Millisecond
	client.sseIdleTimeout = 100 * time.Millisecond

	start := time.Now()
	_, err := client.GetHealthStatus()
	require.Error(t, err)
	assert.Less(t, time.Since(start), 2*time.Second)
	var statusErr *HTTPStatusError
	require.True(t, errors.As(err, &statusErr))
	assert.Equal(t, http.StatusServiceUnavailable, statusErr.StatusCode)

	roomKey := strings.Repeat("a", 64)
	start = time.Now()
	err = client.SubscribeRoomVoiceEvents(context.Background(), roomKey, "tok-1", nil)
	require.Error(t, err)
	assert.Less(t, time.Since(start), 2*time.Second)
	statusErr = nil
	require.True(t, errors.As(err, &statusErr))
	assert.Equal(t, http.StatusServiceUnavailable, statusErr.StatusCode)

	// Non-stalled 410 api_version_deprecated still parses properly.
	ep := restcommon.Endpoint{Method: http.MethodGet, Route: "/deprecated"}
	err = client.do(ep.Compile(nil), nil, nil, 1)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrAPIVersionDeprecated)
}
