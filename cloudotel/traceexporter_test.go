package cloudotel

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"gotest.tools/v3/assert"
)

func TestNewTracerProvider(t *testing.T) {
	type exportedResourceSpans struct {
		ResourceAttributes map[string]string
		SpanNames          []string
	}
	for _, tt := range []struct {
		name              string
		sampleProbability float64
		expected          []exportedResourceSpans
	}{
		{
			name:              "sampled span is exported on shutdown",
			sampleProbability: 1,
			expected: []exportedResourceSpans{
				{
					ResourceAttributes: map[string]string{
						"gcp.project_id": "project",
						"service.name":   "service",
					},
					SpanNames: []string{"span"},
				},
			},
		},
		{
			name:              "unsampled span is not exported",
			sampleProbability: 0,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			service := &fakeTraceService{}
			conn := startFakeCollector(t, func(server *grpc.Server) {
				collectortrace.RegisterTraceServiceServer(server, service)
			})
			tracerProvider, err := newTracerProvider(
				ctx,
				TraceExporterConfig{SampleProbability: tt.sampleProbability},
				resource.NewSchemaless(attribute.String("service.name", "service")),
				"project",
				otlptracegrpc.WithGRPCConn(conn),
			)
			assert.NilError(t, err)
			_, span := tracerProvider.Tracer("test").Start(ctx, "span")
			span.End()
			assert.NilError(t, shutdownTracerProvider(ctx, tracerProvider))
			var actual []exportedResourceSpans
			for _, request := range service.Requests() {
				for _, resourceSpans := range request.GetResourceSpans() {
					exported := exportedResourceSpans{
						ResourceAttributes: stringAttributes(resourceSpans.GetResource().GetAttributes()),
					}
					for _, scopeSpans := range resourceSpans.GetScopeSpans() {
						for _, span := range scopeSpans.GetSpans() {
							exported.SpanNames = append(exported.SpanNames, span.GetName())
						}
					}
					actual = append(actual, exported)
				}
			}
			assert.DeepEqual(t, tt.expected, actual)
		})
	}
}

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
			expected: result{
				Err:              "error shutting down trace exporter: export failed",
				ExporterShutdown: true,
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

// fakeTraceService records the OTLP trace export requests it receives.
type fakeTraceService struct {
	collectortrace.UnimplementedTraceServiceServer
	mu       sync.Mutex
	requests []*collectortrace.ExportTraceServiceRequest
}

func (s *fakeTraceService) Export(
	_ context.Context,
	request *collectortrace.ExportTraceServiceRequest,
) (*collectortrace.ExportTraceServiceResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, request)
	return &collectortrace.ExportTraceServiceResponse{}, nil
}

// Requests returns the received export requests.
func (s *fakeTraceService) Requests() []*collectortrace.ExportTraceServiceRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func TestNewTracerProvider_Timeout(t *testing.T) {
	type result struct {
		ShutdownErr      bool
		ExporterTimedOut bool
	}
	for _, tt := range []struct {
		name     string
		timeout  time.Duration
		env      map[string]string
		expected result
	}{
		{
			name:     "config timeout",
			timeout:  100 * time.Millisecond,
			expected: result{ShutdownErr: true, ExporterTimedOut: true},
		},
		{
			name:     "OTEL_EXPORTER_OTLP_TIMEOUT when config timeout is unset",
			env:      map[string]string{"OTEL_EXPORTER_OTLP_TIMEOUT": "100"},
			expected: result{ShutdownErr: true, ExporterTimedOut: true},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "")
			t.Setenv("OTEL_EXPORTER_OTLP_TRACES_TIMEOUT", "")
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			// Longer than the exporter timeouts under test, shorter than the 10s OTLP default.
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			conn := startFakeCollector(t, func(server *grpc.Server) {
				collectortrace.RegisterTraceServiceServer(server, blockingTraceService{})
			})
			tracerProvider, err := newTracerProvider(
				ctx,
				TraceExporterConfig{Timeout: tt.timeout, SampleProbability: 1},
				resource.Empty(),
				"project",
				otlptracegrpc.WithGRPCConn(conn),
			)
			assert.NilError(t, err)
			_, span := tracerProvider.Tracer("test").Start(ctx, "span")
			span.End()
			err = shutdownTracerProvider(ctx, tracerProvider)
			actual := result{ShutdownErr: err != nil, ExporterTimedOut: ctx.Err() == nil}
			assert.DeepEqual(t, tt.expected, actual)
		})
	}
}

// blockingTraceService blocks each OTLP trace export request until its context is done.
type blockingTraceService struct {
	collectortrace.UnimplementedTraceServiceServer
}

func (blockingTraceService) Export(
	ctx context.Context,
	_ *collectortrace.ExportTraceServiceRequest,
) (*collectortrace.ExportTraceServiceResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
