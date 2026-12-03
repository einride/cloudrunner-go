package cloudotel

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel"
)

// RegisterErrorHandler registers a global OpenTelemetry error handler.
func RegisterErrorHandler(ctx context.Context) {
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		handleError(ctx, err)
	}))
}

func handleError(ctx context.Context, err error) {
	slog.WarnContext(ctx, "otel error", slog.Any("error", err))
}
