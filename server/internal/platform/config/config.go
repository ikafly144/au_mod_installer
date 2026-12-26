package config

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultAddr             = ":8080"
	DefaultPathPrefix       = "/api"
	DefaultAPISchemas       = "v1,v2,v3"
	DefaultVersionInfoTT    = time.Duration(0)
	DefaultJWTAccessTTL     = 20 * time.Minute
	DefaultRefreshTokenTTL  = 90 * 24 * time.Hour
	DefaultMaxModFileBytes  = int64(256 << 20)
	DefaultGitHubOIDCIssuer = "https://token.actions.githubusercontent.com"
	maxAllowedModFileBytes  = int64(2 << 30)
	minJWTSigningKeyBytes   = 32
	ipHashSaltDomain        = "modofus:ip-hash-salt:v1"
)

// Config holds runtime configuration for the Mod of Us server.
type Config struct {
	Addr                string
	AdminAddr           string
	MetricsAddr         string
	PathPrefix          string
	APISchemas          string
	DatabaseURL         string
	ValkeyURL           string
	AutoMigrate         bool
	GitHubToken         string
	VersionInfoTTL      time.Duration
	TrustedProxies      []string
	IPHashSalt          string
	JWTSigningKey       []byte
	JWTAccessTTL        time.Duration
	RefreshTokenTTL     time.Duration
	AllowedModHosts     []string
	MaxModFileBytes     int64
	DiscordAppID        uint64
	DiscordBotToken     string
	DiscordClientSecret string
	DiscordRedirectURI  string
	GitHubOIDCIssuer    string
	GitHubOIDCAudience  string
}

// ResolveDatabaseURL returns the PostgreSQL connection string.
// An explicit DATABASE_URL takes precedence; otherwise, when any POSTGRES_*
// variable is set, a URI-encoded DSN is built via url.UserPassword so special
// characters in POSTGRES_PASSWORD cannot break URL parsing.
func ResolveDatabaseURL() string {
	if explicit := strings.TrimSpace(os.Getenv("DATABASE_URL")); explicit != "" {
		return explicit
	}

	host := strings.TrimSpace(os.Getenv("POSTGRES_HOST"))
	port := strings.TrimSpace(os.Getenv("POSTGRES_PORT"))
	dbName := strings.TrimSpace(os.Getenv("POSTGRES_DB"))
	user := strings.TrimSpace(os.Getenv("POSTGRES_USER"))
	rawPassword := os.Getenv("POSTGRES_PASSWORD")
	sslMode := strings.TrimSpace(os.Getenv("POSTGRES_SSLMODE"))

	if host == "" && port == "" && dbName == "" && user == "" && rawPassword == "" && sslMode == "" {
		return ""
	}

	if host == "" {
		host = "localhost"
	}
	if port == "" {
		port = "5432"
	}
	if dbName == "" {
		dbName = "au_mod_installer"
	}
	if user == "" {
		user = "postgres"
	}
	if sslMode == "" {
		sslMode = "disable"
	}

	userInfo := url.User(user)
	if rawPassword != "" {
		userInfo = url.UserPassword(user, rawPassword)
	}
	q := url.Values{}
	q.Set("sslmode", sslMode)

	u := url.URL{
		Scheme:   "postgres",
		User:     userInfo,
		Host:     net.JoinHostPort(host, port),
		Path:     "/" + dbName,
		RawQuery: q.Encode(),
	}
	return u.String()
}

// Overrides allows CLI flags to override defaults before environment variables are applied.
type Overrides struct {
	Addr        string
	AdminAddr   string
	MetricsAddr string
	PathPrefix  string
	APISchemas  string
	AutoMigrate bool
}

