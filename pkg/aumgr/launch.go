package aumgr

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

const (
	EpicCatalogId  = "729a86a5146640a2ace9e8c595414c56"
	EpicNamespace  = "33956bcb55d4452d8c47e16b94e294bd"
	EpicArtifactId = "963137e4c29d4c79a81323b8fab03a40"
)

type DirectJoinInfo struct {
	LobbyCode      string
	ServerIP       string
	ServerPort     uint16
	MatchMakerIp   string
	MatchMakerPort uint16
}

// ResolveMatchMakerPort returns the effective matchmaker port with precedence:
// explicit port > embedded URL/host:port > scheme default (https=443, http=80).
// Malformed embedded ports return 0.
func ResolveMatchMakerPort(rawIP string, port uint16) uint16 {
	if port > 0 {
		return port
	}
	s := strings.TrimSpace(rawIP)
	if s == "" {
		return 0
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Scheme != "" {
			if pStr := u.Port(); pStr != "" {
				if p, err := strconv.ParseUint(pStr, 10, 16); err == nil && p > 0 {
					return uint16(p)
				}
				return 0
			}
			if strings.EqualFold(u.Scheme, "https") {
				return 443
			}
			if strings.EqualFold(u.Scheme, "http") {
				return 80
			}
		}
		return 0
	}
	if _, pStr, err := net.SplitHostPort(s); err == nil {
		if p, err := strconv.ParseUint(pStr, 10, 16); err == nil && p > 0 {
			return uint16(p)
		}
	}
	return 0
}
