package main

import (
	"crypto/sha256"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateBootstrapPAT(t *testing.T) {
	plain, prefix, hash, err := generateBootstrapPAT()
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(plain, adminPATPrefix))
	assert.Len(t, prefix, 12)
	assert.True(t, strings.HasPrefix(plain, prefix))

	want := sha256.Sum256([]byte(plain))
	assert.Equal(t, want[:], hash)

	plain2, _, _, err := generateBootstrapPAT()
	require.NoError(t, err)
	assert.NotEqual(t, plain, plain2)
}

func TestGenerateBucketSeed(t *testing.T) {
	s1, err := generateBucketSeed()
	require.NoError(t, err)
	s2, err := generateBucketSeed()
	require.NoError(t, err)
	assert.Len(t, s1, 32)
	assert.NotEqual(t, s1, s2)
}
