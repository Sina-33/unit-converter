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

// MCPServer is a configured Model Context Protocol server for one workspace.
//
// Headers hold credentials, so they are never loaded by the read paths here:
// the API returns header *names* only, and the agent runtime reads the values
// directly from the database when it builds a tool registry.
type MCPServer struct {
	ID             uuid.UUID  `json:"id"`
	WorkspaceID    uuid.UUID  `json:"-"`
	Name           string     `json:"name"`
	Transport      string     `json:"transport"`
	URL            string     `json:"url"`
	HeaderNames    []string   `json:"header_names"`
	Enabled        bool       `json:"enabled"`
	AllowedTools   []string   `json:"allowed_tools"`
	TimeoutSeconds int        `json:"timeout_seconds"`
	LastStatus     string     `json:"last_status,omitempty"`
	LastError      string     `json:"last_error,omitempty"`
	LastCheckedAt  *time.Time `json:"last_checked_at,omitempty"`
	ToolCount      int        `json:"tool_count"`
	CreatedAt      time.Time  `json:"created_at"`

	Tools []MCPTool `json:"tools,omitempty"`
}

type MCPTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	Discovered  time.Time       `json:"discovered_at"`
}

type IntegrationRepo struct{ db pg.Pool }

func NewIntegrationRepo(db pg.Pool) *IntegrationRepo { return &IntegrationRepo{db: db} }

// serverColumns projects header *keys* rather than the object, so a credential
// cannot reach a response body by accident: there is no code path that loads it.
const serverColumns = `id, workspace_id, name, transport, url,
	COALESCE((SELECT array_agg(k ORDER BY k) FROM jsonb_object_keys(headers) AS k), '{}') AS header_names,
	enabled, allowed_tools, timeout_seconds, COALESCE(last_status, ''),
	COALESCE(last_error, ''), last_checked_at, tool_count, created_at`

