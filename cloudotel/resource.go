package cloudotel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"go.einride.tech/cloudrunner/cloudruntime"
	"go.opentelemetry.io/contrib/detectors/gcp"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

// ResourceConfig configures NewResourceWithConfig behavior.
type ResourceConfig struct {
	// AllowPartialResource allows startup to continue when OTel resource detection is partial (e.g. some detectors
	// fail). A warning is logged.
	AllowPartialResource bool
	// AllowSchemaURLConflict allows startup to continue when OTel resource schema URLs conflict during merge.
	// A warning is logged.
	AllowSchemaURLConflict bool
}

// NewResource creates and detects attributes for a new OpenTelemetry resource.
func NewResource(ctx context.Context) (*resource.Resource, error) {
	return NewResourceWithConfig(ctx, ResourceConfig{})
}

// NewResourceWithConfig creates and detects attributes for a new OpenTelemetry resource, with optional tolerance for
// partial resources and schema URL conflicts configured via ResourceConfig.
func NewResourceWithConfig(ctx context.Context, config ResourceConfig) (*resource.Resource, error) {
	opts := []resource.Option{
		resource.WithTelemetrySDK(),
		resource.WithDetectors(gcp.NewDetector()),
	}

	// On Cloud Run Jobs, the GCP detector sets faas.instance to the instance ID, which becomes the `instance` label
	// of prometheus_target and starts new time series on every execution. The task index keeps cardinality low.
	//
	// Upstream keeps the instance ID: it matches the OTel faas.instance convention, and the detector also sets
	// gcp.cloud_run.job.task_index. Keep this override until the detector sets faas.instance to the task index.
	// See https://github.com/GoogleCloudPlatform/opentelemetry-operations-go/issues/874.
	if e, ok := cloudruntime.TaskIndex(); ok {
		opts = append(opts, resource.WithAttributes(semconv.FaaSInstanceKey.String(strconv.Itoa(e))))
	}
	if e, ok := cloudruntime.Service(); ok {
		opts = append(opts, resource.WithAttributes(semconv.ServiceName(e)))
	}
	// Last, so that OTEL_RESOURCE_ATTRIBUTES and OTEL_SERVICE_NAME take precedence.
	opts = append(opts, resource.WithFromEnv())
	result, err := resource.New(ctx, opts...)
	if err != nil {
		if config.AllowPartialResource && errors.Is(err, resource.ErrPartialResource) {
			slog.WarnContext(ctx, "partial otel resource being used", slog.Any("error", err))
			return result, nil
		}
		if config.AllowSchemaURLConflict && errors.Is(err, resource.ErrSchemaURLConflict) {
			slog.WarnContext(ctx, "otel resource schema merge conflict, using anyway", slog.Any("error", err))
			return result, nil
		}
		return nil, fmt.Errorf("init telemetry resource: %w", err)
	}
	return result, nil
}
