package rest

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeEndpoint(t *testing.T) {
	assert.Equal(t, "", NormalizeEndpoint("", 0))
	assert.Equal(t, "example.com:443", NormalizeEndpoint("HTTPS://Example.COM/path?q=1", 0))
	assert.Equal(t, "example.com:80", NormalizeEndpoint("http://example.com/", 0))
	assert.Equal(t, "10.0.0.1:22023", NormalizeEndpoint("10.0.0.1:22023", 0))
	assert.Equal(t, "10.0.0.1:22025", NormalizeEndpoint("10.0.0.1:22023", 22025))
	assert.Equal(t, "[::1]:22023", NormalizeEndpoint("[::1]", 22023))
}

func TestFormatLobbyEndpointTag(t *testing.T) {
	assert.Equal(t, "", FormatLobbyEndpointTag("10.0.0.1", 22023, "", 0, "  "))
	assert.Equal(t, "match.example.com:443@ABCD", FormatLobbyEndpointTag("https://match.example.com", 0, "10.0.0.1", 22023, "abcd"))
	assert.Equal(t, "10.0.0.1:22023@ABCD", FormatLobbyEndpointTag("", 0, "10.0.0.1", 22023, "abcd"))
}