func (r *IntegrationRepo) List(ctx context.Context, workspaceID uuid.UUID) ([]MCPServer, error) {
	rows, err := r.db.Query(ctx,
		`SELECT `+serverColumns+` FROM mcp_servers WHERE workspace_id = $1 ORDER BY name`,
		workspaceID)
	if err != nil {
		return nil, fmt.Errorf("repo: list mcp servers: %w", err)
	}
	defer rows.Close()

	out := []MCPServer{}
	for rows.Next() {
		var s MCPServer
		if err := rows.Scan(&s.ID, &s.WorkspaceID, &s.Name, &s.Transport, &s.URL,
			&s.HeaderNames, &s.Enabled, &s.AllowedTools, &s.TimeoutSeconds,
			&s.LastStatus, &s.LastError, &s.LastCheckedAt, &s.ToolCount,
			&s.CreatedAt); err != nil {
			return nil, fmt.Errorf("repo: scan mcp server: %w", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return r.attachTools(ctx, out)
}

func (r *IntegrationRepo) attachTools(ctx context.Context, servers []MCPServer) ([]MCPServer, error) {
	if len(servers) == 0 {
		return servers, nil
	}
	ids := make([]uuid.UUID, 0, len(servers))
	for _, s := range servers {
		ids = append(ids, s.ID)
	}
	rows, err := r.db.Query(ctx, `
		SELECT mcp_server_id, name, description, input_schema, discovered_at
		FROM mcp_tools WHERE mcp_server_id = ANY($1) ORDER BY name`, ids)
	if err != nil {
		return nil, fmt.Errorf("repo: list mcp tools: %w", err)
	}
	defer rows.Close()

	byServer := map[uuid.UUID][]MCPTool{}
	for rows.Next() {
		var serverID uuid.UUID
		var t MCPTool
		var schema []byte
		if err := rows.Scan(&serverID, &t.Name, &t.Description, &schema, &t.Discovered); err != nil {
			return nil, fmt.Errorf("repo: scan mcp tool: %w", err)
		}
		t.InputSchema = schema
		byServer[serverID] = append(byServer[serverID], t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range servers {
		servers[i].Tools = byServer[servers[i].ID]
	}
	return servers, nil
}

func (r *IntegrationRepo) ByID(ctx context.Context, workspaceID, id uuid.UUID) (*MCPServer, error) {
	var s MCPServer
	err := r.db.QueryRow(ctx,
		`SELECT `+serverColumns+` FROM mcp_servers WHERE id = $1 AND workspace_id = $2`,
		id, workspaceID,
	).Scan(&s.ID, &s.WorkspaceID, &s.Name, &s.Transport, &s.URL,
		&s.HeaderNames, &s.Enabled, &s.AllowedTools, &s.TimeoutSeconds,
		&s.LastStatus, &s.LastError, &s.LastCheckedAt, &s.ToolCount, &s.CreatedAt)
	if pg.IsNoRows(err) {
		return nil, domain.NotFound("mcp_server_not_found", "That integration does not exist.")
	}
	if err != nil {
		return nil, fmt.Errorf("repo: mcp server by id: %w", err)
	}
	return &s, nil
}

type MCPServerInput struct {
	OrganizationID uuid.UUID
	WorkspaceID    uuid.UUID
	Name           string
	Transport      string
	URL            string
	Headers        map[string]string
	AllowedTools   []string
	TimeoutSeconds int
	Enabled        bool
	CreatedBy      *uuid.UUID
}

func (r *IntegrationRepo) Create(ctx context.Context, in MCPServerInput) (*MCPServer, error) {
	// A nil map marshals to the JSON scalar `null`, and jsonb_object_keys
	// rejects a scalar; header-name projection in serverColumns depends on
	// the column always holding a JSON object, even an empty one.
	headerValues := in.Headers
	if headerValues == nil {
		headerValues = map[string]string{}
	}
	headers, err := json.Marshal(headerValues)
	if err != nil {
		return nil, fmt.Errorf("repo: encode mcp headers: %w", err)
	}
	// A nil slice is a NULL parameter to pgx, not "use the column default";
	// the column is NOT NULL, so an omitted allowlist must be sent as an
	// explicit empty array meaning "every tool this server advertises".
	allowedTools := in.AllowedTools
	if allowedTools == nil {
		allowedTools = []string{}
	}
	var id uuid.UUID
	err = r.db.QueryRow(ctx, `
		INSERT INTO mcp_servers
			(organization_id, workspace_id, name, transport, url, headers,
			 allowed_tools, timeout_seconds, enabled, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id`,
		in.OrganizationID, in.WorkspaceID, in.Name, in.Transport, in.URL, headers,
		allowedTools, in.TimeoutSeconds, in.Enabled, in.CreatedBy,
	).Scan(&id)
	if pg.IsUniqueViolation(err, "") {
		return nil, domain.Conflict("mcp_server_exists",
			"An integration with that name already exists in this workspace.")
	}
	if err != nil {
		return nil, fmt.Errorf("repo: create mcp server: %w", err)
	}
	return r.ByID(ctx, in.WorkspaceID, id)
}

// Update applies a partial change. Headers are only rewritten when supplied,
// so toggling `enabled` does not require the client to resend credentials it
// was never allowed to read back.
func (r *IntegrationRepo) Update(ctx context.Context, workspaceID, id uuid.UUID, enabled *bool, url *string, headers map[string]string, allowedTools []string) (*MCPServer, error) {
	var headerJSON []byte
	if headers != nil {
		encoded, err := json.Marshal(headers)
		if err != nil {
			return nil, fmt.Errorf("repo: encode mcp headers: %w", err)
		}
		headerJSON = encoded
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE mcp_servers SET
			enabled       = COALESCE($3, enabled),
			url           = COALESCE($4, url),
			headers       = COALESCE($5::jsonb, headers),
			allowed_tools = COALESCE($6, allowed_tools),
			updated_at    = now()
		WHERE id = $1 AND workspace_id = $2`,
		id, workspaceID, enabled, url, headerJSON, allowedTools)
	if err != nil {
		return nil, fmt.Errorf("repo: update mcp server: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, domain.NotFound("mcp_server_not_found", "That integration does not exist.")
	}
	return r.ByID(ctx, workspaceID, id)
}

func (r *IntegrationRepo) Delete(ctx context.Context, workspaceID, id uuid.UUID) error {
	tag, err := r.db.Exec(ctx,
		`DELETE FROM mcp_servers WHERE id = $1 AND workspace_id = $2`, id, workspaceID)
	if err != nil {
		return fmt.Errorf("repo: delete mcp server: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("mcp_server_not_found", "That integration does not exist.")
	}
	return nil
}

// RecordProbe stores the outcome of a discovery attempt and replaces the
// server's known tool list. Discovery is performed by the agent runtime, which
// is the process that actually speaks MCP.
func (r *IntegrationRepo) RecordProbe(ctx context.Context, id uuid.UUID, status, detail string, tools []MCPTool) error {
	if _, err := r.db.Exec(ctx, `
		UPDATE mcp_servers
		SET last_status = $2, last_error = NULLIF($3, ''), last_checked_at = now(),
		    tool_count = $4, updated_at = now()
		WHERE id = $1`, id, status, detail, len(tools)); err != nil {
		return fmt.Errorf("repo: record mcp probe: %w", err)
	}
	if _, err := r.db.Exec(ctx, `DELETE FROM mcp_tools WHERE mcp_server_id = $1`, id); err != nil {
		return fmt.Errorf("repo: clear mcp tools: %w", err)
	}
	for _, t := range tools {
		schema := t.InputSchema
		if len(schema) == 0 {
			schema = []byte("{}")
		}
		if _, err := r.db.Exec(ctx, `
			INSERT INTO mcp_tools (mcp_server_id, name, description, input_schema)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (mcp_server_id, name) DO UPDATE
				SET description = EXCLUDED.description, input_schema = EXCLUDED.input_schema`,
			id, t.Name, t.Description, schema); err != nil {
			return fmt.Errorf("repo: record mcp tool: %w", err)
		}
	}
	return nil
}
