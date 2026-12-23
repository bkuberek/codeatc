// Package version holds the build version shared by all binaries.
package version

// These are set at link time with
// -ldflags "-X github.com/bkuberek/codeatc/internal/version.Version=...".
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// String returns the one-line version for the binary called name.
func String(name string) string {
	return name + " " + Version + " (commit " + Commit + ", built " + Date + ")"
}
