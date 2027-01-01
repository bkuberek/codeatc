package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// The Digest classes of messaging.md, "Digest": the messages to a coordinator that the console may hold for a digest
// instead of delivering them at once. Every other message wakes.
const (
	DigestPeerNotice      = "peer_notice"      // a notice (kind notice) from a session
	DigestLaunchStarted   = "launch_started"   // a queued launch started
	DigestApprovalGranted = "approval_granted" // an approval was granted
	DigestCancellation    = "cancellation"     // a queued launch or command was cancelled by another actor
	DigestConfirmation    = "confirmation"     // the console confirms something the coordinator did
	DigestConsoleNotice   = "console_notice"   // any other notice of the console
)

// AllDigestClasses are the Digest classes, in the order the spec lists them: the default of digest_classes.
var AllDigestClasses = []string{
	DigestPeerNotice, DigestLaunchStarted, DigestApprovalGranted, DigestCancellation, DigestConfirmation,
	DigestConsoleNotice,
}

// The economy settings' defaults and bounds (messaging.md, "Digest"; data-model.md, "Projects").
const (
	DefaultDigestMaxItems = 10
	MaxDigestHoldMinutes  = 1440
	MaxDigestMaxItems     = 100
	// MaxContextTokens bounds the context thresholds of coordinators.md: coordinator_compact_above_tokens and
	// reuse_below_tokens.
	MaxContextTokens = 10_000_000
)

// Economy is a project's economy settings, read from projects.economy: one JSON object whose absent keys take their
// defaults, so '{}' is today's behaviour.
type Economy struct {
	// DigestHoldMinutes is how long the console holds a coordinator's Digest messages; 0, the default, is no digest.
	DigestHoldMinutes int `json:"digest_hold_minutes"`
	// DigestMaxItems is the number of held messages that flushes the digest at once.
	DigestMaxItems int `json:"digest_max_items"`
	// DigestClasses are the Digest classes the console holds; the rest wake. Every class by default.
	DigestClasses []string `json:"digest_classes"`
	// CoordinatorCompactAboveTokens has the console compact an idle coordinator between tasks once its context is at or
	// above it (coordinators.md, "Compaction"); 0, the default, is off.
	CoordinatorCompactAboveTokens int64 `json:"coordinator_compact_above_tokens"`
	// ReuseBelowTokens is the context under which the coordinator may give a finished worker its next task
	// (coordinators.md, "Rules in the coordinator brief"); 0, the default, keeps the rule without a threshold.
	ReuseBelowTokens int64 `json:"reuse_below_tokens"`
	// ReviewSizing sizes reviews to the work they review (slice E3, economy_review.go): the reviewer at the work's
	// tier, CI first, fix-range reviews. Off by default.
	ReviewSizing bool `json:"review_sizing"`
	// Tiering is slice E1's tier settings and order of work (economy_tiers.go).
	Tiering
	// Escalating is slice E3's escalation settings (economy_escalation.go).
	Escalating
	// BudgetGuard is the budget guard's settings (coordinators.md, "Budget guard"), off by default.
	BudgetGuard
	// Preset is the preset the owner applied last in the Models and tiers panel, "" for none (economy_preset.go).
	Preset string `json:"preset"`
}

// Holds says whether the console holds a message of this Digest class for the project's coordinator.
func (e Economy) Holds(class string) bool {
	return e.DigestHoldMinutes > 0 && class != "" && slices.Contains(e.DigestClasses, class)
}

// economyKeys are the keys projects.economy may hold, each with its check. A later slice adds its keys here.
var economyKeys = map[string]func(json.RawMessage) error{
	"digest_hold_minutes":              intIn("digest_hold_minutes", 0, MaxDigestHoldMinutes),
	"digest_max_items":                 intIn("digest_max_items", 1, MaxDigestMaxItems),
	"coordinator_compact_above_tokens": intIn("coordinator_compact_above_tokens", 0, MaxContextTokens),
	"reuse_below_tokens":               intIn("reuse_below_tokens", 0, MaxContextTokens),
	"digest_classes": func(raw json.RawMessage) error {
		var classes []string
		if err := json.Unmarshal(raw, &classes); err != nil || classes == nil {
			return invalid("digest_classes is a list of classes")
		}
		for _, c := range classes {
			if !slices.Contains(AllDigestClasses, c) {
				return invalid("digest_classes: unknown class %q (one of %v)", c, AllDigestClasses)
			}
		}
		return nil
	},
}

