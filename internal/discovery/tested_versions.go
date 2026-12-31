package discovery

import (
	"regexp"
	"strings"
)

// TestedVersion is one fixture set: a CLI version captured on one OS and run by the tests
// (session-discovery.md, "Format drift", version gating).
type TestedVersion struct {
	Provider string
	Version  string
	OS       string
}

// TestedVersions lists one entry per captured fixture set under testdata/fixtures. The parsers do not depend on
// the OS, so a version is tested when any entry names it. A test checks that this list and the fixture
// tree agree.
var TestedVersions = []TestedVersion{
	{Provider: "claude", Version: "2.1.332", OS: "darwin"},
	{Provider: "claude", Version: "2.1.353", OS: "darwin"},
	{Provider: "claude", Version: "2.1.346", OS: "linux"},
	{Provider: "claude", Version: "2.1.353", OS: "linux"},
	{Provider: "codex", Version: "0.177.3", OS: "darwin"},
	{Provider: "codex", Version: "0.180.0", OS: "darwin"},
	{Provider: "codex", Version: "0.172.0", OS: "linux"},
	{Provider: "codex", Version: "0.180.0", OS: "linux"},
}

// Tested says whether the version of a provider's CLI is one the fixtures cover. An unlisted version gets
// the warning untested_version; versions decide warnings, never parsing.
func Tested(provider, version string) bool {
	for _, t := range TestedVersions {
		if t.Provider == provider && t.Version == version {
			return true
		}
	}
	return false
}

var versionNumber = regexp.MustCompile(`\d+(?:\.\d+)+`)

// ParseVersion takes the version number out of the output of `<cli> --version`: `codex-cli 0.177.3` is
// 0.177.3. It returns "" when the text holds none.
func ParseVersion(output string) string {
	return versionNumber.FindString(strings.TrimSpace(output))
}
