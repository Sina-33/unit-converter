package http

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/service"
)

type evidenceResponse struct {
	ID          string   `json:"id"`
	SourceKind  string   `json:"source_kind"`
	Filename    string   `json:"filename,omitempty"`
	Section     string   `json:"section,omitempty"`
	PageStart   *int     `json:"page_start,omitempty"`
	PageEnd     *int     `json:"page_end,omitempty"`
	Excerpt     string   `json:"excerpt"`
	URL         string   `json:"url,omitempty"`
	Title       string   `json:"title,omitempty"`
	PublishedAt *string  `json:"published_at,omitempty"`
	Score       *float64 `json:"retrieval_score,omitempty"`
	DocumentID  string   `json:"document_id,omitempty"`
	ChunkID     string   `json:"chunk_id,omitempty"`
	CreatedAt   string   `json:"created_at"`
}

func toEvidence(e *domain.Evidence) evidenceResponse {
	out := evidenceResponse{
		ID:          e.ID.String(),
		SourceKind:  e.SourceKind,
		Filename:    e.Filename,
		Section:     e.Section,
		PageStart:   e.PageStart,
		PageEnd:     e.PageEnd,
		Excerpt:     e.Excerpt,
		URL:         e.URL,
		Title:       e.Title,
		PublishedAt: formatTime(e.PublishedAt),
		Score:       e.RetrievalScore,
		CreatedAt:   e.CreatedAt.UTC().Format(time.RFC3339),
	}
	if e.DocumentID != nil {
		out.DocumentID = e.DocumentID.String()
	}
	if e.ChunkID != nil {
		out.ChunkID = e.ChunkID.String()
	}
	return out
}

