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
	cfg      config.Config
	log      *slog.Logger
	db       *pg.DB
	auth     *service.AuthService
	tenancy  *service.TenancyService
	missions *service.MissionService
	streams  *eventstream.Reader
}

func NewServer(
	cfg config.Config,
	log *slog.Logger,
	db *pg.DB,
	auth *service.AuthService,
	tenancy *service.TenancyService,
	missions *service.MissionService,
	streams *eventstream.Reader,
) *Server {
	return &Server{
		cfg:      cfg,
		log:      log,
		db:       db,
		auth:     auth,
		tenancy:  tenancy,
		missions: missions,
		streams:  streams,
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

			r.With(s.requirePermission(domain.PermAuditRead)).
				Get("/audit-log", s.handleListAuditLog)

			r.Route("/missions", func(r chi.Router) {
				r.Post("/", s.handleCreateMission)
				r.Get("/", s.handleListMissions)
				r.Get("/{missionID}", s.handleGetMission)
				r.Post("/{missionID}/cancel", s.handleCancelMission)
				r.Post("/{missionID}/approval", s.handleDecideApproval)
				r.Get("/{missionID}/events", s.handleListEvents)
			})
		})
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
