package build

import (
	"runtime/debug"
	"testing"
)

func TestFromModule(t *testing.T) {
	installed := func(version string, settings ...debug.BuildSetting) *debug.BuildInfo {
		info := &debug.BuildInfo{Settings: settings}
		info.Main.Version = version
		return info
	}
	fromCheckout := []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.revision", Value: "1a2b3c4d"}}

	for _, c := range []struct {
		why     string
		version string
		info    *debug.BuildInfo
		want    string
	}{
		{"go install ...@v0.5.0", "dev", installed("v0.5.0"), "0.5.0"},
		{"a pre-release tag", "dev", installed("v0.6.0-rc.1"), "0.6.0-rc.1"},
		{"the ldflags of a release win", "0.5.0", installed("v0.4.0"), "0.5.0"},
		{"go build in a checkout", "dev", installed("(devel)", fromCheckout...), "dev"},
		{"go build in a checkout at a tag", "dev", installed("v0.5.0", fromCheckout...), "dev"},
		{"go build with uncommitted work", "dev", installed("v0.5.1-0.20261020123456-1a2b3c4d5e6f+dirty", fromCheckout...), "dev"},
		{"go install ...@a-commit", "dev", installed("v0.5.1-0.20261020123456-1a2b3c4d5e6f"), "dev"},
		{"a pseudo-version after a pre-release", "dev", installed("v0.6.0-rc.1.0.20261020123456-1a2b3c4d5e6f"), "dev"},
		{"a test binary", "dev", installed(""), "dev"},
	} {
		if got := fromModule(c.version, c.info); got != c.want {
			t.Errorf("%s: version %q from %q, want %q", c.why, got, c.info.Main.Version, c.want)
		}
	}
}
