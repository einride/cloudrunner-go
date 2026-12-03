package cloudruntime

import (
	"os"
	"runtime/debug"
)

//nolint:gochecknoglobals // set via build-time linker flags
var serviceVersion string

// ServiceVersionFromLinkerFlags returns the exact value of the variable:
//
//	go.einride.tech/cloudrunner/cloudruntime.serviceVersion
//
// This variable can be set during build-time to provide a default value for the service version.
//
// Example:
//
//	go build -ldflags="-X 'go.einride.tech/cloudrunner/cloudruntime.serviceVersion=v1.0.0'"
//
// Deprecated: The linker flag will be removed. Remove it from builds: go build embeds the VCS revision, which
// [ServiceVersion] uses instead. Builds without VCS information, such as Docker builds that copy the sources
// without .git, should set the SERVICE_VERSION environment variable.
func ServiceVersionFromLinkerFlags() string {
	return serviceVersion
}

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
// - the go.einride.tech/cloudrunner/cloudruntime.serviceVersion variable (must be set at build-time)
// - the VCS revision from the embedded build info
// - the "K_REVISION" environment variable
// - no version.
//
// The linker flag and the "K_REVISION" fallback are deprecated and will be removed. After that, the version is
// taken from "SERVICE_VERSION" or the build info.
func ServiceVersion() (string, bool) {
	if serviceVersionFromEnv, ok := os.LookupEnv("SERVICE_VERSION"); ok {
		return serviceVersionFromEnv, ok
	}
	if serviceVersion != "" {
		return serviceVersion, true
	}
	if version, ok := ServiceVersionFromBuildInfo(); ok {
		return version, true
	}
	if revision, ok := os.LookupEnv("K_REVISION"); ok {
		return revision, true
	}
	return "", false
}
