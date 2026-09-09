// Package reqid carries the request correlation id on a context.
//
// It lives in its own package because both the transport layer and the
// outbound agent client need it: putting it in the service layer would force
// the client to import the services that call it.
package reqid

import "context"

type ctxKey struct{}

func With(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// From returns the request id, or "" when the context did not pass through the
// request-id middleware.
func From(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}
