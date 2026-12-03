package cloudruntime

import (
	"runtime/debug"
	"testing"

	"gotest.tools/v3/assert"
)

func TestServiceVersion(t *testing.T) {
	type result struct {
		Version string
		OK      bool
	}
	for _, tt := range []struct {
		name       string
		env        map[string]string
		linkerFlag string
		want       result
	}{
		{
			name:       "SERVICE_VERSION first",
			env:        map[string]string{"SERVICE_VERSION": "foo", "K_REVISION": "baz"},
			linkerFlag: "bar",
			want:       result{Version: "foo", OK: true},
		},
		{
			name:       "linker flag second",
			env:        map[string]string{"K_REVISION": "baz"},
			linkerFlag: "bar",
			want:       result{Version: "bar", OK: true},
		},
		{
			// Test binaries carry no VCS build info, so K_REVISION is next.
			name: "K_REVISION last",
			env:  map[string]string{"K_REVISION": "baz"},
			want: result{Version: "baz", OK: true},
		},
		{
			name: "no version",
			want: result{},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for key, value := range tt.env {
				setEnv(t, key, value)
			}
			setServiceVersion(t, tt.linkerFlag)
			version, ok := ServiceVersion()
			assert.DeepEqual(t, tt.want, result{Version: version, OK: ok})
		})
	}
}

func TestVersionFromBuildSettings(t *testing.T) {
	type result struct {
		Version string
		OK      bool
	}
	for _, tt := range []struct {
		name     string
		settings []debug.BuildSetting
		want     result
	}{
		{
			name: "clean",
			settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "abc123"},
				{Key: "vcs.modified", Value: "false"},
			},
			want: result{Version: "abc123", OK: true},
		},
		{
			name: "dirty",
			settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "abc123"},
				{Key: "vcs.modified", Value: "true"},
			},
			want: result{Version: "abc123-dirty", OK: true},
		},
		{
			name:     "no revision",
			settings: []debug.BuildSetting{{Key: "vcs.modified", Value: "true"}},
			want:     result{},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			version, ok := versionFromBuildSettings(tt.settings)
			assert.DeepEqual(t, tt.want, result{Version: version, OK: ok})
		})
	}
}

func setServiceVersion(t *testing.T, value string) {
	prev := serviceVersion
	serviceVersion = value
	t.Cleanup(func() {
		serviceVersion = prev
	})
}