// Load reads configuration from defaults, CLI overrides, and environment variables.
// Environment variables take precedence over defaults/flags to preserve existing server behavior.
func Load(ov Overrides) (Config, []string, error) {
	var warnings []string

	cfg := Config{
		Addr:             DefaultAddr,
		PathPrefix:       DefaultPathPrefix,
		APISchemas:       DefaultAPISchemas,
		AutoMigrate:      ov.AutoMigrate,
		JWTAccessTTL:     DefaultJWTAccessTTL,
		RefreshTokenTTL:  DefaultRefreshTokenTTL,
		MaxModFileBytes:  DefaultMaxModFileBytes,
		GitHubOIDCIssuer: DefaultGitHubOIDCIssuer,
	}

	if strings.TrimSpace(ov.Addr) != "" {
		cfg.Addr = strings.TrimSpace(ov.Addr)
	}
	if strings.TrimSpace(ov.AdminAddr) != "" {
		cfg.AdminAddr = strings.TrimSpace(ov.AdminAddr)
	}
	if strings.TrimSpace(ov.MetricsAddr) != "" {
		cfg.MetricsAddr = strings.TrimSpace(ov.MetricsAddr)
	}
	if strings.TrimSpace(ov.PathPrefix) != "" {
		cfg.PathPrefix = strings.TrimSpace(ov.PathPrefix)
	}
	if strings.TrimSpace(ov.APISchemas) != "" {
		cfg.APISchemas = strings.TrimSpace(ov.APISchemas)
	}

	if v := strings.TrimSpace(os.Getenv("ADDR")); v != "" {
		cfg.Addr = v
	}
	if v := strings.TrimSpace(os.Getenv("ADMIN_ADDR")); v != "" {
		cfg.AdminAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("METRICS_ADDR")); v != "" {
		cfg.MetricsAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("PATH_PREFIX")); v != "" {
		cfg.PathPrefix = v
	}
	if v := strings.TrimSpace(os.Getenv("API_SCHEMAS")); v != "" {
		cfg.APISchemas = v
	}
	cfg.DatabaseURL = ResolveDatabaseURL()
	cfg.ValkeyURL = strings.TrimSpace(os.Getenv("VALKEY_URL"))
	cfg.GitHubToken = os.Getenv("GITHUB_TOKEN")
	cfg.IPHashSalt = os.Getenv("IP_HASH_SALT")

	if rawKey := strings.TrimSpace(os.Getenv("JWT_SIGNING_KEY")); rawKey != "" {
		decoded, err := base64.StdEncoding.DecodeString(rawKey)
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(rawKey)
			if err != nil {
				return Config{}, warnings, fmt.Errorf("invalid JWT_SIGNING_KEY: must be valid base64")
			}
		}
		if len(decoded) < minJWTSigningKeyBytes {
			return Config{}, warnings, fmt.Errorf("invalid JWT_SIGNING_KEY: decoded key must be at least %d bytes", minJWTSigningKeyBytes)
		}
		cfg.JWTSigningKey = decoded
	}

	if rawAccessTTL := strings.TrimSpace(os.Getenv("JWT_ACCESS_TTL")); rawAccessTTL != "" {
		parsed, err := time.ParseDuration(rawAccessTTL)
		if err != nil {
			return Config{}, warnings, fmt.Errorf("invalid JWT_ACCESS_TTL %q: %w", rawAccessTTL, err)
		}
		if parsed < time.Minute || parsed > 2*time.Hour {
			return Config{}, warnings, fmt.Errorf("invalid JWT_ACCESS_TTL %q: must be between 1m and 2h", rawAccessTTL)
		}
		cfg.JWTAccessTTL = parsed
	}

	if rawRefreshTTL := strings.TrimSpace(os.Getenv("REFRESH_TOKEN_TTL")); rawRefreshTTL != "" {
		parsed, err := time.ParseDuration(rawRefreshTTL)
		if err != nil {
			return Config{}, warnings, fmt.Errorf("invalid REFRESH_TOKEN_TTL %q: %w", rawRefreshTTL, err)
		}
		if parsed < time.Hour {
			return Config{}, warnings, fmt.Errorf("invalid REFRESH_TOKEN_TTL %q: must be at least 1h", rawRefreshTTL)
		}
		cfg.RefreshTokenTTL = parsed
	}

	if cfg.IPHashSalt == "" && len(cfg.JWTSigningKey) >= minJWTSigningKeyBytes {
		mac := hmac.New(sha256.New, cfg.JWTSigningKey)
		_, _ = mac.Write([]byte(ipHashSaltDomain))
		cfg.IPHashSalt = hex.EncodeToString(mac.Sum(nil))
	}

	if rawAuto := strings.TrimSpace(os.Getenv("AUTO_MIGRATE")); rawAuto != "" {
		parsed, err := strconv.ParseBool(rawAuto)
		if err != nil {
			return Config{}, warnings, fmt.Errorf("invalid AUTO_MIGRATE value %q: %w", rawAuto, err)
		}
		cfg.AutoMigrate = parsed
	}

	if rawTTL := strings.TrimSpace(os.Getenv("VERSION_INFO_TTL")); rawTTL != "" {
		parsed, err := time.ParseDuration(rawTTL)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("invalid VERSION_INFO_TTL %q; using default: %v", rawTTL, err))
		} else {
			cfg.VersionInfoTTL = parsed
		}
	}

	if rawProxies := os.Getenv("TRUSTED_PROXIES"); rawProxies != "" {
		for p := range strings.SplitSeq(rawProxies, ",") {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				cfg.TrustedProxies = append(cfg.TrustedProxies, trimmed)
			}
		}
	}

	if rawHosts := os.Getenv("ALLOWED_MOD_HOSTS"); rawHosts != "" {
		for h := range strings.SplitSeq(rawHosts, ",") {
			if trimmed := strings.ToLower(strings.TrimSpace(h)); trimmed != "" {
				cfg.AllowedModHosts = append(cfg.AllowedModHosts, trimmed)
			}
		}
	}

	if rawMaxBytes := strings.TrimSpace(os.Getenv("MAX_MOD_FILE_BYTES")); rawMaxBytes != "" {
		parsed, err := strconv.ParseInt(rawMaxBytes, 10, 64)
		if err != nil {
			return Config{}, warnings, fmt.Errorf("invalid MAX_MOD_FILE_BYTES value %q: %w", rawMaxBytes, err)
		}
		if parsed < 1 || parsed > maxAllowedModFileBytes {
			return Config{}, warnings, fmt.Errorf("invalid MAX_MOD_FILE_BYTES value %d: must be between 1 and %d", parsed, maxAllowedModFileBytes)
		}
		cfg.MaxModFileBytes = parsed
	}

	if rawDiscordAppID := strings.TrimSpace(os.Getenv("DISCORD_APP_ID")); rawDiscordAppID != "" {
		parsed, err := strconv.ParseUint(rawDiscordAppID, 10, 64)
		if err != nil || parsed == 0 {
			return Config{}, warnings, fmt.Errorf("invalid DISCORD_APP_ID %q: must be a positive unsigned integer", rawDiscordAppID)
		}
		cfg.DiscordAppID = parsed
	}
	cfg.DiscordBotToken = strings.TrimSpace(os.Getenv("DISCORD_BOT_TOKEN"))
	cfg.DiscordClientSecret = strings.TrimSpace(os.Getenv("DISCORD_CLIENT_SECRET"))
	if rawRedirect := strings.TrimSpace(os.Getenv("DISCORD_REDIRECT_URI")); rawRedirect != "" {
		parsed, err := url.Parse(rawRedirect)
		if err != nil || parsed.Scheme == "" {
			return Config{}, warnings, fmt.Errorf("invalid DISCORD_REDIRECT_URI %q: must be a valid URI with scheme", rawRedirect)
		}
		if (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host == "" {
			return Config{}, warnings, fmt.Errorf("invalid DISCORD_REDIRECT_URI %q: http(s) URI must include host", rawRedirect)
		}
		if parsed.Host == "" && parsed.Path == "" && parsed.Opaque == "" {
			return Config{}, warnings, fmt.Errorf("invalid DISCORD_REDIRECT_URI %q: URI must include host or path", rawRedirect)
		}
		if strings.Contains(rawRedirect, "#") {
			return Config{}, warnings, fmt.Errorf("invalid DISCORD_REDIRECT_URI %q: URI must not include fragment", rawRedirect)
		}
		cfg.DiscordRedirectURI = rawRedirect
	}
	if rawIssuer := strings.TrimSpace(os.Getenv("GITHUB_OIDC_ISSUER")); rawIssuer != "" {
		parsed, err := url.Parse(rawIssuer)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
			parsed.User != nil || strings.ContainsAny(rawIssuer, "?#") {
			return Config{}, warnings, fmt.Errorf("invalid GITHUB_OIDC_ISSUER %q: must be a valid http(s) URL without userinfo, query, or fragment", rawIssuer)
		}
		cfg.GitHubOIDCIssuer = strings.TrimRight(rawIssuer, "/")
	}
	cfg.GitHubOIDCAudience = strings.TrimSpace(os.Getenv("GITHUB_OIDC_AUDIENCE"))

	return cfg, warnings, nil
}
