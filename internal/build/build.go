// Package build is what this binary says it is: the version, where it came
// from, and the number that decides whether two machines can talk to each other.
//
// It is its own package because three different layers need it and none of them
// should depend on the others: the command layer prints it, the HTTP server
// answers it on /v1/health, and the relay refuses to work with a server whose
// api differs. Setting it from one place also means one -ldflags line rather
// than one per package.
package build

import (
	"fmt"
	"regexp"
	"runtime/debug"
	"strings"
)

// Version, Commit and Date are set at build time with -ldflags. A build from a
// working copy says so rather than claiming a release it is not.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

func init() {
	if info, ok := debug.ReadBuildInfo(); ok {
		Version = fromModule(Version, info)
	}
}

// release is a release tag and nothing else: not a pseudo-version, whose
// pre-release part carries a hyphen of its own, and nothing with build
// metadata, such as +dirty.
var release = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$`)

// fromModule is the version of a build that had no -ldflags but was still made
// from a release: `go install github.com/AlexParco/mnemo/cmd/mnemo@v0.5.0`
// builds the module at that tag, and Go records the tag. Without this such a
// binary says "dev", and `mnemo update` can never tell it is current.
//
// A build from a working copy stays "dev" even when Go names a version for it,
// which it does from the tags of the checkout: that build is whatever is in the
// files, not the release. It is told apart by the vcs settings Go records only
// for a working copy; a module downloaded to be installed has none. Its commit
// and date stay unknown: the module cache does not keep them.
func fromModule(version string, info *debug.BuildInfo) string {
	if version != "dev" || !release.MatchString(info.Main.Version) {
		return version
	}
	for _, setting := range info.Settings {
		if strings.HasPrefix(setting.Key, "vcs") {
			return version
		}
	}
	return strings.TrimPrefix(info.Main.Version, "v")
}

// API is the version of the HTTP interface and the relay that speaks to it.
//
// It is not the release version, and it does not move when the release version
// does: it changes only when the interface changes in a way the other side
// cannot handle. A server and a client must have the same number, and when they
// do not, the one that is older is told to update — which is only possible
// because this number says nothing about features, only about compatibility.
const API = 1

// Line is what `mnemo version` and `mnemo --version` print.
func Line() string {
	return fmt.Sprintf("mnemo %s (commit %s, built %s, api %d)", Version, Commit, Date, API)
}
