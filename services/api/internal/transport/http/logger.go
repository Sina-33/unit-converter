package http

import "log/slog"

// logger is the small slog surface the transport uses, kept as an alias so
// helpers can be called with either the server logger or the default one.
type logger = *slog.Logger
