package cloudotel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"go.einride.tech/cloudrunner/cloudruntime"
	"go.opentelemetry.io/contrib/detectors/gcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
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

	if serviceName, ok := serviceName(); ok {
		// Register the `service.name` attribute.
		//
		// This can be done in a typesafe way via semconv.ServiceNameKey in go.opentelemetry.io/otel/semconv but this
		// needs its version pinned in the Go import path, which is somewhat unconventional.
		opts = append(opts, resource.WithAttributes(attribute.String("service.name", serviceName)))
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

// serviceName returns the service.name resource attribute, which names the service on spans and becomes the job label
// of metrics. The GCP detector doesn't set it (it puts the Cloud Run name in faas.name), and the SDK's unknown_service
// default doesn't apply to a resource passed to the providers. Cloud Run Jobs: CLOUD_RUN_JOB. Cloud Run worker pools:
// CLOUD_RUN_WORKER_POOL. Cloud Run services: K_SERVICE. Elsewhere, e.g. GKE or locally: the binary name.
func serviceName() (string, bool) {
	job, isJob := cloudruntime.Job()
	workerPool, isWorkerPool := cloudruntime.WorkerPool()
	switch {
	case isJob && job != "":
		return job, true
	case isWorkerPool && workerPool != "":
		return workerPool, true
	default:
		return cloudruntime.Service()
	}
}
