package protocol_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestLaunchEffortValidation(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		for _, effort := range append([]string{""}, protocol.EffortValues(provider)...) {
			if err := protocol.ValidateLaunchOptions(protocol.LaunchOptions{Effort: effort}, provider); err != nil {
				t.Errorf("%s/%s: %v", provider, effort, err)
			}
		}
		if provider == protocol.ProviderCodex {
			for _, effort := range []string{"future-effort", "HIGH", "high --help", " high"} {
				if err := protocol.ValidateEffort(provider, effort); err != nil {
					t.Errorf("Codex schema string %q: %v", effort, err)
				}
			}
			continue
		}
		for _, effort := range []string{"invalid", "HIGH", "high --help", " high"} {
			err := protocol.ValidateEffort(provider, effort)
			if err == nil || !strings.Contains(err.Error(), "low, medium, high, xhigh, max") {
				t.Errorf("%s/%q: %v", provider, effort, err)
			}
		}
	}
	if err := protocol.ValidateEffort("claude", "ultra"); err == nil {
		t.Fatal("Claude accepted Codex-only effort")
	}
	if err := protocol.ValidateLaunchOptions(protocol.LaunchOptions{CodexConfig: protocol.CodexConfig{"model_reasoning_effort": "high"}}, "codex"); err == nil {
		t.Fatal("effort bypassed typed field through codex_config")
	}
}
