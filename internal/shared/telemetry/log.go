// Package telemetry propagates diagnostic identifiers without request contents.
package telemetry

import (
	"context"
	"log/slog"
)

type loggerKey struct{}

// With adds only host-owned metadata (work, invocation and round identifiers).
func With(ctx context.Context, attrs ...any) context.Context {
	return context.WithValue(ctx, loggerKey{}, Logger(ctx).With(attrs...))
}
func Logger(ctx context.Context) *slog.Logger {
	if logger, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok {
		return logger
	}
	return slog.Default()
}

func WithLogger(ctx context.Context, logger *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, logger)
}
