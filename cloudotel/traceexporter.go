package cloudotel

import (
	"context"
	"fmt"
	"time"

	traceexporter "github.com/GoogleCloudPlatform/opentelemetry-operations-go/exporter/trace" //nolint:staticcheck // SA1019: pending OTLP migration
	gcppropagator "github.com/GoogleCloudPlatform/opentelemetry-operations-go/propagator"     //nolint:staticcheck // SA1019: pending removal
	"go.einride.tech/cloudrunner/cloudruntime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/bridge/opencensus"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// TraceExporterConfig configures the trace exporter.
type TraceExporterConfig struct {
	Enabled           bool          `onGCE:"true"`
	Timeout           time.Duration `default:"10s"`
	SampleProbability float64       `default:"0.01"`
}

// StartTraceExporter starts the OpenTelemetry Cloud Trace exporter.
//
// It also installs the OpenCensus trace bridge. The bridge is deprecated, since OpenCensus is archived,
// and will be removed. Migrate instrumentation to OpenTelemetry.
func StartTraceExporter(
	ctx context.Context,
	exporterConfig TraceExporterConfig,
	resource *resource.Resource,
) (func(context.Context) error, error) {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		// TODO: Remove CloudTraceFormatPropagator. The x-cloud-trace-context header is
		// GCP-specific and legacy; GCP now sends the W3C traceparent header on all requests.
		// See https://cloud.google.com/trace/docs/trace-context
		//nolint:staticcheck // SA1019: pending removal
		gcppropagator.CloudTraceFormatPropagator{},
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	if !exporterConfig.Enabled {
		return func(context.Context) error { return nil }, nil
	}
	projectID, ok := cloudruntime.ResolveProjectID(ctx)
	if !ok {
		return nil, fmt.Errorf("start trace exporter: unknown project ID")
	}
	// TODO: Migrate to otlptracegrpc.
	// See https://github.com/GoogleCloudPlatform/opentelemetry-operations-go/blob/main/MIGRATION.md.
	//nolint:staticcheck // SA1019: pending OTLP migration
	exporter, err := traceexporter.New(
		traceexporter.WithProjectID(projectID),
		traceexporter.WithTimeout(exporterConfig.Timeout),
	)
	if err != nil {
		return nil, fmt.Errorf("start trace exporter: %w", err)
	}
	tracerProvider := sdktrace.NewTracerProvider(
		sdktrace.WithResource(resource),
		sdktrace.WithBatcher(exporter),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(exporterConfig.SampleProbability))),
	)
	otel.SetTracerProvider(tracerProvider)
	opencensus.InstallTraceBridge()
	cleanup := func(ctx context.Context) error {
		return shutdownTracerProvider(ctx, tracerProvider)
	}
	return cleanup, nil
}

// shutdownTracerProvider flushes and stops tracerProvider.
func shutdownTracerProvider(ctx context.Context, tracerProvider *sdktrace.TracerProvider) error {
	if err := tracerProvider.ForceFlush(ctx); err != nil {
		return fmt.Errorf("error shutting down trace exporter: %v", err)
	}
	if err := tracerProvider.Shutdown(ctx); err != nil {
		return fmt.Errorf("error shutting down trace exporter: %v", err)
	}
	return nil
}
