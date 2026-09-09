package repo

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

type EventRepo struct{ db pg.Pool }

func NewEventRepo(db pg.Pool) *EventRepo { return &EventRepo{db: db} }

type Event struct {
	ID         uuid.UUID  `json:"id"`
	MissionID  uuid.UUID  `json:"mission_id"`
	Seq        int64      `json:"seq"`
	Type       string     `json:"type"`
	AgentRunID *uuid.UUID `json:"agent_run_id,omitempty"`
	Payload    []byte     `json:"-"`
	CreatedAt  time.Time  `json:"created_at"`
}

// Since returns events after a sequence number, workspace-scoped. This is what
// backs SSE resume: a client reconnecting with Last-Event-ID replays exactly
// what it missed from the durable log, with no dependence on Redis retention.
func (r *EventRepo) Since(ctx context.Context, workspaceID, missionID uuid.UUID, afterSeq int64, limit int) ([]Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, mission_id, seq, type, agent_run_id, payload, created_at
		FROM agent_events
		WHERE mission_id = $1 AND workspace_id = $2 AND seq > $3
		ORDER BY seq
		LIMIT $4`, missionID, workspaceID, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("repo: list events: %w", err)
	}
	defer rows.Close()

	out := make([]Event, 0, limit)
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.MissionID, &e.Seq, &e.Type,
			&e.AgentRunID, &e.Payload, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("repo: scan event: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// LatestSeq is the highest sequence recorded for a mission, used to decide
// whether a stream has anything left to deliver.
func (r *EventRepo) LatestSeq(ctx context.Context, missionID uuid.UUID) (int64, error) {
	var seq int64
	err := r.db.QueryRow(ctx,
		`SELECT COALESCE(MAX(seq), 0) FROM agent_events WHERE mission_id = $1`,
		missionID).Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("repo: latest event seq: %w", err)
	}
	return seq, nil
}

type ApprovalRecord struct {
	ID          uuid.UUID  `json:"id"`
	MissionID   uuid.UUID  `json:"mission_id"`
	InterruptID string     `json:"interrupt_id"`
	Kind        string     `json:"kind"`
	Prompt      string     `json:"prompt"`
	Payload     []byte     `json:"-"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	DecidedAt   *time.Time `json:"decided_at,omitempty"`
}

// UpsertPending records an approval request. The runtime may re-emit the same
// interrupt after a restart, so this is idempotent on (mission, interrupt).
func (r *EventRepo) UpsertPending(ctx context.Context, a *ApprovalRecord) error {
	err := r.db.QueryRow(ctx, `
		INSERT INTO approvals (mission_id, interrupt_id, kind, prompt, payload, status)
		VALUES ($1, $2, $3, $4, $5, 'pending')
		ON CONFLICT (mission_id, interrupt_id) DO UPDATE
			SET prompt = EXCLUDED.prompt, payload = EXCLUDED.payload
		RETURNING id, created_at`,
		a.MissionID, a.InterruptID, a.Kind, a.Prompt, a.Payload,
	).Scan(&a.ID, &a.CreatedAt)
	if err != nil {
		return fmt.Errorf("repo: upsert approval: %w", err)
	}
	return nil
}

func (r *EventRepo) PendingApproval(ctx context.Context, missionID uuid.UUID) (*ApprovalRecord, error) {
	var a ApprovalRecord
	err := r.db.QueryRow(ctx, `
		SELECT id, mission_id, interrupt_id, kind, prompt, payload, status, created_at, decided_at
		FROM approvals
		WHERE mission_id = $1 AND status = 'pending'
		ORDER BY created_at DESC
		LIMIT 1`, missionID,
	).Scan(&a.ID, &a.MissionID, &a.InterruptID, &a.Kind, &a.Prompt,
		&a.Payload, &a.Status, &a.CreatedAt, &a.DecidedAt)
	if pg.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("repo: pending approval: %w", err)
	}
	return &a, nil
}

// Decide records an approval decision. The status guard makes it single-use:
// two operators clicking approve cannot resume the mission twice.
func (r *EventRepo) Decide(ctx context.Context, approvalID, userID uuid.UUID, status, note string) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE approvals
		SET status = $2, decided_by = $3, decision_note = NULLIF($4, ''), decided_at = now()
		WHERE id = $1 AND status = 'pending'`, approvalID, status, userID, note)
	if err != nil {
		return fmt.Errorf("repo: decide approval: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil // Already decided; caller treats this as a no-op.
	}
	return nil
}
