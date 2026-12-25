package config

import (
	"bytes"
	"encoding/base64"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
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

func TestResolveDatabaseURL(t *testing.T) {
	t.Run("empty when nothing set", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "")
		t.Setenv("POSTGRES_HOST", "")
		t.Setenv("POSTGRES_PORT", "")
		t.Setenv("POSTGRES_DB", "")
		t.Setenv("POSTGRES_USER", "")
		t.Setenv("POSTGRES_PASSWORD", "")
		t.Setenv("POSTGRES_SSLMODE", "")

		assert.Empty(t, ResolveDatabaseURL())
	})

	t.Run("explicit DATABASE_URL overrides POSTGRES_*", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://override:secret@custom:5433/other?sslmode=require")
		t.Setenv("POSTGRES_HOST", "postgres")
		t.Setenv("POSTGRES_PASSWORD", "abc%zz")

		assert.Equal(t, "postgres://override:secret@custom:5433/other?sslmode=require", ResolveDatabaseURL())
	})

	t.Run("encodes special characters in POSTGRES_PASSWORD", func(t *testing.T) {
		for _, pw := range []string{"abc%zz", "p@ss:w/rd#1?x", " lead & trail "} {
			t.Setenv("DATABASE_URL", "")
			t.Setenv("POSTGRES_HOST", "postgres")
			t.Setenv("POSTGRES_PORT", "5432")
			t.Setenv("POSTGRES_DB", "au_mod_installer")
			t.Setenv("POSTGRES_USER", "my:user")
			t.Setenv("POSTGRES_PASSWORD", pw)
			t.Setenv("POSTGRES_SSLMODE", "disable")

			dsn := ResolveDatabaseURL()
			parsed, err := pgconn.ParseConfig(dsn)
			require.NoError(t, err, "password=%q dsn=%q", pw, dsn)
			assert.Equal(t, "postgres", parsed.Host)
			assert.Equal(t, uint16(5432), parsed.Port)
			assert.Equal(t, "au_mod_installer", parsed.Database)
			assert.Equal(t, "my:user", parsed.User)
			assert.Equal(t, pw, parsed.Password)
		}
	})
}

func TestLoad_JWTConfigAndDerivedIPHashSalt(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	b64Key := base64.StdEncoding.EncodeToString(key)

	t.Setenv("AUTO_MIGRATE", "")
	t.Setenv("VERSION_INFO_TTL", "")
	t.Setenv("JWT_SIGNING_KEY", b64Key)
	t.Setenv("JWT_ACCESS_TTL", "15m")
	t.Setenv("REFRESH_TOKEN_TTL", "720h")
	t.Setenv("IP_HASH_SALT", "")

	cfg, _, err := Load(Overrides{})
	require.NoError(t, err)
	assert.Equal(t, key, cfg.JWTSigningKey)
	assert.Equal(t, 15*time.Minute, cfg.JWTAccessTTL)
	assert.Equal(t, 720*time.Hour, cfg.RefreshTokenTTL)
	assert.Len(t, cfg.IPHashSalt, 64)

	// Raw (unpadded) base64 is also accepted.
	t.Setenv("JWT_SIGNING_KEY", base64.RawStdEncoding.EncodeToString(key))
	cfg, _, err = Load(Overrides{})
	require.NoError(t, err)
	assert.Equal(t, key, cfg.JWTSigningKey)

	// Explicit IP_HASH_SALT overrides derived salt.
	t.Setenv("IP_HASH_SALT", "explicit-salt")
	cfg, _, err = Load(Overrides{})
	require.NoError(t, err)
	assert.Equal(t, "explicit-salt", cfg.IPHashSalt)

	// Invalid base64 fails.
	t.Setenv("JWT_SIGNING_KEY", "not!valid!base64")
	_, _, err = Load(Overrides{})
	assert.Error(t, err)

	// Short key (< 32 bytes) fails.
	t.Setenv("JWT_SIGNING_KEY", base64.StdEncoding.EncodeToString([]byte("too-short")))
	_, _, err = Load(Overrides{})
	assert.Error(t, err)

	// Out-of-range TTLs fail.
	t.Setenv("JWT_SIGNING_KEY", b64Key)
	t.Setenv("JWT_ACCESS_TTL", "30s")
	_, _, err = Load(Overrides{})
	assert.Error(t, err)

	t.Setenv("JWT_ACCESS_TTL", "3h")
	_, _, err = Load(Overrides{})
	assert.Error(t, err)

	t.Setenv("JWT_ACCESS_TTL", "20m")
	t.Setenv("REFRESH_TOKEN_TTL", "30m")
	_, _, err = Load(Overrides{})
	assert.Error(t, err)
}

