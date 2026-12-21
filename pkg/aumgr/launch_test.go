package aumgr

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResolveMatchMakerPort(t *testing.T) {
	tests := []struct {
		name  string
		rawIP string
		port  uint16
		want  uint16
	}{
		{name: "explicit port overrides URL port", rawIP: "https://host:8443", port: 9443, want: 9443},
		{name: "https embedded port preserved", rawIP: "https://host:8443", port: 0, want: 8443},
		{name: "http embedded port preserved", rawIP: "http://host:8080", port: 0, want: 8080},
		{name: "https default port", rawIP: "https://host", port: 0, want: 443},
		{name: "http default port", rawIP: "http://host", port: 0, want: 80},
		{name: "malformed URL embedded port rejected", rawIP: "https://host:abc", port: 0, want: 0},
		{name: "host with port", rawIP: "host:22023", port: 0, want: 22023},
		{name: "ipv6 bracketed with port", rawIP: "[::1]:8443", port: 0, want: 8443},
		{name: "bare host returns zero", rawIP: "host", port: 0, want: 0},
		{name: "empty returns zero", rawIP: "  ", port: 0, want: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ResolveMatchMakerPort(tc.rawIP, tc.port))
		})
	}
}
