package pg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Migration is one forward migration file.
type Migration struct {
	Version  string
	Name     string
	SQL      string
	Checksum string
}

// advisoryLockKey namespaces the migration lock. Any constant works as long as
// every instance uses the same one; this is "agentos" hashed to a stable int64.
const advisoryLockKey int64 = 4_071_002_311

// LoadMigrations reads *.up.sql from dir, ordered by filename. The numeric
// prefix is the version, so ordering is lexical and therefore deterministic
// across filesystems.
func LoadMigrations(dir string) ([]Migration, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("migrate: read %s: %w", dir, err)
	}

	var out []Migration
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("migrate: read %s: %w", name, err)
		}
		sum := sha256.Sum256(body)
		version, label, _ := strings.Cut(strings.TrimSuffix(name, ".up.sql"), "_")
		out = append(out, Migration{
			Version:  version,
			Name:     label,
			SQL:      string(body),
			Checksum: hex.EncodeToString(sum[:]),
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("migrate: no .up.sql files in %s", dir)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// Migrate applies every pending migration.
//
// Three properties matter for an automated deployment. A session-level
// advisory lock serialises concurrent starters, so scaling the API to three
// replicas does not run the same migration three times. Each migration runs in
// its own transaction, so a failure leaves the database at a known version
// rather than half-applied. And a checksum mismatch on an already-applied
// migration is a hard error: an edited migration means the deployed schema is
// not the one in source control, and silently continuing hides that forever.
func Migrate(ctx context.Context, connString string, migrations []Migration, log *slog.Logger) error {
	conn, err := pgx.Connect(ctx, connString)
	if err != nil {
		return fmt.Errorf("migrate: connect: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, advisoryLockKey); err != nil {
		return fmt.Errorf("migrate: acquire lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, advisoryLockKey)
	}()

	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version     TEXT PRIMARY KEY,
			name        TEXT NOT NULL,
			checksum    TEXT NOT NULL,
			applied_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
			duration_ms INTEGER NOT NULL DEFAULT 0
		)`); err != nil {
		return fmt.Errorf("migrate: create ledger: %w", err)
	}

	applied := map[string]string{}
	rows, err := conn.Query(ctx, `SELECT version, checksum FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("migrate: read ledger: %w", err)
	}
	for rows.Next() {
		var version, checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			rows.Close()
			return fmt.Errorf("migrate: scan ledger: %w", err)
		}
		applied[version] = checksum
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("migrate: read ledger: %w", err)
	}

	pending := 0
	for _, m := range migrations {
		if existing, ok := applied[m.Version]; ok {
			if existing != m.Checksum {
				return fmt.Errorf(
					"migrate: %s_%s was modified after it was applied "+
						"(recorded %s, file %s); create a new migration instead",
					m.Version, m.Name, existing[:12], m.Checksum[:12])
			}
			continue
		}

		start := time.Now()
		tx, err := conn.Begin(ctx)
		if err != nil {
			return fmt.Errorf("migrate: begin %s: %w", m.Version, err)
		}
		if _, err := tx.Exec(ctx, m.SQL); err != nil {
			rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = tx.Rollback(rbCtx)
			cancel()
			return fmt.Errorf("migrate: apply %s_%s: %w", m.Version, m.Name, err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO schema_migrations (version, name, checksum, duration_ms)
			VALUES ($1, $2, $3, $4)`,
			m.Version, m.Name, m.Checksum, time.Since(start).Milliseconds()); err != nil {
			rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = tx.Rollback(rbCtx)
			cancel()
			return fmt.Errorf("migrate: record %s: %w", m.Version, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("migrate: commit %s: %w", m.Version, err)
		}
		pending++
		if log != nil {
			log.Info("migration applied",
				"version", m.Version, "name", m.Name, "duration_ms", time.Since(start).Milliseconds())
		}
	}

	if log != nil {
		log.Info("migrations up to date", "applied", pending, "total", len(migrations))
	}
	return nil
}
