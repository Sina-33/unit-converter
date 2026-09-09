package agentclient

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
)

// ToolDescriptor is one tool the runtime has registered, as the runtime
// describes it. The control plane does not maintain a second, hand-written
// list of tools: what the product shows is what the agent can actually call.
type ToolDescriptor struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Source      string          `json:"source"`
	Permission  string          `json:"permission,omitempty"`
	Timeout     float64         `json:"timeout_seconds,omitempty"`
	Network     bool            `json:"network"`
	Tags        []string        `json:"tags,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

type ToolInventory struct {
	ContractVersion int               `json:"contract_version"`
	Tools           []ToolDescriptor  `json:"tools"`
	Agents          []AgentSpec       `json:"agents"`
	Models          map[string]string `json:"models"`
	Embeddings      string            `json:"embedding_model"`
	Reranker        string            `json:"reranker,omitempty"`
	SearchProvider  string            `json:"search_provider,omitempty"`
}

// AgentSpec describes one specialist the supervisor can delegate to, including
// the tools it is permitted to use. Capability separation is a claim the
// product makes, so it is reported from the runtime that enforces it.
type AgentSpec struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tools       []string `json:"tools"`
}

// Tools asks the runtime what it has registered for a workspace. The workspace
// matters because MCP servers are per-workspace configuration.
func (c *Client) Tools(ctx context.Context, workspaceID uuid.UUID) (*ToolInventory, error) {
	var out ToolInventory
	err := c.postInto(ctx, "/internal/v1/tools", map[string]any{
		"contract_version": ContractVersion,
		"workspace_id":     workspaceID.String(),
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

type DiscoveredTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

type MCPProbeResult struct {
	ContractVersion int              `json:"contract_version"`
	Status          string           `json:"status"`
	Detail          string           `json:"detail,omitempty"`
	Tools           []DiscoveredTool `json:"tools"`
}

// ProbeMCP asks the runtime to connect to one configured MCP server and list
// its tools. Discovery runs in the runtime because that is the process that
// speaks MCP and holds the adapter; the control plane records the outcome.
func (c *Client) ProbeMCP(ctx context.Context, workspaceID, serverID uuid.UUID) (*MCPProbeResult, error) {
	var out MCPProbeResult
	err := c.postInto(ctx, "/internal/v1/mcp/probe", map[string]any{
		"contract_version": ContractVersion,
		"workspace_id":     workspaceID.String(),
		"server_id":        serverID.String(),
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// RuntimeStatus is the agent runtime's self-report for the admin diagnostics
// surface.
type RuntimeStatus struct {
	ContractVersion int               `json:"contract_version"`
	Status          string            `json:"status"`
	Checks          map[string]string `json:"checks"`
	Version         string            `json:"version,omitempty"`
	DeepAgents      string            `json:"deepagents_version,omitempty"`
	LangGraph       string            `json:"langgraph_version,omitempty"`
	ActiveMissions  int               `json:"active_missions"`
}

func (c *Client) Status(ctx context.Context) (*RuntimeStatus, error) {
	var out RuntimeStatus
	if err := c.postInto(ctx, "/internal/v1/status", map[string]any{
		"contract_version": ContractVersion,
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
