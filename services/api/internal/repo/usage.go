package repo

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

// UsageRepo records and reports metered consumption. Usage is written by the
// control plane at the points it can observe reliably (missions, uploads) and
// by the agent runtime for model and embedding tokens.
type UsageRepo struct{ db pg.Pool }

func NewUsageRepo(db pg.Pool) *UsageRepo { return &UsageRepo{db: db} }

func (r *UsageRepo) Record(ctx context.Context, orgID uuid.UUID, workspaceID, missionID *uuid.UUID, kind, model string, quantity int64) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO usage_records (organization_id, workspace_id, mission_id, kind, model, quantity)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6)`,
		orgID, workspaceID, missionID, kind, model, quantity)
	if err != nil {
		return fmt.Errorf("repo: record usage: %w", err)
	}
	return nil
}

// UsageBucket is one day's consumption of one kind, for the usage chart.
type UsageBucket struct {
	Day      time.Time `json:"day"`
	Kind     string    `json:"kind"`
	Quantity int64     `json:"quantity"`
}

// Summary aggregates usage over a window. The window is capped server-side so
// a client cannot request an unbounded scan of the usage table.
func (r *UsageRepo) Summary(ctx context.Context, orgID uuid.UUID, days int) ([]UsageBucket, map[string]int64, error) {
	if days <= 0 || days > 365 {
		days = 30
	}
	rows, err := r.db.Query(ctx, `
		SELECT date_trunc('day', created_at) AS day, kind, sum(quantity)::bigint
		FROM usage_records
		WHERE organization_id = $1 AND created_at >= now() - make_interval(days => $2)
		GROUP BY day, kind
		ORDER BY day`, orgID, days)
	if err != nil {
		return nil, nil, fmt.Errorf("repo: usage summary: %w", err)
	}
	defer rows.Close()

	buckets := []UsageBucket{}
	totals := map[string]int64{}
	for rows.Next() {
		var b UsageBucket
		if err := rows.Scan(&b.Day, &b.Kind, &b.Quantity); err != nil {
			return nil, nil, fmt.Errorf("repo: scan usage: %w", err)
		}
		buckets = append(buckets, b)
		totals[b.Kind] += b.Quantity
	}
	return buckets, totals, rows.Err()
}

// WorkspaceCounters are the headline numbers on the dashboard. One query, so
// the dashboard costs a single round trip rather than six.
type WorkspaceCounters struct {
	MissionsTotal     int64 `json:"missions_total"`
	MissionsActive    int64 `json:"missions_active"`
	MissionsCompleted int64 `json:"missions_completed"`
	MissionsFailed    int64 `json:"missions_failed"`
	PendingApprovals  int64 `json:"pending_approvals"`
	Documents         int64 `json:"documents"`
	IndexedChunks     int64 `json:"indexed_chunks"`
	Reports           int64 `json:"reports"`
	Artifacts         int64 `json:"artifacts"`
	EvidenceRecords   int64 `json:"evidence_records"`
	RetrievalRounds   int64 `json:"retrieval_rounds"`
	ToolCalls         int64 `json:"tool_calls"`
}

func (r *UsageRepo) Counters(ctx context.Context, workspaceID uuid.UUID) (*WorkspaceCounters, error) {
	var c WorkspaceCounters
	err := r.db.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM missions WHERE workspace_id = $1),
			(SELECT count(*) FROM missions WHERE workspace_id = $1
			   AND status IN ('queued','planning','running','awaiting_approval')),
			(SELECT count(*) FROM missions WHERE workspace_id = $1 AND status = 'completed'),
			(SELECT count(*) FROM missions WHERE workspace_id = $1 AND status = 'failed'),
			(SELECT count(*) FROM approvals a JOIN missions m ON m.id = a.mission_id
			   WHERE m.workspace_id = $1 AND a.status = 'pending'),
			(SELECT count(*) FROM documents WHERE workspace_id = $1 AND deleted_at IS NULL),
			(SELECT count(*) FROM document_chunks WHERE workspace_id = $1),
			(SELECT count(*) FROM reports WHERE workspace_id = $1),
			(SELECT count(*) FROM generated_artifacts WHERE workspace_id = $1),
			(SELECT count(*) FROM evidence WHERE workspace_id = $1),
			(SELECT count(*) FROM retrieval_runs WHERE workspace_id = $1),
			(SELECT count(*) FROM tool_calls t JOIN missions m ON m.id = t.mission_id
			   WHERE m.workspace_id = $1)`,
		workspaceID,
	).Scan(&c.MissionsTotal, &c.MissionsActive, &c.MissionsCompleted, &c.MissionsFailed,
		&c.PendingApprovals, &c.Documents, &c.IndexedChunks, &c.Reports, &c.Artifacts,
		&c.EvidenceRecords, &c.RetrievalRounds, &c.ToolCalls)
	if err != nil {
		return nil, fmt.Errorf("repo: workspace counters: %w", err)
	}
	return &c, nil
}
