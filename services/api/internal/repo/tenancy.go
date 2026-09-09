package repo

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

type TenancyRepo struct{ db pg.Pool }

func NewTenancyRepo(db pg.Pool) *TenancyRepo          { return &TenancyRepo{db: db} }
func (r *TenancyRepo) WithTx(tx pg.Pool) *TenancyRepo { return &TenancyRepo{db: tx} }

func (r *TenancyRepo) CreateOrganization(ctx context.Context, o *domain.Organization) error {
	err := r.db.QueryRow(ctx, `
		INSERT INTO organizations (slug, name) VALUES ($1, $2)
		RETURNING id, created_at, updated_at`, o.Slug, o.Name,
	).Scan(&o.ID, &o.CreatedAt, &o.UpdatedAt)
	if pg.IsUniqueViolation(err, "") {
		return domain.Conflict("slug_taken", "That organization identifier is already in use.").Wrap(err)
	}
	if err != nil {
		return fmt.Errorf("repo: create organization: %w", err)
	}
	return nil
}

func (r *TenancyRepo) AddMember(ctx context.Context, orgID, userID uuid.UUID, role domain.Role) error {
	if !role.Valid() {
		return domain.Invalid("invalid_role", "Unknown role.")
	}
	_, err := r.db.Exec(ctx, `
		INSERT INTO organization_members (organization_id, user_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (organization_id, user_id)
		DO UPDATE SET role = EXCLUDED.role, updated_at = now()`,
		orgID, userID, string(role))
	if err != nil {
		return fmt.Errorf("repo: add member: %w", err)
	}
	return nil
}

// RoleFor returns the caller's role in an organization. A non-member yields
// not-found rather than forbidden so membership itself is not enumerable.
func (r *TenancyRepo) RoleFor(ctx context.Context, orgID, userID uuid.UUID) (domain.Role, error) {
	var role string
	err := r.db.QueryRow(ctx,
		`SELECT role FROM organization_members WHERE organization_id = $1 AND user_id = $2`,
		orgID, userID).Scan(&role)
	if pg.IsNoRows(err) {
		return "", domain.NotFound("not_a_member", "Organization not found.").Wrap(err)
	}
	if err != nil {
		return "", fmt.Errorf("repo: role lookup: %w", err)
	}
	return domain.Role(role), nil
}

func (r *TenancyRepo) OrganizationsForUser(ctx context.Context, userID uuid.UUID) ([]domain.Organization, []domain.Role, error) {
	rows, err := r.db.Query(ctx, `
		SELECT o.id, o.slug, o.name, o.created_at, o.updated_at, m.role
		FROM organizations o
		JOIN organization_members m ON m.organization_id = o.id
		WHERE m.user_id = $1
		ORDER BY o.name`, userID)
	if err != nil {
		return nil, nil, fmt.Errorf("repo: list organizations: %w", err)
	}
	defer rows.Close()

	var orgs []domain.Organization
	var roles []domain.Role
	for rows.Next() {
		var o domain.Organization
		var role string
		if err := rows.Scan(&o.ID, &o.Slug, &o.Name, &o.CreatedAt, &o.UpdatedAt, &role); err != nil {
			return nil, nil, fmt.Errorf("repo: scan organization: %w", err)
		}
		orgs = append(orgs, o)
		roles = append(roles, domain.Role(role))
	}
	return orgs, roles, rows.Err()
}

func (r *TenancyRepo) CreateWorkspace(ctx context.Context, w *domain.Workspace) error {
	settings, err := json.Marshal(w.Settings)
	if err != nil {
		return fmt.Errorf("repo: marshal workspace settings: %w", err)
	}
	err = r.db.QueryRow(ctx, `
		INSERT INTO workspaces (organization_id, slug, name, settings)
		VALUES ($1, $2, $3, $4)
		RETURNING id, created_at, updated_at`,
		w.OrganizationID, w.Slug, w.Name, settings,
	).Scan(&w.ID, &w.CreatedAt, &w.UpdatedAt)
	if pg.IsUniqueViolation(err, "") {
		return domain.Conflict("slug_taken", "That workspace identifier is already in use.").Wrap(err)
	}
	if err != nil {
		return fmt.Errorf("repo: create workspace: %w", err)
	}
	return nil
}

