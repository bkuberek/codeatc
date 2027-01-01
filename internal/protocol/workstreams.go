package protocol

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Workstreams (data-model.md, "Workstreams"): a named part of a project's work, selected by a tracker project, a
// label or paths in the repository.
const (
	// MaxStreams is how many streams a project has at most.
	MaxStreams = 12
	// MaxStreamName is the longest name of a stream, in bytes.
	MaxStreamName = 200
	// MaxStreamPaths is how many paths a stream owns at most, and MaxStreamPath the longest, in bytes.
	MaxStreamPaths = 16
	MaxStreamPath  = 256
	// MaxStreamLabel is the longest label a label stream matches, in bytes.
	MaxStreamLabel = 64
	// MaxStreamSkip is how many tracker projects a project's stream_skip holds at most.
	MaxStreamSkip = 100

	// The kinds of a stream's scope.
	StreamScopeNone           = "none"
	StreamScopeTrackerProject = "tracker_project"
	StreamScopeLabel          = "label"

	// The leads of a stream. W1 takes none only; W3 adds standing and W4 on_demand.
	StreamLeadNone     = "none"
	StreamLeadStanding = "standing"
	StreamLeadOnDemand = "on_demand"

	// The values of a project's streams_from_tracker.
	StreamsPropose = "propose"
	StreamsCreate  = "create"

	EventStreamCreated = "stream.created"
	EventStreamUpdated = "stream.updated"
	EventStreamDeleted = "stream.deleted"
)

// StreamChanges is the data of stream.created, stream.updated and stream.deleted: stream_id, slug and the fields
// that changed, never the notes file's contents.
type StreamChanges map[string]any

var streamSlug = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ValidStreamSlug says whether s has the shape of a stream's slug and is not one of the reserved words of roles.
func ValidStreamSlug(s string) bool {
	if !streamSlug.MatchString(s) {
		return false
	}
	for _, r := range ReservedRoleSlugs {
		if r == s {
			return false
		}
	}
	return true
}

// ValidTrackerProjectID says whether id is a tracker project's ID a stream can name: a Linear project UUID.
func ValidTrackerProjectID(id string) bool { return linearProjectPattern.MatchString(id) }

// StreamSlugFrom makes a stream's slug from a name (work.md, "Streams from the tracker"): lowercase, every run of
// other characters one hyphen, at most 32 bytes, "s-" before one that does not start with a letter. It answers ""
// only for a name with no letter or digit.
func StreamSlugFrom(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
			continue
		}
		dash = true
	}
	s := b.String()
	if s == "" {
		return ""
	}
	if s[0] < 'a' || s[0] > 'z' {
		s = "s-" + s
	}
	if len(s) > 32 {
		s = strings.TrimRight(s[:32], "-")
	}
	return s
}

// ValidateStreamPath refuses a stream's path that data-model.md, "Workstreams" does not take: relative, at most
// MaxStreamPath bytes, with no "..", backslash or control character, optionally "<repository slug>:<prefix>". It
// answers the repository slug, "" for the home repository.
func ValidateStreamPath(p string) (string, error) {
	repo := ""
	if i := strings.IndexByte(p, ':'); i >= 0 {
		repo, p = p[:i], p[i+1:]
		if !projectRefSlug.MatchString(repo) {
			return "", fmt.Errorf("a stream's path names a repository by its slug before the colon")
		}
	}
	switch {
	case p == "" || len(p) > MaxStreamPath:
		return "", fmt.Errorf("a stream's path is 1 to %d bytes", MaxStreamPath)
	case strings.HasPrefix(p, "/") || strings.Contains(p, `\`):
		return "", errors.New("a stream's path is relative to its repository, without a backslash")
	case strings.IndexFunc(p, unicode.IsControl) >= 0 || !utf8.ValidString(p):
		return "", errors.New("a stream's path has no control character")
	}
	for _, part := range strings.Split(strings.TrimSuffix(p, "/"), "/") {
		if part == ".." || part == "." || part == "" {
			return "", errors.New("a stream's path has no empty, . or .. element")
		}
	}
	return repo, nil
}

// ValidateStreamNotesPath refuses a notes path that is not one .md file relative to its root, by the rules of the
// files tracker's reference without a glob.
func ValidateStreamNotesPath(p string) error {
	if err := validateFilesRef(p); err != nil {
		return errors.New("a stream's notes file is a .md file relative to its root, with no empty, ., .. or .git element")
	}
	if strings.ContainsAny(p, "*?[") {
		return errors.New("a stream's notes file is one file, not a glob")
	}
	return nil
}

var projectRefSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// CodeStreamInUse refuses deleting a stream with a live session, and changing its lead while it has a live
// coordinator.
const CodeStreamInUse = "stream_in_use"

// CodeStreamSkipFull refuses adding a tracker project to a project's stream_skip when it holds MaxStreamSkip already:
// deleting a tracker project stream, moving its scope off the tracker project, or dismissing a proposal. The owner
// clears the list first.
const CodeStreamSkipFull = "stream_skip_full"

// StreamCoordinatorAddress is the address of a stream's coordinator, coordinator:<project>/<stream> (messaging.md,
// "Addressing"): the stream's live coordinator, else the project's.
func StreamCoordinatorAddress(project, stream string) string {
	return AddressCoordinator + project + "/" + stream
}

// StreamProjectAddress is the address of every live session of a stream, project:<project>/<stream>.
func StreamProjectAddress(project, stream string) string {
	return AddressProject + project + "/" + stream
}

// SplitStreamTarget splits the value of a coordinator: or project: address into the project and the stream. scoped
// says the value holds a "/": the address names a stream, and an empty stream after the "/" names none, never the
// whole project (messaging.md, "Addressing").
func SplitStreamTarget(value string) (project, stream string, scoped bool) {
	return strings.Cut(value, "/")
}
