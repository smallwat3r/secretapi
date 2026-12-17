package version

import (
	"runtime/debug"
	"testing"
)

func TestString(t *testing.T) {
	stub := func(main string, ok bool) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Version: main}}, ok
		}
	}
	cases := []struct {
		name      string
		linked    string
		buildInfo func() (*debug.BuildInfo, bool)
		want      string
	}{
		{"link time version wins", "v1.2.3", stub("v9.9.9", true), "v1.2.3"},
		{"module version from go install", "", stub("v1.2.3", true), "v1.2.3"},
		{"devel build", "", stub("(devel)", true), "dev"},
		{"no build info", "", stub("", false), "dev"},
	}

	origVersion, origRead := Version, readBuildInfo
	t.Cleanup(func() { Version, readBuildInfo = origVersion, origRead })
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			Version, readBuildInfo = c.linked, c.buildInfo
			if got := String(); got != c.want {
				t.Errorf("String() = %q, want %q", got, c.want)
			}
		})
	}
}
