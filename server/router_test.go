package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restcommon "github.com/ikafly144/au_mod_installer/common/rest"
	"github.com/ikafly144/au_mod_installer/server/service"
)

type staticVersionInfoProvider struct{}

func (staticVersionInfoProvider) GetVersionInfo(ctx context.Context) (*restcommon.VersionInfo, error) {
	return &restcommon.VersionInfo{}, nil
}

func TestRouter_ShareGame_AcceptsMultipartFormData(t *testing.T) {
	srv := service.NewModService(nil)
	handler := router(srv, staticVersionInfoProvider{}, "", "")

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	part, err := writer.CreateFormFile("aupack", "test.aupack")
	require.NoError(t, err)
	_, err = part.Write([]byte("pack-data"))
	require.NoError(t, err)
	require.NoError(t, writer.WriteField("lobby_code", "ABCD"))
	require.NoError(t, writer.WriteField("server_ip", "127.0.0.1"))
	require.NoError(t, writer.WriteField("server_port", "22023"))
	require.NoError(t, writer.WriteField("game_version", "2024.3.5"))
	require.NoError(t, writer.WriteField("launcher_version", "v1.6.0"))
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/share_game", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var rs struct {
		SessionID string `json:"session_id"`
		HostKey   string `json:"host_key"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rs))
	assert.NotEmpty(t, rs.SessionID)
	assert.NotEmpty(t, rs.HostKey)

	// Verify /join_game returns game_version
	joinReq := httptest.NewRequest(http.MethodGet, "/join_game?session_id="+rs.SessionID+"&download=1", nil)
	joinRec := httptest.NewRecorder()
	handler.ServeHTTP(joinRec, joinReq)
	require.Equal(t, http.StatusOK, joinRec.Code)
	var downloadRs restcommon.JoinGameDownloadResponse
	require.NoError(t, json.Unmarshal(joinRec.Body.Bytes(), &downloadRs))
	assert.Equal(t, "2024.3.5", downloadRs.Room.GameVersion)
	assert.Equal(t, "v1.6.0", downloadRs.Room.LauncherVersion)
}

func TestRouter_ShareGame_RejectsInvalidServerPort(t *testing.T) {
	srv := service.NewModService(nil)
	handler := router(srv, staticVersionInfoProvider{}, "", "")

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	part, err := writer.CreateFormFile("aupack", "test.aupack")
	require.NoError(t, err)
	_, err = part.Write([]byte("pack-data"))
	require.NoError(t, err)
	require.NoError(t, writer.WriteField("server_port", "not-a-number"))
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/share_game", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestJoinGameHTML(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		html := joinGameHTML("", "mod-of-us://join_game/v1/test-session?server=http%3A%2F%2Flocalhost%3A8080", true)
		assert.Contains(t, html, "参加リンクを開いています...")
		assert.NotContains(t, html, `class="error"`)
		assert.Contains(t, html, `href="mod-of-us://join_game/v1/test-session?server=http%3A%2F%2Flocalhost%3A8080"`)
		assert.Contains(t, html, `const link="mod-of-us:\/\/join_game\/v1\/test-session?server=http%3A%2F%2Flocalhost%3A8080";`)
		assert.Contains(t, html, launcherReleaseURL)
	})

	t.Run("failure with error message", func(t *testing.T) {
		html := joinGameHTML("エラーが発生しました & <script>", "mod-of-us://join_game/v1/test-session?error_type=invalid_session&server=http%3A%2F%2Flocalhost%3A8080", false)
		assert.Contains(t, html, "参加リンクを開けませんでした。")
		assert.Contains(t, html, `<p class="error">エラーが発生しました &amp; &lt;script&gt;</p>`)
		assert.Contains(t, html, `href="mod-of-us://join_game/v1/test-session?error_type=invalid_session&amp;server=http%3A%2F%2Flocalhost%3A8080"`)
		assert.Contains(t, html, launcherReleaseURL)
	})
}

func TestBuildJoinGameDeepLink(t *testing.T) {
	assert.Equal(
		t,
		"mod-of-us://join_game/v1/test-session?server=http%3A%2F%2Flocalhost%3A8080",
		buildJoinGameDeepLink("http://localhost:8080", "test-session", ""),
	)
	assert.Equal(
		t,
		"mod-of-us://join_game/v1/test-session?error_type=invalid_session&server=http%3A%2F%2Flocalhost%3A8080",
		buildJoinGameDeepLink("http://localhost:8080", "test-session", restcommon.JoinGameErrorInvalidSession),
	)
	assert.Equal(
		t,
		"mod-of-us://join_game/v1/test-session?error_type=session_not_found&server=http%3A%2F%2Flocalhost%3A8080",
		buildJoinGameDeepLink("http://localhost:8080", "test-session", restcommon.JoinGameErrorSessionNotFound),
	)
	assert.Equal(
		t,
		"mod-of-us://join_game/v1/test-session?error_type=session_expired&server=http%3A%2F%2Flocalhost%3A8080",
		buildJoinGameDeepLink("http://localhost:8080", "test-session", restcommon.JoinGameErrorSessionExpired),
	)
}

func TestRouter_JoinGame_HTML(t *testing.T) {
	srv := service.NewModService(nil)
	handler := router(srv, staticVersionInfoProvider{}, "", "")

	t.Run("valid session returns HTML", func(t *testing.T) {
		body := &bytes.Buffer{}
		writer := multipart.NewWriter(body)
		part, err := writer.CreateFormFile("aupack", "test.aupack")
		require.NoError(t, err)
		_, err = part.Write([]byte("pack-data"))
		require.NoError(t, err)
		require.NoError(t, writer.Close())

		createReq := httptest.NewRequest(http.MethodPost, "/share_game", body)
		createReq.Header.Set("Content-Type", writer.FormDataContentType())
		createRec := httptest.NewRecorder()
		handler.ServeHTTP(createRec, createReq)
		require.Equal(t, http.StatusOK, createRec.Code)

		var rs struct {
			SessionID string `json:"session_id"`
		}
		require.NoError(t, json.Unmarshal(createRec.Body.Bytes(), &rs))

		joinReq := httptest.NewRequest(http.MethodGet, "/join_game?session_id="+rs.SessionID, nil)
		joinRec := httptest.NewRecorder()
		handler.ServeHTTP(joinRec, joinReq)

		assert.Equal(t, http.StatusOK, joinRec.Code)
		assert.Equal(t, "text/html; charset=utf-8", joinRec.Header().Get("Content-Type"))
		assert.Contains(t, joinRec.Body.String(), "参加リンクを開いています...")
		assert.Contains(t, joinRec.Body.String(), "mod-of-us://join_game/v1/"+rs.SessionID+"?server=")
	})

	t.Run("non-existent session returns 404 HTML", func(t *testing.T) {
		joinReq := httptest.NewRequest(http.MethodGet, "/join_game?session_id=nonexistent", nil)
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
	srv := service.NewModService(nil)
	defer srv.Close()
	handler := router(srv, staticVersionInfoProvider{}, "", "", "127.0.0.1", "::1")
	ts := httptest.NewServer(handler)
	defer ts.Close()
	client := ts.Client()
	roomKey := strings.Repeat("0123456789abcdef", 4)

	// Invalid room key -> 400
	badBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: "invalid", ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	resp, err := client.Post(ts.URL+"/room_voice/sessions", "application/json", bytes.NewReader(badBody))
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// Missing token -> 401
	req, err := http.NewRequest(http.MethodPut, ts.URL+"/room_voice/state", bytes.NewBufferString(`{"room_key":"`+roomKey+`","enabled":true}`))
	require.NoError(t, err)
	resp, err = client.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// Host joins.
	hostJoinBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	req, err = http.NewRequest(http.MethodPost, ts.URL+"/room_voice/sessions", bytes.NewReader(hostJoinBody))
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
	req, err = http.NewRequest(http.MethodPost, ts.URL+"/room_voice/sessions", bytes.NewReader(hostJoinBody))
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
	req, err = http.NewRequest(http.MethodPost, ts.URL+"/room_voice/sessions", bytes.NewReader(guestJoinBody))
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
	req, err = http.NewRequest(http.MethodPut, ts.URL+"/room_voice/state", bytes.NewReader(enableBody))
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
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/room_voice/events?room_key="+roomKey, nil)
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
	req, err = http.NewRequest(http.MethodPut, ts.URL+"/room_voice/state", bytes.NewReader(enableBody))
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
	delReq, err := http.NewRequest(http.MethodDelete, ts.URL+"/room_voice/sessions?room_key="+roomKey, nil)
	require.NoError(t, err)
	delReq.Header.Set(restcommon.HeaderRoomVoiceToken, hostRs.SessionToken)
	resp, err = client.Do(delReq)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	updBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 2, HostClientID: 2})
	require.NoError(t, err)
	updReq, err := http.NewRequest(http.MethodPut, ts.URL+"/room_voice/sessions", bytes.NewReader(updBody))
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
	srv := service.NewModService(nil)
	defer srv.Close()
	handler := router(srv, staticVersionInfoProvider{}, "", "", "192.0.2.10")

	// Untrusted peer rotating X-Forwarded-For shares a single join bucket and gets rate limited.
	for i := 0; i < 60; i++ {
		rk := fmt.Sprintf("%064x", i+1)
		body, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: rk, ClientID: 1, HostClientID: 1})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/room_voice/sessions", bytes.NewReader(body))
		req.RemoteAddr = "198.51.100.5:1234"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}
	spoofBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: fmt.Sprintf("%064x", 999), ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	spoofReq := httptest.NewRequest(http.MethodPost, "/room_voice/sessions", bytes.NewReader(spoofBody))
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
		req := httptest.NewRequest(http.MethodPost, "/room_voice/sessions", bytes.NewReader(body))
		req.RemoteAddr = "192.0.2.10:1234"
		req.Header.Set("X-Forwarded-For", "203.0.113.50")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}
	otherBody, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: fmt.Sprintf("%064x", 2000), ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	otherClientReq := httptest.NewRequest(http.MethodPost, "/room_voice/sessions", bytes.NewReader(otherBody))
	otherClientReq.RemoteAddr = "192.0.2.10:1234"
	otherClientReq.Header.Set("X-Forwarded-For", "203.0.113.51")
	otherClientRec := httptest.NewRecorder()
	handler.ServeHTTP(otherClientRec, otherClientReq)
	assert.Equal(t, http.StatusOK, otherClientRec.Code)
}

func TestRouter_RoomVoice_CloseTerminatesSSE(t *testing.T) {
	srv := service.NewModService(nil)
	handler := router(srv, staticVersionInfoProvider{}, "", "")
	ts := httptest.NewServer(handler)
	defer ts.Close()
	roomKey := strings.Repeat("abcdef0123456789", 4)

	body, err := json.Marshal(restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	resp, err := ts.Client().Post(ts.URL+"/room_voice/sessions", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	var rs restcommon.RoomVoiceSessionResponse
	require.NoError(t, json.UnmarshalRead(resp.Body, &rs))
	resp.Body.Close()

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/room_voice/events?room_key="+roomKey, nil)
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
	srv := service.NewModService(nil)
	defer srv.Close()
	handler := router(srv, staticVersionInfoProvider{}, "", "")

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("aupack", "huge.aupack")
	require.NoError(t, err)
	_, err = part.Write(bytes.Repeat([]byte("a"), maxShareGameAupackBytes+1))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/share_game", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestRouter_AbsoluteURL_RespectsTrustedProxiesAndScheme(t *testing.T) {
	srv := service.NewModService(nil)
	defer srv.Close()

	// Without trusted proxies, X-Forwarded-Proto is ignored.
	untrusted := router(srv, staticVersionInfoProvider{}, "", "")
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("aupack", "ok.aupack")
	require.NoError(t, err)
	_, err = part.Write([]byte("ok"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/share_game", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Host = "example.com"
	rec := httptest.NewRecorder()
	untrusted.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var rs1 restcommon.ShareGameResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rs1))
	assert.True(t, strings.HasPrefix(rs1.URL, "http://example.com/"))

	// With trusted proxies, valid https is accepted and invalid schemes are ignored.
	trusted := router(srv, staticVersionInfoProvider{}, "", "", "192.0.2.10")
	for _, tc := range []struct {
		proto string
		want  string
	}{
		{"https", "https://example.com/"},
		{"javascript", "http://example.com/"},
	} {
		b := &bytes.Buffer{}
		w := multipart.NewWriter(b)
		p, err := w.CreateFormFile("aupack", "ok.aupack")
		require.NoError(t, err)
		_, err = p.Write([]byte("ok"))
		require.NoError(t, err)
		require.NoError(t, w.Close())

		r := httptest.NewRequest(http.MethodPost, "/share_game", b)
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
