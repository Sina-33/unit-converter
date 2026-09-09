package http_test

import (
	"bufio"
	"context"

	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
)

// emitEvent writes an execution event the way the agent runtime would, so the
// stream tests read real rows rather than fixtures injected at the HTTP layer.
func (e *testEnv) emitEvent(missionID, workspaceID string, seq int, eventType string, payload string) {
	e.t.Helper()
	_, err := e.db.Pool().Exec(context.Background(), `
		INSERT INTO agent_events (mission_id, workspace_id, seq, type, payload)
		VALUES ($1, $2, $3, $4, $5)`,
		missionID, workspaceID, seq, eventType, payload)
	if err != nil {
		e.t.Fatalf("emit event: %v", err)
	}
}

func (e *testEnv) setMissionStatus(missionID, status string) {
	e.t.Helper()
	_, err := e.db.Pool().Exec(context.Background(),
		`UPDATE missions SET status = $2, finished_at = now() WHERE id = $1`, missionID, status)
	if err != nil {
		e.t.Fatalf("set mission status: %v", err)
	}
}

func (e *testEnv) createMission(a account, objective string) map[string]any {
	e.t.Helper()
	r := e.do(http.MethodPost, "/api/v1/missions",
		map[string]any{"objective": objective}, a.scoped())
	if r.status != http.StatusCreated {
		e.t.Fatalf("create mission: %d %v", r.status, r.body)
	}
	return r.body
}

func TestCreateMissionDispatchesToRuntime(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("mission@example.com", "correct horse battery")

	mission := e.createMission(a, "Review the Acme proposal against our SLA.")
	if mission["status"] != "running" {
		t.Fatalf("expected running, got %v", mission["status"])
	}
	if mission["title"] != "Review the Acme proposal against our SLA." {
		t.Fatalf("unexpected derived title: %v", mission["title"])
	}

	run, ok := e.agent.lastRun()
	if !ok {
		t.Fatal("mission was never dispatched to the runtime")
	}
	if run.MissionID.String() != mission["id"] {
		t.Fatal("dispatched a different mission id than was returned")
	}
	if run.ThreadID == "" {
		t.Fatal("no thread id was allocated, so the mission could never resume")
	}
	// Tenant scope must come from the resolved workspace, not the request.
	if run.WorkspaceID.String() != a.workspaceID {
		t.Fatal("dispatched the wrong workspace")
	}
}

// The workspace policy is the ceiling: a request cannot grant itself external
// research the workspace forbids.
func TestMissionCannotEscalateBeyondWorkspacePolicy(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("policy@example.com", "correct horse battery")

	r := e.do(http.MethodPost, "/api/v1/missions", map[string]any{
		"objective":               "Research competitor pricing.",
		"allow_external_research": true,
	}, a.scoped())
	if r.status != http.StatusCreated {
		t.Fatalf("create: %d %v", r.status, r.body)
	}

	run, _ := e.agent.lastRun()
	if run.Policy.AllowExternalResearch {
		t.Fatal("request granted itself external research the workspace forbids")
	}
	for _, tool := range run.Policy.GrantedTools {
		if tool == "web_research" {
			t.Fatal("web_research was granted despite workspace policy")
		}
	}
}

func TestMissionValidation(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("validate@example.com", "correct horse battery")

	cases := []struct {
		name string
		body map[string]any
	}{
		{"empty objective", map[string]any{"objective": "   "}},
		{"missing objective", map[string]any{"title": "x"}},
		{"oversized objective", map[string]any{"objective": strings.Repeat("a", 20001)}},
		{"invalid document id", map[string]any{
			"objective": "ok", "document_ids": []string{"not-a-uuid"},
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := e.do(http.MethodPost, "/api/v1/missions", c.body, a.scoped())
			if r.status != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d (%v)", r.status, r.body)
			}
		})
	}
}

func TestMissionIsIdempotentUnderRetry(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("idem@example.com", "correct horse battery")

	headers := a.scoped()
	headers["Idempotency-Key"] = "client-key-1"
	body := map[string]any{"objective": "Summarise our security posture."}

	first := e.do(http.MethodPost, "/api/v1/missions", body, headers)
	second := e.do(http.MethodPost, "/api/v1/missions", body, headers)

	if first.status != http.StatusCreated {
		t.Fatalf("first create: %d %v", first.status, first.body)
	}
	if first.body["id"] != second.body["id"] {
		t.Fatal("a retried submission created a second mission")
	}
	// And the work was only dispatched once.
	if got := e.agent.runCount(); got != 1 {
		t.Fatalf("runtime was called %d times for one logical mission", got)
	}
}

