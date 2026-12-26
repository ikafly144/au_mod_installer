package rest

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func mapFriendsError(err error) error {
	if err == nil {
		return nil
	}
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Code {
		case rest.ErrorCodeBlocked:
			return fmt.Errorf("%w: %w", ErrBlocked, err)
		case rest.ErrorCodeAlreadyFriends:
			return fmt.Errorf("%w: %w", ErrAlreadyFriends, err)
		case rest.ErrorCodeConflict:
			return fmt.Errorf("%w: %w", ErrFriendRequestExists, err)
		}
	}
	return mapRoomError(err, false)
}

func (c *clientImpl) GetMyProfile(ctx context.Context) (*rest.UserProfileView, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var out rest.UserProfileView
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3MeProfileGet.Compile(nil), nil, nil, &out); err != nil {
		return nil, mapFriendsError(err)
	}
	return &out, nil
}

func (c *clientImpl) UpdateMyProfile(ctx context.Context, req rest.UpdateProfileRequest) (*rest.UserProfileView, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var out rest.UserProfileView
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3MeProfilePatch.Compile(nil), nil, req, &out); err != nil {
		return nil, mapFriendsError(err)
	}
	return &out, nil
}

func (c *clientImpl) RotateFriendCode(ctx context.Context) (*rest.RotateFriendCodeResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var out rest.RotateFriendCodeResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3FriendCodeRotate.Compile(nil), nil, nil, &out); err != nil {
		return nil, mapFriendsError(err)
	}
	return &out, nil
}

func (c *clientImpl) UpdateMyPresence(ctx context.Context, req rest.UpdatePresenceRequest) (*rest.PresenceState, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var out rest.PresenceState
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3MePresencePut.Compile(nil), nil, req, &out); err != nil {
		return nil, mapFriendsError(err)
	}
	return &out, nil
}

func (c *clientImpl) ListRecentPlayers(ctx context.Context) (*rest.RecentPlayersResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var out rest.RecentPlayersResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3MeRecentPlayers.Compile(nil), nil, nil, &out); err != nil {
		return nil, mapFriendsError(err)
	}
	return &out, nil
}

func (c *clientImpl) ListFriends(ctx context.Context) (*rest.FriendsListResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var out rest.FriendsListResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3FriendsList.Compile(nil), nil, nil, &out); err != nil {
		return nil, mapFriendsError(err)
	}
	return &out, nil
}

func (c *clientImpl) RemoveFriend(ctx context.Context, accountID string) error {
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3FriendDelete.Compile(nil, accountID), nil, nil, nil); err != nil {
		return mapFriendsError(err)
	}
	return nil
}

func (c *clientImpl) ListFriendRequests(ctx context.Context) (*rest.FriendRequestsListResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var out rest.FriendRequestsListResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3FriendRequestsList.Compile(nil), nil, nil, &out); err != nil {
		return nil, mapFriendsError(err)
	}
	return &out, nil
}

func (c *clientImpl) SendFriendRequest(ctx context.Context, req rest.CreateFriendRequest) (*rest.FriendRequestView, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var out rest.FriendRequestView
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3FriendRequestCreate.Compile(nil), nil, req, &out); err != nil {
		return nil, mapFriendsError(err)
	}
	return &out, nil
}

func (c *clientImpl) AcceptFriendRequest(ctx context.Context, requestID string) (*rest.FriendView, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var out rest.FriendView
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3FriendRequestAccept.Compile(nil, requestID), nil, nil, &out); err != nil {
		return nil, mapFriendsError(err)
	}
	return &out, nil
}

func (c *clientImpl) DeclineFriendRequest(ctx context.Context, requestID string) error {
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3FriendRequestDecline.Compile(nil, requestID), nil, nil, nil); err != nil {
		return mapFriendsError(err)
	}
	return nil
}

