package service

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/objectstore"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
	"github.com/sina-33/agentos/services/api/internal/repo"
)

// InsightService reads everything a mission produced or relied on: evidence,
// claims and their verification, reports, generated files, and the execution
// trace behind them.
//
// It is a separate service from MissionService because these are reads over
// data the agent runtime writes. Mission lifecycle and mission forensics have
// different authorization shapes — diagnostics are admin-only, a report is not
// — and folding them together would put two permission models in one file.
type InsightService struct {
	evidence *repo.EvidenceRepo
	reports  *repo.ReportRepo
	diag     *repo.DiagnosticsRepo
	usage    *repo.UsageRepo
	missions *repo.MissionRepo
	store    objectstore.Store
	audit    Auditor
}

func NewInsightService(db *pg.DB, store objectstore.Store, audit Auditor) *InsightService {
	return &InsightService{
		evidence: repo.NewEvidenceRepo(db.Pool()),
		reports:  repo.NewReportRepo(db.Pool()),
		diag:     repo.NewDiagnosticsRepo(db.Pool()),
		usage:    repo.NewUsageRepo(db.Pool()),
		missions: repo.NewMissionRepo(db.Pool()),
		store:    store,
		audit:    audit,
	}
}

// requireMission resolves the mission inside the caller's workspace first, so
// every read below is scoped to a mission the caller can actually see. A
// mission id from another tenant fails here as not-found.
func (s *InsightService) requireMission(ctx context.Context, scope Scope, missionID uuid.UUID) error {
	if err := scope.Require(domain.PermMissionRead); err != nil {
		return err
	}
	_, err := s.missions.ByID(ctx, scope.Workspace.ID, missionID)
	return err
}

func (s *InsightService) Evidence(ctx context.Context, scope Scope, missionID uuid.UUID) ([]domain.Evidence, error) {
	if err := s.requireMission(ctx, scope, missionID); err != nil {
		return nil, err
	}
	return s.evidence.ListForMission(ctx, scope.Workspace.ID, missionID)
}

func (s *InsightService) Claims(ctx context.Context, scope Scope, missionID uuid.UUID) ([]domain.Claim, error) {
	if err := s.requireMission(ctx, scope, missionID); err != nil {
		return nil, err
	}
	return s.evidence.Claims(ctx, scope.Workspace.ID, missionID)
}

func (s *InsightService) MissionReports(ctx context.Context, scope Scope, missionID uuid.UUID) ([]domain.Report, error) {
	if err := s.requireMission(ctx, scope, missionID); err != nil {
		return nil, err
	}
	return s.reports.ListForMission(ctx, scope.Workspace.ID, missionID)
}

func (s *InsightService) Reports(ctx context.Context, scope Scope, limit, offset int) ([]domain.Report, int, error) {
	if err := scope.Require(domain.PermMissionRead); err != nil {
		return nil, 0, err
	}
	return s.reports.ListRecent(ctx, scope.Workspace.ID, limit, offset)
}

func (s *InsightService) Report(ctx context.Context, scope Scope, reportID uuid.UUID) (*domain.Report, error) {
	if err := scope.Require(domain.PermMissionRead); err != nil {
		return nil, err
	}
	return s.reports.ByID(ctx, scope.Workspace.ID, reportID)
}

func (s *InsightService) MissionArtifacts(ctx context.Context, scope Scope, missionID uuid.UUID) ([]domain.Artifact, error) {
	if err := s.requireMission(ctx, scope, missionID); err != nil {
		return nil, err
	}
	return s.reports.ListArtifacts(ctx, scope.Workspace.ID, missionID)
}

func (s *InsightService) Artifacts(ctx context.Context, scope Scope, limit, offset int) ([]domain.Artifact, int, error) {
	if err := scope.Require(domain.PermMissionRead); err != nil {
		return nil, 0, err
	}
	return s.reports.ListWorkspaceArtifacts(ctx, scope.Workspace.ID, limit, offset)
}

