package repo

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

type SessionRepo struct{ db pg.Pool }

func NewSessionRepo(db pg.Pool) *SessionRepo          { return &SessionRepo{db: db} }
func (r *SessionRepo) WithTx(tx pg.Pool) *SessionRepo { return &SessionRepo{db: tx} }

type StoredRefreshToken struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	FamilyID  uuid.UUID
	ExpiresAt time.Time
	RevokedAt *time.Time
}

func (r *SessionRepo) StoreRefresh(ctx context.Context, userID uuid.UUID, hash []byte, family uuid.UUID, expires time.Time, userAgent string) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO refresh_tokens (user_id, token_hash, expires_at, family_id, user_agent)
		VALUES ($1, $2, $3, $4, $5)`,
		userID, hash, expires, family, truncate(userAgent, 256))
	if err != nil {
		return fmt.Errorf("repo: store refresh token: %w", err)
	}
	return nil
}

func (r *SessionRepo) FindRefresh(ctx context.Context, hash []byte) (*StoredRefreshToken, error) {
	var t StoredRefreshToken
	err := r.db.QueryRow(ctx, `
		SELECT id, user_id, family_id, expires_at, revoked_at
		FROM refresh_tokens WHERE token_hash = $1`, hash,
	).Scan(&t.ID, &t.UserID, &t.FamilyID, &t.ExpiresAt, &t.RevokedAt)
	if pg.IsNoRows(err) {
		return nil, domain.Unauthorized("invalid_refresh_token", "Your session has expired. Please sign in again.").Wrap(err)
	}
	if err != nil {
		return nil, fmt.Errorf("repo: find refresh token: %w", err)
	}
	return &t, nil
}

func (r *SessionRepo) RevokeToken(ctx context.Context, id uuid.UUID) error {
	if _, err := r.db.Exec(ctx,
		`UPDATE refresh_tokens SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, id); err != nil {
		return fmt.Errorf("repo: revoke token: %w", err)
	}
	return nil
}

// RevokeFamily invalidates an entire rotation chain. Called when a token that
// was already rotated is presented again, which means the token leaked.
func (r *SessionRepo) RevokeFamily(ctx context.Context, family uuid.UUID) error {
	if _, err := r.db.Exec(ctx,
		`UPDATE refresh_tokens SET revoked_at = now() WHERE family_id = $1 AND revoked_at IS NULL`, family); err != nil {
		return fmt.Errorf("repo: revoke family: %w", err)
	}
	return nil
}

func (r *SessionRepo) RevokeAllForUser(ctx context.Context, userID uuid.UUID) error {
	if _, err := r.db.Exec(ctx,
		`UPDATE refresh_tokens SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
		return fmt.Errorf("repo: revoke user sessions: %w", err)
	}
	return nil
}

// DeleteExpired prunes tokens that can no longer be redeemed. Expired tokens
// are kept for a grace period so replay of a leaked token is still detectable.
func (r *SessionRepo) DeleteExpired(ctx context.Context, grace time.Duration) (int64, error) {
	tag, err := r.db.Exec(ctx,
		`DELETE FROM refresh_tokens WHERE expires_at < now() - $1::interval`, grace.String())
	if err != nil {
		return 0, fmt.Errorf("repo: prune refresh tokens: %w", err)
	}
	return tag.RowsAffected(), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