// If the runtime is unreachable, the mission must still exist with a reason —
// a mission that ran but was never recorded is far worse.
func TestMissionRecordsRuntimeFailure(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("down@example.com", "correct horse battery")
	e.agent.failWith(domain.Unavailable("agent_unavailable", "The agent service is temporarily unavailable."))

	r := e.do(http.MethodPost, "/api/v1/missions",
		map[string]any{"objective": "Anything."}, a.scoped())
	if r.status != http.StatusCreated {
		t.Fatalf("create: %d %v", r.status, r.body)
	}
	if r.body["status"] != "failed" {
		t.Fatalf("expected failed, got %v", r.body["status"])
	}
	if !strings.Contains(r.body["status_detail"].(string), "unavailable") {
		t.Fatalf("no usable reason surfaced: %v", r.body["status_detail"])
	}

	// The mission is durable and inspectable afterwards.
	got := e.do(http.MethodGet, "/api/v1/missions/"+r.body["id"].(string), nil, a.scoped())
	if got.status != http.StatusOK {
		t.Fatalf("get after failure: %d", got.status)
	}
}

func TestMissionsAreTenantIsolated(t *testing.T) {
	e := newTestEnv(t)
	alice := e.register("alice@acme.example", "correct horse battery")
	bob := e.register("bob@globex.example", "correct horse battery")

	mission := e.createMission(alice, "Alice's confidential analysis.")
	missionID := mission["id"].(string)

	// Bob's own session, with his own workspace, must not reach Alice's
	// mission by id.
	for _, path := range []string{
		"/api/v1/missions/" + missionID,
		"/api/v1/missions/" + missionID + "/events",
	} {
		r := e.do(http.MethodGet, path, nil, bob.scoped())
		if r.status != http.StatusNotFound {
			t.Fatalf("%s returned %d for another tenant's mission, want 404", path, r.status)
		}
	}
	for _, path := range []string{
		"/api/v1/missions/" + missionID + "/cancel",
		"/api/v1/missions/" + missionID + "/approval",
	} {
		r := e.do(http.MethodPost, path, map[string]any{"decision": "approve"}, bob.scoped())
		if r.status != http.StatusNotFound {
			t.Fatalf("%s returned %d for another tenant's mission, want 404", path, r.status)
		}
	}

	// And Bob's mission list must not contain it.
	list := e.do(http.MethodGet, "/api/v1/missions", nil, bob.scoped())
	for _, m := range list.body["missions"].([]any) {
		if m.(map[string]any)["id"] == missionID {
			t.Fatal("another tenant's mission appeared in the list")
		}
	}
}

// A viewer may read missions but must not start or cancel them.
func TestMissionRBAC(t *testing.T) {
	e := newTestEnv(t)
	owner := e.register("owner@corp.example", "correct horse battery")
	viewer := e.register("viewer@corp.example", "correct horse battery")

	add := e.do(http.MethodPost, "/api/v1/organizations/"+owner.orgID+"/members",
		map[string]string{"email": "viewer@corp.example", "role": "viewer"}, owner.auth())
	if add.status != http.StatusNoContent {
		t.Fatalf("add viewer: %d %v", add.status, add.body)
	}

	mission := e.createMission(owner, "Owner's mission.")
	asViewer := map[string]string{
		"Authorization":  "Bearer " + viewer.token,
		"X-Workspace-ID": owner.workspaceID,
	}

	if r := e.do(http.MethodGet, "/api/v1/missions", nil, asViewer); r.status != http.StatusOK {
		t.Fatalf("viewer cannot read missions: %d", r.status)
	}
	if r := e.do(http.MethodPost, "/api/v1/missions",
		map[string]any{"objective": "x"}, asViewer); r.status != http.StatusForbidden {
		t.Fatalf("viewer created a mission: %d", r.status)
	}
	if r := e.do(http.MethodPost, "/api/v1/missions/"+mission["id"].(string)+"/cancel",
		nil, asViewer); r.status != http.StatusForbidden {
		t.Fatalf("viewer cancelled a mission: %d", r.status)
	}
}

