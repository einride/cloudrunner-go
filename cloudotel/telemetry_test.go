package cloudotel

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	"gotest.tools/v3/assert"
)

func TestWithProjectID(t *testing.T) {
	for _, tt := range []struct {
		name     string
		resource *resource.Resource
		expected []attribute.KeyValue
	}{
		{
			name:     "nil resource",
			resource: nil,
			expected: []attribute.KeyValue{attribute.String("gcp.project_id", "project")},
		},
		{
			name:     "keeps attributes",
			resource: resource.NewSchemaless(attribute.String("service.name", "service")),
			expected: []attribute.KeyValue{
				attribute.String("gcp.project_id", "project"),
				attribute.String("service.name", "service"),
			},
		},
		{
			name: "overrides project ID",
			resource: resource.NewWithAttributes(
				"https://opentelemetry.io/schemas/1.26.0",
				attribute.String("gcp.project_id", "other"),
			),
			expected: []attribute.KeyValue{attribute.String("gcp.project_id", "project")},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			actual := withProjectID(tt.resource, "project")
			assert.DeepEqual(t, tt.expected, actual.Attributes(), cmp.AllowUnexported(attribute.Value{}))
		})
	}
}
