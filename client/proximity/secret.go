package proximity

import (
	"crypto/sha256"
	"encoding/hex"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const lobbyIDHashPrefix = "mod-of-us:prox-vc:v1:"

// NormalizeEndpoint canonicalizes a matchmaker or game server endpoint by stripping
// URL schemes and paths, separating embedded ports, inferring default ports for
// http/https, lowercasing hosts, and bracketing IPv6 addresses.
func NormalizeEndpoint(rawHost string, port int) string {
	return restcommon.NormalizeEndpoint(rawHost, port)
}

// FormatLobbyEndpointTag returns the canonical "<endpoint>@<CODE>" identifier for the room.
func FormatLobbyEndpointTag(matchMakerIP string, matchMakerPort int, serverIP string, serverPort int, lobbyCode string) string {
	return restcommon.FormatLobbyEndpointTag(matchMakerIP, matchMakerPort, serverIP, serverPort, lobbyCode)
}

// ComputeLobbySecret generates a deterministic, collision-resistant Discord Lobby identifier
// from the Among Us room endpoint and lobby code.
func ComputeLobbySecret(matchMakerIP string, matchMakerPort int, serverIP string, serverPort int, lobbyCode string) string {
	roomTag := FormatLobbyEndpointTag(matchMakerIP, matchMakerPort, serverIP, serverPort, lobbyCode)
	if roomTag == "" {
		return ""
	}
	payload := lobbyIDHashPrefix + roomTag
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// ComputeRoomVoiceKey generates a domain-separated SHA256 room key for the launcher
// server's room voice signaling API so the Discord Lobby secret is never sent to the server.
func ComputeRoomVoiceKey(matchMakerIP string, matchMakerPort int, serverIP string, serverPort int, lobbyCode string) string {
	return restcommon.ComputeRoomVoiceKey(matchMakerIP, matchMakerPort, serverIP, serverPort, lobbyCode)
}
