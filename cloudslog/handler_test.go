package cloudslog

import (
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

func TestHandler(t *testing.T) {
	t.Run("source", func(t *testing.T) {
		var b strings.Builder
		logger := slog.New(newHandler(&b, LoggerConfig{}))
		logger.Info("test")
		assert.Assert(t, strings.Contains(b.String(), "logging.googleapis.com/sourceLocation"))
	})
}

func TestHandler_serviceContext(t *testing.T) {
	type logEntry struct {
		ServiceContext map[string]string `json:"serviceContext"`
	}
	for _, tt := range []struct {
		name     string
		env      map[string]string
		expected logEntry
	}{
		{
			name:     "with version",
			env:      map[string]string{"SERVICE_VERSION": "v1"},
			expected: logEntry{ServiceContext: map[string]string{"service": "my-service", "version": "v1"}},
		},
		{
			name:     "without version",
			expected: logEntry{ServiceContext: map[string]string{"service": "my-service"}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("K_SERVICE", "my-service")
			unsetEnv(t, "SERVICE_VERSION")
			unsetEnv(t, "K_REVISION")
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			var b strings.Builder
			logger := slog.New(newHandler(&b, LoggerConfig{ReportErrors: true}))

			logger.Error("test")

			var actual logEntry
			assert.NilError(t, json.Unmarshal([]byte(b.String()), &actual))
			assert.DeepEqual(t, tt.expected, actual)
		})
	}
}

func unsetEnv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "") // restores the original value after the test
	assert.NilError(t, os.Unsetenv(key))
}
