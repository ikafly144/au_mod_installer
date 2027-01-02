package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/discordapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/flags"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/friends"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/config"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/db"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/migrations"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/ratelimit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/roomlegacy"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/rooms"
	gormrepo "github.com/ikafly144/au_mod_installer/v2/server/repository/gorm"
)

func main() {
	zl := log.Logger
	handler := zerolog.NewSlogHandler(zl)
	slog.SetDefault(slog.New(handler))

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if err := realMain(ctx, os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		slog.ErrorContext(ctx, err.Error())
		os.Exit(1)
	}
}

func realMain(ctx context.Context, args []string) error {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "migrate":
			return runMigrateCommand(ctx, args[1:])
		case "bootstrap-admin":
			return runBootstrapAdminCommand(ctx, args[1:])
		default:
			return fmt.Errorf("unknown subcommand %q (supported: migrate, bootstrap-admin)", args[0])
		}
	}
	return runServer(ctx, args)
}

func runMigrateCommand(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	action := "up"
	if fs.NArg() > 0 {
		action = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	}

	pg, err := db.Open(ctx, config.ResolveDatabaseURL())
	if err != nil {
		return err
	}
	defer pg.Close()

	switch action {
	case "up":
		results, err := migrations.Up(ctx, pg.SQL)
		if err != nil {
			return fmt.Errorf("migrate up failed: %w", err)
		}
		slog.InfoContext(ctx, "Database migrations applied", "count", len(results))
		return nil
	case "down":
		res, err := migrations.Down(ctx, pg.SQL)
		if err != nil {
			return fmt.Errorf("migrate down failed: %w", err)
		}
		if res != nil {
			slog.InfoContext(ctx, "Rolled back database migration", "version", res.Source.Version)
		}
		return nil
	case "status":
		statuses, err := migrations.Status(ctx, pg.SQL)
		if err != nil {
			return fmt.Errorf("migrate status failed: %w", err)
		}
		for _, st := range statuses {
			fmt.Printf("%05d\t%-8s\t%s\n", st.Source.Version, st.State, st.Source.Path)
		}
		return nil
	default:
		return fmt.Errorf("unknown migrate action %q (supported: up, down, status)", action)
	}
}

func runBootstrapAdminCommand(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("bootstrap-admin", flag.ContinueOnError)
	keyName := fs.String("name", "bootstrap-admin", "Human-readable name for the admin API key")
	outputPath := fs.String("output", "", "Optional path to write credentials exclusively (mode 0600); defaults to stdout")
	reissue := fs.Bool("reissue", false, "Issue a new admin:* API key for an existing active admin account")
	revokeExisting := fs.Bool("revoke-existing", false, "With --reissue, revoke existing active API keys of that admin")
	accountID := fs.String("account-id", "", "With --reissue, target active admin account ID when multiple exist")
	if err := fs.Parse(args); err != nil {
		return err
	}

	opts := BootstrapAdminOptions{
		KeyName:        *keyName,
		Reissue:        *reissue,
		RevokeExisting: *revokeExisting,
		AccountID:      *accountID,
	}
	if err := validateBootstrapOptions(opts); err != nil {
		return err
	}

	pg, err := db.Open(ctx, config.ResolveDatabaseURL())
	if err != nil {
		return err
	}
	defer pg.Close()

	outPath := strings.TrimSpace(*outputPath)
	var (
		wroteFile   bool
		wroteStdout bool
	)
	_, err = bootstrapAdmin(ctx, pg.SQL, opts, func(res *BootstrapAdminResult) error {
		content := formatBootstrapOutput(res)
		if outPath != "" {
			if err := writeBootstrapFile(outPath, content); err != nil {
				return err
			}
			wroteFile = true
			return nil
		}
		if _, err := os.Stdout.WriteString(content); err != nil {
			return err
		}
		wroteStdout = true
		return nil
	})
	if err != nil {
		if errors.Is(err, errBootstrapCommitUncertain) {
			if wroteFile {
				_, _ = os.Stderr.WriteString("WARNING: database commit outcome is uncertain; keeping output file " + outPath + " because the issued key may already be active. Verify in the database or run bootstrap-admin --reissue --revoke-existing.\n")
			}
			if wroteStdout {
				_, _ = os.Stderr.WriteString("WARNING: database commit outcome is uncertain; the printed token may already be active. Verify in the database or run bootstrap-admin --reissue --revoke-existing.\n")
			}
		} else {
			if wroteFile {
				_ = os.Remove(outPath)
			}
			if wroteStdout {
				_, _ = os.Stderr.WriteString("WARNING: database transaction failed after writing credentials; the printed token is NOT valid.\n")
			}
		}
		return err
	}

	if outPath != "" {
		if _, err := os.Stdout.WriteString("Admin credentials written to " + outPath + "\n"); err != nil {
			return fmt.Errorf("write confirmation: %w", err)
		}
	}
	return nil
}

