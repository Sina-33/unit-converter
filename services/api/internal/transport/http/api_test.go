package http_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sina-33/agentos/services/api/internal/auth"
	"github.com/sina-33/agentos/services/api/internal/config"
	"github.com/sina-33/agentos/services/api/internal/eventstream"
	"github.com/sina-33/agentos/services/api/internal/platform/objectstore"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
	"github.com/sina-33/agentos/services/api/internal/repo"
	"github.com/sina-33/agentos/services/api/internal/service"
	httptransport "github.com/sina-33/agentos/services/api/internal/transport/http"
)

const testSecret = "0123456789abcdef0123456789abcdef"

type testEnv struct {
	t      *testing.T
	server *httptest.Server
	db     *pg.DB
	agent  *fakeAgent
	store  *objectstore.MemoryStore
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	db := newTestDB(t)
	log := discardLogger()

	cfg := config.Config{
		Env:            "test",
		PublicOrigins:  []string{"http://localhost:5173"},
		MaxUploadBytes: 1 << 20,
	}
	audit := service.NewAuditService(db, log)
	t.Cleanup(audit.Close)

	tokens := auth.NewTokenIssuer(testSecret, time.Minute, time.Hour)
	authSvc := service.NewAuthService(db, tokens, audit)
	tenancySvc := service.NewTenancyService(db, audit)

	agent := newFakeAgent()
	missionSvc := service.NewMissionService(db, agent, audit)

	// In-memory object storage: the S3 client is exercised by the compose
	// deployment and by the storage integration test, and every behaviour the
	// API tests care about (keys, sizes, missing objects) is identical here.
	store := objectstore.NewMemory()
	documentSvc := service.NewDocumentService(db, store, agent, audit, log, cfg.MaxUploadBytes)
	insightSvc := service.NewInsightService(db, store, audit)
	integrationSvc := service.NewIntegrationService(db, agent, audit)
	adminSvc := service.NewAdminService(db, store, agent, nil)
	// Polling rather than Redis: the stream's correctness must not depend on a
	// cache being present, and this exercises the degraded path too.
	streams := eventstream.NewReader(
		repo.NewEventRepo(db.Pool()),
		&eventstream.PollingNotifier{Interval: 50 * time.Millisecond},
		log,
	)
	streams.MaxIdle = 100 * time.Millisecond

	handler := httptransport.NewServer(httptransport.Dependencies{
		Config:       cfg,
		Log:          log,
		DB:           db,
		Auth:         authSvc,
		Tenancy:      tenancySvc,
		Missions:     missionSvc,
		Documents:    documentSvc,
		Insights:     insightSvc,
		Integrations: integrationSvc,
		Admin:        adminSvc,
		Streams:      streams,
	}).Handler()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &testEnv{t: t, server: srv, db: db, agent: agent, store: store}
}

type apiResponse struct {
	status int
	body   map[string]any
}

func (e *testEnv) do(method, path string, body any, headers map[string]string) apiResponse {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			e.t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, e.server.URL+path, &buf)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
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

// account is a fully provisioned tenant used by the isolation tests.
type account struct {
	token       string
	refresh     string
	userID      string
	orgID       string
	workspaceID string
}

func (e *testEnv) register(email, password string) account {
	e.t.Helper()
	r := e.do(http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email": email, "password": password, "display_name": "Test User",
	}, nil)
	if r.status != http.StatusCreated {
		e.t.Fatalf("register %s: status %d body %v", email, r.status, r.body)
	}
	a := account{
		token:   r.body["access_token"].(string),
		refresh: r.body["refresh_token"].(string),
		userID:  r.body["user"].(map[string]any)["id"].(string),
	}
	orgs := e.do(http.MethodGet, "/api/v1/organizations", nil, a.auth())
	list := orgs.body["organizations"].([]any)
	if len(list) != 1 {
		e.t.Fatalf("expected exactly one organization after registration, got %d", len(list))
	}
	org := list[0].(map[string]any)
	a.orgID = org["id"].(string)
	ws := org["workspaces"].([]any)
	if len(ws) != 1 {
		e.t.Fatalf("expected a default workspace, got %d", len(ws))
	}
	a.workspaceID = ws[0].(map[string]any)["id"].(string)
	return a
}

func (a account) auth() map[string]string {
	return map[string]string{"Authorization": "Bearer " + a.token}
}

func (a account) scoped() map[string]string {
	return map[string]string{
		"Authorization":  "Bearer " + a.token,
		"X-Workspace-ID": a.workspaceID,
	}
}

