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

// EvaluationRun is one execution of an evaluation suite. The harness that
// produces these lives in the agent runtime (it needs the retriever and the
// models); the control plane only reads them, so quality history is visible in
// the product rather than only in CI output.
type EvaluationRun struct {
	ID             uuid.UUID       `json:"id"`
	Suite          string          `json:"suite"`
	DatasetVersion string          `json:"dataset_version"`
	Configuration  json.RawMessage `json:"configuration,omitempty"`
	Metrics        json.RawMessage `json:"metrics,omitempty"`
	Passed         int             `json:"passed"`
	Failed         int             `json:"failed"`
	Total          int             `json:"total"`
	Status         string          `json:"status"`
	Detail         string          `json:"detail,omitempty"`
	StartedAt      time.Time       `json:"started_at"`
	FinishedAt     *time.Time      `json:"finished_at,omitempty"`

	Results []EvaluationResult `json:"results,omitempty"`
}

type EvaluationResult struct {
	CaseID    string          `json:"case_id"`
	Category  string          `json:"category"`
	Passed    bool            `json:"passed"`
	Score     *float64        `json:"score,omitempty"`
	Expected  json.RawMessage `json:"expected,omitempty"`
	Observed  json.RawMessage `json:"observed,omitempty"`
	Detail    string          `json:"detail,omitempty"`
	LatencyMS *int            `json:"latency_ms,omitempty"`
}

type EvaluationRepo struct{ db pg.Pool }

func NewEvaluationRepo(db pg.Pool) *EvaluationRepo { return &EvaluationRepo{db: db} }

const evalRunColumns = `id, suite, dataset_version, configuration, metrics,
	passed, failed, total, status, COALESCE(detail, ''), started_at, finished_at`

func (r *EvaluationRepo) List(ctx context.Context, workspaceID uuid.UUID, limit int) ([]EvaluationRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := r.db.Query(ctx,
		`SELECT `+evalRunColumns+` FROM evaluation_runs
		 WHERE workspace_id = $1 ORDER BY started_at DESC LIMIT $2`,
		workspaceID, limit)
	if err != nil {
		return nil, fmt.Errorf("repo: list evaluation runs: %w", err)
	}
	defer rows.Close()

	out := []EvaluationRun{}
	for rows.Next() {
		run, err := scanEvaluationRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *run)
	}
	return out, rows.Err()
}

func (r *EvaluationRepo) ByID(ctx context.Context, workspaceID, id uuid.UUID) (*EvaluationRun, error) {
	row := r.db.QueryRow(ctx,
		`SELECT `+evalRunColumns+` FROM evaluation_runs WHERE id = $1 AND workspace_id = $2`,
		id, workspaceID)

	var run EvaluationRun
	var detail string
	err := row.Scan(&run.ID, &run.Suite, &run.DatasetVersion, &run.Configuration,
		&run.Metrics, &run.Passed, &run.Failed, &run.Total, &run.Status,
		&detail, &run.StartedAt, &run.FinishedAt)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("evaluation_not_found", "That evaluation run does not exist.")
	}
	if err != nil {
		return nil, fmt.Errorf("repo: evaluation run: %w", err)
	}
	run.Detail = detail

	results, err := r.db.Query(ctx, `
		SELECT case_id, category, passed, score, expected, observed,
		       COALESCE(detail, ''), latency_ms
		FROM evaluation_results WHERE evaluation_run_id = $1
		ORDER BY category, case_id`, id)
	if err != nil {
		return nil, fmt.Errorf("repo: evaluation results: %w", err)
	}
	defer results.Close()
	for results.Next() {
		var res EvaluationResult
		if err := results.Scan(&res.CaseID, &res.Category, &res.Passed, &res.Score,
			&res.Expected, &res.Observed, &res.Detail, &res.LatencyMS); err != nil {
			return nil, fmt.Errorf("repo: scan evaluation result: %w", err)
		}
		run.Results = append(run.Results, res)
	}
	return &run, results.Err()
}

type rowScanner interface{ Scan(...any) error }

func scanEvaluationRun(row rowScanner) (*EvaluationRun, error) {
	var run EvaluationRun
	var detail string
	if err := row.Scan(&run.ID, &run.Suite, &run.DatasetVersion, &run.Configuration,
		&run.Metrics, &run.Passed, &run.Failed, &run.Total, &run.Status,
		&detail, &run.StartedAt, &run.FinishedAt); err != nil {
		return nil, fmt.Errorf("repo: scan evaluation run: %w", err)
	}
	run.Detail = detail
	return &run, nil
}
