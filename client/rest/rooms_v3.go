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
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func mapRoomError(err error, isCollectionRoute bool) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrAuthInsecureTransport) {
		return fmt.Errorf("%w: %w", ErrRoomVoiceInsecureTransport, err)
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
		case http.StatusNotFound:
			if isCollectionRoute {
				return fmt.Errorf("%w: %w", ErrRoomVoiceUnavailable, err)
			}
			return fmt.Errorf("%w: %w", ErrRoomNotFound, err)
		case http.StatusGone:
			if statusErr.Code == rest.ErrorCodeAPIVersionDeprecated {
				return err
			}
			return fmt.Errorf("%w: %w", ErrRoomClosed, err)
		case http.StatusConflict:
			return fmt.Errorf("%w: %w", ErrRoomVoiceConflict, err)
		case http.StatusTooManyRequests:
			return fmt.Errorf("%w: %w", ErrRoomVoiceRateLimited, err)
		case http.StatusServiceUnavailable:
			switch statusErr.Code {
			case rest.ErrorCodeVCCapacityReached:
				return fmt.Errorf("%w: %w", ErrRoomVoiceVCCapacityReached, err)
			case rest.ErrorCodeDiscordNotConfigured:
				return fmt.Errorf("%w: %w", ErrDiscordNotConfigured, err)
			}
		}
	}
	return err
}

func (c *clientImpl) roomRequestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, c.effectiveRoomVoiceTimeout())
}

func (c *clientImpl) CreateOrJoinRoom(ctx context.Context, req rest.RoomCreateRequest) (*rest.RoomSnapshotResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var rs rest.RoomSnapshotResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomsCreate.Compile(nil), nil, req, &rs); err != nil {
		return nil, mapRoomError(err, true)
	}
	return &rs, nil
}

func (c *clientImpl) GetRoom(ctx context.Context, roomID string) (*rest.RoomSnapshotResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var rs rest.RoomSnapshotResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomGet.Compile(nil, roomID), nil, nil, &rs); err != nil {
		return nil, mapRoomError(err, false)
	}
	return &rs, nil
}

func (c *clientImpl) CloseRoom(ctx context.Context, roomID string) error {
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomDelete.Compile(nil, roomID), nil, nil, nil); err != nil {
		return mapRoomError(err, false)
	}
	return nil
}

func (c *clientImpl) JoinRoom(ctx context.Context, roomID string, req rest.RoomJoinRequest) (*rest.RoomSnapshotResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var rs rest.RoomSnapshotResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomJoin.Compile(nil, roomID), nil, req, &rs); err != nil {
		return nil, mapRoomError(err, false)
	}
	return &rs, nil
}

func (c *clientImpl) HeartbeatRoom(ctx context.Context, roomID string, req rest.RoomHeartbeatRequest) (*rest.RoomSnapshotResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var rs rest.RoomSnapshotResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomHeartbeat.Compile(nil, roomID), nil, req, &rs); err != nil {
		return nil, mapRoomError(err, false)
	}
	return &rs, nil
}

func (c *clientImpl) LeaveRoom(ctx context.Context, roomID string) error {
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomLeave.Compile(nil, roomID), nil, nil, nil); err != nil {
		return mapRoomError(err, false)
	}
	return nil
}

func (c *clientImpl) TransferRoomHost(ctx context.Context, roomID string, targetAccountID string) (*rest.RoomSnapshotResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var rs rest.RoomSnapshotResponse
	req := rest.RoomTransferHostRequest{TargetAccountID: targetAccountID}
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomTransferHost.Compile(nil, roomID), nil, req, &rs); err != nil {
		return nil, mapRoomError(err, false)
	}
	return &rs, nil
}

func (c *clientImpl) KickRoomMember(ctx context.Context, roomID string, targetAccountID string) (*rest.RoomSnapshotResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var rs rest.RoomSnapshotResponse
	req := rest.RoomKickRequest{TargetAccountID: targetAccountID}
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomKick.Compile(nil, roomID), nil, req, &rs); err != nil {
		return nil, mapRoomError(err, false)
	}
	return &rs, nil
}

