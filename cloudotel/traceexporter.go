package cloudotel

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.einride.tech/cloudrunner/cloudruntime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/oauth"
)

// TraceExporterConfig configures the trace exporter.
type TraceExporterConfig struct {
	Enabled bool `onGCE:"true"`
	// Timeout of each export request. 0 uses the OTLP default: 10s, or OTEL_EXPORTER_OTLP_TIMEOUT.
	Timeout           time.Duration
	SampleProbability float64 `default:"0.01"`
}

// StartTraceExporter starts an OTLP trace exporter that sends to the Google Cloud Telemetry API.
func StartTraceExporter(
	ctx context.Context,
	exporterConfig TraceExporterConfig,
	resource *resource.Resource,
) (func(context.Context) error, error) {
	if !exporterConfig.Enabled {
		return func(context.Context) error { return nil }, nil
	}
	projectID, ok := cloudruntime.ResolveProjectID(ctx)
	if !ok {
		return nil, fmt.Errorf("start trace exporter: unknown project ID")
	}
	// The credentials keep this context for token refreshes, which can run after ctx is done, e.g. during the
	// final flush. WithoutCancel keeps its values (such as an oauth2.HTTPClient) but not its cancellation or deadline.
	creds, err := oauth.NewApplicationDefault(context.WithoutCancel(ctx))
	if err != nil {
		return nil, fmt.Errorf("start trace exporter: %w", err)
	}
	tracerProvider, err := newTracerProvider(
		ctx,
		exporterConfig,
		resource,
		projectID,
		otlptracegrpc.WithEndpoint(telemetryEndpoint),
		otlptracegrpc.WithDialOption(grpc.WithPerRPCCredentials(creds)),
	)
	if err != nil {
		return nil, fmt.Errorf("start trace exporter: %w", err)
	}
	otel.SetTracerProvider(tracerProvider)
	cleanup := func(ctx context.Context) error {
		return shutdownTracerProvider(ctx, tracerProvider)
	}
	return cleanup, nil
}

// newTracerProvider returns a tracer provider that exports to projectID over OTLP, connecting with clientOptions.
func newTracerProvider(
	ctx context.Context,
	exporterConfig TraceExporterConfig,
	resource *resource.Resource,
	projectID string,
	clientOptions ...otlptracegrpc.Option,
) (*sdktrace.TracerProvider, error) {
	// WithTimeout(0) disables the timeout, overriding the default and OTEL_EXPORTER_OTLP_TIMEOUT.
	if exporterConfig.Timeout > 0 {
		clientOptions = append(clientOptions, otlptracegrpc.WithTimeout(exporterConfig.Timeout))
	}
	exporter, err := otlptracegrpc.New(ctx, clientOptions...)
	if err != nil {
		return nil, err
	}
	return sdktrace.NewTracerProvider(
		sdktrace.WithResource(withProjectID(resource, projectID)),
		sdktrace.WithBatcher(exporter),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(exporterConfig.SampleProbability))),
	), nil
}

// shutdownTracerProvider flushes and stops tracerProvider.
func shutdownTracerProvider(ctx context.Context, tracerProvider *sdktrace.TracerProvider) error {
	// Shutdown sends final export errors to otel.Handle; ForceFlush returns them.
	flushErr := tracerProvider.ForceFlush(ctx)
	shutdownErr := tracerProvider.Shutdown(ctx)
	if err := errors.Join(flushErr, shutdownErr); err != nil {
		return fmt.Errorf("error shutting down trace exporter: %v", err)
	}
	return nil
}