func runServer(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	addrFlag := fs.String("addr", config.DefaultAddr, "Address to listen on")
	adminAddrFlag := fs.String("admin-addr", "", "Optional internal address for the Admin Plane API (e.g. :8181); disabled when empty")
	metricsAddrFlag := fs.String("metrics-addr", "", "Optional internal address for /internal/ready and /internal/health (e.g. :9090)")
	pathPrefixFlag := fs.String("path-prefix", config.DefaultPathPrefix, "Path prefix for API endpoints")
	apiSchemasFlag := fs.String("api-schemas", DefaultAPISchemasSpec, "Comma-separated API schema mounts (e.g. v1,v2,v3 or v1:deprecated,v2,v3,staging:latest)")
	autoMigrateFlag := fs.Bool("auto-migrate", false, "Run embedded SQL migrations on startup")
	basePathFlag := fs.String("base-path", "", "Deprecated: ignored; use -api-schemas / API_SCHEMAS instead")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *basePathFlag != "" || os.Getenv("BASE_PATH") != "" {
		slog.WarnContext(ctx, "BASE_PATH / -base-path is deprecated and ignored; configure API_SCHEMAS / -api-schemas instead")
	}

	cfg, warnings, err := config.Load(config.Overrides{
		Addr:        *addrFlag,
		AdminAddr:   *adminAddrFlag,
		MetricsAddr: *metricsAddrFlag,
		PathPrefix:  *pathPrefixFlag,
		APISchemas:  *apiSchemasFlag,
		AutoMigrate: *autoMigrateFlag,
	})
	if err != nil {
		return fmt.Errorf("invalid server configuration: %w", err)
	}
	for _, w := range warnings {
		slog.WarnContext(ctx, w)
	}

	mounts, err := ParseAPISchemas(cfg.APISchemas)
	if err != nil {
		return fmt.Errorf("invalid API schema configuration: %w", err)
	}
	if len(cfg.JWTSigningKey) < 32 {
		return fmt.Errorf("JWT_SIGNING_KEY is required (base64-encoded >= 32 bytes; generate with: openssl rand -base64 32)")
	}

	pg, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("failed to connect to database: %w", err)
	}
	defer pg.Close()

	if cfg.AutoMigrate {
		results, err := migrations.Up(ctx, pg.SQL)
		if err != nil {
			return fmt.Errorf("auto-migrate failed: %w", err)
		}
		slog.InfoContext(ctx, "Applied startup database migrations", "count", len(results))
	}

	var vkStore valkey.Store
	if cfg.ValkeyURL != "" {
		vkClient, err := valkey.Open(ctx, cfg.ValkeyURL)
		if err != nil {
			return fmt.Errorf("failed to connect to valkey: %w", err)
		}
		vkStore = vkClient
		slog.InfoContext(ctx, "Connected to Valkey")
	} else {
		vkStore = valkey.NewMemoryStore()
		slog.WarnContext(ctx, "VALKEY_URL not set; using in-memory fallback store (not suitable for production)")
	}
	defer vkStore.Close()

	catalogSvc := catalog.NewService(gormrepo.NewGormRepository(pg.Gorm))
	roomsSvc := roomlegacy.NewService()
	defer roomsSvc.Close()

	limiter := ratelimit.New(vkStore)
	tokenMgr, err := auth.NewTokenManager(cfg.JWTSigningKey, cfg.JWTAccessTTL)
	if err != nil {
		return fmt.Errorf("failed to initialize token manager: %w", err)
	}
	var discordClient discordapi.Client
	if cfg.DiscordAppID > 0 && (cfg.DiscordBotToken != "" || cfg.DiscordClientSecret != "") {
		discordClient = discordapi.NewHTTPClient(discordapi.Config{
			AppID:        cfg.DiscordAppID,
			BotToken:     cfg.DiscordBotToken,
			ClientSecret: cfg.DiscordClientSecret,
		})
		slog.InfoContext(ctx, "Configured Discord API v10 client", "app_id", cfg.DiscordAppID)
	}

	authStore := auth.NewSQLStore(pg.SQL)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:              authStore,
		Tokens:             tokenMgr,
		Limiter:            limiter,
		Valkey:             vkStore,
		IPHashSalt:         cfg.IPHashSalt,
		RefreshTTL:         cfg.RefreshTokenTTL,
		Discord:            discordClient,
		DiscordAppID:       cfg.DiscordAppID,
		DiscordRedirectURI: cfg.DiscordRedirectURI,
	})
	if err != nil {
		return fmt.Errorf("failed to initialize auth service: %w", err)
	}
	flagsSvc := flags.NewService(flags.NewSQLStore(pg.SQL), vkStore)
	flagsSvc.SetDiscordIdentityLookup(authSvc)
	auditStore := audit.NewSQLStore(pg.SQL)
	voicePolicy := flags.NewRoomVoicePolicy(authSvc, flagsSvc)
	roomsSvc.SetVoicePolicy(voicePolicy)

	roomsV3Svc, err := rooms.NewService(rooms.ServiceOptions{
		Valkey:      vkStore,
		Limiter:     limiter,
		Discord:     discordClient,
		Identity:    authSvc,
		VoicePolicy: voicePolicy,
	})
	if err != nil {
		return fmt.Errorf("failed to initialize v3 rooms service: %w", err)
	}
	roomsV3Svc.StartReaper()
	defer roomsV3Svc.Close()

	friendsSvc, err := friends.NewService(friends.ServiceOptions{
		Store:           friends.NewSQLStore(pg.SQL),
		Valkey:          vkStore,
		Limiter:         limiter,
		DiscordIdentity: authStore,
		Rooms:           roomInviteAdapter{rooms: roomsV3Svc},
	})
	if err != nil {
		return fmt.Errorf("failed to initialize friends service: %w", err)
	}
	roomsV3Svc.SetCoPlayerRecorder(friendsSvc.RecordCoPlayers)

	versionSvc := catalog.NewVersionInfoService(catalog.VersionInfoOptions{
		HTTPClient: &http.Client{Timeout: 10 * time.Second},
		Token:      cfg.GitHubToken,
		TTL:        cfg.VersionInfoTTL,
	})

	if len(cfg.TrustedProxies) > 0 {
		slog.InfoContext(ctx, "Configured trusted proxies", "trusted_proxies", cfg.TrustedProxies)
	} else {
		slog.InfoContext(ctx, "TRUSTED_PROXIES not set; forwarded IP headers will be ignored")
	}

	fileVerifier := catalog.NewExternalFileVerifier(cfg.AllowedModHosts, cfg.MaxModFileBytes)
	var oidcVerifier auth.OIDCVerifier
	if cfg.GitHubOIDCAudience != "" {
		oidcVerifier = auth.NewGitHubOIDCVerifier(auth.GitHubOIDCConfig{
			Issuer:   cfg.GitHubOIDCIssuer,
			Audience: cfg.GitHubOIDCAudience,
		})
		slog.InfoContext(ctx, "Configured GitHub Actions OIDC verifier", "issuer", cfg.GitHubOIDCIssuer, "audience", cfg.GitHubOIDCAudience)
	}

	handler, err := newRouter(RouterDeps{
		Catalog:     catalogSvc,
		Verifier:    fileVerifier,
		OIDC:        oidcVerifier,
		Limiter:     limiter,
		IPHashSalt:  cfg.IPHashSalt,
		Rooms:       roomsSvc,
		RoomsV3:     roomsV3Svc,
		Friends:     friendsSvc,
		VersionInfo: versionSvc,
		Auth:        authSvc,
		Flags:       flagsSvc,
	}, RouterConfig{
		PathPrefix:     cfg.PathPrefix,
		Mounts:         mounts,
		TrustedProxies: cfg.TrustedProxies,
	})
	if err != nil {
		return fmt.Errorf("failed to initialize router: %w", err)
	}
	slog.InfoContext(ctx, "Configured API schema mounts", "path_prefix", cfg.PathPrefix, "api_schemas", cfg.APISchemas)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 2)
	var adminSrv *http.Server
	if cfg.AdminAddr != "" {
		adminHandler := newAdminRouter(AdminRouterDeps{
			Auth:       authSvc,
			Catalog:    catalogSvc,
			Verifier:   fileVerifier,
			Flags:      flagsSvc,
			Audit:      auditStore,
			IPHashSalt: cfg.IPHashSalt,
		}, AdminRouterConfig{
			PathPrefix:     cfg.PathPrefix,
			TrustedProxies: cfg.TrustedProxies,
		})
		adminSrv = &http.Server{
			Addr:              cfg.AdminAddr,
			Handler:           adminHandler,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		go func() {
			if err := adminSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("admin server listen failed (%s): %w", cfg.AdminAddr, err)
			}
		}()
		slog.InfoContext(ctx, "Admin Plane server started", "addr", cfg.AdminAddr)
	}

	var internalSrv *http.Server
	if cfg.MetricsAddr != "" {
		internalHandler := newInternalRouter(func(c *gin.Context) error {
			checkCtx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
			defer cancel()
			if err := pg.Ping(checkCtx); err != nil {
				return fmt.Errorf("postgres: %w", err)
			}
			if err := vkStore.Ping(checkCtx); err != nil {
				return fmt.Errorf("valkey: %w", err)
			}
			return nil
		})
		internalSrv = &http.Server{
			Addr:              cfg.MetricsAddr,
			Handler:           internalHandler,
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		go func() {
			if err := internalSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.ErrorContext(ctx, "internal server listen failed", "addr", cfg.MetricsAddr, "err", err)
			}
		}()
		slog.InfoContext(ctx, "Internal readiness server started", "addr", cfg.MetricsAddr)
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("server listen failed: %w", err)
		}
	}()

	slog.InfoContext(ctx, "Server started", "addr", cfg.Addr)

	select {
	case <-ctx.Done():
	case listenErr := <-errCh:
		return listenErr
	}

	slog.InfoContext(ctx, "Server shutting down")
	roomsV3Svc.Close()
	roomsSvc.Close()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.ErrorContext(ctx, "Server forced to shutdown", "err", err)
	}
	if adminSrv != nil {
		if err := adminSrv.Shutdown(shutdownCtx); err != nil {
			slog.ErrorContext(ctx, "Admin server forced to shutdown", "err", err)
		}
	}
	if internalSrv != nil {
		if err := internalSrv.Shutdown(shutdownCtx); err != nil {
			slog.ErrorContext(ctx, "Internal server forced to shutdown", "err", err)
		}
	}

	slog.InfoContext(ctx, "Server exiting")
	return nil
}

