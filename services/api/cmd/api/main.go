// Command api is the AgentOS control-plane HTTP service.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	nethttp "net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/sina-33/agentos/services/api/internal/agentclient"
	"github.com/sina-33/agentos/services/api/internal/auth"
	"github.com/sina-33/agentos/services/api/internal/config"
	"github.com/sina-33/agentos/services/api/internal/eventstream"
	"github.com/sina-33/agentos/services/api/internal/platform/logging"
	"github.com/sina-33/agentos/services/api/internal/platform/objectstore"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
	"github.com/sina-33/agentos/services/api/internal/repo"
	"github.com/sina-33/agentos/services/api/internal/service"
	httptransport "github.com/sina-33/agentos/services/api/internal/transport/http"
)

// version is set at build time with -ldflags.
var version = "dev"

func main() {
	// A self-probe subcommand, so the container image needs no shell, curl or
	// wget for its healthcheck. The runtime image is distroless; adding a
	// package manager to it purely to run a health probe would be a poor trade.
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := healthcheck(); err != nil {
			fmt.Fprintf(os.Stderr, "unhealthy: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		// The logger may not exist yet, so report startup failure on stderr.
		fmt.Fprintf(os.Stderr, "fatal: %v\n", err)
		os.Exit(1)
	}
}

// healthcheck probes this instance's own readiness endpoint.
func healthcheck() error {
	addr := os.Getenv("AGENTOS_HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}

	client := &nethttp.Client{Timeout: 4 * time.Second}
	resp, err := client.Get("http://" + addr + "/readyz")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != nethttp.StatusOK {
		return fmt.Errorf("readiness returned %d", resp.StatusCode)
	}
	return nil
}

// buildNotifier connects Redis if it is reachable, and degrades to polling
// otherwise. A cache outage must not take live mission updates down with it.
//
// The returned ping function is what the diagnostics surface reports on, so an
// operator can see that realtime fan-out is degraded rather than wondering why
// events feel slow.
func buildNotifier(ctx context.Context, cfg config.Config, log *slog.Logger) (eventstream.Notifier, func(context.Context) error) {
	opts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		log.Warn("invalid Redis URL, falling back to polling for live events", "error", err)
		return &eventstream.PollingNotifier{}, nil
	}
	client := redis.NewClient(opts)
	ping := func(c context.Context) error { return client.Ping(c).Err() }

	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		log.Warn("Redis unreachable, falling back to polling for live events", "error", err)
		_ = client.Close()
		return &eventstream.PollingNotifier{}, nil
	}
	log.Info("connected to redis for realtime events")
	return eventstream.NewRedisNotifier(client, log), ping
}

// buildStorage connects object storage and ensures the bucket exists.
//
// Bucket creation is attempted once at startup rather than on the upload path:
// a first upload should not be the thing that discovers the bucket is missing.
// It is not fatal if it fails — the deployment may have provisioned the bucket
// with credentials this service does not hold — but the failure is logged and
// will surface again, visibly, on the diagnostics page.
func buildStorage(ctx context.Context, cfg config.Config, log *slog.Logger) (objectstore.Store, error) {
	store, err := objectstore.NewS3(objectstore.Config{
		Endpoint:  cfg.Storage.Endpoint,
		Region:    cfg.Storage.Region,
		Bucket:    cfg.Storage.Bucket,
		AccessKey: cfg.Storage.AccessKey,
		SecretKey: cfg.Storage.SecretKey,
		UseSSL:    cfg.Storage.UseSSL,
	})
	if err != nil {
		return nil, err
	}
	ensureCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := store.EnsureBucket(ensureCtx, cfg.Storage.Region); err != nil {
		log.Warn("could not verify object storage bucket", "bucket", cfg.Storage.Bucket, "error", err)
	}
	return store, nil
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := logging.New(cfg.LogLevel, cfg.ServiceName, cfg.Env)
	slog.SetDefault(log)

	// Signal handling is installed before any dependency is opened so a stop
	// during startup still unwinds cleanly.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	connectCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	db, err := pg.Connect(connectCtx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	log.Info("connected to postgres")

	audit := service.NewAuditService(db, log)
	defer audit.Close()

	tokens := auth.NewTokenIssuer(cfg.JWTSecret, cfg.AccessTTL, cfg.RefreshTTL)
	authSvc := service.NewAuthService(db, tokens, audit)
	tenancySvc := service.NewTenancyService(db, audit)

	agent := agentclient.New(cfg.AgentBaseURL, cfg.AgentSharedKey, log)
	missionSvc := service.NewMissionService(db, agent, audit)

	store, err := buildStorage(ctx, cfg, log)
	if err != nil {
		return fmt.Errorf("object storage: %w", err)
	}
	log.Info("connected to object storage", "bucket", cfg.Storage.Bucket)

	documentSvc := service.NewDocumentService(db, store, agent, audit, log, cfg.MaxUploadBytes)
	insightSvc := service.NewInsightService(db, store, audit)
	integrationSvc := service.NewIntegrationService(db, agent, audit)

	// Realtime fan-out is an optimisation over the durable event log. If Redis
	// is unreachable the gateway falls back to polling PostgreSQL, so streams
	// keep working at higher latency instead of going silent.
	notifier, pingRedis := buildNotifier(ctx, cfg, log)
	streams := eventstream.NewReader(repo.NewEventRepo(db.Pool()), notifier, log)
	adminSvc := service.NewAdminService(db, store, agent, pingRedis)

	srv := httptransport.NewServer(httptransport.Dependencies{
		Config:       cfg,
		Log:          log,
		DB:           db,
		Auth:         authSvc,
		Tenancy:      tenancySvc,
		Missions:     missionSvc,
		Documents:    documentSvc,
		Insights:     insightSvc,
		Integrations: integrationSvc,
		Admin:        adminSvc,
		Streams:      streams,
	})
	httpSrv := httptransport.NewHTTPServer(cfg, srv.Handler())

	errCh := make(chan error, 1)
	go func() {
		log.Info("http server listening", "addr", cfg.HTTPAddr, "env", cfg.Env, "version", version)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, nethttp.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
		log.Info("shutdown signal received, draining connections")
	}

	// Graceful shutdown: stop accepting, let in-flight requests finish, then
	// let the deferred closers release the pool and drain the audit queue.
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancelShutdown()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	log.Info("shutdown complete")
	return nil
}
