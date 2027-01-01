package protocol_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestCLIVersionKeepsOnlyAShortPlainVersion(t *testing.T) {
	for in, want := range map[string]string{
		"2.1.353":                      "2.1.353",
		"0.179.0":                      "0.179.0",
		"0.177.3-beta.1":               "0.177.3-beta.1",
		"1.0.0+build.7":                "1.0.0+build.7",
		"3.3a":                         "3.3a",
		"":                             "",
		"v1.2.3":                       "",
		"1.2.3 (Claude Code)":          "",
		"1.2.3\n":                      "",
		"1.2.3<script>":                "",
		"1.2.\u202e3":                  "",
		"1." + strings.Repeat("9", 31): "",
		"1." + strings.Repeat("9", 30): "1." + strings.Repeat("9", 30),
	} {
		if got := protocol.CLIVersion(in); got != want {
			t.Errorf("CLIVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanProviderVersionsDropsOnlyTheBadOnes(t *testing.T) {
	providers := []protocol.ProviderInfo{
		{Provider: protocol.ProviderClaude, Present: true, Version: "2.1.353", SignIn: protocol.SignedIn},
		{Provider: protocol.ProviderCodex, Present: true, Version: "0.179.0 " + strings.Repeat("x", 300), SignIn: protocol.SignedIn},
	}
	protocol.CleanProviderVersions(providers)
	if providers[0].Version != "2.1.353" || providers[1].Version != "" || !providers[1].Present || providers[1].SignIn != protocol.SignedIn {
		t.Fatalf("providers = %+v: only the unreadable version goes, the rest stays", providers)
	}
}