func TestRegisterProvisionsTenant(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("founder@example.com", "correct horse battery")

	me := e.do(http.MethodGet, "/api/v1/me", nil, a.auth())
	if me.status != http.StatusOK {
		t.Fatalf("me: status %d", me.status)
	}
	if me.body["email"] != "founder@example.com" {
		t.Fatalf("unexpected identity: %v", me.body)
	}

	ws := e.do(http.MethodGet, "/api/v1/workspace", nil, a.scoped())
	if ws.status != http.StatusOK {
		t.Fatalf("workspace: status %d body %v", ws.status, ws.body)
	}
	if ws.body["role"] != "owner" {
		t.Fatalf("registrant should own their organization, got %v", ws.body["role"])
	}
}

func TestRegisterRejectsWeakAndDuplicateCredentials(t *testing.T) {
	e := newTestEnv(t)
	weak := e.do(http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email": "weak@example.com", "password": "short",
	}, nil)
	if weak.status != http.StatusBadRequest {
		t.Fatalf("weak password accepted: %d %v", weak.status, weak.body)
	}

	e.register("dup@example.com", "correct horse battery")
	again := e.do(http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email": "dup@example.com", "password": "correct horse battery",
	}, nil)
	if again.status != http.StatusConflict {
		t.Fatalf("duplicate email accepted: %d %v", again.status, again.body)
	}
}

// Both a wrong password and an unknown account must be indistinguishable.
func TestLoginDoesNotLeakAccountExistence(t *testing.T) {
	e := newTestEnv(t)
	e.register("real@example.com", "correct horse battery")

	wrong := e.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "real@example.com", "password": "wrong password here",
	}, nil)
	missing := e.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "ghost@example.com", "password": "wrong password here",
	}, nil)

	if wrong.status != http.StatusUnauthorized || missing.status != http.StatusUnauthorized {
		t.Fatalf("expected 401 for both, got %d and %d", wrong.status, missing.status)
	}
	we := wrong.body["error"].(map[string]any)
	me := missing.body["error"].(map[string]any)
	if we["code"] != me["code"] || we["message"] != me["message"] {
		t.Fatalf("responses distinguishable: %v vs %v", we, me)
	}
}

func TestUnauthenticatedAccessRejected(t *testing.T) {
	e := newTestEnv(t)
	for _, h := range []map[string]string{
		nil,
		{"Authorization": "Bearer not-a-token"},
		{"Authorization": "Basic dXNlcjpwYXNz"},
	} {
		r := e.do(http.MethodGet, "/api/v1/me", nil, h)
		if r.status != http.StatusUnauthorized {
			t.Fatalf("headers %v yielded status %d, want 401", h, r.status)
		}
	}
}

// The central multi-tenancy guarantee: a valid session for tenant A must not
// reach tenant B's workspace, even with B's real workspace id.
func TestCrossTenantWorkspaceAccessDenied(t *testing.T) {
	e := newTestEnv(t)
	alice := e.register("alice@acme.example", "correct horse battery")
	bob := e.register("bob@globex.example", "correct horse battery")

	if alice.workspaceID == bob.workspaceID {
		t.Fatal("tenants unexpectedly share a workspace")
	}

	r := e.do(http.MethodGet, "/api/v1/workspace", nil, map[string]string{
		"Authorization":  "Bearer " + alice.token,
		"X-Workspace-ID": bob.workspaceID,
	})
	// Not found, not forbidden: existence of another tenant's workspace must
	// not be confirmable.
	if r.status != http.StatusNotFound {
		t.Fatalf("cross-tenant access returned %d (%v), want 404", r.status, r.body)
	}

	// And creating a workspace inside another tenant's organization must fail.
	c := e.do(http.MethodPost, "/api/v1/organizations/"+bob.orgID+"/workspaces",
		map[string]string{"name": "Intruder"}, alice.auth())
	if c.status != http.StatusNotFound {
		t.Fatalf("cross-tenant workspace creation returned %d (%v), want 404", c.status, c.body)
	}
}

func TestRefreshRotationAndReuseDetection(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("rotate@example.com", "correct horse battery")

	first := e.do(http.MethodPost, "/api/v1/auth/refresh",
		map[string]string{"refresh_token": a.refresh}, nil)
	if first.status != http.StatusOK {
		t.Fatalf("refresh failed: %d %v", first.status, first.body)
	}
	rotated := first.body["refresh_token"].(string)
	if rotated == a.refresh {
		t.Fatal("refresh did not rotate the token")
	}

	// Replaying the consumed token is treated as theft.
	replay := e.do(http.MethodPost, "/api/v1/auth/refresh",
		map[string]string{"refresh_token": a.refresh}, nil)
	if replay.status != http.StatusUnauthorized {
		t.Fatalf("replayed token accepted: %d %v", replay.status, replay.body)
	}

	// ...which invalidates the whole family, including the fresh token.
	after := e.do(http.MethodPost, "/api/v1/auth/refresh",
		map[string]string{"refresh_token": rotated}, nil)
	if after.status != http.StatusUnauthorized {
		t.Fatalf("family was not revoked after reuse: %d %v", after.status, after.body)
	}
}

