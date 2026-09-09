package service

import (
	"context"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/agentclient"
	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
	"github.com/sina-33/agentos/services/api/internal/repo"
)

// AgentIntrospector is the runtime introspection surface this service needs.
type AgentIntrospector interface {
	Tools(ctx context.Context, workspaceID uuid.UUID) (*agentclient.ToolInventory, error)
	ProbeMCP(ctx context.Context, workspaceID, serverID uuid.UUID) (*agentclient.MCPProbeResult, error)
	Status(ctx context.Context) (*agentclient.RuntimeStatus, error)
}

// IntegrationService owns tool integrations: the built-in tool registry as the
// runtime reports it, and per-workspace MCP server configuration.
type IntegrationService struct {
	repo  *repo.IntegrationRepo
	agent AgentIntrospector
	audit Auditor
}

func NewIntegrationService(db *pg.DB, agent AgentIntrospector, audit Auditor) *IntegrationService {
	return &IntegrationService{
		repo:  repo.NewIntegrationRepo(db.Pool()),
		agent: agent,
		audit: audit,
	}
}

// Inventory reports the tools and specialists the runtime has registered for
// this workspace. It is read straight from the runtime rather than from a
// duplicated list here, so the product cannot advertise a tool that does not
// exist.
func (s *IntegrationService) Inventory(ctx context.Context, scope Scope) (*agentclient.ToolInventory, error) {
	if err := scope.Require(domain.PermWorkspaceRead); err != nil {
		return nil, err
	}
	return s.agent.Tools(ctx, scope.Workspace.ID)
}

func (s *IntegrationService) ListMCP(ctx context.Context, scope Scope) ([]repo.MCPServer, error) {
	if err := scope.Require(domain.PermWorkspaceRead); err != nil {
		return nil, err
	}
	return s.repo.List(ctx, scope.Workspace.ID)
}

type CreateMCPInput struct {
	Name           string
	Transport      string
	URL            string
	Headers        map[string]string
	AllowedTools   []string
	TimeoutSeconds int
	Enabled        bool
}

func (s *IntegrationService) CreateMCP(ctx context.Context, user *domain.User, scope Scope, in CreateMCPInput) (*repo.MCPServer, error) {
	if err := scope.Require(domain.PermIntegrationWrite); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 80 {
		return nil, domain.Invalid("invalid_name", "Give the integration a short name.").
			WithField("name", "required")
	}
	transport := in.Transport
	if transport == "" {
		transport = "streamable_http"
	}
	if transport != "streamable_http" && transport != "sse" {
		return nil, domain.Invalid("unsupported_transport",
			"AgentOS connects to MCP servers over streamable HTTP or SSE.").
			WithField("transport", "unsupported")
	}
	if err := validateMCPURL(in.URL); err != nil {
		return nil, err
	}
	timeout := in.TimeoutSeconds
	if timeout <= 0 || timeout > 120 {
		timeout = 30
	}

	server, err := s.repo.Create(ctx, repo.MCPServerInput{
		OrganizationID: scope.Workspace.OrganizationID,
		WorkspaceID:    scope.Workspace.ID,
		Name:           name,
		Transport:      transport,
		URL:            in.URL,
		Headers:        in.Headers,
		AllowedTools:   in.AllowedTools,
		TimeoutSeconds: timeout,
		Enabled:        in.Enabled,
		CreatedBy:      &user.ID,
	})
	if err != nil {
		return nil, err
	}

	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &scope.Workspace.OrganizationID,
		WorkspaceID:    &scope.Workspace.ID,
		ActorUserID:    &user.ID,
		Action:         "integration.mcp_added",
		ResourceType:   "mcp_server",
		ResourceID:     server.ID.String(),
		Metadata:       map[string]any{"name": server.Name, "url": server.URL},
	})
	return server, nil
}

type UpdateMCPInput struct {
	Enabled      *bool
	URL          *string
	Headers      map[string]string
	AllowedTools []string
}

func (s *IntegrationService) UpdateMCP(ctx context.Context, user *domain.User, scope Scope, id uuid.UUID, in UpdateMCPInput) (*repo.MCPServer, error) {
	if err := scope.Require(domain.PermIntegrationWrite); err != nil {
		return nil, err
	}
	if in.URL != nil {
		if err := validateMCPURL(*in.URL); err != nil {
			return nil, err
		}
	}
	server, err := s.repo.Update(ctx, scope.Workspace.ID, id, in.Enabled, in.URL, in.Headers, in.AllowedTools)
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &scope.Workspace.OrganizationID,
		WorkspaceID:    &scope.Workspace.ID,
		ActorUserID:    &user.ID,
		Action:         "integration.mcp_updated",
		ResourceType:   "mcp_server",
		ResourceID:     server.ID.String(),
	})
	return server, nil
}

func (s *IntegrationService) DeleteMCP(ctx context.Context, user *domain.User, scope Scope, id uuid.UUID) error {
	if err := scope.Require(domain.PermIntegrationWrite); err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, scope.Workspace.ID, id); err != nil {
		return err
	}
	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &scope.Workspace.OrganizationID,
		WorkspaceID:    &scope.Workspace.ID,
		ActorUserID:    &user.ID,
		Action:         "integration.mcp_removed",
		ResourceType:   "mcp_server",
		ResourceID:     id.String(),
	})
	return nil
}

// ProbeMCP asks the runtime to connect and enumerate tools, then records the
// outcome. A server that cannot be reached is recorded as unreachable rather
// than being deleted or silently ignored: the operator needs to see it fail.
func (s *IntegrationService) ProbeMCP(ctx context.Context, user *domain.User, scope Scope, id uuid.UUID) (*repo.MCPServer, error) {
	if err := scope.Require(domain.PermIntegrationWrite); err != nil {
		return nil, err
	}
	server, err := s.repo.ByID(ctx, scope.Workspace.ID, id)
	if err != nil {
		return nil, err
	}

	result, probeErr := s.agent.ProbeMCP(ctx, scope.Workspace.ID, server.ID)
	status, detail := "connected", ""
	tools := []repo.MCPTool{}
	if probeErr != nil {
		status, detail = "unreachable", domain.AsError(probeErr).Message
	} else {
		status = result.Status
		detail = result.Detail
		for _, t := range result.Tools {
			tools = append(tools, repo.MCPTool{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: t.InputSchema,
			})
		}
	}
	if err := s.repo.RecordProbe(ctx, server.ID, status, detail, tools); err != nil {
		return nil, err
	}

	s.audit.Record(ctx, AuditEntry{
		OrganizationID: &scope.Workspace.OrganizationID,
		WorkspaceID:    &scope.Workspace.ID,
		ActorUserID:    &user.ID,
		Action:         "integration.mcp_probed",
		ResourceType:   "mcp_server",
		ResourceID:     server.ID.String(),
		Metadata:       map[string]any{"status": status, "tools": len(tools)},
	})
	return s.repo.ByID(ctx, scope.Workspace.ID, server.ID)
}

// validateMCPURL rejects anything that is not an absolute http(s) URL.
//
// This is a server-side outbound target supplied by a tenant admin, so the
// scheme check is a real control: without it, an operator could point the
// runtime at a file:// or gopher:// URL and turn tool discovery into a
// request forgery primitive.
func validateMCPURL(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !parsed.IsAbs() || parsed.Host == "" {
		return domain.Invalid("invalid_url", "Enter the full URL of the MCP server.").
			WithField("url", "invalid")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return domain.Invalid("invalid_url", "MCP servers must be reachable over HTTP or HTTPS.").
			WithField("url", "unsupported_scheme")
	}
	return nil
}
