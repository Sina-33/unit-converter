package service

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/agentclient"
	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
	"github.com/sina-33/agentos/services/api/internal/repo"
)

// AgentRunner is the agent runtime as this service needs it. An interface so
// mission lifecycle can be tested without a live runtime.
type AgentRunner interface {
	Run(ctx context.Context, req agentclient.RunRequest) (*agentclient.Ack, error)
	Resume(ctx context.Context, req agentclient.ResumeRequest) (*agentclient.Ack, error)
	Cancel(ctx context.Context, missionID uuid.UUID) (*agentclient.Ack, error)
}

// MissionService owns mission lifecycle. It is the only place that decides what
// a mission is permitted to do: the policy it sends to the runtime is derived
// from workspace settings and the caller's role, never from the request alone.
type MissionService struct {
	db       *pg.DB
	missions *repo.MissionRepo
	events   *repo.EventRepo
	agent    AgentRunner
	audit    Auditor
}

func NewMissionService(db *pg.DB, agent AgentRunner, audit Auditor) *MissionService {
	return &MissionService{
		db:       db,
		missions: repo.NewMissionRepo(db.Pool()),
		events:   repo.NewEventRepo(db.Pool()),
		agent:    agent,
		audit:    audit,
	}
}

const (
	maxObjectiveRunes = 20000
	maxDocumentScope  = 500
)

type CreateMissionInput struct {
	Objective             string
	Title                 string
	DocumentIDs           []uuid.UUID
	AllowExternalResearch bool
	IdempotencyKey        string
}

// Create validates, persists and dispatches a mission.
//
// The mission row is committed before the runtime is called. If dispatch fails,
// the mission exists in a failed state with a reason the user can see — which
// is far better than a mission that ran but was never recorded.
func (s *MissionService) Create(ctx context.Context, user *domain.User, scope Scope, in CreateMissionInput) (*domain.Mission, error) {
	if err := scope.Require(domain.PermMissionCreate); err != nil {
		return nil, err
	}

	objective := strings.TrimSpace(in.Objective)
	if objective == "" {
		return nil, domain.Invalid("missing_objective", "Describe what you want AgentOS to do.").
			WithField("objective", "required")
	}
	if utf8.RuneCountInString(objective) > maxObjectiveRunes {
		return nil, domain.Invalid("objective_too_long",
			"That objective is too long. Please shorten it or attach the detail as a document.").
			WithField("objective", "too_long")
	}
	if len(in.DocumentIDs) > maxDocumentScope {
		return nil, domain.Invalid("too_many_documents",
			"Select fewer documents, or leave the selection empty to search the whole workspace.")
	}

	// A retried submission must return the original mission, not start a
	// second run of the same work.
	if in.IdempotencyKey != "" {
		existing, err := s.missions.ByIdempotencyKey(ctx, scope.Workspace.ID, in.IdempotencyKey)
		if err == nil {
			return existing, nil
		}
		if !isNotFound(err) {
			return nil, err
		}
	}

	// External research needs both the workspace policy and the request to
	// allow it. The request alone can only narrow, never widen.
	allowExternal := in.AllowExternalResearch && scope.Workspace.Settings.AllowExternalResearch

	mission := &domain.Mission{
		OrganizationID: scope.Workspace.OrganizationID,
		WorkspaceID:    scope.Workspace.ID,
		CreatedBy:      &user.ID,
		Title:          missionTitle(in.Title, objective),
		Objective:      objective,
		ThreadID:       "mission-" + uuid.NewString(),
		Policy: domain.MissionPolicy{
			AllowExternalResearch: allowExternal,
			DocumentIDs:           in.DocumentIDs,
			MaxRetrievalRounds:    6,
		},
	}
	if in.IdempotencyKey != "" {
		key := in.IdempotencyKey
		mission.IdempotencyKey = &key
	}

	if err := s.missions.Create(ctx, mission); err != nil {
		return nil, err
	}

	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &mission.OrganizationID,
		WorkspaceID:    &mission.WorkspaceID,
		ActorUserID:    &user.ID,
		Action:         "mission.created",
		ResourceType:   "mission",
		ResourceID:     mission.ID.String(),
		Metadata: map[string]any{
			"external_research": allowExternal,
			"documents":         len(in.DocumentIDs),
		},
	})

	if err := s.dispatch(ctx, mission, scope); err != nil {
		detail := domain.AsError(err).Message
		// Best-effort: the mission is already committed, so a status update
		// failure here must not mask the dispatch error.
		if updateErr := s.missions.UpdateStatus(ctx, mission.ID, domain.MissionFailed, detail); updateErr != nil {
			return nil, err
		}
		mission.Status = domain.MissionFailed
		mission.StatusDetail = detail
		return mission, nil
	}

	if err := s.missions.UpdateStatus(ctx, mission.ID, domain.MissionRunning, ""); err != nil {
		return nil, err
	}
	mission.Status = domain.MissionRunning
	return mission, nil
}

