package proximity

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

const lobbySecretPrefix = "mod-of-us:prox-vc:v1:"

// ComputeLobbySecret generates a deterministic, collision-resistant Discord Lobby secret
// from the Among Us room endpoint and lobby code.
func ComputeLobbySecret(matchMakerIP string, matchMakerPort int, serverIP string, serverPort int, lobbyCode string) string {
	code := strings.ToUpper(strings.TrimSpace(lobbyCode))
	if code == "" {
		return ""
	}
	host := strings.TrimRight(strings.ToLower(strings.TrimSpace(matchMakerIP)), "/")
	port := matchMakerPort
	if host == "" {
		host = strings.TrimRight(strings.ToLower(strings.TrimSpace(serverIP)), "/")
		port = serverPort
	}
	endpoint := host
	if port > 0 {
		endpoint = fmt.Sprintf("%s:%d", host, port)
	}
	payload := lobbySecretPrefix + endpoint + "@" + code
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}
