// Package repo holds PostgreSQL-backed persistence. Every query is
// parameterized, and every tenant-scoped query carries its scope in the WHERE
// clause rather than relying on a caller-side check.
package repo

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

type UserRepo struct{ db pg.Pool }

func NewUserRepo(db pg.Pool) *UserRepo { return &UserRepo{db: db} }

// WithTx returns a repository bound to a transaction.
func (r *UserRepo) WithTx(tx pg.Pool) *UserRepo { return &UserRepo{db: tx} }

const userColumns = `id, email, password_hash, display_name, is_active, last_login_at, created_at, updated_at`

func (r *UserRepo) Create(ctx context.Context, u *domain.User) error {
	err := r.db.QueryRow(ctx, `
		INSERT INTO users (email, password_hash, display_name)
		VALUES ($1, $2, $3)
		RETURNING id, created_at, updated_at`,
		u.Email, u.PasswordHash, u.DisplayName,
	).Scan(&u.ID, &u.CreatedAt, &u.UpdatedAt)
	if pg.IsUniqueViolation(err, "") {
		return domain.Conflict("email_taken", "An account with that email already exists.").Wrap(err)
	}
	if err != nil {
		return fmt.Errorf("repo: create user: %w", err)
	}
	u.IsActive = true
	return nil
}

func (r *UserRepo) ByEmail(ctx context.Context, email string) (*domain.User, error) {
	return r.scanOne(ctx, `SELECT `+userColumns+` FROM users WHERE email = $1`, email)
}

func (r *UserRepo) ByID(ctx context.Context, id uuid.UUID) (*domain.User, error) {
	return r.scanOne(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, id)
}

func (r *UserRepo) TouchLogin(ctx context.Context, id uuid.UUID, at time.Time) error {
	if _, err := r.db.Exec(ctx,
		`UPDATE users SET last_login_at = $2, updated_at = now() WHERE id = $1`, id, at); err != nil {
		return fmt.Errorf("repo: touch login: %w", err)
	}
	return nil
}

func (r *UserRepo) scanOne(ctx context.Context, q string, args ...any) (*domain.User, error) {
	var u domain.User
	err := r.db.QueryRow(ctx, q, args...).Scan(
		&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName,
		&u.IsActive, &u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt,
	)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("user_not_found", "User not found.").Wrap(err)
	}
	if err != nil {
		return nil, fmt.Errorf("repo: load user: %w", err)
	}
	return &u, nil
}
