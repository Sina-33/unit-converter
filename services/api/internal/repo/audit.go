package repo

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

type AuditRepo struct{ db pg.Pool }

func NewAuditRepo(db pg.Pool) *AuditRepo { return &AuditRepo{db: db} }

type AuditRecord struct {
	ID           uuid.UUID      `json:"id"`
	ActorUserID  *uuid.UUID     `json:"actor_user_id,omitempty"`
	ActorEmail   *string        `json:"actor_email,omitempty"`
	Action       string         `json:"action"`
	ResourceType string         `json:"resource_type"`
	ResourceID   *string        `json:"resource_id,omitempty"`
	Metadata     map[string]any `json:"metadata"`
	CreatedAt    time.Time      `json:"created_at"`
}

// ListForOrganization returns audit entries newest first, using keyset
// pagination: an OFFSET scan degrades badly once the trail is large.
func (r *AuditRepo) ListForOrganization(ctx context.Context, orgID uuid.UUID, before *time.Time, limit int) ([]AuditRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.db.Query(ctx, `
		SELECT a.id, a.actor_user_id, u.email, a.action, a.resource_type,
		       a.resource_id, a.metadata, a.created_at
		FROM audit_logs a
		LEFT JOIN users u ON u.id = a.actor_user_id
		WHERE a.organization_id = $1
		  AND ($2::timestamptz IS NULL OR a.created_at < $2)
		ORDER BY a.created_at DESC
		LIMIT $3`, orgID, before, limit)
	if err != nil {
		return nil, fmt.Errorf("repo: list audit logs: %w", err)
	}
	defer rows.Close()

	out := make([]AuditRecord, 0, limit)
	for rows.Next() {
		var rec AuditRecord
		var meta []byte
		if err := rows.Scan(&rec.ID, &rec.ActorUserID, &rec.ActorEmail, &rec.Action,
			&rec.ResourceType, &rec.ResourceID, &meta, &rec.CreatedAt); err != nil {
			return nil, fmt.Errorf("repo: scan audit log: %w", err)
		}
		if len(meta) > 0 {
			_ = json.Unmarshal(meta, &rec.Metadata)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
