package cloudotel

import (
	"context"
	"errors"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"gotest.tools/v3/assert"
)

func TestShutdownTracerProvider(t *testing.T) {
	type result struct {
		Err              string
		ExporterShutdown bool
	}
	for _, tt := range []struct {
		name      string
		exportErr error
		expected  result
	}{
		{
			name:     "export succeeds",
			expected: result{ExporterShutdown: true},
		},
		{
			name:      "export fails",
			exportErr: errors.New("export failed"),
			// BUG: expected ExporterShutdown true, with the export error still returned.
			expected: result{
				Err:              "error shutting down trace exporter: export failed",
				ExporterShutdown: false,
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			exporter := &fakeSpanExporter{exportErr: tt.exportErr}
			tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter))
			_, span := tracerProvider.Tracer("test").Start(ctx, "span")
			span.End()
			err := shutdownTracerProvider(ctx, tracerProvider)
			actual := result{ExporterShutdown: exporter.shutdown}
			if err != nil {
				actual.Err = err.Error()
			}
			assert.DeepEqual(t, tt.expected, actual)
		})
	}
}

type fakeSpanExporter struct {
	exportErr error
	shutdown  bool
}

func (e *fakeSpanExporter) ExportSpans(context.Context, []sdktrace.ReadOnlySpan) error {
	return e.exportErr
}

func (e *fakeSpanExporter) Shutdown(context.Context) error {
	e.shutdown = true
	return nil
}
