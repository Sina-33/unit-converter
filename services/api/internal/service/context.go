package service

import (
	"context"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/platform/reqid"
)

type ctxKey int

const (
	ctxKeyUser ctxKey = iota
	ctxKeyWorkspace
	ctxKeyRole
)

// WithRequestID and RequestIDFromContext delegate to the reqid package, which
// both the transport and the outbound agent client depend on.
func WithRequestID(ctx context.Context, id string) context.Context {
	return reqid.With(ctx, id)
}

func RequestIDFromContext(ctx context.Context) string {
	return reqid.From(ctx)
}

func WithUser(ctx context.Context, u *domain.User) context.Context {
	return context.WithValue(ctx, ctxKeyUser, u)
}

// UserFromContext returns the authenticated user, or nil when the request did
// not pass through the authentication middleware.
func UserFromContext(ctx context.Context) *domain.User {
	u, _ := ctx.Value(ctxKeyUser).(*domain.User)
	return u
}

// Scope is a resolved, authorized tenant context: the workspace the request
// targets plus the caller's role within its organization.
type Scope struct {
	Workspace *domain.Workspace
	Role      domain.Role
}

func (s Scope) Can(p domain.Permission) bool { return s.Role.Can(p) }

// Require returns a typed forbidden error when the role lacks the permission.
func (s Scope) Require(p domain.Permission) error {
	if !s.Can(p) {
		return domain.Forbidden("insufficient_role",
			"Your role does not permit this action.")
	}
	return nil
}

func WithScope(ctx context.Context, s Scope) context.Context {
	return context.WithValue(ctx, ctxKeyWorkspace, s)
}

func ScopeFromContext(ctx context.Context) (Scope, bool) {
	s, ok := ctx.Value(ctxKeyWorkspace).(Scope)
	return s, ok
}
