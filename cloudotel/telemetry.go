package cloudotel

import (
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
)

// telemetryEndpoint is the Google Cloud Telemetry API's OTLP endpoint.
const telemetryEndpoint = "telemetry.googleapis.com:443"

// telemetryMaxDataPointsPerRequest is the Telemetry API's limit of metric data points per request.
const telemetryMaxDataPointsPerRequest = 200

// withProjectID returns r with the gcp.project_id attribute, which selects the project the Telemetry API writes to.
func withProjectID(r *resource.Resource, projectID string) *resource.Resource {
	// Merging with a schemaless resource never fails.
	merged, _ := resource.Merge(r, resource.NewSchemaless(attribute.String("gcp.project_id", projectID)))
	return merged
}
