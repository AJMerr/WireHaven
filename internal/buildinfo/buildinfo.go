// Package buildinfo reports the version a WireHaven binary was built from.
package buildinfo

import "runtime/debug"

// Version is the version Go stamps from git at build time: the tag (v0.1.0) on a tagged
// commit, a pseudo-version between tags, and "(devel)" when built without git metadata.
func Version() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		return info.Main.Version
	}
	return "unknown"
}
