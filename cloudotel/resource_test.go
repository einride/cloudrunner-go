package cloudotel

import (
	"testing"

	"gotest.tools/v3/assert"
)

func TestNewResourceWithConfig_Env(t *testing.T) {
	type attributes struct {
		ServiceName string
		Custom      string
	}
	for _, tt := range []struct {
		name     string
		env      map[string]string
		expected attributes
	}{
		{
			name:     "service name from K_SERVICE",
			env:      map[string]string{"K_SERVICE": "k-service"},
			expected: attributes{ServiceName: "k-service"},
		},
		{
			name: "OTEL_SERVICE_NAME overrides K_SERVICE",
			env: map[string]string{
				"K_SERVICE":         "k-service",
				"OTEL_SERVICE_NAME": "otel-service",
			},
			expected: attributes{ServiceName: "otel-service"},
		},
		{
			name: "OTEL_RESOURCE_ATTRIBUTES are added",
			env: map[string]string{
				"K_SERVICE":                "k-service",
				"OTEL_RESOURCE_ATTRIBUTES": "custom=value",
			},
			expected: attributes{ServiceName: "k-service", Custom: "value"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("OTEL_SERVICE_NAME", "")
			t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			r, err := NewResourceWithConfig(t.Context(), ResourceConfig{})
			assert.NilError(t, err)
			var actual attributes
			for _, kv := range r.Attributes() {
				switch kv.Key {
				case "service.name":
					actual.ServiceName = kv.Value.AsString()
				case "custom":
					actual.Custom = kv.Value.AsString()
				}
			}
			assert.DeepEqual(t, tt.expected, actual)
		})
	}
}
