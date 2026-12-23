package httputil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHashIP(t *testing.T) {
	assert.Empty(t, HashIP("", "salt"))
	assert.Empty(t, HashIP("   ", "salt"))

	h1 := HashIP("203.0.113.10", "salt-a")
	h2 := HashIP(" 203.0.113.10 ", "salt-a")
	h3 := HashIP("203.0.113.10", "salt-b")
	h4 := HashIP("203.0.113.11", "salt-a")

	assert.Len(t, h1, 64)
	assert.Equal(t, h1, h2)
	assert.NotEqual(t, h1, h3)
	assert.NotEqual(t, h1, h4)
}
