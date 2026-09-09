// Package http is the HTTP transport. Handlers here decode, delegate to a
// service and encode; they contain no database access and no business rules.
package http

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/service"
)

type errorBody struct {
	Error errorPayload `json:"error"`
}

type errorPayload struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	Fields    map[string]string `json:"fields,omitempty"`
	RequestID string            `json:"request_id,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// The status line is already sent; all that is left is to record it.
		slog.Default().Error("encode response", "error", err)
	}
}

// writeError renders a typed error. Only the domain message reaches the client:
// causes and stack context stay in the server log.
func writeError(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	de := domain.AsError(err)
	status := domain.HTTPStatus(de)
	reqID := service.RequestIDFromContext(r.Context())

	if status >= 500 {
		log.ErrorContext(r.Context(), "request failed",
			"error", err, "code", de.Code, "path", r.URL.Path, "request_id", reqID)
	} else {
		log.InfoContext(r.Context(), "request rejected",
			"code", de.Code, "status", status, "path", r.URL.Path, "request_id", reqID)
	}

	writeJSON(w, status, errorBody{Error: errorPayload{
		Code:      de.Code,
		Message:   de.Message,
		Fields:    de.Fields,
		RequestID: reqID,
	}})
}

// decodeJSON reads a bounded, strictly-typed JSON body. Unknown fields are
// rejected so a client silently misspelling a security-relevant field (say
// "allow_external_reserch") fails loudly instead of defaulting.
func decodeJSON(r *http.Request, maxBytes int64, dst any) error {
	if ct := r.Header.Get("Content-Type"); ct != "" &&
		ct != "application/json" && ct != "application/json; charset=utf-8" {
		return domain.Invalid("unsupported_media_type", "Request body must be JSON.")
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var syn *json.SyntaxError
		if errors.As(err, &syn) {
			return domain.Invalid("malformed_json", "Request body is not valid JSON.").Wrap(err)
		}
		return domain.Invalid("invalid_body", "Request body could not be processed.").Wrap(err)
	}
	if dec.More() {
		return domain.Invalid("invalid_body", "Request body must contain a single JSON object.")
	}
	return nil
}
