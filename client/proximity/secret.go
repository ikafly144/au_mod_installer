package proximity

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"strings"
)

const lobbySecretPrefix = "mod-of-us:prox-vc:v1:"

// NormalizeEndpoint canonicalizes a matchmaker or game server endpoint by stripping
// URL schemes and paths, separating embedded ports, inferring default ports for
// http/https, lowercasing hosts, and bracketing IPv6 addresses.
func NormalizeEndpoint(rawHost string, port int) string {
	s := strings.TrimSpace(rawHost)
	if s == "" {
		return ""
	}

	defaultPort := 0
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "https://"):
		defaultPort = 443
		s = s[len("https://"):]
	case strings.HasPrefix(lower, "http://"):
		defaultPort = 80
		s = s[len("http://"):]
	}

	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	if s == "" {
		return ""
	}

	host := s
	embeddedPort := 0
	if h, pStr, err := net.SplitHostPort(s); err == nil {
		host = h
		if p, err := strconv.Atoi(pStr); err == nil && p > 0 {
			embeddedPort = p
		}
	} else if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	}

	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return ""
	}

	finalPort := port
	if finalPort <= 0 {
		finalPort = embeddedPort
	}
	if finalPort <= 0 {
		finalPort = defaultPort
	}

	formattedHost := host
	if strings.Contains(host, ":") {
		formattedHost = "[" + host + "]"
	}
	if finalPort > 0 {
		return fmt.Sprintf("%s:%d", formattedHost, finalPort)
	}
	return formattedHost
}

// FormatLobbySecretKey returns the canonical "<endpoint>@<CODE>" string used as input
// to the Discord Lobby secret hash.
func FormatLobbySecretKey(matchMakerIP string, matchMakerPort int, serverIP string, serverPort int, lobbyCode string) string {
	code := strings.ToUpper(strings.TrimSpace(lobbyCode))
	if code == "" {
		return ""
	}
	endpoint := NormalizeEndpoint(matchMakerIP, matchMakerPort)
	if endpoint == "" {
		endpoint = NormalizeEndpoint(serverIP, serverPort)
	}
	return endpoint + "@" + code
}

// ComputeLobbySecret generates a deterministic, collision-resistant Discord Lobby secret
// from the Among Us room endpoint and lobby code.
func ComputeLobbySecret(matchMakerIP string, matchMakerPort int, serverIP string, serverPort int, lobbyCode string) string {
	key := FormatLobbySecretKey(matchMakerIP, matchMakerPort, serverIP, serverPort, lobbyCode)
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(lobbySecretPrefix + key))
	return hex.EncodeToString(sum[:])
}
