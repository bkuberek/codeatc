package protocol

import (
	"fmt"
	"slices"
	"strings"
)

// EffortValues lists launch values verified against the provider CLI; empty uses its default.
// Codex's model cache advertises its reasoning levels; individual models may support a subset.
func EffortValues(provider string) []string {
	values := []string{"low", "medium", "high", "xhigh", "max"}
	if provider == ProviderCodex || provider == "" {
		values = append(values, "ultra", "persistent")
	}
	return values
}

// ValidateEffort refuses effort the provider does not accept, naming the supported values.
func ValidateEffort(provider, effort string) error {
	if effort == "" {
		return nil
	}
	values := EffortValues(provider)
	if !slices.Contains(values, effort) {
		return fmt.Errorf("effort for %s is empty (the CLI's default) or one of: %s", provider, strings.Join(values, ", "))
	}
	return nil
}
