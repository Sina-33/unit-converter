package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/sina-33/agentos/services/api/internal/platform/pg"
)

// AuditService writes the audit trail on a bounded background worker. Auditing
// must not add latency to the request path, but it also must not lose entries
// silently or spawn an unbounded number of goroutines, so writes go through a
// fixed-size queue drained by a single worker with its own timeout.
type AuditService struct {
	db     *pg.DB
	log    *slog.Logger
	queue  chan AuditEntry
	wg     sync.WaitGroup
	closed chan struct{}
	once   sync.Once
}

const auditQueueSize = 1024

func NewAuditService(db *pg.DB, log *slog.Logger) *AuditService {
	a := &AuditService{
		db:     db,
		log:    log,
		queue:  make(chan AuditEntry, auditQueueSize),
		closed: make(chan struct{}),
	}
	a.wg.Add(1)
	go a.run()
	return a
}

// Record enqueues an entry. It never blocks the caller: if the queue is full
// the entry is dropped and the drop is logged, which is preferable to stalling
// request handling behind the audit table.
func (a *AuditService) Record(ctx context.Context, e AuditEntry) {
	if e.RequestID == "" {
		e.RequestID = RequestIDFromContext(ctx)
	}
	select {
	case a.queue <- e:
	default:
		a.log.Warn("audit queue full, entry dropped", "action", e.Action)
	}
}

func (a *AuditService) run() {
	defer a.wg.Done()
	for e := range a.queue {
		// Detached context: an audit write must complete even though the
		// request that triggered it has already returned.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := a.write(ctx, e); err != nil {
			a.log.Error("audit write failed", "action", e.Action, "error", err)
		}
		cancel()
	}
}

func (a *AuditService) write(ctx context.Context, e AuditEntry) error {
	meta, err := json.Marshal(e.Metadata)
	if err != nil {
		meta = []byte(`{}`)
	}
	_, err = a.db.Pool().Exec(ctx, `
		INSERT INTO audit_logs
			(organization_id, workspace_id, actor_user_id, action, resource_type, resource_id, request_id, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		e.OrganizationID, e.WorkspaceID, e.ActorUserID, e.Action,
		e.ResourceType, nullIfEmpty(e.ResourceID), nullIfEmpty(e.RequestID), meta)
	return err
}

// Close drains the queue and stops the worker. Safe to call more than once.
func (a *AuditService) Close() {
	a.once.Do(func() {
		close(a.queue)
		a.wg.Wait()
		close(a.closed)
	})
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