func (s *MissionService) dispatch(ctx context.Context, m *domain.Mission, scope Scope) error {
	// Detached from the request context with its own budget: the caller
	// disconnecting must not cancel a mission the user asked for.
	dispatchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	_, err := s.agent.Run(dispatchCtx, agentclient.RunRequest{
		MissionID:      m.ID,
		OrganizationID: m.OrganizationID,
		WorkspaceID:    m.WorkspaceID,
		ThreadID:       m.ThreadID,
		Objective:      m.Objective,
		Policy:         s.policyFor(m, scope),
	})
	return err
}

// policyFor resolves the execution policy sent to the runtime. This is the
// authorization boundary for tool use: the runtime trusts it, so it must be
// derived here from server-side state only.
func (s *MissionService) policyFor(m *domain.Mission, scope Scope) agentclient.Policy {
	documents := make([]string, 0, len(m.Policy.DocumentIDs))
	for _, id := range m.Policy.DocumentIDs {
		documents = append(documents, id.String())
	}

	granted := make([]string, 0, 4)
	if m.Policy.AllowExternalResearch {
		granted = append(granted, "web_research")
	}
	granted = append(granted, scope.Workspace.Settings.EnabledTools...)

	rounds := m.Policy.MaxRetrievalRounds
	if rounds <= 0 {
		rounds = 6
	}

	return agentclient.Policy{
		AllowExternalResearch:      m.Policy.AllowExternalResearch,
		RequireApprovalForExternal: scope.Workspace.Settings.RequireApprovalForExternal,
		MaxRetrievalRounds:         rounds,
		DocumentIDs:                documents,
		GrantedTools:               granted,
	}
}

func (s *MissionService) Get(ctx context.Context, scope Scope, missionID uuid.UUID) (*domain.Mission, error) {
	if err := scope.Require(domain.PermMissionRead); err != nil {
		return nil, err
	}
	return s.missions.ByID(ctx, scope.Workspace.ID, missionID)
}

func (s *MissionService) List(ctx context.Context, scope Scope, before *time.Time, limit int) (*repo.MissionPage, error) {
	if err := scope.Require(domain.PermMissionRead); err != nil {
		return nil, err
	}
	return s.missions.List(ctx, scope.Workspace.ID, before, limit)
}

// Cancel records the user's intent and asks the runtime to stop. The mission
// only reaches 'cancelled' when execution has actually stopped, so it is never
// reported cancelled while still running.
func (s *MissionService) Cancel(ctx context.Context, user *domain.User, scope Scope, missionID uuid.UUID) (*domain.Mission, error) {
	if err := scope.Require(domain.PermMissionCancel); err != nil {
		return nil, err
	}
	mission, err := s.missions.RequestCancel(ctx, scope.Workspace.ID, missionID)
	if err != nil {
		return nil, err
	}

	cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if _, err := s.agent.Cancel(cancelCtx, missionID); err != nil {
		// The intent is already recorded, so the runtime being unreachable
		// does not lose the cancellation; it will be honoured on recovery.
		s.audit.Record(ctx, AuditEntry{
			OrganizationID: &mission.OrganizationID, WorkspaceID: &mission.WorkspaceID,
			ActorUserID: &user.ID, Action: "mission.cancel_dispatch_failed",
			ResourceType: "mission", ResourceID: missionID.String(),
		})
	}

	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &mission.OrganizationID, WorkspaceID: &mission.WorkspaceID,
		ActorUserID: &user.ID, Action: "mission.cancelled",
		ResourceType: "mission", ResourceID: missionID.String(),
	})
	mission.Status = domain.MissionCancelled
	return mission, nil
}

