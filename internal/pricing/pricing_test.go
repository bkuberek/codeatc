package pricing

import (
	"math"
	"testing"
)

func TestTheEmbeddedTableParses(t *testing.T) {
	table := Default()
	if table.AsOf == "" || len(table.Models) < 20 {
		t.Fatalf("table = %q with %d models", table.AsOf, len(table.Models))
	}
	for _, m := range table.Models {
		if m.Input <= 0 || m.Output <= 0 {
			t.Errorf("%s has no input or output price", m.ID)
		}
		if m.Provider == "claude" && (m.CacheRead <= 0 || m.CacheCreation <= 0) {
			t.Errorf("%s has no cache prices", m.ID)
		}
	}
}

func TestNormalize(t *testing.T) {
	for _, tc := range []struct{ provider, in, want string }{
		{"claude", "claude-opus-5-5", "claude-opus-5-5"},
		{"claude", "claude-opus-5-5[1m]", "claude-opus-5-5"},
		{"claude", "claude-sonnet-4-5-20250929", "claude-sonnet-4-5"},
		{"claude", "Claude-Opus-4.5", "claude-opus-4-5"},
		{"claude", "anthropic/claude-haiku-4-5-latest", "claude-haiku-4-5"},
		{"codex", "GPT-5.3-codex", "gpt-5.3-codex"},
		{"codex", "openai/gpt-5.2", "gpt-5.2"},
	} {
		if got := Normalize(tc.provider, tc.in); got != tc.want {
			t.Errorf("Normalize(%q, %q) = %q, want %q", tc.provider, tc.in, got, tc.want)
		}
	}
}

func TestCost(t *testing.T) {
	table := Default()
	// 1M of each counter on Opus 5.5: 4 + 20 + 0.2 + 5.
	got, ok := table.Cost("claude", "claude-opus-5-5", Tokens{Input: 1e6, Output: 1e6, CacheRead: 1e6, CacheCreation: 1e6})
	if !ok || math.Abs(got-29.2) > 1e-9 {
		t.Errorf("opus 5.5 = %v, %v", got, ok)
	}
	got, ok = table.Cost("codex", "gpt-5.3-codex", Tokens{Input: 2e6, Output: 1e6, CacheRead: 4e6, CacheCreation: 9e6})
	if !ok || math.Abs(got-(2*1.75+14+4*0.175)) > 1e-9 {
		t.Errorf("gpt-5.3-codex = %v, %v (cache writes are free)", got, ok)
	}
	// gpt-6.1-sol, the Codex model of the runs proposal 0011 measured: 2 + 10 + 4 * 0.1 for 1M input, 1M output and 4M cached.
	got, ok = table.Cost("codex", "gpt-6.1-sol", Tokens{Input: 1e6, Output: 1e6, CacheRead: 4e6})
	if !ok || math.Abs(got-12.4) > 1e-9 {
		t.Errorf("gpt-6.1-sol = %v, %v", got, ok)
	}
}

func TestAnUnknownModelHasNoEstimate(t *testing.T) {
	for _, model := range []string{"", "haiku", "gpt-9-nova", "claude-opus-9"} {
		if got, ok := Default().Cost("claude", model, Tokens{Input: 1000}); ok || got != 0 {
			t.Errorf("model %q = %v, %v; want no estimate", model, got, ok)
		}
	}
	// The provider is part of the key: a Claude name does not price a Codex model.
	if _, ok := Default().Cost("codex", "claude-opus-5-5", Tokens{Input: 1}); ok {
		t.Error("a claude model priced under codex")
	}
}

func TestParseRefusesABrokenTable(t *testing.T) {
	for name, raw := range map[string]string{
		"not json":  `{`,
		"no as_of":  `{"models":[]}`,
		"bad prov":  `{"as_of":"2026-01-01","models":[{"provider":"x","id":"a"}]}`,
		"no id":     `{"as_of":"2026-01-01","models":[{"provider":"claude"}]}`,
		"negative":  `{"as_of":"2026-01-01","models":[{"provider":"claude","id":"a","input":-1}]}`,
		"duplicate": `{"as_of":"2026-01-01","models":[{"provider":"claude","id":"a"},{"provider":"claude","id":"a"}]}`,
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}
