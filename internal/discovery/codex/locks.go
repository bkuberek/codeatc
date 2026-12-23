package codex

import "regexp"

var (
	threadID   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	lockName   = regexp.MustCompile(`^([0-9a-fA-F-]{36})\.lock$`)
	rolloutRe  = regexp.MustCompile(`^rollout-.+-([0-9a-fA-F-]{36})\.jsonl$`)
	datedParts = regexp.MustCompile(`^\d{4}$|^\d{2}$`)
)

// ValidThreadID says whether s is a thread ID, a UUID.
func ValidThreadID(s string) bool { return threadID.MatchString(s) }

// LockThread reads the thread ID out of the name of a thread-writer lock, `<thread-id>.lock`.
func LockThread(name string) (string, bool) {
	m := lockName.FindStringSubmatch(name)
	if m == nil || !ValidThreadID(m[1]) {
		return "", false
	}
	return m[1], true
}

// RolloutThread reads the thread ID out of a rollout's file name, `rollout-<timestamp>-<thread-id>.jsonl`.
func RolloutThread(name string) (string, bool) {
	m := rolloutRe.FindStringSubmatch(name)
	if m == nil || !ValidThreadID(m[1]) {
		return "", false
	}
	return m[1], true
}

// IsDatePart says whether a directory name is a year, month or day of the sessions tree.
func IsDatePart(name string) bool { return datedParts.MatchString(name) }
