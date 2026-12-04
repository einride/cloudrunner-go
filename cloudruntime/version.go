package cloudruntime

import (
	"os"
	"runtime/debug"
)

// ServiceVersionFromBuildInfo returns the VCS revision from the embedded build info,
// with a "-dirty" suffix when the build had uncommitted changes.
func ServiceVersionFromBuildInfo() (string, bool) {
	buildInfo, ok := debug.ReadBuildInfo()
	if !ok {
		return "", false
	}
	return versionFromBuildSettings(buildInfo.Settings)
}

func versionFromBuildSettings(settings []debug.BuildSetting) (string, bool) {
	var revision string
	var modified bool
	for _, setting := range settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value == "true"
		}
	}
	if revision == "" {
		return "", false
	}
	if modified {
		return revision + "-dirty", true
	}
	return revision, true
}

// ServiceVersion returns the service version of the current runtime.
// The service version is taken from, in order of precedence:
// - the "SERVICE_VERSION" environment variable
// - the VCS revision from the embedded build info
// - no version.
func ServiceVersion() (string, bool) {
	if serviceVersionFromEnv, ok := os.LookupEnv("SERVICE_VERSION"); ok {
		return serviceVersionFromEnv, ok
	}
	if version, ok := ServiceVersionFromBuildInfo(); ok {
		return version, true
	}
	return "", false
}