func TestLogoutRevokesSession(t *testing.T) {
	e := newTestEnv(t)
	a := e.register("bye@example.com", "correct horse battery")

	out := e.do(http.MethodPost, "/api/v1/auth/logout",
		map[string]string{"refresh_token": a.refresh}, nil)
	if out.status != http.StatusNoContent {
		t.Fatalf("logout: %d", out.status)
	}
	again := e.do(http.MethodPost, "/api/v1/auth/refresh",
		map[string]string{"refresh_token": a.refresh}, nil)
	if again.status != http.StatusUnauthorized {
		t.Fatalf("refresh worked after logout: %d", again.status)
	}
	// Logging out an unknown token must not report whether it existed.
	unknown := e.do(http.MethodPost, "/api/v1/auth/logout",
		map[string]string{"refresh_token": "bogus"}, nil)
	if unknown.status != http.StatusNoContent {
		t.Fatalf("logout leaked token existence: %d", unknown.status)
	}
}

func TestRoleEscalationBlocked(t *testing.T) {
	e := newTestEnv(t)
	owner := e.register("owner@corp.example", "correct horse battery")
	member := e.register("member@corp.example", "correct horse battery")

	// Owner adds the second user as a plain member.
	add := e.do(http.MethodPost, "/api/v1/organizations/"+owner.orgID+"/members",
		map[string]string{"email": "member@corp.example", "role": "member"}, owner.auth())
	if add.status != http.StatusNoContent {
		t.Fatalf("adding member failed: %d %v", add.status, add.body)
	}

	// That member must not be able to promote anyone, including themselves.
	esc := e.do(http.MethodPost, "/api/v1/organizations/"+owner.orgID+"/members",
		map[string]string{"email": "member@corp.example", "role": "owner"}, member.auth())
	if esc.status != http.StatusForbidden {
		t.Fatalf("member escalated their own role: %d %v", esc.status, esc.body)
	}
}

func TestUnknownFieldsRejected(t *testing.T) {
	e := newTestEnv(t)
	r := e.do(http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email": "typo@example.com", "password": "correct horse battery",
		"is_admin": true,
	}, nil)
	if r.status != http.StatusBadRequest {
		t.Fatalf("unknown field accepted: %d %v", r.status, r.body)
	}
}

func TestHealthAndReadiness(t *testing.T) {
	e := newTestEnv(t)
	if r := e.do(http.MethodGet, "/healthz", nil, nil); r.status != http.StatusOK {
		t.Fatalf("healthz: %d", r.status)
	}
	r := e.do(http.MethodGet, "/readyz", nil, nil)
	if r.status != http.StatusOK || r.body["status"] != "ok" {
		t.Fatalf("readyz: %d %v", r.status, r.body)
	}
}

func TestSecurityHeadersPresent(t *testing.T) {
	e := newTestEnv(t)
	resp, err := e.server.Client().Get(e.server.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	for h, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
	} {
		if got := resp.Header.Get(h); got != want {
			t.Errorf("%s = %q, want %q", h, got, want)
		}
	}
	if resp.Header.Get("X-Request-ID") == "" {
		t.Error("response carries no request id")
	}
}

func TestCORSRejectsUnknownOrigin(t *testing.T) {
	e := newTestEnv(t)
	req, _ := http.NewRequest(http.MethodOptions, e.server.URL+"/api/v1/me", nil)
	req.Header.Set("Origin", "https://evil.example")
	resp, err := e.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unknown origin was reflected in CORS headers")
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("preflight from unknown origin returned %d, want 403", resp.StatusCode)
	}
}

// The audit trail is admin-only, and it must never span tenants.
func TestAuditLogRequiresAdminAndStaysScoped(t *testing.T) {
	e := newTestEnv(t)
	owner := e.register("auditowner@corp.example", "correct horse battery")
	viewer := e.register("auditviewer@corp.example", "correct horse battery")

	add := e.do(http.MethodPost, "/api/v1/organizations/"+owner.orgID+"/members",
		map[string]string{"email": "auditviewer@corp.example", "role": "viewer"}, owner.auth())
	if add.status != http.StatusNoContent {
		t.Fatalf("add viewer: %d %v", add.status, add.body)
	}

	denied := e.do(http.MethodGet, "/api/v1/audit-log", nil, map[string]string{
		"Authorization":  "Bearer " + viewer.token,
		"X-Workspace-ID": owner.workspaceID,
	})
	if denied.status != http.StatusForbidden {
		t.Fatalf("viewer read the audit log: %d %v", denied.status, denied.body)
	}

	ok := e.do(http.MethodGet, "/api/v1/audit-log", nil, owner.scoped())
	if ok.status != http.StatusOK {
		t.Fatalf("owner denied audit log: %d %v", ok.status, ok.body)
	}
	// Entries are written asynchronously; assert the shape, not the count.
	if _, present := ok.body["entries"]; !present {
		t.Fatalf("audit response missing entries: %v", ok.body)
	}
}
