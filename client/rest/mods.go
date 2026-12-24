package rest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
)

func (c *clientImpl) GetModIDs(limit int, after string, before string) ([]string, error) {
	var mods model.ModListResult

	values := make(url.Values)
	if limit > 0 {
		values.Set("limit", fmt.Sprint(limit))
	}
	if after != "" {
		values.Set("after", after)
	}
	if before != "" {
		values.Set("before", before)
	}

	err := c.do(rest.EndpointGetModList.Compile(values, nil), nil, &mods, 1)
	return mods.IDs, err
}

func (c *clientImpl) GetMod(modID string) (*modmgr.Mod, error) {
	var mod model.ModDetails
	err := c.do(rest.EndpointGetModDetail.Compile(nil, modID), nil, &mod, 1)
	return &modmgr.Mod{ModDetails: mod}, err
}

func (c *clientImpl) GetModVersionIDs(modID string, limit int, after string) ([]string, error) {
	var versions model.ModVersionListResult
	err := c.do(rest.EndpointGetModVersionList.Compile(nil, modID), nil, &versions, 1)
	return versions.IDs, err
}

func (c *clientImpl) GetModVersion(modID string, versionID string) (*modmgr.ModVersion, error) {
	var modVersion modmgr.ModVersion
	err := c.do(rest.EndpointGetModVersionDetail.Compile(nil, modID, versionID), nil, &modVersion, 1)
	return &modVersion, err
}

func (c *clientImpl) GetModThumbnail(modID string) ([]byte, error) {
	var thumbnail []byte
	err := c.do(rest.EndpointGetModThumbnail.Compile(nil, modID), nil, &thumbnail, 1)
	return thumbnail, err
}

func (c *clientImpl) GetLatestModVersion(modID string) (*modmgr.ModVersion, error) {
	mod, err := c.GetMod(modID)
	if err != nil {
		return nil, err
	}
	if mod.LatestVersionID == "" {
		return nil, fmt.Errorf("mod %s does not have a latest version", modID)
	}
	return c.GetModVersion(modID, mod.LatestVersionID)
}

func (c *clientImpl) CheckForUpdates(installedVersions map[string]string) (map[string]*modmgr.ModVersion, error) {
	updates := make(map[string]*modmgr.ModVersion)
	for modID, currentVersion := range installedVersions {
		latest, err := c.GetLatestModVersion(modID)
		if err != nil {
			return nil, fmt.Errorf("failed to check for updates for mod %s: %w", modID, err)
		}
		if latest != nil && latest.VersionID != currentVersion {
			updates[modID] = latest
		}
	}
	return updates, nil
}

func (c *clientImpl) ShareGame(aupack []byte, room rest.RoomInfo) (*rest.ShareGameResponse, error) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	aupackPart, err := writer.CreateFormFile("aupack", "profile.aupack")
	if err != nil {
		return nil, err
	}
	if _, err := aupackPart.Write(aupack); err != nil {
		return nil, err
	}
	if err := writer.WriteField("lobby_code", room.LobbyCode); err != nil {
		return nil, err
	}
	if err := writer.WriteField("server_ip", room.ServerIP); err != nil {
		return nil, err
	}
	if err := writer.WriteField("server_port", fmt.Sprint(room.ServerPort)); err != nil {
		return nil, err
	}
	if err := writer.WriteField("match_maker_ip", room.MatchMakerIp); err != nil {
		return nil, err
	}
	if err := writer.WriteField("match_maker_port", fmt.Sprint(room.MatchMakerPort)); err != nil {
		return nil, err
	}
	if room.GameVersion != "" {
		if err := writer.WriteField("game_version", room.GameVersion); err != nil {
			return nil, err
		}
	}
	if room.LauncherVersion != "" {
		if err := writer.WriteField("launcher_version", room.LauncherVersion); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}

	var rs rest.ShareGameResponse
	err = c.do(rest.EndpointShareGame.Compile(nil), encodedRequestBody{
		ContentType: writer.FormDataContentType(),
		Body:        body.Bytes(),
	}, &rs, 1)
	if err != nil {
		return nil, err
	}
	return &rs, nil
}