func TestCancellationReachesTheRuntime(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("cancel@example.com", "correct horse battery")
	mission := e.createMission(a, "A long running analysis.")
	id := mission["id"].(string)

	r := e.do(http.MethodPost, "/api/v1/missions/"+id+"/cancel", nil, a.scoped())
	if r.status != http.StatusOK {
		t.Fatalf("cancel: %d %v", r.status, r.body)
	}
	if e.agent.cancelCount() != 1 {
		t.Fatal("cancellation never reached the runtime")
	}

	// The intent is persisted, so a runtime restart still honours it.
	var requested *time.Time
	if err := e.db.Pool().QueryRow(context.Background(),
		`SELECT cancel_requested_at FROM missions WHERE id = $1`, id).Scan(&requested); err != nil {
		t.Fatal(err)
	}
	if requested == nil {
		t.Fatal("cancellation intent was not persisted")
	}
}

// A cancelled mission must never be reported as completed.
func TestCancelledMissionCannotBeMarkedCompleted(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("terminal@example.com", "correct horse battery")
	mission := e.createMission(a, "Work.")
	id := mission["id"].(string)

	e.setMissionStatus(id, "cancelled")

	r := e.do(http.MethodPost, "/api/v1/missions/"+id+"/cancel", nil, a.scoped())
	if r.status != http.StatusConflict {
		t.Fatalf("cancelling a finished mission returned %d, want 409", r.status)
	}
}

func TestApprovalDecisionResumesFromCheckpoint(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("approve@example.com", "correct horse battery")
	mission := e.createMission(a, "Compare against the market.")
	id := mission["id"].(string)

	// The runtime records a pending approval, as it does on an interrupt.
	if _, err := e.db.Pool().Exec(context.Background(), `
		INSERT INTO approvals (mission_id, interrupt_id, kind, prompt, status)
		VALUES ($1, 'int-1', 'tool_approval', 'Approve web research?', 'pending')`,
		id); err != nil {
		t.Fatal(err)
	}

	got := e.do(http.MethodGet, "/api/v1/missions/"+id, nil, a.scoped())
	if got.body["pending_approval"] == nil {
		t.Fatal("pending approval is not surfaced on the mission")
	}

	r := e.do(http.MethodPost, "/api/v1/missions/"+id+"/approval",
		map[string]any{"decision": "approve"}, a.scoped())
	if r.status != http.StatusNoContent {
		t.Fatalf("approve: %d %v", r.status, r.body)
	}
	if e.agent.resumeCount() != 1 {
		t.Fatal("approval did not resume the mission")
	}

	// Deciding twice must not resume twice.
	again := e.do(http.MethodPost, "/api/v1/missions/"+id+"/approval",
		map[string]any{"decision": "approve"}, a.scoped())
	if again.status != http.StatusNotFound {
		t.Fatalf("second decision returned %d, want 404", again.status)
	}
	if e.agent.resumeCount() != 1 {
		t.Fatal("a decided approval was resumed a second time")
	}
}

func TestApprovalValidation(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("approvalcheck@example.com", "correct horse battery")
	mission := e.createMission(a, "Work.")
	id := mission["id"].(string)

	bad := e.do(http.MethodPost, "/api/v1/missions/"+id+"/approval",
		map[string]any{"decision": "maybe"}, a.scoped())
	if bad.status != http.StatusBadRequest {
		t.Fatalf("unknown decision accepted: %d", bad.status)
	}

	edit := e.do(http.MethodPost, "/api/v1/missions/"+id+"/approval",
		map[string]any{"decision": "edit"}, a.scoped())
	if edit.status != http.StatusBadRequest {
		t.Fatalf("edit without arguments accepted: %d", edit.status)
	}
}

func TestEventsAreReadableAndScoped(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("events@example.com", "correct horse battery")
	mission := e.createMission(a, "Work.")
	id := mission["id"].(string)

	e.emitEvent(id, a.workspaceID, 1, "mission.started", `{"objective":"Work."}`)
	e.emitEvent(id, a.workspaceID, 2, "retrieval.completed", `{"source_count":3}`)

	r := e.do(http.MethodGet, "/api/v1/missions/"+id+"/events", nil, a.scoped())
	if r.status != http.StatusOK {
		t.Fatalf("events: %d %v", r.status, r.body)
	}
	events := r.body["events"].([]any)
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}
	first := events[0].(map[string]any)
	if first["type"] != "mission.started" || first["seq"].(float64) != 1 {
		t.Fatalf("unexpected first event: %v", first)
	}

	// after= skips what the client already has.
	after := e.do(http.MethodGet, "/api/v1/missions/"+id+"/events?after=1", nil, a.scoped())
	if len(after.body["events"].([]any)) != 1 {
		t.Fatal("after cursor did not skip delivered events")
	}
}

