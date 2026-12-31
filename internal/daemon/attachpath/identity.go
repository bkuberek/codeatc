package attachpath

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The places a file may not come from, decided by what each directory is rather than by how a path spells it. A
// spelling check misses the other names a file system gives one directory: on macOS, APFS case folding (".awſ" is
// ".aws") and the Data volume's firmlink (/System/Volumes/Data/<path> is /<path>). Open walks the real path
// one directory at a time without following links (openNoLinks) and compares each directory it went through, by
// device and inode, with the refused directories.

// errLinked is a walk that met a link, or something other than a directory, where the checked real path had a
// directory or the file: the path changed after the check.
var errLinked = errors.New("a link or a file where a directory was")

// fileID is a file's device and inode.
type fileID struct{ dev, ino uint64 }

// step is one directory the walk went through: its name in its parent and its identity.
type step struct {
	name string
	id   fileID
}

// refusedPlace is a directory that exists on this machine and that no attached file may come from, with the
// rule for the refusal's message; state marks atcd's state directory, which the delivered exception lifts.
type refusedPlace struct {
	id    fileID
	rule  string
	state bool
}

// refusedPlaces are the refused directories that exist: each of protocol.RefusedDirectories below the home, and
// atcd's state directory, with their links followed.
func (r Rules) refusedPlaces() []refusedPlace {
	var out []refusedPlace
	add := func(dir, rule string, state bool) {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			if id, ok := idOf(info); ok {
				out = append(out, refusedPlace{id: id, rule: rule, state: state})
			}
		}
	}
	if r.Home != "" {
		for _, dir := range protocol.RefusedDirectories {
			add(filepath.Join(r.Home, filepath.FromSlash(dir)), "~/"+dir+" or a path inside it", dir == defaultStateDir)
		}
	}
	if r.StateDir != "" {
		add(r.StateDir, "atcd's state directory, which holds its credential", true)
	}
	return out
}

// placeRefusal says why a file reached through the directories of steps may not be attached, or "" when it may:
// one of them is a refused directory. With allowDelivered, a file whose directory is a message's directory right
// below the attachments directory (itself a directory, not a link) is a file atcd delivered, and atcd's state
// directory is not refused for it.
func (r Rules) placeRefusal(steps []step, allowDelivered bool) string {
	places := r.refusedPlaces()
	if len(places) == 0 {
		return ""
	}
	delivered := allowDelivered && r.deliveredSteps(steps)
	for _, s := range steps {
		for _, p := range places {
			if lifted := delivered && p.state; p.id == s.id && !lifted {
				return "it is in " + p.rule
			}
		}
	}
	return ""
}

// deliveredSteps says whether the last two directories of a walk are the attachments directory and a message's
// directory in it.
func (r Rules) deliveredSteps(steps []step) bool {
	if len(steps) < 2 || r.AttachmentsDir == "" || !protocol.ValidULID(steps[len(steps)-1].name) {
		return false
	}
	info, err := os.Lstat(r.AttachmentsDir)
	if err != nil || !info.IsDir() {
		return false
	}
	id, ok := idOf(info)
	return ok && steps[len(steps)-2].id == id
}
