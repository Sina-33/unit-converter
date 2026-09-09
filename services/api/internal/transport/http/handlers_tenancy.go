package http

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/repo"
	"github.com/sina-33/agentos/services/api/internal/service"
)

type workspaceResponse struct {
	ID       string                   `json:"id"`
	Slug     string                   `json:"slug"`
	Name     string                   `json:"name"`
	Settings domain.WorkspaceSettings `json:"settings"`
}

type organizationResponse struct {
	ID         string              `json:"id"`
	Slug       string              `json:"slug"`
	Name       string              `json:"name"`
	Role       string              `json:"role"`
	Workspaces []workspaceResponse `json:"workspaces"`
}

func (s *Server) handleListOrganizations(w http.ResponseWriter, r *http.Request) {
	summaries, err := s.tenancy.Overview(r.Context(), service.UserFromContext(r.Context()))
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]organizationResponse, 0, len(summaries))
	for _, s := range summaries {
		ws := make([]workspaceResponse, 0, len(s.Workspaces))
		for _, w := range s.Workspaces {
			ws = append(ws, workspaceResponse{
				ID: w.ID.String(), Slug: w.Slug, Name: w.Name, Settings: w.Settings,
			})
		}
		out = append(out, organizationResponse{
			ID:   s.Organization.ID.String(),
			Slug: s.Organization.Slug,
			Name: s.Organization.Name,
			Role: string(s.Role), Workspaces: ws,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"organizations": out})
}

type createWorkspaceRequest struct {
	Name     string                    `json:"name"`
	Slug     string                    `json:"slug"`
	Settings *domain.WorkspaceSettings `json:"settings"`
}

func (s *Server) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgID"))
	if err != nil {
		writeError(w, r, s.log, domain.Invalid("invalid_organization", "Invalid organization identifier."))
		return
	}
	var req createWorkspaceRequest
	if err := decodeJSON(r, maxJSONBody, &req); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	in := service.CreateWorkspaceInput{OrganizationID: orgID, Name: req.Name, Slug: req.Slug}
	if req.Settings != nil {
		in.Settings = *req.Settings
	}
	ws, err := s.tenancy.CreateWorkspace(r.Context(), service.UserFromContext(r.Context()), in)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusCreated, workspaceResponse{
		ID: ws.ID.String(), Slug: ws.Slug, Name: ws.Name, Settings: ws.Settings,
	})
}

type inviteMemberRequest struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

func (s *Server) handleInviteMember(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgID"))
	if err != nil {
		writeError(w, r, s.log, domain.Invalid("invalid_organization", "Invalid organization identifier."))
		return
	}
	var req inviteMemberRequest
	if err := decodeJSON(r, maxJSONBody, &req); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	role := domain.Role(req.Role)
	if !role.Valid() {
		writeError(w, r, s.log, domain.Invalid("invalid_role", "Unknown role.").WithField("role", "invalid"))
		return
	}
	if err := s.tenancy.InviteMember(r.Context(), service.UserFromContext(r.Context()), orgID, req.Email, role); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCurrentWorkspace(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace": workspaceResponse{
			ID:       scope.Workspace.ID.String(),
			Slug:     scope.Workspace.Slug,
			Name:     scope.Workspace.Name,
			Settings: scope.Workspace.Settings,
		},
		"role": string(scope.Role),
	})
}

type updateWorkspaceSettingsRequest struct {
	AllowExternalResearch      bool     `json:"allow_external_research"`
	RequireApprovalForExternal bool     `json:"require_approval_for_external"`
	EnabledTools               []string `json:"enabled_tools"`
}

// handleUpdateWorkspaceSettings changes the workspace's agent policy — the
// server-side ceiling every mission request is checked against. Mounted
// behind requirePermission(PermWorkspaceWrite): a member cannot grant their
// own missions a capability the workspace does not have.
func (s *Server) handleUpdateWorkspaceSettings(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())

	var req updateWorkspaceSettingsRequest
	if err := decodeJSON(r, maxJSONBody, &req); err != nil {
		writeError(w, r, s.log, err)
		return
	}

	ws, err := s.tenancy.UpdateSettings(r.Context(), service.UserFromContext(r.Context()), scope,
		domain.WorkspaceSettings{
			AllowExternalResearch:      req.AllowExternalResearch,
			RequireApprovalForExternal: req.RequireApprovalForExternal,
			EnabledTools:               req.EnabledTools,
		})
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace": workspaceResponse{
			ID: ws.ID.String(), Slug: ws.Slug, Name: ws.Name, Settings: ws.Settings,
		},
		"role": string(scope.Role),
	})
}

// handleListAuditLog serves the organization's audit trail. It is mounted
// behind requirePermission(PermAuditRead), so the handler itself does not
// re-check the role; it only scopes the query to the resolved tenant.
func (s *Server) handleListAuditLog(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())

	var before *time.Time
	if raw := r.URL.Query().Get("before"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeError(w, r, s.log, domain.Invalid("invalid_cursor", "Invalid pagination cursor."))
			return
		}
		before = &t
	}
	limit, err := strconv.Atoi(cmpOr(r.URL.Query().Get("limit"), "50"))
	if err != nil {
		writeError(w, r, s.log, domain.Invalid("invalid_limit", "Invalid page size."))
		return
	}

	records, err := repo.NewAuditRepo(s.db.Pool()).
		ListForOrganization(r.Context(), scope.Workspace.OrganizationID, before, limit)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	var next *string
	if len(records) > 0 {
		c := records[len(records)-1].CreatedAt.UTC().Format(time.RFC3339Nano)
		next = &c
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": records, "next_cursor": next})
}

func cmpOr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