func (c *clientImpl) CancelFriendRequest(ctx context.Context, requestID string) error {
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3FriendRequestCancel.Compile(nil, requestID), nil, nil, nil); err != nil {
		return mapFriendsError(err)
	}
	return nil
}

func (c *clientImpl) ListBlocks(ctx context.Context) (*rest.BlocksListResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var out rest.BlocksListResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3BlocksList.Compile(nil), nil, nil, &out); err != nil {
		return nil, mapFriendsError(err)
	}
	return &out, nil
}

func (c *clientImpl) AddBlock(ctx context.Context, accountID string) error {
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3BlockAdd.Compile(nil, accountID), nil, nil, nil); err != nil {
		return mapFriendsError(err)
	}
	return nil
}

func (c *clientImpl) RemoveBlock(ctx context.Context, accountID string) error {
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3BlockRemove.Compile(nil, accountID), nil, nil, nil); err != nil {
		return mapFriendsError(err)
	}
	return nil
}

func (c *clientImpl) SendRoomInvite(ctx context.Context, roomID string, targetAccountID string) error {
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	req := rest.RoomInviteRequest{TargetAccountID: targetAccountID}
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomInviteSend.Compile(nil, roomID), nil, req, nil); err != nil {
		return mapFriendsError(err)
	}
	return nil
}

func (c *clientImpl) SendRoomJoinRequest(ctx context.Context, roomID string) (*rest.RoomJoinRequestResponse, error) {
	if c.auth == nil {
		return nil, ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	var out rest.RoomJoinRequestResponse
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomJoinRequestSend.Compile(nil, roomID), nil, nil, &out); err != nil {
		return nil, mapFriendsError(err)
	}
	return &out, nil
}

func (c *clientImpl) ReplyRoomJoinRequest(ctx context.Context, roomID string, requesterAccountID string, approve bool) error {
	if c.auth == nil {
		return ErrRoomVoiceUnauthorized
	}
	reqCtx, cancel := c.roomRequestContext(ctx)
	defer cancel()
	req := rest.RoomJoinRequestReplyRequest{Approve: approve}
	if err := c.doAuthenticated(reqCtx, c.HTTPClient, rest.EndpointV3RoomJoinRequestReply.Compile(nil, roomID, requesterAccountID), nil, req, nil); err != nil {
		return mapFriendsError(err)
	}
	return nil
}

func (c *clientImpl) SubscribeUserEvents(ctx context.Context, onEvent func(rest.UserEvent)) error {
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
		return mapFriendsError(err)
	}

	resp, streamCancel, stopTimer, idleTimedOut, resetIdle, err := c.openUserEventStream(ctx, token)
	if err != nil {
		return mapFriendsError(err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		_ = resp.Body.Close()
		stopTimer()
		streamCancel()

		newToken, refreshErr := c.auth.RefreshAfterUnauthorized(ctx, token)
		if refreshErr != nil {
			return fmt.Errorf("%w: %w", ErrRoomVoiceUnauthorized, parseHTTPStatusError(http.StatusUnauthorized, nil))
		}
		resp, streamCancel, stopTimer, idleTimedOut, resetIdle, err = c.openUserEventStream(ctx, newToken)
		if err != nil {
			return mapFriendsError(err)
		}
	}
	defer resp.Body.Close()
	defer stopTimer()
	defer streamCancel()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapFriendsError(parseHTTPStatusError(resp.StatusCode, resp.Body))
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
				var ev rest.UserEvent
				if err := json.Unmarshal([]byte(payload), &ev); err == nil {
					if ev.Type == "" && eventName != "" {
						ev.Type = eventName
					}
					if onEvent != nil {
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

func (c *clientImpl) openUserEventStream(
	ctx context.Context,
	token string,
) (resp *http.Response, cancelStream context.CancelFunc, stopTimer func(), idleTimedOut *atomic.Bool, resetIdle func(), err error) {
	endpoint := rest.EndpointV3MeEvents.Compile(nil)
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
