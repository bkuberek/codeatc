package protocol

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// EffortValues lists launch values verified against the provider CLI; empty uses its default.
// Codex's model cache advertises its reasoning levels; individual models may support a subset.
func EffortValues(provider string) []string {
	values := []string{"low", "medium", "high", "xhigh", "max"}
	if provider == ProviderCodex || provider == "" {
		values = append(values, "ultra")
	}
	return values
}

var effortName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidateEffort checks Claude's closed set and bounded Codex identifiers.
// An unresolved provider is checked again after launch resolves it.
func ValidateEffort(provider, effort string) error {
	if effort == "" {
		return nil
	}
	if provider == ProviderCodex || provider == "" {
		if !effortName.MatchString(effort) {
			return fmt.Errorf("effort must match ^[a-z][a-z0-9_-]{0,31}$")
		}
		return nil
	}
	values := EffortValues(provider)
	if !slices.Contains(values, effort) {
		return fmt.Errorf("effort for %s is empty (the CLI's default) or one of: %s", provider, strings.Join(values, ", "))
	}
	return nil
}
