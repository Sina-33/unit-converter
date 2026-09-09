package http

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/sina-33/agentos/services/api/internal/config"
	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/eventstream"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
	"github.com/sina-33/agentos/services/api/internal/service"
)

// Server wires services into an HTTP router. It holds no state of its own
// beyond its dependencies, so it is safe for concurrent use.
type Server struct {
	cfg          config.Config
	log          *slog.Logger
	db           *pg.DB
	auth         *service.AuthService
	tenancy      *service.TenancyService
	missions     *service.MissionService
	documents    *service.DocumentService
	insights     *service.InsightService
	integrations *service.IntegrationService
	admin        *service.AdminService
	streams      *eventstream.Reader
}

// Dependencies is the server's wiring. A struct rather than a positional
// parameter list: eleven services in a call signature is where a caller starts
// passing the wrong one to the right slot.
type Dependencies struct {
	Config       config.Config
	Log          *slog.Logger
	DB           *pg.DB
	Auth         *service.AuthService
	Tenancy      *service.TenancyService
	Missions     *service.MissionService
	Documents    *service.DocumentService
	Insights     *service.InsightService
	Integrations *service.IntegrationService
	Admin        *service.AdminService
	Streams      *eventstream.Reader
}

func NewServer(deps Dependencies) *Server {
	return &Server{
		cfg:          deps.Config,
		log:          deps.Log,
		db:           deps.DB,
		auth:         deps.Auth,
		tenancy:      deps.Tenancy,
		missions:     deps.Missions,
		documents:    deps.Documents,
		insights:     deps.Insights,
		integrations: deps.Integrations,
		admin:        deps.Admin,
		streams:      deps.Streams,
	}
}

const maxJSONBody = 1 << 20 // 1 MiB

