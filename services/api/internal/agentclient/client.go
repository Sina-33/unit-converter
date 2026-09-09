// Package agentclient is the Go side of the service contract with the Python
// agent runtime. It owns request signing, timeouts, bounded retries and
// contract-version negotiation, so no caller has to think about the wire.
package agentclient

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/reqid"
)

// ContractVersion is the version this client speaks. It must match
// packages/contracts/version.json; a contract test asserts that.
const ContractVersion = 1

const (
	headerSignature = "X-AgentOS-Signature"
	headerTimestamp = "X-AgentOS-Timestamp"
	headerRequestID = "X-AgentOS-Request-ID"
)

type Client struct {
	baseURL string
	secret  []byte
	http    *http.Client
	log     *slog.Logger
	now     func() time.Time
}

func New(baseURL, secret string, log *slog.Logger) *Client {
	return &Client{
		baseURL: baseURL,
		secret:  []byte(secret),
		log:     log,
		now:     time.Now,
		http: &http.Client{
			// The runtime accepts missions and returns immediately, so this
			// bounds the acknowledgement, not the mission.
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        20,
				MaxIdleConnsPerHost: 10,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
}

// Policy is the server-resolved execution policy for a mission. Every field is
// decided by the control plane from workspace settings and the request; the
// agent cannot widen any of it.
type Policy struct {
	AllowExternalResearch      bool     `json:"allow_external_research"`
	RequireApprovalForExternal bool     `json:"require_approval_for_external"`
	MaxRetrievalRounds         int      `json:"max_retrieval_rounds,omitempty"`
	DocumentIDs                []string `json:"document_ids,omitempty"`
	GrantedTools               []string `json:"granted_tools,omitempty"`
}

type RunRequest struct {
	ContractVersion int       `json:"contract_version"`
	MissionID       uuid.UUID `json:"mission_id"`
	OrganizationID  uuid.UUID `json:"organization_id"`
	WorkspaceID     uuid.UUID `json:"workspace_id"`
	ThreadID        string    `json:"thread_id"`
	Objective       string    `json:"objective"`
	Policy          Policy    `json:"policy"`
}

type ResumeRequest struct {
	ContractVersion int            `json:"contract_version"`
	MissionID       uuid.UUID      `json:"mission_id"`
	OrganizationID  uuid.UUID      `json:"organization_id"`
	WorkspaceID     uuid.UUID      `json:"workspace_id"`
	ThreadID        string         `json:"thread_id"`
	InterruptID     string         `json:"interrupt_id"`
	Decision        string         `json:"decision"`
	Message         string         `json:"message,omitempty"`
	EditedArgs      map[string]any `json:"edited_args,omitempty"`
	Policy          Policy         `json:"policy"`
}

type Ack struct {
	ContractVersion int    `json:"contract_version"`
	Status          string `json:"status"`
	Accepted        bool   `json:"accepted"`
}

type errorEnvelope struct {
	ContractVersion int `json:"contract_version"`
	Error           struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		Retryable bool   `json:"retryable"`
	} `json:"error"`
}

func (c *Client) Run(ctx context.Context, req RunRequest) (*Ack, error) {
	req.ContractVersion = ContractVersion
	return c.post(ctx, "/internal/v1/missions/run", req)
}

func (c *Client) Resume(ctx context.Context, req ResumeRequest) (*Ack, error) {
	req.ContractVersion = ContractVersion
	return c.post(ctx, fmt.Sprintf("/internal/v1/missions/%s/resume", req.MissionID), req)
}

// Cancel asks the runtime to stop a mission. Cancelling something the runtime
// is not running is not an error: the control plane is the authority on status,
// and cancellation must be idempotent.
func (c *Client) Cancel(ctx context.Context, missionID uuid.UUID) (*Ack, error) {
	return c.post(ctx,
		fmt.Sprintf("/internal/v1/missions/%s/cancel", missionID),
		map[string]any{"contract_version": ContractVersion})
}

func (c *Client) post(ctx context.Context, path string, payload any) (*Ack, error) {
	var ack Ack
	if err := c.postInto(ctx, path, payload, &ack); err != nil {
		return nil, err
	}
	if ack.ContractVersion != 0 && ack.ContractVersion != ContractVersion {
		return nil, domain.Internal("contract_mismatch",
			"The agent service speaks a different protocol version.").
			Wrap(fmt.Errorf("agent returned contract version %d, expected %d",
				ack.ContractVersion, ContractVersion))
	}
	return &ack, nil
}

// postInto is the signed request path. It decodes into dst so callers that
// need more than an acknowledgement (tool discovery, runtime introspection)
// share the same signing, retry and error mapping as mission dispatch.
func (c *Client) postInto(ctx context.Context, path string, payload any, dst any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("agentclient: encode request: %w", err)
	}

	// Bounded retries with backoff. Only transport failures and 5xx are
	// retried: a 4xx is a request bug, and repeating it wastes time and hides
	// the real error.
	const maxAttempts = 3
	delay := 200 * time.Millisecond
	var lastErr error

	for attempt := 0; attempt < maxAttempts; attempt++ {
		payload, retryable, err := c.attempt(ctx, path, body)
		if err == nil {
			if dst == nil {
				return nil
			}
			if err := json.Unmarshal(payload, dst); err != nil {
				return domain.Internal("agent_protocol_error",
					"The agent service returned an unreadable response.").Wrap(err)
			}
			return nil
		}
		lastErr = err
		if !retryable || ctx.Err() != nil {
			return err
		}
		if attempt < maxAttempts-1 {
			c.log.WarnContext(ctx, "agent runtime call failed, retrying",
				"path", path, "attempt", attempt+1, "error", err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
			delay *= 2
		}
	}
	return lastErr
}

// attempt performs one signed request, returning the raw response body plus
// whether the failure is worth retrying.
func (c *Client) attempt(ctx context.Context, path string, body []byte) ([]byte, bool, error) {
	requestID := reqid.From(ctx)
	if requestID == "" {
		requestID = uuid.NewString()
	}
	timestamp := strconv.FormatFloat(float64(c.now().UnixNano())/1e9, 'f', 3, 64)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, false, fmt.Errorf("agentclient: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerTimestamp, timestamp)
	req.Header.Set(headerRequestID, requestID)
	req.Header.Set(headerSignature, Sign(c.secret, timestamp, requestID, body))

	resp, err := c.http.Do(req)
	if err != nil {
		// Transport failures are worth retrying: the runtime may be restarting.
		return nil, true, domain.Unavailable("agent_unavailable",
			"The agent service is temporarily unavailable. Please try again.").Wrap(err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Bounded read: a misbehaving or compromised runtime must not be able to
	// exhaust this process's memory.
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, true, domain.Unavailable("agent_unavailable",
			"The agent service response could not be read.").Wrap(err)
	}

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return payload, false, nil

	case resp.StatusCode >= 500:
		return nil, true, domain.Unavailable("agent_unavailable",
			"The agent service is temporarily unavailable. Please try again.").
			Wrap(fmt.Errorf("agent returned %d: %s", resp.StatusCode, truncate(payload)))

	case resp.StatusCode == http.StatusUnauthorized:
		// A signing failure is a deployment problem, not a user problem.
		return nil, false, domain.Internal("agent_auth_failed",
			"The agent service rejected this request.").
			Wrap(fmt.Errorf("agent rejected service credentials"))

	default:
		var envelope errorEnvelope
		if err := json.Unmarshal(payload, &envelope); err == nil && envelope.Error.Code != "" {
			return nil, envelope.Error.Retryable, domain.Invalid(
				"agent_rejected_request", envelope.Error.Message).
				Wrap(fmt.Errorf("agent error %s", envelope.Error.Code))
		}
		return nil, false, domain.Internal("agent_protocol_error",
			"The agent service returned an unexpected response.").
			Wrap(fmt.Errorf("agent returned %d: %s", resp.StatusCode, truncate(payload)))
	}
}

// Sign produces the HMAC-SHA256 signature over timestamp, request id and body.
// Exported so contract tests can verify it against the Python implementation.
func Sign(secret []byte, timestamp, requestID string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write([]byte(requestID))
	mac.Write([]byte("."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func truncate(b []byte) string {
	const max = 300
	if len(b) > max {
		return string(b[:max]) + "..."
	}
	return string(b)
}
