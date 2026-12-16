package cloudotel

import (
	"os"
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
			name:     "service name on Cloud Run Jobs",
			env:      map[string]string{"CLOUD_RUN_JOB": "my-job"},
			expected: attributes{ServiceName: "my-job"},
		},
		{
			name:     "empty CLOUD_RUN_JOB is ignored",
			env:      map[string]string{"CLOUD_RUN_JOB": "", "K_SERVICE": "k-service"},
			expected: attributes{ServiceName: "k-service"},
		},
		{
			name:     "service name on Cloud Run Worker Pools",
			env:      map[string]string{"CLOUD_RUN_WORKER_POOL": "my-worker-pool"},
			expected: attributes{ServiceName: "my-worker-pool"},
		},
		{
			name:     "empty CLOUD_RUN_WORKER_POOL is ignored",
			env:      map[string]string{"CLOUD_RUN_WORKER_POOL": "", "K_SERVICE": "k-service"},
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
			unsetEnv(t, "K_SERVICE")
			unsetEnv(t, "CLOUD_RUN_JOB")
			unsetEnv(t, "CLOUD_RUN_WORKER_POOL")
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

func unsetEnv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "") // restores the original value after the test
	assert.NilError(t, os.Unsetenv(key))
}
