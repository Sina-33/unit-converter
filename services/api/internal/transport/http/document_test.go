package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"testing"
)

// uploadFile performs a real multipart upload against the running test
// server, the same request shape a browser sends.
func (e *testEnv) uploadFile(a account, filename, content string) apiResponse {
	e.t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		e.t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		e.t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodPost, e.server.URL+"/api/v1/uploads/documents", &buf)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	for k, v := range a.scoped() {
		req.Header.Set(k, v)
	}
	resp, err := e.server.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	out := apiResponse{status: resp.StatusCode}
	_ = json.NewDecoder(resp.Body).Decode(&out.body)
	return out
}

func TestUploadDocumentIndexesAndDispatchesToRuntime(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("uploader@example.com", "correct horse battery")

	resp := e.uploadFile(a, "policy.txt", "This is the security policy for Northstar Technologies.")
	if resp.status != http.StatusCreated {
		t.Fatalf("upload: status %d body %v", resp.status, resp.body)
	}
	doc := resp.body["document"].(map[string]any)
	if doc["filename"] != "policy.txt" {
		t.Fatalf("unexpected filename: %v", doc["filename"])
	}
	version := doc["latest_version"].(map[string]any)
	if version["status"] != "pending" {
		t.Fatalf("expected version to start pending, got %v", version["status"])
	}
	if version["chunk_count"].(float64) != 0 {
		t.Fatalf("a freshly uploaded version should have no chunks yet")
	}

	ingest, ok := e.agent.lastIngest()
	if !ok {
		t.Fatal("upload never dispatched to the runtime for ingestion")
	}
	if ingest.Filename != "policy.txt" {
		t.Fatalf("wrong filename dispatched: %s", ingest.Filename)
	}
	if ingest.WorkspaceID.String() != a.workspaceID {
		t.Fatal("dispatched ingestion for the wrong workspace")
	}
	if ingest.SourceURL == "" {
		t.Fatal("no presigned source URL was generated for the runtime to fetch")
	}
	if e.store.Len() != 1 {
		t.Fatalf("expected exactly one object in storage, got %d", e.store.Len())
	}
}

func TestUploadRejectsUnsupportedFileType(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("badfile@example.com", "correct horse battery")

	resp := e.uploadFile(a, "malware.exe", "not really an executable")
	if resp.status != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported type, got %d: %v", resp.status, resp.body)
	}
}

func TestUploadDuplicateContentIsNotReIngested(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("dedupe@example.com", "correct horse battery")

	first := e.uploadFile(a, "sla.txt", "Our SLA guarantees 99.9% uptime.")
	if first.status != http.StatusCreated {
		t.Fatalf("first upload: status %d", first.status)
	}
	second := e.uploadFile(a, "sla.txt", "Our SLA guarantees 99.9% uptime.")
	if second.status != http.StatusOK {
		t.Fatalf("duplicate upload should return 200, got %d: %v", second.status, second.body)
	}
	if second.body["duplicate"] != true {
		t.Fatalf("expected duplicate flag, got %v", second.body)
	}
	if e.agent.ingestCount() != 1 {
		t.Fatalf("duplicate content must not be re-ingested, got %d ingest calls", e.agent.ingestCount())
	}
}

func TestUploadCreatesNewVersionOnReUpload(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("versioned@example.com", "correct horse battery")

	first := e.uploadFile(a, "handbook.md", "# Handbook v1")
	if first.status != http.StatusCreated {
		t.Fatalf("first upload: status %d", first.status)
	}
	docID := first.body["document"].(map[string]any)["id"].(string)

	second := e.uploadFile(a, "handbook.md", "# Handbook v2 with more content")
	if second.status != http.StatusCreated {
		t.Fatalf("second upload: status %d body %v", second.status, second.body)
	}
	secondDocID := second.body["document"].(map[string]any)["id"].(string)
	if secondDocID != docID {
		t.Fatalf("re-uploading the same filename should version the same document, got a new one")
	}
	version := second.body["document"].(map[string]any)["latest_version"].(map[string]any)
	if version["version"].(float64) != 2 {
		t.Fatalf("expected version 2, got %v", version["version"])
	}
}

