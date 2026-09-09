package repo

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

// DiagnosticsRepo reads execution internals: agent runs, tool calls and the
// full retrieval trace. These are what let a reviewer confirm the retrieval
// pipeline is real, so the data is returned unembellished — the query the
// agent actually issued, the ranks each index actually produced.
type DiagnosticsRepo struct{ db pg.Pool }

func NewDiagnosticsRepo(db pg.Pool) *DiagnosticsRepo { return &DiagnosticsRepo{db: db} }

func (r *DiagnosticsRepo) AgentRuns(ctx context.Context, workspaceID, missionID uuid.UUID) ([]domain.AgentRun, error) {
	rows, err := r.db.Query(ctx, `
		SELECT a.id, a.mission_id, a.parent_id, a.agent_name, a.agent_kind,
		       COALESCE(a.task, ''), a.status, COALESCE(a.model, ''),
		       a.input_tokens, a.output_tokens, COALESCE(a.error, ''),
		       a.started_at, a.finished_at
		FROM agent_runs a
		JOIN missions m ON m.id = a.mission_id
		WHERE a.mission_id = $1 AND m.workspace_id = $2
		ORDER BY a.started_at, a.id`, missionID, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("repo: list agent runs: %w", err)
	}
	defer rows.Close()

	out := []domain.AgentRun{}
	for rows.Next() {
		var a domain.AgentRun
		if err := rows.Scan(&a.ID, &a.MissionID, &a.ParentID, &a.AgentName, &a.AgentKind,
			&a.Task, &a.Status, &a.Model, &a.InputTokens, &a.OutputTokens, &a.Error,
			&a.StartedAt, &a.FinishedAt); err != nil {
			return nil, fmt.Errorf("repo: scan agent run: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *DiagnosticsRepo) ToolCalls(ctx context.Context, workspaceID, missionID uuid.UUID) ([]domain.ToolCall, error) {
	rows, err := r.db.Query(ctx, `
		SELECT t.id, t.mission_id, t.agent_run_id, t.tool_name, t.source, t.arguments,
		       COALESCE(t.result_summary, ''), t.status, COALESCE(t.error, ''),
		       t.duration_ms, t.started_at, t.finished_at
		FROM tool_calls t
		JOIN missions m ON m.id = t.mission_id
		WHERE t.mission_id = $1 AND m.workspace_id = $2
		ORDER BY t.started_at, t.id`, missionID, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("repo: list tool calls: %w", err)
	}
	defer rows.Close()

	out := []domain.ToolCall{}
	for rows.Next() {
		var t domain.ToolCall
		if err := rows.Scan(&t.ID, &t.MissionID, &t.AgentRunID, &t.ToolName, &t.Source,
			&t.Arguments, &t.ResultSummary, &t.Status, &t.Error, &t.DurationMS,
			&t.StartedAt, &t.FinishedAt); err != nil {
			return nil, fmt.Errorf("repo: scan tool call: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RetrievalRuns returns every retrieval round for a mission with its ranked
// results. Results are fetched in one extra query rather than N, and attached
// in memory: a mission with twenty rounds should not cost twenty round trips.
func (r *DiagnosticsRepo) RetrievalRuns(ctx context.Context, workspaceID, missionID uuid.UUID) ([]domain.RetrievalRun, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, mission_id, workspace_id, round, original_query,
		       COALESCE(rewritten_query, ''), sub_queries, filters, strategy,
		       COALESCE(reranker, ''), vector_hits, lexical_hits, selected_count,
		       sufficient, latency_ms, created_at
		FROM retrieval_runs
		WHERE mission_id = $1 AND workspace_id = $2
		ORDER BY created_at, round`, missionID, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("repo: list retrieval runs: %w", err)
	}
	defer rows.Close()

	runs := []domain.RetrievalRun{}
	ids := []uuid.UUID{}
	for rows.Next() {
		var run domain.RetrievalRun
		if err := rows.Scan(&run.ID, &run.MissionID, &run.WorkspaceID, &run.Round,
			&run.OriginalQuery, &run.RewrittenQuery, &run.SubQueries, &run.Filters,
			&run.Strategy, &run.Reranker, &run.VectorHits, &run.LexicalHits,
			&run.SelectedCount, &run.Sufficient, &run.LatencyMS, &run.CreatedAt); err != nil {
			return nil, fmt.Errorf("repo: scan retrieval run: %w", err)
		}
		runs = append(runs, run)
		ids = append(ids, run.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return runs, nil
	}

	byRun, err := r.retrievalResults(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range runs {
		runs[i].Results = byRun[runs[i].ID]
	}
	return runs, nil
}

func (r *DiagnosticsRepo) retrievalResults(ctx context.Context, runIDs []uuid.UUID) (map[uuid.UUID][]domain.RetrievalResult, error) {
	rows, err := r.db.Query(ctx, `
		SELECT rr.retrieval_run_id, rr.id, rr.chunk_id, rr.rank, rr.vector_rank,
		       rr.lexical_rank, rr.vector_score, rr.lexical_score, rr.fusion_score,
		       rr.rerank_score, rr.selected,
		       COALESCE(d.filename, ''),
		       COALESCE(c.section, ''), c.page_start,
		       COALESCE(left(c.content, 400), '')
		FROM retrieval_results rr
		LEFT JOIN document_chunks c ON c.id = rr.chunk_id
		LEFT JOIN documents d ON d.id = c.document_id
		WHERE rr.retrieval_run_id = ANY($1)
		ORDER BY rr.retrieval_run_id, rr.rank`, runIDs)
	if err != nil {
		return nil, fmt.Errorf("repo: list retrieval results: %w", err)
	}
	defer rows.Close()

	out := make(map[uuid.UUID][]domain.RetrievalResult, len(runIDs))
	for rows.Next() {
		var runID uuid.UUID
		var res domain.RetrievalResult
		if err := rows.Scan(&runID, &res.ID, &res.ChunkID, &res.Rank, &res.VectorRank,
			&res.LexicalRank, &res.VectorScore, &res.LexicalScore, &res.FusionScore,
			&res.RerankScore, &res.Selected, &res.Filename, &res.Section,
			&res.PageStart, &res.Excerpt); err != nil {
			return nil, fmt.Errorf("repo: scan retrieval result: %w", err)
		}
		out[runID] = append(out[runID], res)
	}
	return out, rows.Err()
}

// WorkspaceRetrievalRuns backs the workspace-wide RAG diagnostics surface,
// including retrieval performed outside a mission.
func (r *DiagnosticsRepo) WorkspaceRetrievalRuns(ctx context.Context, workspaceID uuid.UUID, limit int) ([]domain.RetrievalRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, mission_id, workspace_id, round, original_query,
		       COALESCE(rewritten_query, ''), sub_queries, filters, strategy,
		       COALESCE(reranker, ''), vector_hits, lexical_hits, selected_count,
		       sufficient, latency_ms, created_at
		FROM retrieval_runs
		WHERE workspace_id = $1
		ORDER BY created_at DESC
		LIMIT $2`, workspaceID, limit)
	if err != nil {
		return nil, fmt.Errorf("repo: list workspace retrieval runs: %w", err)
	}
	defer rows.Close()

	runs := []domain.RetrievalRun{}
	for rows.Next() {
		var run domain.RetrievalRun
		if err := rows.Scan(&run.ID, &run.MissionID, &run.WorkspaceID, &run.Round,
			&run.OriginalQuery, &run.RewrittenQuery, &run.SubQueries, &run.Filters,
			&run.Strategy, &run.Reranker, &run.VectorHits, &run.LexicalHits,
			&run.SelectedCount, &run.Sufficient, &run.LatencyMS, &run.CreatedAt); err != nil {
			return nil, fmt.Errorf("repo: scan retrieval run: %w", err)
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}
