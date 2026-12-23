package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoad_DefaultsAndEnvPrecedence(t *testing.T) {
	t.Setenv("ADDR", "")
	t.Setenv("METRICS_ADDR", ":9090")
	t.Setenv("PATH_PREFIX", "/custom")
	t.Setenv("API_SCHEMAS", "v1:deprecated,v2")
	t.Setenv("DATABASE_URL", "postgres://u:p@db:5432/app")
	t.Setenv("VALKEY_URL", "redis://valkey:6379/0")
	t.Setenv("AUTO_MIGRATE", "true")
	t.Setenv("VERSION_INFO_TTL", "5m")
	t.Setenv("TRUSTED_PROXIES", "127.0.0.1/32, 172.16.0.0/12")

	cfg, warnings, err := Load(Overrides{
		Addr:       ":8180",
		PathPrefix: "/ignored",
	})
	require.NoError(t, err)
	assert.Empty(t, warnings)
	assert.Equal(t, ":8180", cfg.Addr)
	assert.Equal(t, ":9090", cfg.MetricsAddr)
	assert.Equal(t, "/custom", cfg.PathPrefix)
	assert.Equal(t, "v1:deprecated,v2", cfg.APISchemas)
	assert.Equal(t, "postgres://u:p@db:5432/app", cfg.DatabaseURL)
	assert.Equal(t, "redis://valkey:6379/0", cfg.ValkeyURL)
	assert.True(t, cfg.AutoMigrate)
	assert.Equal(t, 5*time.Minute, cfg.VersionInfoTTL)
	assert.Equal(t, []string{"127.0.0.1/32", "172.16.0.0/12"}, cfg.TrustedProxies)
}

func TestLoad_InvalidAutoMigrateFails(t *testing.T) {
	t.Setenv("AUTO_MIGRATE", "not-a-bool")
	_, _, err := Load(Overrides{})
	assert.Error(t, err)
}

func TestLoad_InvalidVersionInfoTTLWarns(t *testing.T) {
	t.Setenv("AUTO_MIGRATE", "")
	t.Setenv("VERSION_INFO_TTL", "bad-duration")
	cfg, warnings, err := Load(Overrides{})
	require.NoError(t, err)
	assert.Zero(t, cfg.VersionInfoTTL)
	assert.Len(t, warnings, 1)
}
