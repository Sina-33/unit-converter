package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/agentclient"
	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/objectstore"
	"github.com/sina-33/agentos/services/api/internal/platform/pg"
	"github.com/sina-33/agentos/services/api/internal/repo"
)

// AdminService backs the operator surfaces: dependency health, schema version
// and evaluation history. Everything here is gated on diagnostics:read, so a
// normal business user never sees infrastructure detail.
type AdminService struct {
	db          *pg.DB
	store       objectstore.Store
	agent       AgentIntrospector
	evaluations *repo.EvaluationRepo
	pingRedis   func(ctx context.Context) error
}

func NewAdminService(db *pg.DB, store objectstore.Store, agent AgentIntrospector, pingRedis func(context.Context) error) *AdminService {
	return &AdminService{
		db:          db,
		store:       store,
		agent:       agent,
		evaluations: repo.NewEvaluationRepo(db.Pool()),
		pingRedis:   pingRedis,
	}
}

type ComponentStatus struct {
	Name      string `json:"name"`
	Status    string `json:"status"` // ok | degraded | unavailable | disabled
	Detail    string `json:"detail,omitempty"`
	LatencyMS int64  `json:"latency_ms"`
}

type SystemStatus struct {
	Status     string                     `json:"status"`
	CheckedAt  time.Time                  `json:"checked_at"`
	Components []ComponentStatus          `json:"components"`
	Schema     []SchemaMigration          `json:"schema_migrations"`
	Runtime    *agentclient.RuntimeStatus `json:"agent_runtime,omitempty"`
}

type SchemaMigration struct {
	Version   string    `json:"version"`
	Name      string    `json:"name"`
	AppliedAt time.Time `json:"applied_at"`
}

// SystemStatus probes every dependency in parallel with a short per-check
// budget, so one hung component cannot make the diagnostics page itself hang.
func (s *AdminService) SystemStatus(ctx context.Context, scope Scope) (*SystemStatus, error) {
	if err := scope.Require(domain.PermDiagnosticsRead); err != nil {
		return nil, err
	}

	type result struct {
		index int
		comp  ComponentStatus
	}
	checks := []struct {
		name string
		fn   func(context.Context) error
	}{
		{"postgres", func(c context.Context) error { return s.db.Ping(c) }},
		{"redis", s.pingRedis},
		{"object_storage", func(c context.Context) error {
			// A stat on a key that is not expected to exist still exercises
			// credentials, connectivity and bucket resolution.
			_, err := s.store.Stat(c, "healthcheck/.probe")
			if err == nil || errorsIsNotFound(err) {
				return nil
			}
			return err
		}},
		{"agent_runtime", func(c context.Context) error {
			_, err := s.agent.Status(c)
			return err
		}},
	}

	results := make(chan result, len(checks))
	for i, check := range checks {
		go func(i int, name string, fn func(context.Context) error) {
			comp := ComponentStatus{Name: name, Status: "ok"}
			if fn == nil {
				comp.Status = "disabled"
				comp.Detail = "Not configured in this deployment."
				results <- result{i, comp}
				return
			}
			checkCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			start := time.Now()
			if err := fn(checkCtx); err != nil {
				comp.Status = "unavailable"
				comp.Detail = domain.AsError(err).Message
			}
			comp.LatencyMS = time.Since(start).Milliseconds()
			results <- result{i, comp}
		}(i, check.name, check.fn)
	}

	components := make([]ComponentStatus, len(checks))
	for range checks {
		r := <-results
		components[r.index] = r.comp
	}

	status := "ok"
	for _, c := range components {
		if c.Status == "unavailable" {
			// Postgres down is an outage; anything else degrades the product
			// without stopping it, which is exactly how the services behave.
			if c.Name == "postgres" {
				status = "unavailable"
				break
			}
			status = "degraded"
		}
	}

	out := &SystemStatus{
		Status:     status,
		CheckedAt:  time.Now().UTC(),
		Components: components,
	}
	if migrations, err := s.schemaVersions(ctx); err == nil {
		out.Schema = migrations
	}
	if runtime, err := s.agent.Status(ctx); err == nil {
		out.Runtime = runtime
	}
	return out, nil
}

func (s *AdminService) schemaVersions(ctx context.Context) ([]SchemaMigration, error) {
	rows, err := s.db.Pool().Query(ctx,
		`SELECT version, name, applied_at FROM schema_migrations ORDER BY version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SchemaMigration{}
	for rows.Next() {
		var m SchemaMigration
		if err := rows.Scan(&m.Version, &m.Name, &m.AppliedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *AdminService) Evaluations(ctx context.Context, scope Scope, limit int) ([]repo.EvaluationRun, error) {
	if err := scope.Require(domain.PermDiagnosticsRead); err != nil {
		return nil, err
	}
	return s.evaluations.List(ctx, scope.Workspace.ID, limit)
}

func (s *AdminService) Evaluation(ctx context.Context, scope Scope, id uuid.UUID) (*repo.EvaluationRun, error) {
	if err := scope.Require(domain.PermDiagnosticsRead); err != nil {
		return nil, err
	}
	return s.evaluations.ByID(ctx, scope.Workspace.ID, id)
}

func errorsIsNotFound(err error) bool {
	return errors.Is(err, objectstore.ErrNotFound)
}