func (c *clientImpl) DeleteSharedGame(sessionID, hostKey string) error {
	values := make(url.Values)
	values.Set("session_id", sessionID)
	values.Set("host_key", hostKey)
	return c.do(rest.EndpointDeleteShareGame.Compile(values), nil, nil, 1)
}

func (c *clientImpl) UpdateSharedGameExpiration(sessionID, hostKey string) (*rest.ShareGameResponse, error) {
	values := make(url.Values)
	values.Set("session_id", sessionID)
	values.Set("host_key", hostKey)
	var rs rest.ShareGameResponse
	if err := c.do(rest.EndpointUpdateShareGame.Compile(values), nil, &rs, 1); err != nil {
		return nil, err
	}
	return &rs, nil
}

func (c *clientImpl) GetJoinGameDownload(sessionID string) (*rest.JoinGameDownloadResponse, error) {
	values := make(url.Values)
	values.Set("session_id", sessionID)
	values.Set("download", "1")
	var rs rest.JoinGameDownloadResponse
	if err := c.do(rest.EndpointJoinGame.Compile(values), nil, &rs, 1); err != nil {
		return nil, err
	}
	return &rs, nil
}

func mapRoomVoiceError(err error) error {
	if err == nil {
		return nil
	}
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) {
		switch statusErr.StatusCode {
		case http.StatusUnauthorized:
			return fmt.Errorf("%w: %w", ErrRoomVoiceUnauthorized, err)
		case http.StatusForbidden:
			if statusErr.Code == rest.ErrorCodeFeatureNotEnabled {
				return fmt.Errorf("%w: %w", ErrRoomVoiceFeatureNotEnabled, err)
			}
			return fmt.Errorf("%w: %w", ErrRoomVoiceForbidden, err)
		case http.StatusServiceUnavailable:
			if statusErr.Code == rest.ErrorCodeVCCapacityReached {
				return fmt.Errorf("%w: %w", ErrRoomVoiceVCCapacityReached, err)
			}
		case http.StatusConflict:
			return fmt.Errorf("%w: %w", ErrRoomVoiceConflict, err)
		case http.StatusTooManyRequests:
			return fmt.Errorf("%w: %w", ErrRoomVoiceRateLimited, err)
		case http.StatusNotFound, http.StatusGone:
			return fmt.Errorf("%w: %w", ErrRoomVoiceUnavailable, err)
		}
	}
	return err
}

func validateSecureBaseURL(rawBaseURL string, insecureErr error) error {
	u, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil || u.Host == "" {
		return insecureErr
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		host := strings.ToLower(u.Hostname())
		if host == "localhost" {
			return nil
		}
		if addr, err := netip.ParseAddr(host); err == nil && addr.IsLoopback() {
			return nil
		}
		return insecureErr
	default:
		return insecureErr
	}
}

func validateRoomVoiceURL(rawBaseURL string) error {
	return validateSecureBaseURL(rawBaseURL, ErrRoomVoiceInsecureTransport)
}

func validateAuthBaseURL(rawBaseURL string) error {
	return validateSecureBaseURL(rawBaseURL, ErrAuthInsecureTransport)
}

func (c *clientImpl) JoinRoomVoiceSession(req rest.RoomVoiceSessionRequest) (*rest.RoomVoiceSessionResponse, error) {
	if err := validateRoomVoiceURL(c.BaseURL); err != nil {
		return nil, err
	}
	var rs rest.RoomVoiceSessionResponse
	if err := c.doRoomVoiceWithHeaders(c.effectiveRoomVoiceTimeout(), rest.EndpointJoinRoomVoiceSession.Compile(nil), nil, req, &rs); err != nil {
		return nil, mapRoomVoiceError(err)
	}
	return &rs, nil
}

func (c *clientImpl) UpdateRoomVoiceSession(token string, req rest.RoomVoiceSessionRequest) (*rest.RoomVoiceSessionResponse, error) {
	if err := validateRoomVoiceURL(c.BaseURL); err != nil {
		return nil, err
	}
	var rs rest.RoomVoiceSessionResponse
	headers := map[string]string{rest.HeaderRoomVoiceToken: token}
	if err := c.doRoomVoiceWithHeaders(c.effectiveRoomVoiceTimeout(), rest.EndpointUpdateRoomVoiceSession.Compile(nil), headers, req, &rs); err != nil {
		return nil, mapRoomVoiceError(err)
	}
	return &rs, nil
}