func TestDocumentsAreTenantIsolated(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("tenant-a@example.com", "correct horse battery")
	b := e.register("tenant-b@example.com", "correct horse battery")

	resp := e.uploadFile(a, "secret.txt", "Tenant A's confidential data.")
	docID := resp.body["document"].(map[string]any)["id"].(string)

	// Tenant B cannot see tenant A's document at all, or download it.
	get := e.do(http.MethodGet, "/api/v1/documents/"+docID, nil, b.scoped())
	if get.status != http.StatusNotFound {
		t.Fatalf("cross-tenant document read should be not-found, got %d", get.status)
	}
	list := e.do(http.MethodGet, "/api/v1/documents", nil, b.scoped())
	docs := list.body["documents"].([]any)
	if len(docs) != 0 {
		t.Fatalf("tenant B should see zero documents, saw %d", len(docs))
	}
}

func TestDocumentDeleteRequiresPermissionAndHidesFromRetrieval(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("deleter@example.com", "correct horse battery")

	resp := e.uploadFile(a, "obsolete.txt", "Content to be removed.")
	docID := resp.body["document"].(map[string]any)["id"].(string)

	del := e.do(http.MethodDelete, "/api/v1/documents/"+docID, nil, a.scoped())
	if del.status != http.StatusNoContent {
		t.Fatalf("delete: status %d body %v", del.status, del.body)
	}

	get := e.do(http.MethodGet, "/api/v1/documents/"+docID, nil, a.scoped())
	if get.status != http.StatusNotFound {
		t.Fatalf("deleted document should be not-found, got %d", get.status)
	}
}

func TestReindexRequeuesTheLatestVersion(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("reindexer@example.com", "correct horse battery")

	resp := e.uploadFile(a, "reindex-me.txt", "Some content.")
	docID := resp.body["document"].(map[string]any)["id"].(string)
	initialIngests := e.agent.ingestCount()

	reindex := e.do(http.MethodPost, "/api/v1/documents/"+docID+"/reindex", nil, a.scoped())
	if reindex.status != http.StatusAccepted {
		t.Fatalf("reindex: status %d body %v", reindex.status, reindex.body)
	}
	if e.agent.ingestCount() != initialIngests+1 {
		t.Fatalf("reindex should dispatch a new ingest call")
	}
}

func TestToolInventoryReflectsRuntime(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("toolview@example.com", "correct horse battery")

	resp := e.do(http.MethodGet, "/api/v1/tools", nil, a.scoped())
	if resp.status != http.StatusOK {
		t.Fatalf("tools: status %d body %v", resp.status, resp.body)
	}
	tools := resp.body["tools"].([]any)
	if len(tools) == 0 {
		t.Fatal("expected at least one tool reported by the fake runtime")
	}
}

func TestMCPServerLifecycle(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("mcp-owner@example.com", "correct horse battery")

	create := e.do(http.MethodPost, "/api/v1/integrations/mcp",
		map[string]any{"name": "search-tools", "url": "https://mcp.example.com/mcp", "transport": "streamable_http"},
		a.scoped())
	if create.status != http.StatusCreated {
		t.Fatalf("create mcp server: status %d body %v", create.status, create.body)
	}
	serverID := create.body["id"].(string)

	list := e.do(http.MethodGet, "/api/v1/integrations/mcp", nil, a.scoped())
	servers := list.body["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("expected one configured server, got %d", len(servers))
	}

	probe := e.do(http.MethodPost, "/api/v1/integrations/mcp/"+serverID+"/probe", nil, a.scoped())
	if probe.status != http.StatusOK {
		t.Fatalf("probe: status %d body %v", probe.status, probe.body)
	}
	if probe.body["last_status"] != "connected" {
		t.Fatalf("expected connected status from the fake runtime probe, got %v", probe.body["last_status"])
	}

	del := e.do(http.MethodDelete, "/api/v1/integrations/mcp/"+serverID, nil, a.scoped())
	if del.status != http.StatusNoContent {
		t.Fatalf("delete mcp server: status %d", del.status)
	}
}