func (c *clientImpl) UpdateRoomVoice(ctx context.Context, roomID string, req rest.RoomVoiceUpdateRequest) (*rest.RoomSnapshotResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var rs rest.RoomSnapshotResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomVoiceUpdate.Compile(nil, roomID), nil, req, &rs); err != nil {
		return nil, mapRoomError(err, false)
	}
	return &rs, nil
}

func (c *clientImpl) PutRoomShare(ctx context.Context, roomID string, aupack []byte, visibility string, friendsOpen bool, room *rest.RoomInfo) (*rest.RoomShareResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	aupackPart, err := writer.CreateFormFile("aupack", "profile.aupack")
	if err != nil {
		return nil, err
	}
	if _, err := aupackPart.Write(aupack); err != nil {
		return nil, err
	}
	if visibility != "" {
		if err := writer.WriteField("visibility", visibility); err != nil {
			return nil, err
		}
	}
	if err := writer.WriteField("friends_open", fmt.Sprint(friendsOpen)); err != nil {
		return nil, err
	}
	if room != nil {
		fields := [][2]string{
			{"lobby_code", room.LobbyCode},
			{"server_ip", room.ServerIP},
			{"server_port", fmt.Sprint(room.ServerPort)},
			{"match_maker_ip", room.MatchMakerIp},
			{"match_maker_port", fmt.Sprint(room.MatchMakerPort)},
			{"game_version", room.GameVersion},
			{"launcher_version", room.LauncherVersion},
		}
		for _, kv := range fields {
			if kv[1] == "" {
				continue
			}
			if err := writer.WriteField(kv[0], kv[1]); err != nil {
				return nil, err
			}
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}

	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var rs rest.RoomShareResponse
	err = c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomSharePut.Compile(nil, roomID), nil, encodedRequestBody{
		ContentType: writer.FormDataContentType(),
		Body:        body.Bytes(),
	}, &rs)
	if err != nil {
		return nil, mapRoomError(err, false)
	}
	return &rs, nil
}

func (c *clientImpl) DeleteRoomShare(ctx context.Context, roomID string) error {
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomShareDelete.Compile(nil, roomID), nil, nil, nil); err != nil {
		return mapRoomError(err, false)
	}
	return nil
}

func (c *clientImpl) CreateRoomJoinLink(ctx context.Context, roomID string) (*rest.RoomJoinLinkResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var rs rest.RoomJoinLinkResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomJoinLinkCreate.Compile(nil, roomID), nil, nil, &rs); err != nil {
		return nil, mapRoomError(err, false)
	}
	return &rs, nil
}

func (c *clientImpl) RevokeRoomJoinLink(ctx context.Context, roomID string) error {
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomJoinLinkDelete.Compile(nil, roomID), nil, nil, nil); err != nil {
		return mapRoomError(err, false)
	}
	return nil
}

func (c *clientImpl) GetRoomJoinDownload(ctx context.Context, joinToken string) (*rest.RoomJoinDownloadResponse, error) {
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	values := make(url.Values)
	values.Set("download", "1")
	var rs rest.RoomJoinDownloadResponse
	if err := c.doWithContext(reqCtx, rest.EndpointV3JoinByToken.Compile(values, joinToken), nil, &rs, 1); err != nil {
		var statusErr *HTTPStatusError
		if errors.As(err, &statusErr) {
			switch statusErr.StatusCode {
			case http.StatusNotFound:
				return nil, fmt.Errorf("%w: %w", ErrJoinLinkNotFound, err)
			case http.StatusGone:
				if statusErr.Code != rest.ErrorCodeAPIVersionDeprecated {
					return nil, fmt.Errorf("%w: %w", ErrJoinLinkExpired, err)
				}
			}
		}
		return nil, mapRoomError(err, false)
	}
	return &rs, nil
}