func (c *clientImpl) LeaveRoomVoiceSession(roomKey, token string) error {
	if err := validateRoomVoiceURL(c.BaseURL); err != nil {
		return err
	}
	values := make(url.Values)
	values.Set("room_key", roomKey)
	headers := map[string]string{rest.HeaderRoomVoiceToken: token}
	if err := c.doRoomVoiceWithHeaders(c.effectiveRoomVoiceTimeout(), rest.EndpointLeaveRoomVoiceSession.Compile(values), headers, nil, nil); err != nil {
		return mapRoomVoiceError(err)
	}
	return nil
}

func (c *clientImpl) SetRoomVoiceState(token string, req rest.SetRoomVoiceStateRequest) (*rest.RoomVoiceSessionResponse, error) {
	if err := validateRoomVoiceURL(c.BaseURL); err != nil {
		return nil, err
	}
	var rs rest.RoomVoiceSessionResponse
	headers := map[string]string{rest.HeaderRoomVoiceToken: token}
	if err := c.doRoomVoiceWithHeaders(c.effectiveRoomVoiceTimeout(), rest.EndpointSetRoomVoiceState.Compile(nil), headers, req, &rs); err != nil {
		return nil, mapRoomVoiceError(err)
	}
	return &rs, nil
}

func (c *clientImpl) SubscribeRoomVoiceEvents(ctx context.Context, roomKey, token string, onEvent func(rest.RoomVoiceEvent)) error {
	if err := validateRoomVoiceURL(c.BaseURL); err != nil {
		return err
	}
	values := make(url.Values)
	values.Set("room_key", roomKey)
	endpoint := rest.EndpointRoomVoiceEvents.Compile(values)

	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()

	rq, err := http.NewRequestWithContext(streamCtx, endpoint.Endpoint.Method, c.BaseURL+endpoint.URL, nil)
	if err != nil {
		return err
	}
	rq.Header.Set("User-Agent", c.UserAgent)
	rq.Header.Set("Accept", "text/event-stream")
	rq.Header.Set("Cache-Control", "no-cache")
	if token != "" {
		rq.Header.Set(rest.HeaderRoomVoiceToken, token)
	}

	httpClient := c.roomVoiceHTTPClient(true)

	idleTimeout := c.effectiveSSEIdleTimeout()
	var idleTimedOut atomic.Bool
	var timerMu sync.Mutex
	stopped := false
	idleTimer := time.AfterFunc(idleTimeout, func() {
		timerMu.Lock()
		if stopped {
			timerMu.Unlock()
			return
		}
		timerMu.Unlock()
		idleTimedOut.Store(true)
		cancelStream()
	})
	resetIdle := func() {
		timerMu.Lock()
		if !stopped {
			idleTimer.Reset(idleTimeout)
		}
		timerMu.Unlock()
	}
	defer func() {
		timerMu.Lock()
		stopped = true
		idleTimer.Stop()
		timerMu.Unlock()
	}()

	resp, err := httpClient.Do(rq)
	if err != nil {
		if idleTimedOut.Load() {
			return context.DeadlineExceeded
		}
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errReadTimeout := min(idleTimeout, 5*time.Second)
		timerMu.Lock()
		if !stopped {
			idleTimer.Reset(errReadTimeout)
		}
		timerMu.Unlock()
		return mapRoomVoiceError(parseHTTPStatusError(resp.StatusCode, resp.Body))
	}
	resetIdle()

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 4096), 64*1024)

	var eventName string
	var dataLines []string
	for scanner.Scan() {
		resetIdle()
		line := scanner.Text()
		if line == "" {
			if len(dataLines) > 0 && (eventName == "" || eventName == "state") {
				payload := strings.Join(dataLines, "\n")
				var ev rest.RoomVoiceEvent
				if err := json.Unmarshal([]byte(payload), &ev); err == nil && onEvent != nil {
					onEvent(ev)
				}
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
			continue
		}
		if after, ok := strings.CutPrefix(line, "data:"); ok {
			dataLines = append(dataLines, strings.TrimPrefix(after, " "))
		}
	}

	if idleTimedOut.Load() {
		return context.DeadlineExceeded
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.EOF
}
