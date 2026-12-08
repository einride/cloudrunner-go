package cloudotel

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.einride.tech/cloudrunner/cloudruntime"
	hostinstrumentation "go.opentelemetry.io/contrib/instrumentation/host"
	runtimeinstrumentation "go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/oauth"
)

// MetricExporterConfig configures the metrics exporter.
type MetricExporterConfig struct {
	Enabled bool `onGCE:"false"`
	// Interval between exports. 0 uses the SDK default: 60s, or OTEL_METRIC_EXPORT_INTERVAL.
	Interval               time.Duration
	RuntimeInstrumentation bool `onGCE:"true"`
	HostInstrumentation    bool `onGCE:"true"`
	// DropMetrics is a list of metric names to drop. Supports wildcards (e.g., "http.client.*").
	// This can be used to reduce cost and cardinality by excluding unwanted metrics.
	DropMetrics []string
}

// StartMetricExporter starts an OTLP metric exporter that sends to the Google Cloud Telemetry API.
func StartMetricExporter(
	ctx context.Context,
	exporterConfig MetricExporterConfig,
	resource *resource.Resource,
) (func(context.Context) error, error) {
	if !exporterConfig.Enabled {
		return func(context.Context) error { return nil }, nil
	}
	projectID, ok := cloudruntime.ResolveProjectID(ctx)
	if !ok {
		return nil, fmt.Errorf("start metric exporter: unknown project ID")
	}
	// The credentials keep this context for token refreshes, which can run after ctx is done, e.g. during the
	// final flush. WithoutCancel keeps its values (such as an oauth2.HTTPClient) but not its cancellation or deadline.
	creds, err := oauth.NewApplicationDefault(context.WithoutCancel(ctx))
	if err != nil {
		return nil, fmt.Errorf("start metric exporter: %w", err)
	}
	provider, err := newMeterProvider(
		ctx,
		exporterConfig,
		resource,
		projectID,
		otlpmetricgrpc.WithEndpoint(telemetryEndpoint),
		otlpmetricgrpc.WithDialOption(grpc.WithPerRPCCredentials(creds)),
	)
	if err != nil {
		return nil, fmt.Errorf("start metric exporter: %w", err)
	}
	otel.SetMeterProvider(provider)
	shutdown := func(ctx context.Context) error {
		if err := provider.Shutdown(ctx); err != nil {
			return fmt.Errorf("error stopping metric provider, final metric export might have failed: %v", err)
		}
		return nil
	}
	if exporterConfig.RuntimeInstrumentation {
		if err := runtimeinstrumentation.Start(); err != nil {
			return nil, errors.Join(
				shutdown(ctx),
				fmt.Errorf("start metric exporter: start runtime instrumentation: %w", err),
			)
		}
	}
	if exporterConfig.HostInstrumentation {
		if err := hostinstrumentation.Start(); err != nil {
			return nil, errors.Join(
				shutdown(ctx),
				fmt.Errorf("start metric exporter: start host instrumentation: %w", err),
			)
		}
	}
	return shutdown, nil
}

// newMeterProvider returns a meter provider that exports to projectID over OTLP, connecting with clientOptions.
func newMeterProvider(
	ctx context.Context,
	exporterConfig MetricExporterConfig,
	resource *resource.Resource,
	projectID string,
	clientOptions ...otlpmetricgrpc.Option,
) (*sdkmetric.MeterProvider, error) {
	exporter, err := otlpmetricgrpc.New(ctx, clientOptions...)
	if err != nil {
		return nil, err
	}
	readerOpts := []sdkmetric.PeriodicReaderOption{
		sdkmetric.WithInterval(exporterConfig.Interval),
		sdkmetric.WithMaxExportBatchSize(telemetryMaxDataPointsPerRequest),
	}
	reader := sdkmetric.NewPeriodicReader(exporter, readerOpts...)
	views := make([]sdkmetric.View, 0, len(exporterConfig.DropMetrics))
	for _, name := range exporterConfig.DropMetrics {
		views = append(views, dropMetricView(name))
	}
	return sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(reader),
		sdkmetric.WithResource(withProjectID(resource, projectID)),
		sdkmetric.WithView(views...),
	), nil
}

func dropMetricView(name string) sdkmetric.View {
	return sdkmetric.NewView(
		sdkmetric.Instrument{Name: name},
		sdkmetric.Stream{Aggregation: sdkmetric.AggregationDrop{}},
	)
}
