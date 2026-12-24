package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultAddr          = ":8080"
	DefaultPathPrefix    = "/api"
	DefaultAPISchemas    = "v1,v2"
	DefaultVersionInfoTT = time.Duration(0)
)

// Config holds runtime configuration for the Mod of Us server.
type Config struct {
	Addr           string
	MetricsAddr    string
	PathPrefix     string
	APISchemas     string
	DatabaseURL    string
	ValkeyURL      string
	AutoMigrate    bool
	GitHubToken    string
	VersionInfoTTL time.Duration
	TrustedProxies []string
	IPHashSalt     string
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
		Addr:        DefaultAddr,
		PathPrefix:  DefaultPathPrefix,
		APISchemas:  DefaultAPISchemas,
		AutoMigrate: ov.AutoMigrate,
	}

	if strings.TrimSpace(ov.Addr) != "" {
		cfg.Addr = strings.TrimSpace(ov.Addr)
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

	return cfg, warnings, nil
}
