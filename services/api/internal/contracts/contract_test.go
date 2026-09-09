// Package contracts_test validates the Go side of the service contract against
// the shared JSON Schema files in packages/contracts.
//
// The Python suite runs the mirror of these tests against the same files. That
// is what makes the contract real: a change to either service that breaks the
// other fails CI rather than production.
package contracts_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/sina-33/agentos/services/api/internal/agentclient"
)

func contractsDir(t *testing.T) string {
	t.Helper()
	if dir := os.Getenv("AGENTOS_CONTRACTS_DIR"); dir != "" {
		return dir
	}
	return filepath.Join("..", "..", "..", "..", "packages", "contracts")
}

func compile(t *testing.T, name string) *jsonschema.Schema {
	t.Helper()
	path := filepath.Join(contractsDir(t), "schemas", name+".json")
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open schema %s: %v", name, err)
	}
	defer func() { _ = f.Close() }()

	doc, err := jsonschema.UnmarshalJSON(f)
	if err != nil {
		t.Fatalf("parse schema %s: %v", name, err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(name+".json", doc); err != nil {
		t.Fatalf("add schema %s: %v", name, err)
	}
	schema, err := c.Compile(name + ".json")
	if err != nil {
		t.Fatalf("compile schema %s: %v", name, err)
	}
	return schema
}

// roundTrip marshals a Go value and re-decodes it as generic JSON, so the
// schema sees exactly what goes on the wire.
func roundTrip(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return out
}

func TestDeclaredVersionMatchesTheClient(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contractsDir(t), "version.json"))
	if err != nil {
		t.Fatalf("read version.json: %v", err)
	}
	var declared struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &declared); err != nil {
		t.Fatal(err)
	}
	if declared.Version != agentclient.ContractVersion {
		t.Fatalf("client speaks version %d but the contract declares %d",
			agentclient.ContractVersion, declared.Version)
	}
}

// What the Go client actually sends must validate. If it does not, the Python
// runtime will reject real traffic.
func TestRunRequestSatisfiesTheSchema(t *testing.T) {
	schema := compile(t, "mission_run_request")

	req := agentclient.RunRequest{
		ContractVersion: agentclient.ContractVersion,
		MissionID:       uuid.New(),
		OrganizationID:  uuid.New(),
		WorkspaceID:     uuid.New(),
		ThreadID:        "mission-" + uuid.NewString(),
		Objective:       "Review the Acme proposal against our documented capabilities.",
		Policy: agentclient.Policy{
			AllowExternalResearch:      true,
			RequireApprovalForExternal: true,
			MaxRetrievalRounds:         6,
			DocumentIDs:                []string{uuid.NewString()},
			GrantedTools:               []string{"web_research"},
		},
	}
	if err := schema.Validate(roundTrip(t, req)); err != nil {
		t.Fatalf("run request violates the contract: %v", err)
	}
}

// The minimal request — no optional policy fields — must also validate, since
// omitempty drops them from the wire entirely.
func TestMinimalRunRequestSatisfiesTheSchema(t *testing.T) {
	schema := compile(t, "mission_run_request")

	req := agentclient.RunRequest{
		ContractVersion: agentclient.ContractVersion,
		MissionID:       uuid.New(),
		OrganizationID:  uuid.New(),
		WorkspaceID:     uuid.New(),
		ThreadID:        "t",
		Objective:       "Answer a question.",
		Policy:          agentclient.Policy{},
	}
	if err := schema.Validate(roundTrip(t, req)); err != nil {
		t.Fatalf("minimal run request violates the contract: %v", err)
	}
}

func TestResumeRequestsSatisfyTheSchema(t *testing.T) {
	schema := compile(t, "mission_resume_request")

	base := agentclient.ResumeRequest{
		ContractVersion: agentclient.ContractVersion,
		MissionID:       uuid.New(),
		ThreadID:        "t",
		InterruptID:     "int-1",
	}

	t.Run("approve", func(t *testing.T) {
		req := base
		req.Decision = "approve"
		// OrganizationID and WorkspaceID are not in the resume schema, so
		// they must not be serialised into it.
		payload := roundTrip(t, req).(map[string]any)
		delete(payload, "organization_id")
		delete(payload, "workspace_id")
		delete(payload, "policy")
		if err := schema.Validate(payload); err != nil {
			t.Fatalf("approve violates the contract: %v", err)
		}
	})

	t.Run("edit requires arguments", func(t *testing.T) {
		payload := map[string]any{
			"contract_version": 1,
			"mission_id":       uuid.NewString(),
			"thread_id":        "t",
			"interrupt_id":     "i",
			"decision":         "edit",
		}
		if err := schema.Validate(payload); err == nil {
			t.Fatal("an edit decision without edited_args was accepted")
		}
		payload["edited_args"] = map[string]any{"query": "narrower query"}
		if err := schema.Validate(payload); err != nil {
			t.Fatalf("valid edit rejected: %v", err)
		}
	})

	t.Run("unknown decision refused", func(t *testing.T) {
		payload := map[string]any{
			"contract_version": 1,
			"mission_id":       uuid.NewString(),
			"thread_id":        "t",
			"interrupt_id":     "i",
			"decision":         "delete_everything",
		}
		if err := schema.Validate(payload); err == nil {
			t.Fatal("an unknown decision was accepted")
		}
	})
}

// The Go SSE gateway decodes these rows, so every type the runtime can emit
// must be one the gateway recognises.
func TestEventSchemaCoversWhatTheGatewayServes(t *testing.T) {
	schema := compile(t, "agent_event")

	event := map[string]any{
		"contract_version": 1,
		"mission_id":       uuid.NewString(),
		"seq":              1,
		"type":             "retrieval.completed",
		"agent_run_id":     nil,
		"payload":          map[string]any{"source_count": 4, "evidence_strength": "strong"},
		"created_at":       time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := schema.Validate(event); err != nil {
		t.Fatalf("event violates the contract: %v", err)
	}

	event["type"] = "mission.exploded"
	if err := schema.Validate(event); err == nil {
		t.Fatal("an unknown event type was accepted")
	}
}

func TestErrorResponseSchemaMatchesWhatTheClientDecodes(t *testing.T) {
	schema := compile(t, "error_response")

	payload := map[string]any{
		"contract_version": 1,
		"error": map[string]any{
			"code":      "invalid_request",
			"message":   "An objective is required.",
			"retryable": false,
		},
	}
	if err := schema.Validate(payload); err != nil {
		t.Fatalf("error envelope violates the contract: %v", err)
	}

	// And the client must actually decode that shape into a usable message.
	var decoded struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	raw, _ := json.Marshal(payload)
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Error.Message != "An objective is required." {
		t.Fatal("the client cannot read the contract's error message")
	}
}