func intIn(key string, lo, hi int) func(json.RawMessage) error {
	return func(raw json.RawMessage) error {
		var n int
		if err := json.Unmarshal(raw, &n); err != nil || n < lo || n > hi {
			return invalid("%s is a whole number from %d to %d", key, lo, hi)
		}
		return nil
	}
}

// EconomyKeys lists the keys projects.economy accepts, sorted.
func EconomyKeys() []string { return slices.Sorted(maps.Keys(economyKeys)) }

// EconomySettings reads the project's economy settings with their defaults.
func (p Project) EconomySettings() Economy { return ParseEconomy(p.Economy) }

// ParseEconomy reads a stored economy object with its defaults. A value that does not parse is its default: the
// store only writes objects that MergeEconomy checked.
func ParseEconomy(raw json.RawMessage) Economy {
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(orEmptyObject(raw), &doc)
	e := Economy{DigestMaxItems: DefaultDigestMaxItems, DigestClasses: slices.Clone(AllDigestClasses)}
	e.Tiering = parseTiering(doc)
	e.ReviewSizing = parseReviewSizing(doc)
	e.Escalating = parseEscalating(doc)
	e.BudgetGuard = parseBudgetGuard(doc)
	e.Preset = parsePreset(doc)
	if v, ok := doc["digest_hold_minutes"]; ok {
		_ = json.Unmarshal(v, &e.DigestHoldMinutes)
	}
	if v, ok := doc["digest_max_items"]; ok {
		_ = json.Unmarshal(v, &e.DigestMaxItems)
	}
	if v, ok := doc["coordinator_compact_above_tokens"]; ok {
		_ = json.Unmarshal(v, &e.CoordinatorCompactAboveTokens)
	}
	if v, ok := doc["reuse_below_tokens"]; ok {
		_ = json.Unmarshal(v, &e.ReuseBelowTokens)
	}
	if v, ok := doc["digest_classes"]; ok {
		var classes []string
		if json.Unmarshal(v, &classes) == nil && classes != nil {
			e.DigestClasses = classes
		}
	}
	return e
}

// MergeEconomy applies a patch to a stored economy object, as a JSON merge patch one level deep: each key of the patch
// replaces the stored value, and a key whose value is null is removed, back to its default. The result is checked
// whole: an unknown key, or a value out of its range, is invalid. It returns the merged object, compact.
func MergeEconomy(stored, patch json.RawMessage) (json.RawMessage, error) {
	var doc, changes map[string]json.RawMessage
	if err := json.Unmarshal(orEmptyObject(stored), &doc); err != nil {
		return nil, fmt.Errorf("store: stored economy settings: %w", err)
	}
	if doc == nil {
		doc = map[string]json.RawMessage{}
	}
	if err := json.Unmarshal(orEmptyObject(patch), &changes); err != nil || changes == nil {
		return nil, invalid("economy is a JSON object")
	}
	for k, v := range changes {
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			delete(doc, k)
			continue
		}
		doc[k] = v
	}
	if err := ValidateEconomy(doc); err != nil {
		return nil, err
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("store: economy settings: %w", err)
	}
	return out, nil
}

// ValidateEconomy checks an economy object's keys and values.
func ValidateEconomy(doc map[string]json.RawMessage) error {
	for _, k := range slices.Sorted(maps.Keys(doc)) {
		check, ok := economyKeys[k]
		if !ok {
			return invalid("economy: unknown setting %q (one of %v)", k, EconomyKeys())
		}
		if err := check(doc[k]); err != nil {
			return err
		}
	}
	return validateBudgetGuard(doc)
}

// ClassWake marks a message that always wakes its coordinator: NewMessage.Class for the console's own notices that
// need a decision (messaging.md, "Digest").
const ClassWake = "wake"

// DigestClassOf is the Digest class of a message, or "" when it wakes: the class its sender in the console set, else
// the owner's messages and every message of an owner request wake, a session's notice is peer_notice and its other
// kinds wake, and a notice of the console is console_notice.
func DigestClassOf(m NewMessage) string {
	switch {
	case m.Class == ClassWake:
		return ""
	case m.Class != "":
		return m.Class
	case m.FromKind == FromOwner || m.RequestID != "":
		return ""
	case m.FromKind == FromSession:
		if m.Kind == MsgNotice {
			return DigestPeerNotice
		}
		return ""
	default:
		return DigestConsoleNotice
	}
}