func (s *Server) handleMissionEvidence(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, ok := missionIDParam(w, r, s)
	if !ok {
		return
	}
	records, err := s.insights.Evidence(r.Context(), scope, missionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]evidenceResponse, 0, len(records))
	for i := range records {
		out = append(out, toEvidence(&records[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"evidence": out})
}

type claimResponse struct {
	ID          string   `json:"id"`
	Text        string   `json:"text"`
	Importance  string   `json:"importance"`
	State       string   `json:"state"`
	Rationale   string   `json:"rationale,omitempty"`
	Confidence  *float64 `json:"confidence,omitempty"`
	EvidenceIDs []string `json:"evidence_ids"`
	VerifiedAt  *string  `json:"verified_at,omitempty"`
}

func (s *Server) handleMissionClaims(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, ok := missionIDParam(w, r, s)
	if !ok {
		return
	}
	claims, err := s.insights.Claims(r.Context(), scope, missionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]claimResponse, 0, len(claims))
	for _, c := range claims {
		ids := make([]string, 0, len(c.EvidenceIDs))
		for _, id := range c.EvidenceIDs {
			ids = append(ids, id.String())
		}
		out = append(out, claimResponse{
			ID:          c.ID.String(),
			Text:        c.Text,
			Importance:  c.Importance,
			State:       string(c.State),
			Rationale:   c.Rationale,
			Confidence:  c.Confidence,
			EvidenceIDs: ids,
			VerifiedAt:  formatTime(c.VerifiedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"claims": out})
}

type reportResponse struct {
	ID           string          `json:"id"`
	MissionID    string          `json:"mission_id"`
	Kind         string          `json:"kind"`
	Title        string          `json:"title"`
	BodyMarkdown string          `json:"body_markdown"`
	Structured   json.RawMessage `json:"structured,omitempty"`
	CreatedAt    string          `json:"created_at"`
}

func toReport(rep *domain.Report) reportResponse {
	out := reportResponse{
		ID:           rep.ID.String(),
		MissionID:    rep.MissionID.String(),
		Kind:         rep.Kind,
		Title:        rep.Title,
		BodyMarkdown: rep.BodyMarkdown,
		CreatedAt:    rep.CreatedAt.UTC().Format(time.RFC3339),
	}
	if len(rep.Structured) > 0 {
		out.Structured = json.RawMessage(rep.Structured)
	}
	return out
}

func (s *Server) handleMissionReports(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, ok := missionIDParam(w, r, s)
	if !ok {
		return
	}
	reports, err := s.insights.MissionReports(r.Context(), scope, missionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]reportResponse, 0, len(reports))
	for i := range reports {
		out = append(out, toReport(&reports[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"reports": out})
}

func (s *Server) handleListReports(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))

	reports, total, err := s.insights.Reports(r.Context(), scope, limit, max(offset, 0))
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]reportResponse, 0, len(reports))
	for i := range reports {
		out = append(out, toReport(&reports[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"reports": out, "total": total})
}

func (s *Server) handleGetReport(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	id, err := uuid.Parse(chi.URLParam(r, "reportID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("report_not_found", "That report does not exist."))
		return
	}
	rep, err := s.insights.Report(r.Context(), scope, id)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, toReport(rep))
}

type artifactResponse struct {
	ID        string `json:"id"`
	MissionID string `json:"mission_id"`
	ReportID  string `json:"report_id,omitempty"`
	Filename  string `json:"filename"`
	MimeType  string `json:"mime_type"`
	SizeBytes int64  `json:"size_bytes"`
	CreatedAt string `json:"created_at"`
}

func toArtifact(a *domain.Artifact) artifactResponse {
	out := artifactResponse{
		ID:        a.ID.String(),
		MissionID: a.MissionID.String(),
		Filename:  a.Filename,
		MimeType:  a.MimeType,
		SizeBytes: a.SizeBytes,
		CreatedAt: a.CreatedAt.UTC().Format(time.RFC3339),
	}
	if a.ReportID != nil {
		out.ReportID = a.ReportID.String()
	}
	return out
}

func (s *Server) handleMissionArtifacts(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, ok := missionIDParam(w, r, s)
	if !ok {
		return
	}
	artifacts, err := s.insights.MissionArtifacts(r.Context(), scope, missionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]artifactResponse, 0, len(artifacts))
	for i := range artifacts {
		out = append(out, toArtifact(&artifacts[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": out})
}

func (s *Server) handleListArtifacts(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))

	artifacts, total, err := s.insights.Artifacts(r.Context(), scope, limit, max(offset, 0))
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]artifactResponse, 0, len(artifacts))
	for i := range artifacts {
		out = append(out, toArtifact(&artifacts[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": out, "total": total})
}

func (s *Server) handleDownloadArtifact(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	id, err := uuid.Parse(chi.URLParam(r, "artifactID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("artifact_not_found", "That file does not exist."))
		return
	}
	body, artifact, err := s.insights.DownloadArtifact(
		r.Context(), service.UserFromContext(r.Context()), scope, id)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	defer func() { _ = body.Close() }()

	writeAttachment(w, artifact.Filename, artifact.MimeType, artifact.SizeBytes)
	if _, err := io.Copy(w, body); err != nil {
		s.log.WarnContext(r.Context(), "artifact download interrupted",
			"artifact_id", artifact.ID, "error", err)
	}
}

type agentRunResponse struct {
	ID         string  `json:"id"`
	ParentID   string  `json:"parent_id,omitempty"`
	AgentName  string  `json:"agent_name"`
	AgentKind  string  `json:"agent_kind"`
	Task       string  `json:"task,omitempty"`
	Status     string  `json:"status"`
	Model      string  `json:"model,omitempty"`
	Error      string  `json:"error,omitempty"`
	StartedAt  string  `json:"started_at"`
	FinishedAt *string `json:"finished_at,omitempty"`
}

func (s *Server) handleMissionAgentRuns(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, ok := missionIDParam(w, r, s)
	if !ok {
		return
	}
	runs, err := s.insights.AgentRuns(r.Context(), scope, missionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]agentRunResponse, 0, len(runs))
	for _, run := range runs {
		item := agentRunResponse{
			ID:         run.ID.String(),
			AgentName:  run.AgentName,
			AgentKind:  run.AgentKind,
			Task:       run.Task,
			Status:     run.Status,
			Model:      run.Model,
			Error:      run.Error,
			StartedAt:  run.StartedAt.UTC().Format(time.RFC3339),
			FinishedAt: formatTime(run.FinishedAt),
		}
		if run.ParentID != nil {
			item.ParentID = run.ParentID.String()
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"agent_runs": out})
}

type toolCallResponse struct {
	ID         string          `json:"id"`
	ToolName   string          `json:"tool_name"`
	Source     string          `json:"source"`
	Arguments  json.RawMessage `json:"arguments,omitempty"`
	Result     string          `json:"result_summary,omitempty"`
	Status     string          `json:"status"`
	Error      string          `json:"error,omitempty"`
	DurationMS *int            `json:"duration_ms,omitempty"`
	StartedAt  string          `json:"started_at"`
}

func (s *Server) handleMissionToolCalls(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, ok := missionIDParam(w, r, s)
	if !ok {
		return
	}
	calls, err := s.insights.ToolCalls(r.Context(), scope, missionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]toolCallResponse, 0, len(calls))
	for _, c := range calls {
		item := toolCallResponse{
			ID:         c.ID.String(),
			ToolName:   c.ToolName,
			Source:     c.Source,
			Result:     c.ResultSummary,
			Status:     c.Status,
			Error:      c.Error,
			DurationMS: c.DurationMS,
			StartedAt:  c.StartedAt.UTC().Format(time.RFC3339),
		}
		if len(c.Arguments) > 0 {
			item.Arguments = json.RawMessage(c.Arguments)
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"tool_calls": out})
}

type retrievalResultResponse struct {
	Rank         int      `json:"rank"`
	ChunkID      string   `json:"chunk_id,omitempty"`
	Filename     string   `json:"filename,omitempty"`
	Section      string   `json:"section,omitempty"`
	PageStart    *int     `json:"page_start,omitempty"`
	VectorRank   *int     `json:"vector_rank,omitempty"`
	LexicalRank  *int     `json:"lexical_rank,omitempty"`
	VectorScore  *float64 `json:"vector_score,omitempty"`
	LexicalScore *float64 `json:"lexical_score,omitempty"`
	FusionScore  float64  `json:"fusion_score"`
	RerankScore  *float64 `json:"rerank_score,omitempty"`
	Selected     bool     `json:"selected"`
	Excerpt      string   `json:"excerpt,omitempty"`
}

type retrievalRunResponse struct {
	ID             string                    `json:"id"`
	MissionID      string                    `json:"mission_id,omitempty"`
	Round          int                       `json:"round"`
	OriginalQuery  string                    `json:"original_query"`
	RewrittenQuery string                    `json:"rewritten_query,omitempty"`
	SubQueries     []string                  `json:"sub_queries"`
	Strategy       string                    `json:"strategy"`
	Reranker       string                    `json:"reranker,omitempty"`
	VectorHits     int                       `json:"vector_hits"`
	LexicalHits    int                       `json:"lexical_hits"`
	SelectedCount  int                       `json:"selected_count"`
	Sufficient     *bool                     `json:"sufficient,omitempty"`
	LatencyMS      *int                      `json:"latency_ms,omitempty"`
	CreatedAt      string                    `json:"created_at"`
	Results        []retrievalResultResponse `json:"results"`
}

func toRetrievalRun(run *domain.RetrievalRun) retrievalRunResponse {
	out := retrievalRunResponse{
		ID:             run.ID.String(),
		Round:          run.Round,
		OriginalQuery:  run.OriginalQuery,
		RewrittenQuery: run.RewrittenQuery,
		SubQueries:     run.SubQueries,
		Strategy:       run.Strategy,
		Reranker:       run.Reranker,
		VectorHits:     run.VectorHits,
		LexicalHits:    run.LexicalHits,
		SelectedCount:  run.SelectedCount,
		Sufficient:     run.Sufficient,
		LatencyMS:      run.LatencyMS,
		CreatedAt:      run.CreatedAt.UTC().Format(time.RFC3339),
		Results:        make([]retrievalResultResponse, 0, len(run.Results)),
	}
	if out.SubQueries == nil {
		out.SubQueries = []string{}
	}
	if run.MissionID != nil {
		out.MissionID = run.MissionID.String()
	}
	for _, res := range run.Results {
		item := retrievalResultResponse{
			Rank:         res.Rank,
			Filename:     res.Filename,
			Section:      res.Section,
			PageStart:    res.PageStart,
			VectorRank:   res.VectorRank,
			LexicalRank:  res.LexicalRank,
			VectorScore:  res.VectorScore,
			LexicalScore: res.LexicalScore,
			FusionScore:  res.FusionScore,
			RerankScore:  res.RerankScore,
			Selected:     res.Selected,
			Excerpt:      res.Excerpt,
		}
		if res.ChunkID != nil {
			item.ChunkID = res.ChunkID.String()
		}
		out.Results = append(out.Results, item)
	}
	return out
}

func (s *Server) handleMissionRetrievals(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	missionID, ok := missionIDParam(w, r, s)
	if !ok {
		return
	}
	runs, err := s.insights.RetrievalRuns(r.Context(), scope, missionID)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]retrievalRunResponse, 0, len(runs))
	for i := range runs {
		out = append(out, toRetrievalRun(&runs[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"retrieval_runs": out})
}

func (s *Server) handleWorkspaceRetrievals(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	runs, err := s.insights.WorkspaceRetrievalRuns(r.Context(), scope, limit)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	out := make([]retrievalRunResponse, 0, len(runs))
	for i := range runs {
		out = append(out, toRetrievalRun(&runs[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"retrieval_runs": out})
}

func (s *Server) handleWorkspaceOverview(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	counters, err := s.insights.Counters(r.Context(), scope)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"counters": counters})
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	summary, err := s.insights.Usage(r.Context(), scope, days)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

// missionIDParam parses the mission id from the path, writing a not-found
// response and returning false when it is malformed. An unparseable id is not
// found rather than invalid: the caller learns nothing either way.
func missionIDParam(w http.ResponseWriter, r *http.Request, s *Server) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "missionID"))
	if err != nil {
		writeError(w, r, s.log, domain.NotFound("mission_not_found", "That mission does not exist."))
		return uuid.Nil, false
	}
	return id, true
}
