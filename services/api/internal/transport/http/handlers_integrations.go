package http

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/service"
)

// handleListTools reports what the agent runtime has registered for this
// workspace: built-in tools, MCP tools, the specialists and which tools each
// one may call.
func (s *Server) handleListTools(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	inventory, err := s.integrations.Inventory(r.Context(), scope)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, inventory)
}

func (s *Server) handleListMCPServers(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	servers, err := s.integrations.ListMCP(r.Context(), scope)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

type createMCPRequest struct {
	Name           string            `json:"name"`
	Transport      string            `json:"transport"`
	URL            string            `json:"url"`
	Headers        map[string]string `json:"headers"`
	AllowedTools   []string          `json:"allowed_tools"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Enabled        *bool             `json:"enabled"`
}

func (s *Server) handleCreateMCPServer(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())

	var req createMCPRequest
	if err := decodeJSON(r, maxJSONBody, &req); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	server, err := s.integrations.CreateMCP(r.Context(), service.UserFromContext(r.Context()), scope,
		service.CreateMCPInput{
			Name:           req.Name,
			Transport:      req.Transport,
			URL:            req.URL,
			Headers:        req.Headers,
			AllowedTools:   req.AllowedTools,
			TimeoutSeconds: req.TimeoutSeconds,
			Enabled:        enabled,
		})
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusCreated, server)
}

type updateMCPRequest struct {
	Enabled      *bool             `json:"enabled"`
	URL          *string           `json:"url"`
	Headers      map[string]string `json:"headers"`
	AllowedTools []string          `json:"allowed_tools"`
}

func (s *Server) handleUpdateMCPServer(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	id, ok := mcpIDParam(w, r, s)
	if !ok {
		return
	}
	var req updateMCPRequest
	if err := decodeJSON(r, maxJSONBody, &req); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	server, err := s.integrations.UpdateMCP(r.Context(), service.UserFromContext(r.Context()), scope, id,
		service.UpdateMCPInput{
			Enabled:      req.Enabled,
			URL:          req.URL,
			Headers:      req.Headers,
			AllowedTools: req.AllowedTools,
		})
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, server)
}

func (s *Server) handleDeleteMCPServer(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	id, ok := mcpIDParam(w, r, s)
	if !ok {
		return
	}
	if err := s.integrations.DeleteMCP(r.Context(), service.UserFromContext(r.Context()), scope, id); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleProbeMCPServer runs live tool discovery against a configured server.
func (s *Server) handleProbeMCPServer(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	id, ok := mcpIDParam(w, r, s)
	if !ok {
		return
	}
	server, err := s.integrations.ProbeMCP(r.Context(), service.UserFromContext(r.Context()), scope, id)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, server)
}

func mcpIDParam(w http.ResponseWriter, r *http.Request, s *Server) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "serverID"))
	if err != nil {
		writeError(w, r, s.log,
			domain.NotFound("mcp_server_not_found", "That integration does not exist."))
		return uuid.Nil, false
	}
	return id, true
}

func (s *Server) handleSystemStatus(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	status, err := s.admin.SystemStatus(r.Context(), scope)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleListEvaluations(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	runs, err := s.admin.Evaluations(r.Context(), scope, limit)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *Server) handleGetEvaluation(w http.ResponseWriter, r *http.Request) {
	scope, _ := service.ScopeFromContext(r.Context())
	id, err := uuid.Parse(chi.URLParam(r, "runID"))
	if err != nil {
		writeError(w, r, s.log,
			domain.NotFound("evaluation_not_found", "That evaluation run does not exist."))
		return
	}
	run, err := s.admin.Evaluation(r.Context(), scope, id)
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}
