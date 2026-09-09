package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
	"github.com/sina-33/agentos/services/api/internal/repo"
)

// TenancyService resolves and authorizes tenant scope. Every workspace-scoped
// operation in the application funnels through ResolveScope, which is the
// single place tenant isolation is enforced.
type TenancyService struct {
	db      *pg.DB
	tenancy *repo.TenancyRepo
	audit   Auditor
}

func NewTenancyService(db *pg.DB, audit Auditor) *TenancyService {
	return &TenancyService{db: db, tenancy: repo.NewTenancyRepo(db.Pool()), audit: audit}
}

// ResolveScope authorizes a user against a workspace id supplied by the client.
// The id from the browser is treated purely as a lookup key: authorization
// comes from the membership join, never from the request.
func (s *TenancyService) ResolveScope(ctx context.Context, user *domain.User, workspaceID uuid.UUID) (Scope, error) {
	if user == nil {
		return Scope{}, domain.Unauthorized("not_authenticated", "Authentication required.")
	}
	ws, role, err := s.tenancy.WorkspaceForUser(ctx, workspaceID, user.ID)
	if err != nil {
		return Scope{}, err
	}
	return Scope{Workspace: ws, Role: role}, nil
}

type OrganizationSummary struct {
	Organization domain.Organization
	Role         domain.Role
	Workspaces   []domain.Workspace
}

// Overview lists everything the caller can reach, which is what the app shell
// loads on sign-in.
func (s *TenancyService) Overview(ctx context.Context, user *domain.User) ([]OrganizationSummary, error) {
	orgs, roles, err := s.tenancy.OrganizationsForUser(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	out := make([]OrganizationSummary, 0, len(orgs))
	for i, o := range orgs {
		ws, err := s.tenancy.WorkspacesForOrg(ctx, o.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, OrganizationSummary{Organization: o, Role: roles[i], Workspaces: ws})
	}
	return out, nil
}

type CreateWorkspaceInput struct {
	OrganizationID uuid.UUID
	Slug           string
	Name           string
	Settings       domain.WorkspaceSettings
}

// UpdateSettings changes a workspace's agent policy: whether missions may use
// external research, and whether an outbound call still requires human
// approval. Only PermWorkspaceWrite holders (admin/owner) may change it — a
// member launching missions must not also be able to widen what they run.
func (s *TenancyService) UpdateSettings(ctx context.Context, user *domain.User, scope Scope, settings domain.WorkspaceSettings) (*domain.Workspace, error) {
	if err := scope.Require(domain.PermWorkspaceWrite); err != nil {
		return nil, err
	}
	ws, err := s.tenancy.UpdateSettings(ctx, scope.Workspace.ID, settings)
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &scope.Workspace.OrganizationID,
		WorkspaceID:    &scope.Workspace.ID,
		ActorUserID:    &user.ID,
		Action:         "workspace.settings_updated",
		ResourceType:   "workspace",
		ResourceID:     scope.Workspace.ID.String(),
		Metadata: map[string]any{
			"allow_external_research":       settings.AllowExternalResearch,
			"require_approval_for_external": settings.RequireApprovalForExternal,
		},
	})
	return ws, nil
}

func (s *TenancyService) CreateWorkspace(ctx context.Context, user *domain.User, in CreateWorkspaceInput) (*domain.Workspace, error) {
	role, err := s.tenancy.RoleFor(ctx, in.OrganizationID, user.ID)
	if err != nil {
		return nil, err
	}
	if !role.Can(domain.PermWorkspaceWrite) {
		return nil, domain.Forbidden("insufficient_role", "Your role does not permit creating workspaces.")
	}
	if in.Name == "" {
		return nil, domain.Invalid("invalid_name", "Workspace name is required.").WithField("name", "required")
	}
	if in.Slug == "" {
		in.Slug = uniqueSlug(in.Name)
	}
	ws := &domain.Workspace{
		OrganizationID: in.OrganizationID,
		Slug:           in.Slug,
		Name:           in.Name,
		Settings:       in.Settings,
	}
	if err := s.tenancy.CreateWorkspace(ctx, ws); err != nil {
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &in.OrganizationID, WorkspaceID: &ws.ID, ActorUserID: &user.ID,
		Action: "workspace.created", ResourceType: "workspace", ResourceID: ws.ID.String(),
	})
	return ws, nil
}

// InviteMember adds an existing user to an organization.
func (s *TenancyService) InviteMember(ctx context.Context, user *domain.User, orgID uuid.UUID, email string, role domain.Role) error {
	actorRole, err := s.tenancy.RoleFor(ctx, orgID, user.ID)
	if err != nil {
		return err
	}
	if !actorRole.Can(domain.PermMemberManage) {
		return domain.Forbidden("insufficient_role", "Your role does not permit managing members.")
	}
	// Privilege escalation guard: nobody may grant a role above their own.
	if !actorRole.AtLeast(role) {
		return domain.Forbidden("role_escalation", "You cannot grant a role higher than your own.")
	}
	target, err := repo.NewUserRepo(s.db.Pool()).ByEmail(ctx, email)
	if err != nil {
		return err
	}
	if err := s.tenancy.AddMember(ctx, orgID, target.ID, role); err != nil {
		return err
	}
	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &orgID, ActorUserID: &user.ID,
		Action: "member.added", ResourceType: "user", ResourceID: target.ID.String(),
		Metadata: map[string]any{"role": string(role)},
	})
	return nil
}
