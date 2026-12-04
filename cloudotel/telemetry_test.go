package cloudotel

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	"gotest.tools/v3/assert"
)

func TestWithProjectID(t *testing.T) {
	type result struct {
		SchemaURL  string
		Attributes []attribute.KeyValue
	}
	for _, tt := range []struct {
		name     string
		resource *resource.Resource
		expected result
	}{
		{
			name:     "nil resource",
			resource: nil,
			expected: result{
				Attributes: []attribute.KeyValue{attribute.String("gcp.project_id", "project")},
			},
		},
		{
			name:     "keeps attributes",
			resource: resource.NewSchemaless(attribute.String("service.name", "service")),
			expected: result{
				Attributes: []attribute.KeyValue{
					attribute.String("gcp.project_id", "project"),
					attribute.String("service.name", "service"),
				},
			},
		},
		{
			name: "overrides project ID",
			resource: resource.NewWithAttributes(
				"https://opentelemetry.io/schemas/1.26.0",
				attribute.String("gcp.project_id", "other"),
			),
			expected: result{
				SchemaURL:  "https://opentelemetry.io/schemas/1.26.0",
				Attributes: []attribute.KeyValue{attribute.String("gcp.project_id", "project")},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := withProjectID(tt.resource, "project")
			actual := result{SchemaURL: r.SchemaURL(), Attributes: r.Attributes()}
			assert.DeepEqual(t, tt.expected, actual, cmp.AllowUnexported(attribute.Value{}))
		})
	}
}
