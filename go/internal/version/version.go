// Package version exposes the build version. The default value is
// overridden at build time via:
//
//	go build -ldflags "-X github.com/charlesqing/openobserve-mcp-server/internal/version.Version=v0.2.6"
package version

// Version is the server version. "dev" means an untagged local build.
var Version = "dev"

// String returns the printable version string.
func String() string {
	return Version
}
