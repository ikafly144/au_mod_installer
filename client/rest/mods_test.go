package rest

import (
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restcommon "github.com/ikafly144/au_mod_installer/common/rest"
	"github.com/ikafly144/au_mod_installer/common/rest/model"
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
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			require.Equal(t, "/room_voice", r.URL.Path)
			assert.Equal(t, roomKey, r.URL.Query().Get("room_key"))
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomVoiceStateResponse{
				RoomKey: roomKey,
				Enabled: true,
			}))
		case http.MethodPut:
			require.Equal(t, "/room_voice", r.URL.Path)
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			var req restcommon.SetRoomVoiceStateRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, roomKey, req.RoomKey)
			assert.True(t, req.Enabled)
			assert.Equal(t, "hk-1", req.HostKey)
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomVoiceStateResponse{
				RoomKey: roomKey,
				Enabled: true,
				HostKey: "hk-1",
			}))
		default:
			t.Errorf("unexpected method: %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()

	client := NewClient(server.URL)
	got, err := client.GetRoomVoiceState(roomKey)
	require.NoError(t, err)
	assert.Equal(t, roomKey, got.RoomKey)
	assert.True(t, got.Enabled)

	updated, err := client.SetRoomVoiceState(restcommon.SetRoomVoiceStateRequest{
		RoomKey: roomKey,
		HostKey: "hk-1",
		Enabled: true,
	})
	require.NoError(t, err)
	assert.True(t, updated.Enabled)
	assert.Equal(t, "hk-1", updated.HostKey)

	fc, err := NewFileClient("unused.json")
	require.NoError(t, err)
	_, err = fc.GetRoomVoiceState(roomKey)
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	_, err = fc.SetRoomVoiceState(restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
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
	_, err := client.GetRoomVoiceState(roomKey)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second)

	start = time.Now()
	_, err = client.SetRoomVoiceState(restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second)
}
