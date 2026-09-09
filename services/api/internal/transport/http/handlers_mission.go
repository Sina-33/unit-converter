package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/eventstream"
	"github.com/sina-33/agentos/services/api/internal/service"
)

type missionResponse struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	Objective    string  `json:"objective"`
	Status       string  `json:"status"`
	StatusDetail string  `json:"status_detail,omitempty"`
	CreatedAt    string  `json:"created_at"`
	StartedAt    *string `json:"started_at,omitempty"`
	FinishedAt   *string `json:"finished_at,omitempty"`
	Policy       struct {
		AllowExternalResearch bool `json:"allow_external_research"`
		DocumentCount         int  `json:"document_count"`
	} `json:"policy"`
}

func toMission(m *domain.Mission) missionResponse {
	out := missionResponse{
		ID:           m.ID.String(),
		Title:        m.Title,
		Objective:    m.Objective,
		Status:       string(m.Status),
		StatusDetail: m.StatusDetail,
		CreatedAt:    m.CreatedAt.UTC().Format(time.RFC3339),
		StartedAt:    formatTime(m.StartedAt),
		FinishedAt:   formatTime(m.FinishedAt),
	}
	out.Policy.AllowExternalResearch = m.Policy.AllowExternalResearch
	out.Policy.DocumentCount = len(m.Policy.DocumentIDs)
	return out
}

func formatTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

type createMissionRequest struct {
	Objective             string   `json:"objective"`
	Title                 string   `json:"title"`
	DocumentIDs           []string `json:"document_ids"`
	AllowExternalResearch bool     `json:"allow_external_research"`
}

func (s *Server) handleCreateMission(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())

	var req createMissionRequest
	if err := decodeJSON(r, maxJSONBody, &req); err != nil {
		writeError(w, r, s.log, err)
		return
	}

	documentIDs := make([]uuid.UUID, 0, len(req.DocumentIDs))
	for _, raw := range req.DocumentIDs {
		id, err := uuid.Parse(raw)
		if err != nil {
			writeError(w, r, s.log,
				domain.Invalid("invalid_document", "One of the selected documents is invalid."))
			return
		}
		documentIDs = append(documentIDs, id)
	}

	mission, err := s.missions.Create(r.Context(), service.UserFromContext(r.Context()), scope,
		service.CreateMissionInput{
			Objective:             req.Objective,
			Title:                 req.Title,
			DocumentIDs:           documentIDs,
			AllowExternalResearch: req.AllowExternalResearch,
			// Lets a client retry a submission safely after a network failure.
			IdempotencyKey: r.Header.Get("Idempotency-Key"),
		})
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusCreated, toMission(mission))
}