func TestLoad_AdminAndModVerificationConfig(t *testing.T) {
	t.Setenv("AUTO_MIGRATE", "")
	t.Setenv("VERSION_INFO_TTL", "")
	t.Setenv("JWT_SIGNING_KEY", "")
	t.Setenv("JWT_ACCESS_TTL", "")
	t.Setenv("REFRESH_TOKEN_TTL", "")
	t.Setenv("ADMIN_ADDR", ":8181")
	t.Setenv("ALLOWED_MOD_HOSTS", " CDN.Example.com , ,mirrors.example.org ")
	t.Setenv("MAX_MOD_FILE_BYTES", "1048576")

	cfg, _, err := Load(Overrides{AdminAddr: ":9999"})
	require.NoError(t, err)
	assert.Equal(t, ":8181", cfg.AdminAddr)
	assert.Equal(t, []string{"cdn.example.com", "mirrors.example.org"}, cfg.AllowedModHosts)
	assert.Equal(t, int64(1048576), cfg.MaxModFileBytes)

	// Default max mod file bytes when unset.
	t.Setenv("MAX_MOD_FILE_BYTES", "")
	cfg, _, err = Load(Overrides{})
	require.NoError(t, err)
	assert.Equal(t, DefaultMaxModFileBytes, cfg.MaxModFileBytes)

	// Invalid / out-of-range MAX_MOD_FILE_BYTES fails.
	for _, bad := range []string{"0", "-10", "abc", "3000000000"} {
		t.Setenv("MAX_MOD_FILE_BYTES", bad)
		_, _, err = Load(Overrides{})
		assert.Error(t, err, "expected error for MAX_MOD_FILE_BYTES=%q", bad)
	}
}

func TestLoad_Phase2OptionalConfig(t *testing.T) {
	t.Setenv("AUTO_MIGRATE", "")
	t.Setenv("VERSION_INFO_TTL", "")
	t.Setenv("JWT_SIGNING_KEY", "")
	t.Setenv("JWT_ACCESS_TTL", "")
	t.Setenv("REFRESH_TOKEN_TTL", "")
	t.Setenv("MAX_MOD_FILE_BYTES", "")
	t.Setenv("DISCORD_APP_ID", "")
	t.Setenv("DISCORD_BOT_TOKEN", "")
	t.Setenv("DISCORD_CLIENT_SECRET", "")
	t.Setenv("DISCORD_REDIRECT_URI", "")
	t.Setenv("GITHUB_OIDC_ISSUER", "")
	t.Setenv("GITHUB_OIDC_AUDIENCE", "")

	// Unset optional Phase 2 variables succeed with defaults and no warnings.
	cfg, warnings, err := Load(Overrides{})
	require.NoError(t, err)
	assert.Empty(t, warnings)
	assert.Zero(t, cfg.DiscordAppID)
	assert.Empty(t, cfg.DiscordBotToken)
	assert.Empty(t, cfg.DiscordClientSecret)
	assert.Empty(t, cfg.DiscordRedirectURI)
	assert.Equal(t, DefaultGitHubOIDCIssuer, cfg.GitHubOIDCIssuer)
	assert.Empty(t, cfg.GitHubOIDCAudience)

	// Valid Phase 2 variables are parsed and trimmed.
	t.Setenv("DISCORD_APP_ID", " 123456789012345678 ")
	t.Setenv("DISCORD_BOT_TOKEN", " bot-token-example ")
	t.Setenv("DISCORD_CLIENT_SECRET", " client-secret-example ")
	t.Setenv("DISCORD_REDIRECT_URI", " http://127.0.0.1/callback ")
	t.Setenv("GITHUB_OIDC_ISSUER", " https://issuer.example.com ")
	t.Setenv("GITHUB_OIDC_AUDIENCE", " https://api.example.com ")

	cfg, warnings, err = Load(Overrides{})
	require.NoError(t, err)
	assert.Empty(t, warnings)
	assert.Equal(t, uint64(123456789012345678), cfg.DiscordAppID)
	assert.Equal(t, "bot-token-example", cfg.DiscordBotToken)
	assert.Equal(t, "client-secret-example", cfg.DiscordClientSecret)
	assert.Equal(t, "http://127.0.0.1/callback", cfg.DiscordRedirectURI)
	assert.Equal(t, "https://issuer.example.com", cfg.GitHubOIDCIssuer)
	assert.Equal(t, "https://api.example.com", cfg.GitHubOIDCAudience)

	// Invalid DISCORD_APP_ID fails.
	for _, bad := range []string{"0", "-1", "not-a-number"} {
		t.Setenv("DISCORD_APP_ID", bad)
		_, _, err = Load(Overrides{})
		assert.Error(t, err, "expected error for DISCORD_APP_ID=%q", bad)
	}
	t.Setenv("DISCORD_APP_ID", "12345")

	// Invalid DISCORD_REDIRECT_URI fails.
	for _, bad := range []string{"relative/path", "https://", "custom:", "http://127.0.0.1/callback#frag"} {
		t.Setenv("DISCORD_REDIRECT_URI", bad)
		_, _, err = Load(Overrides{})
		assert.Error(t, err, "expected error for DISCORD_REDIRECT_URI=%q", bad)
	}
	t.Setenv("DISCORD_REDIRECT_URI", "http://127.0.0.1/callback")

	// Trailing slash in GITHUB_OIDC_ISSUER is normalized.
	t.Setenv("GITHUB_OIDC_ISSUER", "https://issuer.example.com/")
	cfg, _, err = Load(Overrides{})
	require.NoError(t, err)
	assert.Equal(t, "https://issuer.example.com", cfg.GitHubOIDCIssuer)

	// Invalid GITHUB_OIDC_ISSUER fails.
	for _, bad := range []string{
		"ftp://example.com",
		"https://",
		"not-a-url",
		"https://issuer.example.com/?x=1",
		"https://issuer.example.com/#frag",
		"https://u:p@issuer.example.com",
		"https://issuer.example.com?",
	} {
		t.Setenv("GITHUB_OIDC_ISSUER", bad)
		_, _, err = Load(Overrides{})
		assert.Error(t, err, "expected error for GITHUB_OIDC_ISSUER=%q", bad)
	}
}