// UpdateSettings replaces a workspace's agent policy.
//
// This is the server-side ceiling every mission's policy is checked against
// (MissionService.policyFor): a mission request can only narrow what is
// enabled here, never widen it, so changing it is the one way to actually
// grant a workspace external research or relax its approval requirement.
func (r *TenancyRepo) UpdateSettings(ctx context.Context, workspaceID uuid.UUID, settings domain.WorkspaceSettings) (*domain.Workspace, error) {
	encoded, err := json.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("repo: marshal workspace settings: %w", err)
	}
	tag, err := r.db.Exec(ctx,
		`UPDATE workspaces SET settings = $2, updated_at = now() WHERE id = $1`,
		workspaceID, encoded)
	if err != nil {
		return nil, fmt.Errorf("repo: update workspace settings: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, domain.NotFound("workspace_not_found", "That workspace does not exist.")
	}
	return r.WorkspaceByID(ctx, workspaceID)
}

// WorkspaceByID loads a workspace without any tenant filter. Callers must pair
// it with an authorization check; prefer WorkspaceForUser.
func (r *TenancyRepo) WorkspaceByID(ctx context.Context, id uuid.UUID) (*domain.Workspace, error) {
	return r.scanWorkspace(ctx, `
		SELECT id, organization_id, slug, name, settings, created_at, updated_at
		FROM workspaces WHERE id = $1`, id)
}

// WorkspaceForUser resolves a workspace and the caller's role in one query.
// Joining membership into the lookup means an unauthorized workspace id is
// indistinguishable from a nonexistent one, and no caller can forget the check.
func (r *TenancyRepo) WorkspaceForUser(ctx context.Context, wsID, userID uuid.UUID) (*domain.Workspace, domain.Role, error) {
	var w domain.Workspace
	var settings []byte
	var role string
	err := r.db.QueryRow(ctx, `
		SELECT w.id, w.organization_id, w.slug, w.name, w.settings, w.created_at, w.updated_at, m.role
		FROM workspaces w
		JOIN organization_members m
		  ON m.organization_id = w.organization_id AND m.user_id = $2
		WHERE w.id = $1`, wsID, userID,
	).Scan(&w.ID, &w.OrganizationID, &w.Slug, &w.Name, &settings, &w.CreatedAt, &w.UpdatedAt, &role)
	if pg.IsNoRows(err) {
		return nil, "", domain.NotFound("workspace_not_found", "Workspace not found.").Wrap(err)
	}
	if err != nil {
		return nil, "", fmt.Errorf("repo: workspace for user: %w", err)
	}
	if err := json.Unmarshal(settings, &w.Settings); err != nil {
		return nil, "", fmt.Errorf("repo: decode workspace settings: %w", err)
	}
	return &w, domain.Role(role), nil
}

func (r *TenancyRepo) WorkspacesForOrg(ctx context.Context, orgID uuid.UUID) ([]domain.Workspace, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, organization_id, slug, name, settings, created_at, updated_at
		FROM workspaces WHERE organization_id = $1 ORDER BY name`, orgID)
	if err != nil {
		return nil, fmt.Errorf("repo: list workspaces: %w", err)
	}
	defer rows.Close()

	var out []domain.Workspace
	for rows.Next() {
		var w domain.Workspace
		var settings []byte
		if err := rows.Scan(&w.ID, &w.OrganizationID, &w.Slug, &w.Name, &settings, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, fmt.Errorf("repo: scan workspace: %w", err)
		}
		if err := json.Unmarshal(settings, &w.Settings); err != nil {
			return nil, fmt.Errorf("repo: decode workspace settings: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (r *TenancyRepo) scanWorkspace(ctx context.Context, q string, args ...any) (*domain.Workspace, error) {
	var w domain.Workspace
	var settings []byte
	err := r.db.QueryRow(ctx, q, args...).Scan(
		&w.ID, &w.OrganizationID, &w.Slug, &w.Name, &settings, &w.CreatedAt, &w.UpdatedAt)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("workspace_not_found", "Workspace not found.").Wrap(err)
	}
	if err != nil {
		return nil, fmt.Errorf("repo: load workspace: %w", err)
	}
	if err := json.Unmarshal(settings, &w.Settings); err != nil {
		return nil, fmt.Errorf("repo: decode workspace settings: %w", err)
	}
	return &w, nil
}
