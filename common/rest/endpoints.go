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
	APIVersionLatest = APIVersionV2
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