func (s *Server) handleListMissions(w http.ResponseWriter, r *http.Request) {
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
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	page, err := s.missions.List(r.Context(), scope, before, limit)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]missionResponse, 0, len(page.Missions))
	for i := range page.Missions {
		out = append(out, toMission(&page.Missions[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"missions":    out,
		"next_cursor": formatTime(page.NextCursor),
	})
}

func (s *Server) handleGetMission(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, err := uuid.Parse(chi.URLParam(r, "missionID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("mission_not_found", "Mission not found."))
		return
	}
	mission, err := s.missions.Get(r.Context(), scope, missionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}

	approval, err := s.missions.PendingApproval(r.Context(), scope, missionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	response := map[string]any{"mission": toMission(mission)}
	if approval != nil {
		response["pending_approval"] = map[string]any{
			"id":           approval.ID.String(),
			"interrupt_id": approval.InterruptID,
			"kind":         approval.Kind,
			"prompt":       approval.Prompt,
			"created_at":   approval.CreatedAt.UTC().Format(time.RFC3339),
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleCancelMission(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, err := uuid.Parse(chi.URLParam(r, "missionID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("mission_not_found", "Mission not found."))
		return
	}
	mission, err := s.missions.Cancel(r.Context(), service.UserFromContext(r.Context()), scope, missionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, toMission(mission))
}

type approvalDecisionRequest struct {
	Decision   string         `json:"decision"`
	Note       string         `json:"note"`
	EditedArgs map[string]any `json:"edited_args"`
}

func (s *Server) handleDecideApproval(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, err := uuid.Parse(chi.URLParam(r, "missionID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("mission_not_found", "Mission not found."))
		return
	}
	var req approvalDecisionRequest
	if err := decodeJSON(r, maxJSONBody, &req); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	if err := s.missions.DecideApproval(r.Context(), service.UserFromContext(r.Context()), scope,
		service.ApprovalDecisionInput{
			MissionID:  missionID,
			Decision:   req.Decision,
			Note:       req.Note,
			EditedArgs: req.EditedArgs,
		}); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleListEvents serves the event log as a plain paginated read, for clients
// that prefer polling or need history without opening a stream.
func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, err := uuid.Parse(chi.URLParam(r, "missionID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("mission_not_found", "Mission not found."))
		return
	}
	afterSeq, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	events, err := s.missions.Events(r.Context(), scope, missionID, afterSeq, limit)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]map[string]any, 0, len(events))
	for _, e := range events {
		payload := json.RawMessage(e.Payload)
		if len(payload) == 0 {
			payload = json.RawMessage(`{}`)
		}
		out = append(out, map[string]any{
			"seq":        e.Seq,
			"type":       e.Type,
			"payload":    payload,
			"created_at": e.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out})
}

// handleStreamEvents is the SSE gateway.
//
// It is mounted outside the global request timeout, since a live stream is not
// a stuck request. Authorization still happens first: the workspace scope is
// resolved before a single byte is written.
func (s *Server) handleStreamEvents(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, err := uuid.Parse(chi.URLParam(r, "missionID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("mission_not_found", "Mission not found."))
		return
	}

	// Confirm the mission belongs to this workspace before streaming.
	mission, err := s.missions.Get(r.Context(), scope, missionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, r, s.log,
			domain.Internal("streaming_unsupported", "Streaming is not available."))
		return
	}

	// Resume point: the browser's Last-Event-ID, or an explicit ?after=.
	afterSeq := int64(0)
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n >= 0 {
			afterSeq = n
		}
	} else if raw := r.URL.Query().Get("after"); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n >= 0 {
			afterSeq = n
		}
	}

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache, no-transform")
	header.Set("Connection", "keep-alive")
	// Stops nginx buffering the stream into uselessness.
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Tell the client how long to wait before reconnecting, and confirm the
	// stream is open even if no events follow immediately.
	_, _ = fmt.Fprintf(w, "retry: 3000\n\n")
	_, _ = fmt.Fprintf(w, ": connected to mission %s\n\n", mission.ID)
	flusher.Flush()

	ctx := r.Context()
	emit := func(msg eventstream.Message) error {
		// The SSE id is the mission sequence, which is what makes
		// Last-Event-ID resume exact.
		if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n",
			msg.Seq, msg.Type, msg.Payload); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	isDone := func(c context.Context) (bool, error) {
		current, err := s.missions.Get(c, scope, missionID)
		if err != nil {
			return false, err
		}
		return current.Status.IsTerminal(), nil
	}

	// Heartbeats keep proxies from closing an idle stream.
	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	go func() {
		for {
			select {
			case <-streamCtx.Done():
				return
			case <-heartbeat.C:
				// A comment frame: valid SSE, ignored by EventSource.
				if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
					cancelStream()
					return
				}
				flusher.Flush()
			}
		}
	}()

	if err := s.streams.Stream(streamCtx, scope.Workspace.ID, missionID, afterSeq, emit, isDone); err != nil &&
		streamCtx.Err() == nil {
		s.log.ErrorContext(ctx, "event stream failed",
			"mission_id", missionID, "error", err)
	}
}
