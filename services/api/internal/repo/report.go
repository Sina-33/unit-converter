package repo

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

// ReportRepo reads the deliverables a mission produced. Reports and artifacts
// are written by the agent runtime, which owns generation; the control plane
// owns access control over them.
type ReportRepo struct{ db pg.Pool }

func NewReportRepo(db pg.Pool) *ReportRepo { return &ReportRepo{db: db} }

func (r *ReportRepo) ListForMission(ctx context.Context, workspaceID, missionID uuid.UUID) ([]domain.Report, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, mission_id, workspace_id, kind, title, body_markdown, structured, created_at
		FROM reports
		WHERE mission_id = $1 AND workspace_id = $2
		ORDER BY created_at`, missionID, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("repo: list reports: %w", err)
	}
	defer rows.Close()

	out := []domain.Report{}
	for rows.Next() {
		var rep domain.Report
		if err := rows.Scan(&rep.ID, &rep.MissionID, &rep.WorkspaceID, &rep.Kind,
			&rep.Title, &rep.BodyMarkdown, &rep.Structured, &rep.CreatedAt); err != nil {
			return nil, fmt.Errorf("repo: scan report: %w", err)
		}
		out = append(out, rep)
	}
	return out, rows.Err()
}

// ListRecent backs the workspace-level Reports surface, which is how a user
// finds a deliverable months later without remembering which mission made it.
func (r *ReportRepo) ListRecent(ctx context.Context, workspaceID uuid.UUID, limit, offset int) ([]domain.Report, int, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, mission_id, workspace_id, kind, title, body_markdown, structured, created_at
		FROM reports
		WHERE workspace_id = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3`, workspaceID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("repo: list recent reports: %w", err)
	}
	defer rows.Close()

	out := []domain.Report{}
	for rows.Next() {
		var rep domain.Report
		if err := rows.Scan(&rep.ID, &rep.MissionID, &rep.WorkspaceID, &rep.Kind,
			&rep.Title, &rep.BodyMarkdown, &rep.Structured, &rep.CreatedAt); err != nil {
			return nil, 0, fmt.Errorf("repo: scan report: %w", err)
		}
		out = append(out, rep)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	var total int
	if err := r.db.QueryRow(ctx,
		`SELECT count(*) FROM reports WHERE workspace_id = $1`, workspaceID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("repo: count reports: %w", err)
	}
	return out, total, nil
}

func (r *ReportRepo) ByID(ctx context.Context, workspaceID, reportID uuid.UUID) (*domain.Report, error) {
	var rep domain.Report
	err := r.db.QueryRow(ctx, `
		SELECT id, mission_id, workspace_id, kind, title, body_markdown, structured, created_at
		FROM reports WHERE id = $1 AND workspace_id = $2`,
		reportID, workspaceID,
	).Scan(&rep.ID, &rep.MissionID, &rep.WorkspaceID, &rep.Kind,
		&rep.Title, &rep.BodyMarkdown, &rep.Structured, &rep.CreatedAt)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("report_not_found", "That report does not exist.")
	}
	if err != nil {
		return nil, fmt.Errorf("repo: report by id: %w", err)
	}
	return &rep, nil
}

const artifactColumns = `id, mission_id, workspace_id, report_id, filename,
	mime_type, size_bytes, storage_key, created_at`

func (r *ReportRepo) ListArtifacts(ctx context.Context, workspaceID, missionID uuid.UUID) ([]domain.Artifact, error) {
	rows, err := r.db.Query(ctx,
		`SELECT `+artifactColumns+` FROM generated_artifacts
		 WHERE mission_id = $1 AND workspace_id = $2 ORDER BY created_at`,
		missionID, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("repo: list artifacts: %w", err)
	}
	defer rows.Close()
	return scanArtifacts(rows)
}

func (r *ReportRepo) ListWorkspaceArtifacts(ctx context.Context, workspaceID uuid.UUID, limit, offset int) ([]domain.Artifact, int, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := r.db.Query(ctx,
		`SELECT `+artifactColumns+` FROM generated_artifacts
		 WHERE workspace_id = $1 ORDER BY created_at DESC LIMIT $2 OFFSET $3`,
		workspaceID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("repo: list workspace artifacts: %w", err)
	}
	defer rows.Close()
	out, err := scanArtifacts(rows)
	if err != nil {
		return nil, 0, err
	}

	var total int
	if err := r.db.QueryRow(ctx,
		`SELECT count(*) FROM generated_artifacts WHERE workspace_id = $1`,
		workspaceID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("repo: count artifacts: %w", err)
	}
	return out, total, nil
}

func (r *ReportRepo) ArtifactByID(ctx context.Context, workspaceID, artifactID uuid.UUID) (*domain.Artifact, error) {
	var a domain.Artifact
	err := r.db.QueryRow(ctx,
		`SELECT `+artifactColumns+` FROM generated_artifacts WHERE id = $1 AND workspace_id = $2`,
		artifactID, workspaceID,
	).Scan(&a.ID, &a.MissionID, &a.WorkspaceID, &a.ReportID, &a.Filename,
		&a.MimeType, &a.SizeBytes, &a.StorageKey, &a.CreatedAt)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("artifact_not_found", "That file does not exist.")
	}
	if err != nil {
		return nil, fmt.Errorf("repo: artifact by id: %w", err)
	}
	return &a, nil
}

func scanArtifacts(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
},
) ([]domain.Artifact, error) {
	out := []domain.Artifact{}
	for rows.Next() {
		var a domain.Artifact
		if err := rows.Scan(&a.ID, &a.MissionID, &a.WorkspaceID, &a.ReportID, &a.Filename,
			&a.MimeType, &a.SizeBytes, &a.StorageKey, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("repo: scan artifact: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