type roomInviteAdapter struct {
	rooms *rooms.Service
}

func (a roomInviteAdapter) GetRoomInviteInfo(ctx context.Context, roomID string) (*friends.RoomInviteInfo, error) {
	summary, err := a.rooms.GetRoomInviteSummary(ctx, roomID)
	if err != nil {
		if errors.Is(err, rooms.ErrRoomNotFound) || errors.Is(err, rooms.ErrRoomClosed) {
			return nil, friends.ErrRoomNotFound
		}
		return nil, err
	}
	return &friends.RoomInviteInfo{
		RoomID:         summary.RoomID,
		HostAccountID:  summary.HostAccountID,
		Visibility:     summary.Visibility,
		ShareAvailable: summary.ShareAvailable,
		VoiceEnabled:   summary.VoiceEnabled,
		MemberIDs:      summary.MemberIDs,
	}, nil
}

func (a roomInviteAdapter) IssueInviteJoinToken(ctx context.Context, roomID, issuedBy, targetAccountID string, ttl time.Duration) (string, error) {
	token, err := a.rooms.IssueInviteJoinToken(ctx, roomID, issuedBy, targetAccountID, ttl)
	if err != nil {
		switch {
		case errors.Is(err, rooms.ErrRoomNotFound), errors.Is(err, rooms.ErrRoomClosed):
			return "", friends.ErrRoomNotFound
		case errors.Is(err, rooms.ErrShareNotFound), errors.Is(err, rooms.ErrShareExpired):
			return "", friends.ErrRoomNotJoinable
		default:
			return "", err
		}
	}
	return token, nil
}
