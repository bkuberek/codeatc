package protocol

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// A session's handle (terminal.md, "Session handles"): a short, readable name, unique among every session, that
// names it in the UI, URLs, atc and message addresses. The lane ID stays the key.

// MaxHandle bounds a handle, in characters: a launch with no name takes its handle as its name, and a name is at
// most MaxSessionName characters.
const MaxHandle = MaxSessionName

// HandleOwner is the one word a handle may never be: it is the owner's address.
const HandleOwner = "owner"

// MaxHandleCounterTries is how many values of a prefix's counter a default handle tries before it takes the lane's
// last six characters instead (terminal.md, "Session handles", Taken).
const MaxHandleCounterTries = 100

// TmuxSessionPrefix starts the name of every managed tmux session: atc-<handle> (terminal.md, "Session naming").
const TmuxSessionPrefix = "lab-"

// AddressHandle names a session by its handle (messaging.md, "Addressing").
const AddressHandle = "handle:"

var (
	handlePattern      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)
	handleOther        = regexp.MustCompile(`[^a-z0-9]+`)
	tmuxSessionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)
)

// ValidHandle checks a handle: lowercase ASCII letters, digits and hyphens, starting and ending with a letter or a
// digit, 1 to 64 characters, and neither owner nor a ULID in either case, so a handle is never read as a lane ID.
func ValidHandle(handle string) error {
	switch {
	case !handlePattern.MatchString(handle):
		return errors.New("a handle is 1 to 64 lowercase letters, digits and hyphens, and starts and ends with a letter or a digit")
	case handle == HandleOwner:
		return errors.New("owner is the owner's address, not a handle")
	case LooksLikeULID(handle):
		return errors.New("a handle is never a ULID, which would read as a lane ID")
	}
	return nil
}

// LooksLikeULID says whether s is a ULID in either case.
func LooksLikeULID(s string) bool { return ValidULID(strings.ToUpper(s)) }

// HandleWord makes text into the characters a handle takes: lowercased, each run of other characters one hyphen,
// and the hyphens at both ends trimmed. It is how a name becomes a handle and a project slug or machine name a
// handle's prefix.
func HandleWord(text string) string {
	return strings.Trim(handleOther.ReplaceAllString(strings.ToLower(text), "-"), "-")
}

// HandleFromName derives a handle from a launch's name (terminal.md, "Session handles", From a given name): its
// handle word cut to 64 characters. It is empty when the result is no valid handle (empty, owner or a ULID), and
// the launch then takes the default handle.
func HandleFromName(name string) string {
	handle := cutHandle(HandleWord(name), MaxHandle)
	if ValidHandle(handle) != nil {
		return ""
	}
	return handle
}

// cutHandle cuts text to at most n characters and trims the hyphens it then ends in.
func cutHandle(text string, n int) string {
	if len(text) > n {
		text = text[:n]
	}
	return strings.TrimRight(text, "-")
}

// HandlePrefix is the first part of a session's default handle: the project's slug, or for a session with no
// project its machine's name, as a handle word. A prefix with nothing left is "session".
func HandlePrefix(projectSlug, machineName string) string {
	source := projectSlug
	if source == "" {
		source = machineName
	}
	if prefix := HandleWord(source); prefix != "" {
		return prefix
	}
	return "session"
}

// HandleCounterKey names the counter of a prefix and role in handle_counters: <prefix>-<role>, the whole prefix
// even when a handle has to cut it.
func HandleCounterKey(prefix, role string) string { return prefix + "-" + role }

// DefaultHandle is <prefix>-<role>-<n>, with the prefix cut (and a hyphen it ends in trimmed) so the whole fits 64
// characters. n is the counter's value, or the lane's last six characters when the counter gave up.
func DefaultHandle(prefix, role, n string) string {
	tail := "-" + role + "-" + n
	return cutHandle(prefix, MaxHandle-len(tail)) + tail
}

// DefaultHandleN is DefaultHandle with the counter's value.
func DefaultHandleN(prefix, role string, n int64) string {
	return DefaultHandle(prefix, role, strconv.FormatInt(n, 10))
}

// LaneSuffix is the last six characters of a lane ID in lowercase, which tell lanes apart where a name must be
// short.
func LaneSuffix(laneID string) string {
	lane := strings.ToLower(laneID)
	return lane[max(0, len(lane)-6):]
}

// SuffixedHandle is a taken handle with the suffix -<k> (k from 2), the part before it cut so the whole fits 64
// characters.
func SuffixedHandle(handle string, k int) string {
	tail := "-" + strconv.Itoa(k)
	return cutHandle(handle, MaxHandle-len(tail)) + tail
}

// TmuxSessionName is the tmux session of a managed session: atc-<handle>.
func TmuxSessionName(handle string) string { return TmuxSessionPrefix + handle }

// TmuxFallbackName is the tmux session of a managed session whose name another tmux session holds (an ended lane's
// dead pane): atc-<handle>-<the lane's last six characters>.
func TmuxFallbackName(handle, laneID string) string {
	return TmuxSessionPrefix + handle + "-" + LaneSuffix(laneID)
}

// ValidTmuxSessionName checks the name of a tmux session the console asks atcd to give: lowercase letters, digits
// and hyphens, starting with a letter or a digit, at most 100 characters. The name never holds the characters tmux
// reads in a target (`:`, `.`, `=`).
func ValidTmuxSessionName(name string) error {
	if !tmuxSessionPattern.MatchString(name) {
		return errors.New("a tmux session name is 1 to 100 lowercase letters, digits and hyphens")
	}
	return nil
}

// LaneRef is a session as a caller names it where a lane ID is taken: a lane ID, or a handle.
type LaneRef struct {
	LaneID string
	Handle string
}

// ParseLaneRef reads where a lane ID is taken (terminal.md, "Session handles", Resolving): lane:<id> and a value that
// is a ULID (in either case) are a lane ID, handle:<h> and any other value a handle. A value that is neither a lane
// ID nor a valid handle is an error.
func ParseLaneRef(value string) (LaneRef, error) {
	value = strings.TrimSpace(value)
	if id, ok := strings.CutPrefix(value, AddressLane); ok {
		if !LooksLikeULID(id) {
			return LaneRef{}, errors.New("lane:<id> names a lane ID, a ULID")
		}
		return LaneRef{LaneID: strings.ToUpper(id)}, nil
	}
	if LooksLikeULID(value) {
		return LaneRef{LaneID: strings.ToUpper(value)}, nil
	}
	handle, _ := strings.CutPrefix(value, AddressHandle)
	if err := ValidHandle(handle); err != nil {
		return LaneRef{}, errors.New("names no session: give its lane ID or its handle (atc sessions lists them)")
	}
	return LaneRef{Handle: handle}, nil
}

// ValidLaneRef says whether a value names a session as ParseLaneRef reads it.
func ValidLaneRef(value string) bool {
	_, err := ParseLaneRef(value)
	return err == nil
}
