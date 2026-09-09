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
	"syscall"
	"time"

	"github.com/sina-33/agentos/services/api/internal/auth"
	"github.com/sina-33/agentos/services/api/internal/config"
	"github.com/sina-33/agentos/services/api/internal/platform/logging"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
	"github.com/sina-33/agentos/services/api/internal/service"
	httptransport "github.com/sina-33/agentos/services/api/internal/transport/http"
)

func main() {
	if err := run(); err != nil {
		// The logger may not exist yet, so report startup failure on stderr.
		fmt.Fprintf(os.Stderr, "fatal: %v\n", err)
		os.Exit(1)
	}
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

	srv := httptransport.NewServer(cfg, log, db, authSvc, tenancySvc)
	httpSrv := httptransport.NewHTTPServer(cfg, srv.Handler())

	errCh := make(chan error, 1)
	go func() {
		log.Info("http server listening", "addr", cfg.HTTPAddr, "env", cfg.Env)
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
