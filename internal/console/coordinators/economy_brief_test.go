package coordinators

import (
	"strings"
	"testing"
)

// With reuse_below_tokens set, step 8 reuses a finished worker only for a task in the same area under the threshold,
// and otherwise stops it for a fresh one; with coordinator_compact_above_tokens set, the rules say when the console
// compacts the coordinator and what to write down first. At 0 neither changes the brief (coordinators.md, "Rules in
// the coordinator brief", "Compaction").
func TestBriefEconomyRules(t *testing.T) {
	d := rolesData()
	plain, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	d.ReuseBelowTokens, d.CompactAboveTokens = 100000, 150000
	got, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "economy_short_contexts", got)
	for _, want := range []string{
		"give it its next task only when that task is in the same area as its last one and its context is under 100000 tokens",
		"your context is at least 150000 tokens, it types /compact at your prompt",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the brief does not say %q", want)
		}
		if strings.Contains(plain, want) {
			t.Errorf("the brief says %q with both settings off", want)
		}
	}
	if !strings.Contains(plain, "either give it its next task at once or stop it with atc_stop") || strings.Contains(got, "either give it its next task at once") {
		t.Errorf("step 8 does not follow reuse_below_tokens")
	}
}
