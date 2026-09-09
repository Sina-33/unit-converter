package agentclient_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/agentclient"
	"github.com/sina-33/agentos/services/api/internal/domain"
)

const secret = "0123456789abcdef0123456789abcdef"

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

func runRequest() agentclient.RunRequest {
	return agentclient.RunRequest{
		MissionID:      uuid.New(),
		OrganizationID: uuid.New(),
		WorkspaceID:    uuid.New(),
		ThreadID:       "thread-1",
		Objective:      "Review the proposal.",
		Policy: agentclient.Policy{
			AllowExternalResearch:      true,
			RequireApprovalForExternal: true,
			MaxRetrievalRounds:         6,
		},
	}
}

// The wire payload is what the Python runtime validates against the shared
// schema, so the version has to be on it — not merely in a Go constant.
func TestRequestCarriesContractVersionAndPolicy(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &captured)
		writeAck(w)
	}))
	defer server.Close()

	client := agentclient.New(server.URL, secret, testLogger())
	if _, err := client.Run(context.Background(), runRequest()); err != nil {
		t.Fatal(err)
	}

	if captured["contract_version"].(float64) != agentclient.ContractVersion {
		t.Fatalf("wire payload declared version %v", captured["contract_version"])
	}
	policy := captured["policy"].(map[string]any)
	if policy["allow_external_research"] != true || policy["require_approval_for_external"] != true {
		t.Fatalf("policy did not survive serialisation: %v", policy)
	}
}

// Every request must be signed over its exact body, so the runtime can detect
// tampering and reject anything unsigned.
func TestRequestsAreSigned(t *testing.T) {
	var verified atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		timestamp := r.Header.Get("X-AgentOS-Timestamp")
		requestID := r.Header.Get("X-AgentOS-Request-ID")
		signature := r.Header.Get("X-AgentOS-Signature")

		if timestamp == "" || requestID == "" || signature == "" {
			t.Error("a signature header was missing")
		}
		if expected := agentclient.Sign([]byte(secret), timestamp, requestID, body); expected != signature {
			t.Errorf("signature mismatch: got %s want %s", signature, expected)
		}
		// The timestamp must be a usable epoch, or the runtime's skew check
		// can never pass.
		if ts, err := strconv.ParseFloat(timestamp, 64); err != nil || ts <= 0 {
			t.Errorf("unusable timestamp %q", timestamp)
		}
		verified.Store(true)
		writeAck(w)
	}))
	defer server.Close()

	client := agentclient.New(server.URL, secret, testLogger())
	if _, err := client.Run(context.Background(), runRequest()); err != nil {
		t.Fatal(err)
	}
	if !verified.Load() {
		t.Fatal("the server never saw a request")
	}
}

func TestSignatureCoversTheBody(t *testing.T) {
	sig := agentclient.Sign([]byte(secret), "1", "r", []byte(`{"workspace":"mine"}`))
	other := agentclient.Sign([]byte(secret), "1", "r", []byte(`{"workspace":"yours"}`))
	if sig == other {
		t.Fatal("signature does not depend on the body")
	}
	// Field boundaries must not be shiftable.
	if agentclient.Sign([]byte(secret), "1", "ab", []byte("c")) ==
		agentclient.Sign([]byte(secret), "1", "a", []byte("bc")) {
		t.Fatal("field boundaries can be shifted")
	}
}

// A transient failure should be retried; the mission should not be lost to one
// unlucky restart of the runtime.
func TestServerErrorsAreRetried(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		writeAck(w)
	}))
	defer server.Close()

	client := agentclient.New(server.URL, secret, testLogger())
	if _, err := client.Run(context.Background(), runRequest()); err != nil {
		t.Fatalf("retries did not recover: %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}
}

// A 4xx is a request bug. Repeating it wastes time and hides the real error.
func TestClientErrorsAreNotRetried(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"contract_version":1,"error":{"code":"invalid_request","message":"An objective is required."}}`))
	}))
	defer server.Close()

	client := agentclient.New(server.URL, secret, testLogger())
	_, err := client.Run(context.Background(), runRequest())
	if err == nil {
		t.Fatal("a rejected request reported success")
	}
	if attempts.Load() != 1 {
		t.Fatalf("a 4xx was retried %d times", attempts.Load())
	}
	// The runtime's user-safe message must reach the caller.
	if got := domain.AsError(err).Message; got != "An objective is required." {
		t.Fatalf("error message was lost: %q", got)
	}
}

func TestRetriesAreBounded(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	client := agentclient.New(server.URL, secret, testLogger())
	if _, err := client.Run(context.Background(), runRequest()); err == nil {
		t.Fatal("expected failure after exhausting retries")
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected exactly 3 attempts, got %d", attempts.Load())
	}
}

func TestUnavailableRuntimeYieldsAUserSafeError(t *testing.T) {
	// A closed port: the runtime is down.
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	client := agentclient.New(url, secret, testLogger())
	_, err := client.Run(context.Background(), runRequest())
	if err == nil {
		t.Fatal("expected an error against a dead runtime")
	}
	de := domain.AsError(err)
	if de.Kind != domain.KindUnavailable {
		t.Fatalf("expected an unavailable error, got %s", de.Kind)
	}
	// No connection strings or stack detail in what a user might see.
	if de.Message == "" || len(de.Message) > 120 {
		t.Fatalf("unhelpful user message: %q", de.Message)
	}
}

// A runtime speaking a different contract version must be refused rather than
// interpreted, since the same field names may mean something else.
func TestContractVersionMismatchIsRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"contract_version":99,"status":"running","accepted":true}`))
	}))
	defer server.Close()

	client := agentclient.New(server.URL, secret, testLogger())
	_, err := client.Run(context.Background(), runRequest())
	if err == nil {
		t.Fatal("a mismatched contract version was accepted")
	}
	if domain.AsError(err).Code != "contract_mismatch" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCancelIsAddressedToTheMission(t *testing.T) {
	missionID := uuid.New()
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		writeAck(w)
	}))
	defer server.Close()

	client := agentclient.New(server.URL, secret, testLogger())
	if _, err := client.Cancel(context.Background(), missionID); err != nil {
		t.Fatal(err)
	}
	if want := "/internal/v1/missions/" + missionID.String() + "/cancel"; path != want {
		t.Fatalf("cancel went to %q, want %q", path, want)
	}
}

// A cancelled caller context must stop the retry loop promptly.
func TestContextCancellationStopsRetries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	client := agentclient.New(server.URL, secret, testLogger())
	start := time.Now()
	if _, err := client.Run(ctx, runRequest()); err == nil {
		t.Fatal("expected failure with a cancelled context")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("cancellation took %v to take effect", elapsed)
	}
}

func writeAck(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"contract_version":1,"status":"running","accepted":true}`))
}
