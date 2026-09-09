// Command migrate applies the SQL migrations in AGENTOS_MIGRATIONS_DIR.
//
// It is a separate binary from the API so the deployment can run migrations as
// a one-shot job that must succeed before the API starts, rather than having
// every API replica race to migrate on boot.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sina-33/agentos/services/api/internal/platform/logging"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

func main() {
	log := logging.New(env("AGENTOS_LOG_LEVEL", "info"), "agentos-migrate", env("AGENTOS_ENV", "development"))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, log); err != nil {
		log.Error("migration failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	url := os.Getenv("AGENTOS_DATABASE_URL")
	if url == "" {
		return fmt.Errorf("AGENTOS_DATABASE_URL is required")
	}
	dir := env("AGENTOS_MIGRATIONS_DIR", "/app/migrations")

	migrations, err := pg.LoadMigrations(dir)
	if err != nil {
		return err
	}
	log.Info("loaded migrations", "count", len(migrations), "dir", dir)

	// The database may still be starting when this job runs, so a bounded
	// retry replaces a depends_on healthcheck that the operator would
	// otherwise have to get exactly right.
	deadline := time.Now().Add(waitTimeout())
	var lastErr error
	for attempt := 1; ; attempt++ {
		runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		err := pg.Migrate(runCtx, url, migrations, log)
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		if ctx.Err() != nil || time.Now().After(deadline) {
			return lastErr
		}
		log.Warn("database not ready, retrying", "attempt", attempt, "error", err)
		select {
		case <-ctx.Done():
			return lastErr
		case <-time.After(2 * time.Second):
		}
	}
}

func waitTimeout() time.Duration {
	if raw := os.Getenv("AGENTOS_MIGRATE_WAIT"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil {
			return d
		}
	}
	return 90 * time.Second
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
