// Package version reports which build of secretapi is running.
package version

import "runtime/debug"

// Version is set at link time for builds that carry no module version, such
// as Docker images:
//
//	-ldflags "-X github.com/smallwat3r/secretapi/internal/version.Version=v1.2.3"
var Version string

// readBuildInfo is a variable so tests can stub the build information.
var readBuildInfo = debug.ReadBuildInfo

// String returns the version set at link time, else the module version Go
// records for "go install ...@v1.2.3" and builds from a git checkout, else
// "dev".
func String() string {
	if Version != "" {
		return Version
	}
	if info, ok := readBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return "dev"
}