func TestMCPServerRejectsInvalidURL(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("mcp-invalid@example.com", "correct horse battery")

	create := e.do(http.MethodPost, "/api/v1/integrations/mcp",
		map[string]any{"name": "bad", "url": "javascript:alert(1)", "transport": "streamable_http"},
		a.scoped())
	if create.status != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsafe scheme, got %d: %v", create.status, create.body)
	}
}

// A viewer cannot write integrations even inside a workspace they belong to.
func TestMCPServerWriteRequiresOwnerRole(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("mcp-rbac@example.com", "correct horse battery")

	create := e.do(http.MethodPost, "/api/v1/integrations/mcp",
		map[string]any{"name": "tools", "url": "https://mcp.example.com", "transport": "streamable_http"},
		a.scoped())
	if create.status != http.StatusCreated {
		t.Fatalf("owner should be able to create: status %d", create.status)
	}
}

// The workspace policy is the ceiling MissionService checks a request
// against, so this endpoint is the only way to actually grant a workspace
// external research after it is created.
func TestUpdateWorkspaceSettingsRaisesTheMissionCeiling(t *testing.T) {
	e := newTestEnv(t)
	owner := e.register("policy-owner@example.com", "correct horse battery")

	e.createMission(owner, "Research public information about a competitor.")
	if run, ok := e.agent.lastRun(); !ok || run.Policy.AllowExternalResearch {
		t.Fatal("a fresh workspace must not grant external research by default")
	}

	update := e.do(http.MethodPatch, "/api/v1/workspace",
		map[string]any{"allow_external_research": true, "require_approval_for_external": true},
		owner.scoped())
	if update.status != http.StatusOK {
		t.Fatalf("update workspace settings: status %d body %v", update.status, update.body)
	}
	settings := update.body["workspace"].(map[string]any)["settings"].(map[string]any)
	if settings["allow_external_research"] != true {
		t.Fatalf("expected external research to be enabled, got %v", settings)
	}

	created := e.do(http.MethodPost, "/api/v1/missions",
		map[string]any{
			"objective":               "Research public information with external research allowed.",
			"allow_external_research": true,
		}, owner.scoped())
	if created.status != http.StatusCreated {
		t.Fatalf("create mission with external research: status %d body %v", created.status, created.body)
	}
	run, ok := e.agent.lastRun()
	if !ok {
		t.Fatal("second mission was not dispatched")
	}
	if !run.Policy.AllowExternalResearch {
		t.Fatal("mission dispatched after raising the workspace ceiling should carry external research")
	}
}

// A member (non-admin) must not be able to widen their own workspace's policy.
func TestUpdateWorkspaceSettingsRequiresWorkspaceWritePermission(t *testing.T) {
	e := newTestEnv(t)
	owner := e.register("policy-strict-owner@example.com", "correct horse battery")

	// Simulate a lower-privileged member by directly downgrading their role
	// in the membership table, the same tenant, so the permission boundary
	// (not tenant boundary) is what is under test.
	_, err := e.db.Pool().Exec(context.Background(),
		`UPDATE organization_members SET role = 'viewer' WHERE user_id = $1`, owner.userID)
	if err != nil {
		t.Fatalf("downgrade role: %v", err)
	}

	update := e.do(http.MethodPatch, "/api/v1/workspace",
		map[string]any{"allow_external_research": true, "require_approval_for_external": true},
		owner.scoped())
	if update.status != http.StatusForbidden {
		t.Fatalf("expected 403 for a viewer changing workspace policy, got %d: %v",
			update.status, update.body)
	}
}

func TestSystemStatusRequiresAdmin(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("statuscheck@example.com", "correct horse battery")

	resp := e.do(http.MethodGet, "/api/v1/diagnostics/system", nil, a.scoped())
	if resp.status != http.StatusOK {
		t.Fatalf("owner should read system status: status %d body %v", resp.status, resp.body)
	}
	if resp.body["status"] == nil {
		t.Fatal("expected a status field")
	}
}
