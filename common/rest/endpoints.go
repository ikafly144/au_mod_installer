package rest

import (
	"fmt"
	"net/url"
	"strings"
)

const (
	HeaderRoomVoiceToken   = "X-Room-Voice-Token"
	HeaderClientVersion    = "X-Client-Version"
	HeaderDeprecation      = "Deprecation"
	HeaderAPILatestVersion = "X-API-Latest-Version"

	APIVersionV1     = "v1"
	APIVersionV2     = "v2"
	APIVersionV3     = "v3"
	APIVersionLatest = APIVersionV3
)

var (
	EndpointHealth                      = NewEndpoint("GET", "/health")
	EndpointGetModList                  = NewEndpoint("GET", "/mods")
	EndpointGetModDetail                = NewEndpoint("GET", "/mod/:mod_id")
	EndpointGetModThumbnail             = NewEndpoint("GET", "/mod/:mod_id/thumbnail")
	EndpointGetModVersionList           = NewEndpoint("GET", "/mod/:mod_id/versions")
	EndpointGetModVersionDetail         = NewEndpoint("GET", "/mod/:mod_id/version/:version_id")
	EndpointShareGame                   = NewEndpoint("POST", "/share_game")
	EndpointUpdateShareGame             = NewEndpoint("PUT", "/share_game")
	EndpointDeleteShareGame             = NewEndpoint("DELETE", "/share_game")
	EndpointJoinGame                    = NewEndpoint("GET", "/join_game")
	EndpointJoinRoomVoiceSession        = NewEndpoint("POST", "/room_voice/sessions")
	EndpointUpdateRoomVoiceSession      = NewEndpoint("PUT", "/room_voice/sessions")
	EndpointLeaveRoomVoiceSession       = NewEndpoint("DELETE", "/room_voice/sessions")
	EndpointSetRoomVoiceState           = NewEndpoint("PUT", "/room_voice/state")
	EndpointRoomVoiceEvents             = NewEndpoint("GET", "/room_voice/events")
	EndpointGetVersionInfo              = NewEndpoint("GET", "/version_info")
	EndpointAuthAnonymous               = NewEndpoint("POST", "/auth/anonymous")
	EndpointAuthRefresh                 = NewEndpoint("POST", "/auth/refresh")
	EndpointAuthMe                      = NewEndpoint("GET", "/auth/me")
	EndpointAuthDiscordProvisionalToken = NewEndpoint("POST", "/auth/discord/provisional-token")
	EndpointAuthDiscordToken            = NewEndpoint("POST", "/auth/discord/token")
	EndpointAuthDiscordRefresh          = NewEndpoint("POST", "/auth/discord/refresh")
	EndpointAuthDiscordRevoke           = NewEndpoint("POST", "/auth/discord/revoke")
	EndpointGetFlags                    = NewEndpoint("GET", "/flags")
	EndpointV3RoomsCreate               = NewEndpoint("POST", "/rooms")
	EndpointV3RoomGet                   = NewEndpoint("GET", "/rooms/:room_id")
	EndpointV3RoomDelete                = NewEndpoint("DELETE", "/rooms/:room_id")
	EndpointV3RoomJoin                  = NewEndpoint("POST", "/rooms/:room_id/join")
	EndpointV3RoomHeartbeat             = NewEndpoint("PUT", "/rooms/:room_id/heartbeat")
	EndpointV3RoomLeave                 = NewEndpoint("POST", "/rooms/:room_id/leave")
	EndpointV3RoomTransferHost          = NewEndpoint("PATCH", "/rooms/:room_id/host")
	EndpointV3RoomKick                  = NewEndpoint("POST", "/rooms/:room_id/kick")
	EndpointV3RoomVoiceUpdate           = NewEndpoint("PUT", "/rooms/:room_id/voice")
	EndpointV3RoomSharePut              = NewEndpoint("PUT", "/rooms/:room_id/share")
	EndpointV3RoomShareDelete           = NewEndpoint("DELETE", "/rooms/:room_id/share")
	EndpointV3RoomJoinLinkCreate        = NewEndpoint("POST", "/rooms/:room_id/join-link")
	EndpointV3RoomJoinLinkDelete        = NewEndpoint("DELETE", "/rooms/:room_id/join-link")
	EndpointV3JoinByToken               = NewEndpoint("GET", "/join/:token")
	EndpointV3RoomEvents                = NewEndpoint("GET", "/rooms/:room_id/events")
	EndpointV3MeProfileGet              = NewEndpoint("GET", "/me/profile")
	EndpointV3MeProfilePatch            = NewEndpoint("PATCH", "/me/profile")
	EndpointV3MePresencePut             = NewEndpoint("PUT", "/me/presence")
	EndpointV3MeEvents                  = NewEndpoint("GET", "/me/events")
	EndpointV3MeRecentPlayers           = NewEndpoint("GET", "/me/recent-players")
	EndpointV3FriendsList               = NewEndpoint("GET", "/friends")
	EndpointV3FriendDelete              = NewEndpoint("DELETE", "/friends/:account_id")
	EndpointV3FriendCodeRotate          = NewEndpoint("POST", "/friends/code/rotate")
	EndpointV3FriendRequestsList        = NewEndpoint("GET", "/friends/requests")
	EndpointV3FriendRequestCreate       = NewEndpoint("POST", "/friends/requests")
	EndpointV3FriendRequestAccept       = NewEndpoint("POST", "/friends/requests/:id/accept")
	EndpointV3FriendRequestDecline      = NewEndpoint("POST", "/friends/requests/:id/decline")
	EndpointV3FriendRequestCancel       = NewEndpoint("DELETE", "/friends/requests/:id")
	EndpointV3BlocksList                = NewEndpoint("GET", "/blocks")
	EndpointV3BlockAdd                  = NewEndpoint("PUT", "/blocks/:account_id")
	EndpointV3BlockRemove               = NewEndpoint("DELETE", "/blocks/:account_id")
	EndpointV3RoomInviteSend            = NewEndpoint("POST", "/rooms/:room_id/invites")
	EndpointV3RoomJoinRequestSend       = NewEndpoint("POST", "/rooms/:room_id/join-requests")
	EndpointV3RoomJoinRequestReply      = NewEndpoint("POST", "/rooms/:room_id/join-requests/:account_id/reply")
	EndpointPublisherCreateModVersion   = NewEndpoint("POST", "/publisher/mods/:mod_id/versions")
	EndpointPublisherYankModVersion     = NewEndpoint("POST", "/publisher/mods/:mod_id/versions/:version_id/yank")
)

func NewEndpoint(method, path string) *Endpoint {
	return &Endpoint{
		Method: method,
		Route:  path,
	}
}

type Endpoint struct {
	Method string
	Route  string
}

type CompiledEndpoint struct {
	Endpoint *Endpoint

	URL string
}

func (e *Endpoint) Compile(values url.Values, params ...any) *CompiledEndpoint {
	path := e.Route
	for _, param := range params {
		start := strings.Index(path, ":")
		if start == -1 {
			break
		}
		end := strings.Index(path[start:], "/") + start
		if end == start-1 {
			end = len(path)
		}
		if start == -1 || end < start {
			break
		}
		paramValue := fmt.Sprint(param)
		path = path[:start] + url.PathEscape(paramValue) + path[end:]
	}
	query := values.Encode()
	if query != "" {
		query = "?" + query
	}
	return &CompiledEndpoint{
		Endpoint: e,
		URL:      path + query,
	}
}
