package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	gormrepo "github.com/ikafly144/au_mod_installer/v2/server/repository/gorm"
	"github.com/ikafly144/au_mod_installer/v2/server/service"
)

func main() {
	zl := log.Logger
	handler := zerolog.NewSlogHandler(zl)
	slog.SetDefault(slog.New(handler))

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	if err := realMain(ctx); err != nil {
		slog.ErrorContext(ctx, err.Error())
	}
}

func realMain(ctx context.Context) error {
	var addr = flag.String("addr", ":8080", "Address to listen on")
	var pathPrefix = flag.String("path-prefix", "/api", "Path prefix for API endpoints")
	var apiSchemas = flag.String("api-schemas", DefaultAPISchemasSpec, "Comma-separated API schema mounts (e.g. v1,v2 or v1:deprecated,v2,staging:latest)")
	var basePath = flag.String("base-path", "", "Deprecated: ignored; use -api-schemas / API_SCHEMAS instead")
	flag.Parse()

	// read from environment variables
	if envAddr := os.Getenv("ADDR"); envAddr != "" {
		*addr = envAddr
	}
	if envPathPrefix := os.Getenv("PATH_PREFIX"); envPathPrefix != "" {
		*pathPrefix = envPathPrefix
	}
	if envAPISchemas := os.Getenv("API_SCHEMAS"); envAPISchemas != "" {
		*apiSchemas = envAPISchemas
	}
	if *basePath != "" || os.Getenv("BASE_PATH") != "" {
		slog.WarnContext(ctx, "BASE_PATH / -base-path is deprecated and ignored; configure API_SCHEMAS / -api-schemas instead")
	}

	mounts, err := ParseAPISchemas(*apiSchemas)
	if err != nil {
		return fmt.Errorf("invalid API schema configuration: %w", err)
	}

	db, err := gorm.Open(postgres.Open(os.Getenv("DATABASE_URL")))
	if err != nil {
		return fmt.Errorf("failed to connect to database: %w", err)
	}
	modSrv := service.NewModService(gormrepo.NewGormRepository(db))
	versionInfoTTL := time.Duration(0)
	if rawTTL := os.Getenv("VERSION_INFO_TTL"); rawTTL != "" {
		parsedTTL, err := time.ParseDuration(rawTTL)
		if err != nil {
			slog.WarnContext(ctx, "Invalid VERSION_INFO_TTL; using default", "value", rawTTL, "error", err)
		} else {
			versionInfoTTL = parsedTTL
		}
	}
	versionSvc := service.NewVersionInfoService(service.VersionInfoOptions{
		HTTPClient: &http.Client{Timeout: 10 * time.Second},
		Token:      os.Getenv("GITHUB_TOKEN"),
		TTL:        versionInfoTTL,
	})

	var trustedProxies []string
	if rawProxies := os.Getenv("TRUSTED_PROXIES"); rawProxies != "" {
		for _, p := range strings.Split(rawProxies, ",") {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				trustedProxies = append(trustedProxies, trimmed)
			}
		}
	}
	if len(trustedProxies) > 0 {
		slog.InfoContext(ctx, "Configured trusted proxies", "trusted_proxies", trustedProxies)
	} else {
		slog.InfoContext(ctx, "TRUSTED_PROXIES not set; forwarded IP headers will be ignored")
	}

	handler, err := newRouter(modSrv, versionSvc, RouterConfig{
		PathPrefix:     *pathPrefix,
		Mounts:         mounts,
		TrustedProxies: trustedProxies,
	})
	if err != nil {
		return fmt.Errorf("failed to initialize router: %w", err)
	}
	slog.InfoContext(ctx, "Configured API schema mounts", "path_prefix", *pathPrefix, "api_schemas", *apiSchemas)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.ErrorContext(ctx, "listen: %s\n", "err", err)
		}
	}()

	slog.InfoContext(ctx, "Server started")

	<-ctx.Done()

	slog.InfoContext(ctx, "Server shutting down")
	modSrv.Close()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.ErrorContext(ctx, "Server forced to shutdown: %s\n", "err", err)
	}

	slog.InfoContext(ctx, "Server exiting")

	return nil
}