// DownloadArtifact streams a generated file. The bytes are proxied rather than
// redirected to a presigned URL: a redirect would hand the browser a
// credential-bearing URL that outlives the session and bypasses this
// authorization check on replay.
func (s *InsightService) DownloadArtifact(ctx context.Context, user *domain.User, scope Scope, artifactID uuid.UUID) (io.ReadCloser, *domain.Artifact, error) {
	if err := scope.Require(domain.PermMissionRead); err != nil {
		return nil, nil, err
	}
	artifact, err := s.reports.ArtifactByID(ctx, scope.Workspace.ID, artifactID)
	if err != nil {
		return nil, nil, err
	}
	body, _, err := s.store.Get(ctx, artifact.StorageKey)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil, nil, domain.NotFound("file_missing", "That file is no longer available.")
	}
	if err != nil {
		return nil, nil, domain.Unavailable("storage_unavailable",
			"File storage is temporarily unavailable.").Wrap(err)
	}

	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &scope.Workspace.OrganizationID,
		WorkspaceID:    &scope.Workspace.ID,
		ActorUserID:    &user.ID,
		Action:         "artifact.downloaded",
		ResourceType:   "generated_artifact",
		ResourceID:     artifact.ID.String(),
		Metadata:       map[string]any{"filename": artifact.Filename},
	})
	return body, artifact, nil
}

func (s *InsightService) AgentRuns(ctx context.Context, scope Scope, missionID uuid.UUID) ([]domain.AgentRun, error) {
	if err := s.requireMission(ctx, scope, missionID); err != nil {
		return nil, err
	}
	return s.diag.AgentRuns(ctx, scope.Workspace.ID, missionID)
}

func (s *InsightService) ToolCalls(ctx context.Context, scope Scope, missionID uuid.UUID) ([]domain.ToolCall, error) {
	if err := s.requireMission(ctx, scope, missionID); err != nil {
		return nil, err
	}
	return s.diag.ToolCalls(ctx, scope.Workspace.ID, missionID)
}

// RetrievalRuns is the RAG diagnostics read. It exposes the rewritten queries,
// per-index ranks and fusion scores, which is more internal detail than a
// business user needs and exactly what a reviewer needs — so it is gated on
// the diagnostics permission rather than mission:read.
func (s *InsightService) RetrievalRuns(ctx context.Context, scope Scope, missionID uuid.UUID) ([]domain.RetrievalRun, error) {
	if err := scope.Require(domain.PermDiagnosticsRead); err != nil {
		return nil, err
	}
	if err := s.requireMission(ctx, scope, missionID); err != nil {
		return nil, err
	}
	return s.diag.RetrievalRuns(ctx, scope.Workspace.ID, missionID)
}

func (s *InsightService) WorkspaceRetrievalRuns(ctx context.Context, scope Scope, limit int) ([]domain.RetrievalRun, error) {
	if err := scope.Require(domain.PermDiagnosticsRead); err != nil {
		return nil, err
	}
	return s.diag.WorkspaceRetrievalRuns(ctx, scope.Workspace.ID, limit)
}

func (s *InsightService) Counters(ctx context.Context, scope Scope) (*repo.WorkspaceCounters, error) {
	if err := scope.Require(domain.PermWorkspaceRead); err != nil {
		return nil, err
	}
	return s.usage.Counters(ctx, scope.Workspace.ID)
}

type UsageSummary struct {
	Buckets []repo.UsageBucket `json:"buckets"`
	Totals  map[string]int64   `json:"totals"`
	Days    int                `json:"days"`
	From    time.Time          `json:"from"`
}

func (s *InsightService) Usage(ctx context.Context, scope Scope, days int) (*UsageSummary, error) {
	if err := scope.Require(domain.PermWorkspaceRead); err != nil {
		return nil, err
	}
	if days <= 0 || days > 365 {
		days = 30
	}
	buckets, totals, err := s.usage.Summary(ctx, scope.Workspace.OrganizationID, days)
	if err != nil {
		return nil, err
	}
	return &UsageSummary{
		Buckets: buckets,
		Totals:  totals,
		Days:    days,
		From:    time.Now().UTC().AddDate(0, 0, -days),
	}, nil
}