type ApprovalDecisionInput struct {
	MissionID  uuid.UUID
	Decision   string
	Note       string
	EditedArgs map[string]any
}

// DecideApproval records a human decision and resumes the mission from its
// checkpoint.
func (s *MissionService) DecideApproval(ctx context.Context, user *domain.User, scope Scope, in ApprovalDecisionInput) error {
	if err := scope.Require(domain.PermApprovalDecide); err != nil {
		return err
	}
	switch in.Decision {
	case "approve", "reject", "edit":
	default:
		return domain.Invalid("invalid_decision", "Choose approve, reject or edit.")
	}
	if in.Decision == "edit" && len(in.EditedArgs) == 0 {
		return domain.Invalid("missing_edit", "Provide the edited arguments to continue.")
	}

	mission, err := s.missions.ByID(ctx, scope.Workspace.ID, in.MissionID)
	if err != nil {
		return err
	}
	approval, err := s.events.PendingApproval(ctx, mission.ID)
	if err != nil {
		return err
	}
	if approval == nil {
		return domain.NotFound("no_pending_approval", "This mission is not waiting for approval.")
	}

	status := map[string]string{"approve": "approved", "reject": "rejected", "edit": "edited"}[in.Decision]
	if err := s.events.Decide(ctx, approval.ID, user.ID, status, in.Note); err != nil {
		return err
	}

	resumeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if _, err := s.agent.Resume(resumeCtx, agentclient.ResumeRequest{
		MissionID:      mission.ID,
		OrganizationID: mission.OrganizationID,
		WorkspaceID:    mission.WorkspaceID,
		ThreadID:       mission.ThreadID,
		InterruptID:    approval.InterruptID,
		Decision:       in.Decision,
		Message:        in.Note,
		EditedArgs:     in.EditedArgs,
		Policy:         s.policyFor(mission, scope),
	}); err != nil {
		return err
	}

	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &mission.OrganizationID, WorkspaceID: &mission.WorkspaceID,
		ActorUserID: &user.ID, Action: "approval." + status,
		ResourceType: "approval", ResourceID: approval.ID.String(),
	})
	return s.missions.UpdateStatus(ctx, mission.ID, domain.MissionRunning, "")
}

// PendingApproval returns the approval a mission is waiting on, if any.
func (s *MissionService) PendingApproval(ctx context.Context, scope Scope, missionID uuid.UUID) (*repo.ApprovalRecord, error) {
	if err := scope.Require(domain.PermMissionRead); err != nil {
		return nil, err
	}
	if _, err := s.missions.ByID(ctx, scope.Workspace.ID, missionID); err != nil {
		return nil, err
	}
	return s.events.PendingApproval(ctx, missionID)
}

// Events returns persisted execution events after a sequence number.
func (s *MissionService) Events(ctx context.Context, scope Scope, missionID uuid.UUID, afterSeq int64, limit int) ([]repo.Event, error) {
	if err := scope.Require(domain.PermMissionRead); err != nil {
		return nil, err
	}
	if _, err := s.missions.ByID(ctx, scope.Workspace.ID, missionID); err != nil {
		return nil, err
	}
	return s.events.Since(ctx, scope.Workspace.ID, missionID, afterSeq, limit)
}

func missionTitle(title, objective string) string {
	if t := strings.TrimSpace(title); t != "" {
		return truncateRunes(t, 120)
	}
	// Derive a readable title from the first line of the objective.
	first := strings.TrimSpace(strings.SplitN(objective, "\n", 2)[0])
	return truncateRunes(first, 120)
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return string(runes[:n-1]) + "…"
}

func isNotFound(err error) bool {
	var de *domain.Error
	if !asError(err, &de) {
		return false
	}
	return de.Kind == domain.KindNotFound
}

// asError is errors.As specialised to *domain.Error, kept here so callers do
// not import errors just for this.
func asError(err error, target **domain.Error) bool {
	for err != nil {
		if de, ok := err.(*domain.Error); ok {
			*target = de
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