func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()

	r.Use(requestID)
	r.Use(recoverPanic(s.log))
	r.Use(securityHeaders)
	r.Use(cors(s.cfg.PublicOrigins))
	r.Use(requestLogger(s.log))

	// Liveness and readiness are deliberately outside auth, rate limiting and
	// the request timeout so an orchestrator can always reach them.
	r.Get("/healthz", s.handleLive)
	r.Get("/readyz", s.handleReady)

	// Unauthenticated auth endpoints get a tight IP-keyed limit: this is where
	// credential stuffing lands.
	authLimiter := newTokenBucket(30, 10)
	r.Route("/api/v1/auth", func(r chi.Router) {
		r.Use(timeout(15 * time.Second))
		r.Use(rateLimit(authLimiter, s.log))
		r.Post("/register", s.handleRegister)
		r.Post("/login", s.handleLogin)
		r.Post("/refresh", s.handleRefresh)
		r.Post("/logout", s.handleLogout)
	})

	apiLimiter := newTokenBucket(600, 120)
	r.Route("/api/v1", func(r chi.Router) {
		r.Use(timeout(30 * time.Second))
		r.Use(s.authenticate)
		r.Use(rateLimit(apiLimiter, s.log))

		r.Get("/me", s.handleMe)
		r.Get("/organizations", s.handleListOrganizations)
		r.Post("/organizations/{orgID}/workspaces", s.handleCreateWorkspace)
		r.Post("/organizations/{orgID}/members", s.handleInviteMember)

		// Everything below resolves and authorizes a workspace first.
		r.Group(func(r chi.Router) {
			r.Use(s.requireWorkspace)
			r.Get("/workspace", s.handleCurrentWorkspace)
			r.With(s.requirePermission(domain.PermWorkspaceWrite)).
				Patch("/workspace", s.handleUpdateWorkspaceSettings)

			r.With(s.requirePermission(domain.PermAuditRead)).
				Get("/audit-log", s.handleListAuditLog)

			r.Get("/overview", s.handleWorkspaceOverview)
			r.Get("/usage", s.handleUsage)

			r.Route("/missions", func(r chi.Router) {
				r.Post("/", s.handleCreateMission)
				r.Get("/", s.handleListMissions)
				r.Get("/{missionID}", s.handleGetMission)
				r.Post("/{missionID}/cancel", s.handleCancelMission)
				r.Post("/{missionID}/approval", s.handleDecideApproval)
				r.Get("/{missionID}/events", s.handleListEvents)
				r.Get("/{missionID}/evidence", s.handleMissionEvidence)
				r.Get("/{missionID}/claims", s.handleMissionClaims)
				r.Get("/{missionID}/reports", s.handleMissionReports)
				r.Get("/{missionID}/artifacts", s.handleMissionArtifacts)
				r.Get("/{missionID}/agent-runs", s.handleMissionAgentRuns)
				r.Get("/{missionID}/tool-calls", s.handleMissionToolCalls)
				// Retrieval internals are admin-only; the service checks the
				// permission too, so this is defence in depth, not the control.
				r.With(s.requirePermission(domain.PermDiagnosticsRead)).
					Get("/{missionID}/retrievals", s.handleMissionRetrievals)
			})

			r.Route("/documents", func(r chi.Router) {
				r.Get("/", s.handleListDocuments)
				r.Get("/stats", s.handleDocumentStats)
				r.Get("/{documentID}", s.handleGetDocument)
				r.Get("/{documentID}/download", s.handleDownloadDocument)
				r.Post("/{documentID}/reindex", s.handleReindexDocument)
				r.Delete("/{documentID}", s.handleDeleteDocument)
			})

			r.Get("/reports", s.handleListReports)
			r.Get("/reports/{reportID}", s.handleGetReport)
			r.Get("/artifacts", s.handleListArtifacts)
			r.Get("/artifacts/{artifactID}/download", s.handleDownloadArtifact)

			r.Get("/tools", s.handleListTools)
			r.Route("/integrations/mcp", func(r chi.Router) {
				r.Get("/", s.handleListMCPServers)
				r.With(s.requirePermission(domain.PermIntegrationWrite)).Group(func(r chi.Router) {
					r.Post("/", s.handleCreateMCPServer)
					r.Patch("/{serverID}", s.handleUpdateMCPServer)
					r.Delete("/{serverID}", s.handleDeleteMCPServer)
					// Discovery reaches out to a third-party server, so it gets
					// its own budget rather than the shared request timeout.
					r.With(timeout(45*time.Second)).
						Post("/{serverID}/probe", s.handleProbeMCPServer)
				})
			})

			r.With(s.requirePermission(domain.PermDiagnosticsRead)).Group(func(r chi.Router) {
				r.Get("/diagnostics/system", s.handleSystemStatus)
				r.Get("/diagnostics/retrievals", s.handleWorkspaceRetrievals)
				r.Get("/evaluations", s.handleListEvaluations)
				r.Get("/evaluations/{runID}", s.handleGetEvaluation)
			})
		})
	})

	// Uploads sit outside the shared 30-second budget. A 50 MB PDF arriving
	// over a slow connection is a legitimate long request, not a stuck one, and
	// a nested timeout cannot extend an outer one — so the route lives here
	// rather than inside the group above. Authentication, rate limiting and
	// workspace authorization all still apply.
	uploadLimiter := newTokenBucket(60, 10)
	r.Route("/api/v1/uploads", func(r chi.Router) {
		r.Use(timeout(10 * time.Minute))
		r.Use(s.authenticate)
		r.Use(rateLimit(uploadLimiter, s.log))
		r.Use(s.requireWorkspace)
		r.Post("/documents", s.handleUploadDocument)
	})

	// Live event streams sit outside the request timeout: a long-lived SSE
	// connection is not a stuck request. Authentication and workspace
	// authorization still apply.
	r.Route("/api/v1/stream", func(r chi.Router) {
		r.Use(s.authenticate)
		r.Use(s.requireWorkspace)
		r.Get("/missions/{missionID}/events", s.handleStreamEvents)
	})

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, s.log, domain.NotFound("not_found", "The requested resource does not exist."))
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, s.log, domain.Invalid("method_not_allowed", "That method is not supported here."))
	})
	return r
}

// NewHTTPServer applies the timeouts that protect against slow-client attacks.
// WriteTimeout is generous because SSE responses are long-lived.
func NewHTTPServer(cfg config.Config, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
}

func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleReady reports whether dependencies are actually usable, so a rolling
// deploy does not send traffic to an instance that cannot reach its database.
func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	checks := map[string]string{"database": "ok"}
	status := http.StatusOK
	if err := s.db.Ping(ctx); err != nil {
		checks["database"] = "unavailable"
		status = http.StatusServiceUnavailable
		s.log.ErrorContext(ctx, "readiness: database unreachable", "error", err)
	}
	writeJSON(w, status, map[string]any{
		"status": map[bool]string{true: "ok", false: "degraded"}[status == http.StatusOK],
		"checks": checks,
	})
}