func (c *clientImpl) SubscribeRoomEvents(ctx context.Context, roomID string, onSnapshot func(rest.RoomSnapshotResponse), onEvent func(rest.RoomEvent)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateAuthBaseURL(c.BaseURL); err != nil {
		return fmt.Errorf("%w: %w", ErrRoomVoiceInsecureTransport, err)
	}
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	token, err := c.auth.EnsureAccessToken(ctx)
	if err != nil {
		return mapRoomError(err, false)
	}

	resp, streamCancel, stopTimer, idleTimedOut, resetIdle, err := c.openRoomEventStream(ctx, roomID, token)
	if err != nil {
		return mapRoomError(err, false)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		_ = resp.Body.Close()
		stopTimer()
		streamCancel()

		newToken, refreshErr := c.auth.RefreshAfterUnauthorized(ctx, token)
		if refreshErr != nil {
			return fmt.Errorf("%w: %w", ErrRoomVoiceUnauthorized, parseHTTPStatusError(http.StatusUnauthorized, nil))
		}
		resp, streamCancel, stopTimer, idleTimedOut, resetIdle, err = c.openRoomEventStream(ctx, roomID, newToken)
		if err != nil {
			return mapRoomError(err, false)
		}
	}
	defer resp.Body.Close()
	defer stopTimer()
	defer streamCancel()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapRoomError(parseHTTPStatusError(resp.StatusCode, resp.Body), false)
	}
	resetIdle()

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 4096), 256*1024)

	var eventName string
	var dataLines []string
	for scanner.Scan() {
		resetIdle()
		line := scanner.Text()
		if line == "" {
			if len(dataLines) > 0 {
				payload := strings.Join(dataLines, "\n")
				if eventName == rest.RoomEventSnapshot {
					var snap rest.RoomSnapshotResponse
					if err := json.Unmarshal([]byte(payload), &snap); err == nil && onSnapshot != nil {
						onSnapshot(snap)
					}
				} else {
					var ev rest.RoomEvent
					if err := json.Unmarshal([]byte(payload), &ev); err == nil && onEvent != nil {
						onEvent(ev)
					}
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

func (c *clientImpl) openRoomEventStream(
	ctx context.Context,
	roomID string,
	token string,
) (resp *http.Response, cancelStream context.CancelFunc, stopTimer func(), idleTimedOut *atomic.Bool, resetIdle func(), err error) {
	endpoint := rest.EndpointV3RoomEvents.Compile(nil, roomID)
	streamCtx, cancel := context.WithCancel(ctx)

	rq, err := http.NewRequestWithContext(streamCtx, endpoint.Endpoint.Method, c.BaseURL+endpoint.URL, nil)
	if err != nil {
		cancel()
		return nil, nil, nil, nil, nil, err
	}
	rq.Header.Set("User-Agent", c.UserAgent)
	rq.Header.Set("Accept", "text/event-stream")
	rq.Header.Set("Cache-Control", "no-cache")
	rq.Header.Set("Authorization", "Bearer "+token)
	if c.authClientVer != "" {
		rq.Header.Set(rest.HeaderClientVersion, c.authClientVer)
	}

	idleTimeout := c.effectiveSSEIdleTimeout()
	timedOut := &atomic.Bool{}
	var timerMu sync.Mutex
	stopped := false
	idleTimer := time.AfterFunc(idleTimeout, func() {
		timerMu.Lock()
		if stopped {
			timerMu.Unlock()
			return
		}
		timerMu.Unlock()
		timedOut.Store(true)
		cancel()
	})
	reset := func() {
		timerMu.Lock()
		if !stopped {
			idleTimer.Reset(idleTimeout)
		}
		timerMu.Unlock()
	}
	stop := func() {
		timerMu.Lock()
		stopped = true
		idleTimer.Stop()
		timerMu.Unlock()
	}

	httpClient := c.streamingAuthHTTPClient()
	r, err := httpClient.Do(rq)
	if err != nil {
		stop()
		cancel()
		if timedOut.Load() {
			return nil, nil, nil, nil, nil, context.DeadlineExceeded
		}
		return nil, nil, nil, nil, nil, err
	}
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		errReadTimeout := min(idleTimeout, 5*time.Second)
		timerMu.Lock()
		if !stopped {
			idleTimer.Reset(errReadTimeout)
		}
		timerMu.Unlock()
	}
	return r, cancel, stop, timedOut, reset, nil
}
