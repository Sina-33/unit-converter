package repo

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

type MissionRepo struct{ db pg.Pool }

func NewMissionRepo(db pg.Pool) *MissionRepo          { return &MissionRepo{db: db} }
func (r *MissionRepo) WithTx(tx pg.Pool) *MissionRepo { return &MissionRepo{db: tx} }

const missionColumns = `id, organization_id, workspace_id, created_by, title, objective,
	status, COALESCE(status_detail, ''), thread_id, policy, idempotency_key,
	cancel_requested_at, started_at, finished_at, created_at, updated_at`

func (r *MissionRepo) Create(ctx context.Context, m *domain.Mission) error {
	policy, err := json.Marshal(m.Policy)
	if err != nil {
		return fmt.Errorf("repo: marshal mission policy: %w", err)
	}
	err = r.db.QueryRow(ctx, `
		INSERT INTO missions
			(organization_id, workspace_id, created_by, title, objective, thread_id,
			 policy, idempotency_key, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'queued')
		RETURNING id, created_at, updated_at`,
		m.OrganizationID, m.WorkspaceID, m.CreatedBy, m.Title, m.Objective,
		m.ThreadID, policy, m.IdempotencyKey,
	).Scan(&m.ID, &m.CreatedAt, &m.UpdatedAt)
	if pg.IsUniqueViolation(err, "uq_mission_idem") {
		return domain.Conflict("duplicate_mission", "This mission has already been submitted.").Wrap(err)
	}
	if err != nil {
		return fmt.Errorf("repo: create mission: %w", err)
	}
	m.Status = domain.MissionQueued
	return nil
}

// ByIdempotencyKey lets a retried submission return the original mission
// instead of creating a second one.
func (r *MissionRepo) ByIdempotencyKey(ctx context.Context, workspaceID uuid.UUID, key string) (*domain.Mission, error) {
	return r.scanOne(ctx,
		`SELECT `+missionColumns+` FROM missions WHERE workspace_id = $1 AND idempotency_key = $2`,
		workspaceID, key)
}

// ByID is workspace-scoped: a mission id from another tenant resolves to
// not-found rather than leaking its existence.
func (r *MissionRepo) ByID(ctx context.Context, workspaceID, missionID uuid.UUID) (*domain.Mission, error) {
	return r.scanOne(ctx,
		`SELECT `+missionColumns+` FROM missions WHERE id = $1 AND workspace_id = $2`,
		missionID, workspaceID)
}

type MissionPage struct {
	Missions   []domain.Mission
	NextCursor *time.Time
}

// List uses keyset pagination on created_at: an OFFSET scan degrades once a
// workspace has run thousands of missions.
func (r *MissionRepo) List(ctx context.Context, workspaceID uuid.UUID, before *time.Time, limit int) (*MissionPage, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := r.db.Query(ctx, `
		SELECT `+missionColumns+`
		FROM missions
		WHERE workspace_id = $1 AND ($2::timestamptz IS NULL OR created_at < $2)
		ORDER BY created_at DESC
		LIMIT $3`, workspaceID, before, limit)
	if err != nil {
		return nil, fmt.Errorf("repo: list missions: %w", err)
	}
	defer rows.Close()

	page := &MissionPage{Missions: make([]domain.Mission, 0, limit)}
	for rows.Next() {
		m, err := scanMission(rows)
		if err != nil {
			return nil, err
		}
		page.Missions = append(page.Missions, *m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repo: scan missions: %w", err)
	}
	if len(page.Missions) == limit {
		cursor := page.Missions[len(page.Missions)-1].CreatedAt
		page.NextCursor = &cursor
	}
	return page, nil
}

// UpdateStatus moves a mission between states. The guard in the WHERE clause is
// what stops a late event from resurrecting a cancelled mission or marking a
// finished one as running.
func (r *MissionRepo) UpdateStatus(ctx context.Context, missionID uuid.UUID, status domain.MissionStatus, detail string) error {
	// $2 is cast explicitly: it is compared as text and assigned as the
	// mission_status enum in the same statement, which Postgres cannot type
	// on its own.
	tag, err := r.db.Exec(ctx, `
		UPDATE missions
		SET status = $2::mission_status,
		    status_detail = NULLIF($3, ''),
		    started_at = CASE WHEN started_at IS NULL AND $2::text IN ('planning','running')
		                      THEN now() ELSE started_at END,
		    finished_at = CASE WHEN $2::text IN ('completed','failed','cancelled')
		                       THEN now() ELSE finished_at END,
		    updated_at = now()
		WHERE id = $1
		  AND status NOT IN ('completed', 'failed', 'cancelled')`,
		missionID, string(status), detail)
	if err != nil {
		return fmt.Errorf("repo: update mission status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.Conflict("mission_finished", "This mission has already finished.")
	}
	return nil
}

// RequestCancel marks the intent to cancel. The runtime observes it and the
// mission reaches 'cancelled' when execution actually stops, so a mission is
// never reported cancelled while still running.
func (r *MissionRepo) RequestCancel(ctx context.Context, workspaceID, missionID uuid.UUID) (*domain.Mission, error) {
	m, err := r.ByID(ctx, workspaceID, missionID)
	if err != nil {
		return nil, err
	}
	if m.Status.IsTerminal() {
		return nil, domain.Conflict("mission_finished",
			"This mission has already finished and cannot be cancelled.")
	}
	if _, err := r.db.Exec(ctx,
		`UPDATE missions SET cancel_requested_at = COALESCE(cancel_requested_at, now()),
		 updated_at = now() WHERE id = $1`, missionID); err != nil {
		return nil, fmt.Errorf("repo: request cancel: %w", err)
	}
	return m, nil
}

func (r *MissionRepo) scanOne(ctx context.Context, q string, args ...any) (*domain.Mission, error) {
	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("repo: load mission: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("repo: load mission: %w", err)
		}
		return nil, domain.NotFound("mission_not_found", "Mission not found.")
	}
	return scanMission(rows)
}

type scannable interface {
	Scan(dest ...any) error
}

func scanMission(row scannable) (*domain.Mission, error) {
	var m domain.Mission
	var status string
	var policy []byte
	if err := row.Scan(
		&m.ID, &m.OrganizationID, &m.WorkspaceID, &m.CreatedBy, &m.Title, &m.Objective,
		&status, &m.StatusDetail, &m.ThreadID, &policy, &m.IdempotencyKey,
		&m.CancelRequested, &m.StartedAt, &m.FinishedAt, &m.CreatedAt, &m.UpdatedAt,
	); err != nil {
		return nil, fmt.Errorf("repo: scan mission: %w", err)
	}
	m.Status = domain.MissionStatus(status)
	if len(policy) > 0 {
		if err := json.Unmarshal(policy, &m.Policy); err != nil {
			return nil, fmt.Errorf("repo: decode mission policy: %w", err)
		}
	}
	return &m, nil
}
