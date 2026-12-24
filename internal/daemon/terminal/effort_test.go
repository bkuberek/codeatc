package terminal

import (
	"slices"
	"strconv"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestLaunchArgumentsEffort(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		efforts := append([]string{""}, protocol.EffortValues(provider)...)
		if provider == protocol.ProviderCodex {
			efforts = append(efforts, "future-effort")
		}
		for _, effort := range efforts {
			item := protocol.LaunchItem{Provider: provider, PermissionMode: "default", Effort: effort}
			args, err := launchArguments(item, "UUID", "task", "/srv/example", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			flag, value := "--effort", effort
			if provider == "codex" {
				flag, value = "-c", "model_reasoning_effort="+strconv.Quote(effort)
			}
			idx := slices.Index(args, value)
			if effort != "" && (idx < 1 || args[idx-1] != flag) {
				t.Errorf("%s/%s: %q", provider, effort, args)
			}
			if effort == "" && (slices.Contains(args, "--effort") || slices.Contains(args, "model_reasoning_effort=")) {
				t.Errorf("default adds effort flag: %q", args)
			}
		}
		if _, err := launchArguments(protocol.LaunchItem{Provider: provider, PermissionMode: "default", Effort: "invalid"}, "UUID", "task", "/srv/example", nil, nil); err == nil && provider == protocol.ProviderClaude {
			t.Fatal("invalid Claude effort accepted")
		}
	}
}
