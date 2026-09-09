package http_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

// testDBURL is the integration-test database. Tests are skipped rather than
// failed when it is absent so `go test ./...` still works on a bare checkout.
var testDBURL = os.Getenv("AGENTOS_TEST_DATABASE_URL")

func requireDB(t *testing.T) {
	t.Helper()
	if testDBURL == "" {
		t.Skip("AGENTOS_TEST_DATABASE_URL not set; skipping integration test")
	}
}

// newTestDB creates an isolated database per test, migrates it and drops it on
// cleanup. Isolation by database (not by transaction) is what lets the tests
// exercise the service layer's own transactions.
func newTestDB(t *testing.T) *pg.DB {
	t.Helper()
	requireDB(t)

	ctx := context.Background()
	admin, err := pgxpool.New(ctx, testDBURL)
	if err != nil {
		t.Fatalf("connect admin pool: %v", err)
	}
	defer admin.Close()

	name := fmt.Sprintf("agentos_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+quoteIdent(name)); err != nil {
		t.Fatalf("create test database: %v", err)
	}

	url := replaceDBName(testDBURL, name)
	db, err := pg.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	if err := migrate(ctx, db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	t.Cleanup(func() {
		db.Close()
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		admin2, err := pgxpool.New(cleanupCtx, testDBURL)
		if err != nil {
			return
		}
		defer admin2.Close()
		_, _ = admin2.Exec(cleanupCtx,
			`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1`, name)
		_, _ = admin2.Exec(cleanupCtx, `DROP DATABASE IF EXISTS `+quoteIdent(name))
	})
	return db
}

func migrate(ctx context.Context, db *pg.DB) error {
	dir := migrationsDir()
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no migrations found in %s", dir)
	}
	for _, f := range files {
		sql, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if _, err := db.Raw().Exec(ctx, string(sql)); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
	}
	return nil
}

func migrationsDir() string {
	if d := os.Getenv("AGENTOS_MIGRATIONS_DIR"); d != "" {
		return d
	}
	return filepath.Join("..", "..", "..", "..", "..", "migrations")
}

func quoteIdent(s string) string { return `"` + s + `"` }

func replaceDBName(url, name string) string {
	// Test URLs are of the form postgres://user:pass@host:port/dbname?opts
	i := len(url)
	if q := indexByte(url, '?'); q >= 0 {
		i = q
	}
	base, query := url[:i], url[i:]
	slash := lastIndexByte(base, '/')
	return base[:slash+1] + name + query
}

func indexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}

func lastIndexByte(s string, b byte) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == b {
			return i
		}
	}
	return -1
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}