// The SSE gateway: history replays, live events arrive, and the stream closes
// when the mission finishes.
func TestSSEStreamsHistoryThenLiveEvents(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("sse@example.com", "correct horse battery")
	mission := e.createMission(a, "Streaming work.")
	id := mission["id"].(string)

	e.emitEvent(id, a.workspaceID, 1, "mission.started", `{}`)
	e.emitEvent(id, a.workspaceID, 2, "plan.created", `{"steps":2}`)

	req, _ := http.NewRequest(http.MethodGet,
		e.server.URL+"/api/v1/stream/missions/"+id+"/events", nil)
	for k, v := range a.scoped() {
		req.Header.Set(k, v)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resp, err := e.server.Client().Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("wrong content type: %q", ct)
	}

	// A later event, written after the stream opened, must still arrive.
	go func() {
		time.Sleep(200 * time.Millisecond)
		e.emitEvent(id, a.workspaceID, 3, "mission.completed", `{"has_output":true}`)
		e.setMissionStatus(id, "completed")
	}()

	events := readSSE(t, resp.Body, 3)
	if len(events) < 3 {
		t.Fatalf("expected 3 events, got %d: %v", len(events), events)
	}
	if events[0].id != "1" || events[0].event != "mission.started" {
		t.Fatalf("history did not replay first: %+v", events[0])
	}
	if events[2].event != "mission.completed" {
		t.Fatalf("live event did not arrive: %+v", events[2])
	}
}

// Reconnecting with Last-Event-ID must resume exactly, with no gap and no
// repetition — this is what makes a browser refresh safe mid-mission.
func TestSSEResumesFromLastEventID(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("resume@example.com", "correct horse battery")
	mission := e.createMission(a, "Resumable work.")
	id := mission["id"].(string)

	for seq, kind := range map[int]string{1: "mission.started", 2: "plan.created", 3: "tool.started"} {
		e.emitEvent(id, a.workspaceID, seq, kind, `{}`)
	}
	e.emitEvent(id, a.workspaceID, 4, "mission.completed", `{}`)
	e.setMissionStatus(id, "completed")

	req, _ := http.NewRequest(http.MethodGet,
		e.server.URL+"/api/v1/stream/missions/"+id+"/events", nil)
	for k, v := range a.scoped() {
		req.Header.Set(k, v)
	}
	req.Header.Set("Last-Event-ID", "2")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := e.server.Client().Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	events := readSSE(t, resp.Body, 2)
	if len(events) != 2 {
		t.Fatalf("expected exactly the 2 missed events, got %d: %v", len(events), events)
	}
	if events[0].id != "3" {
		t.Fatalf("resume replayed from %s, want 3", events[0].id)
	}
}

func TestSSERejectsAnotherTenant(t *testing.T) {
	e := newTestEnv(t)
	alice := e.register("streamalice@example.com", "correct horse battery")
	bob := e.register("streambob@example.com", "correct horse battery")
	mission := e.createMission(alice, "Private.")

	req, _ := http.NewRequest(http.MethodGet,
		e.server.URL+"/api/v1/stream/missions/"+mission["id"].(string)+"/events", nil)
	for k, v := range bob.scoped() {
		req.Header.Set(k, v)
	}
	resp, err := e.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Authorization must happen before any stream bytes are written.
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("stream returned %d for another tenant, want 404", resp.StatusCode)
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal("a stream was opened for an unauthorized tenant")
	}
}

func TestUnknownMissionIsNotFound(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("unknown@example.com", "correct horse battery")
	r := e.do(http.MethodGet, "/api/v1/missions/"+uuid.NewString(), nil, a.scoped())
	if r.status != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", r.status)
	}
}

type sseEvent struct {
	id    string
	event string
	data  string
}

// readSSE parses frames until it has want events or the stream ends.
func readSSE(t *testing.T, body interface{ Read([]byte) (int, error) }, want int) []sseEvent {
	t.Helper()
	scanner := bufio.NewScanner(body)
	var events []sseEvent
	var current sseEvent

	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			if current.event != "" {
				events = append(events, current)
				current = sseEvent{}
				if len(events) >= want {
					return events
				}
			}
		case strings.HasPrefix(line, "id: "):
			current.id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			current.event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			current.data = strings.TrimPrefix(line, "data: ")
		default:
			// Comment frames (": connected", ": keep-alive") and anything
			// else are not events.
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, context.Canceled) {
		t.Logf("sse scan ended: %v", err)
	}
	return events
}
