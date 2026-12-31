package protocol

import (
	"path"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
)

// RefusedDirectories are the directories below a machine's home that no launch option may name and no attached
// file may come from, nor anything inside them (terminal.md, "Launch options", Where the paths may point;
// messaging.md, "Attachment paths"): they hold keys, credentials and the daemons' own state.
var RefusedDirectories = []string{
	".ssh", ".gnupg", ".aws", ".kube", ".docker", ".claude", ".codex", ".config",
	".local/state/atcd", ".local/share/atc-tower", ".local/share/keyrings", "Library/Keychains",
	// The daemons' state before the rename to CodeATC, which may still hold a credential (deployment.md, "Old
	// directories").
	".local/state/labd", ".local/share/lab-console",
}

// FoldsCase says whether paths on an OS compare ignoring case: macOS, whose file systems ignore case by default.
func FoldsCase(goos string) bool { return goos == "darwin" }

// FoldCase is a name or a path with its case folded the way a case-insensitive file system compares it, so that
// names APFS takes for one compare equal. It applies Unicode full case folding, as APFS does, under which "ß" is
// "ss", U+FB06 (LATIN SMALL LIGATURE ST) is "st", U+017F (LATIN SMALL LETTER LONG S) is "s" and U+212A (KELVIN SIGN)
// is "k", then replaces each rune by one member of its simple case-folding orbit, the same for every member.
// strings.ToLower is not enough: it leaves the long s and the ligatures alone. Composed and decomposed accents,
// which APFS also takes for one name, are not normalized: every refused name is ASCII.
func FoldCase(s string) string { return strings.Map(foldRune, cases.Fold().String(s)) }

// foldRune is the lower case of the smallest rune of r's simple case-folding orbit.
func foldRune(r rune) rune {
	lowest := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		lowest = min(lowest, f)
	}
	return unicode.ToLower(lowest)
}

// IsGitName says whether one element of a path names Git's directory, in any case: on a case-insensitive file system
// .GIT is .git, and a check that does not know the file system refuses every spelling. The code points HFS+ ignores
// in a name are ignored too, so ".g\u200cit" is .git, as on an HFS+ volume.
func IsGitName(name string) bool { return FoldCase(strings.Map(dropHFSIgnorable, name)) == ".git" }

// dropHFSIgnorable drops the code points HFS+ ignores in a name (the ones Git's is_hfs_dotgit skips): U+200C to
// U+200F, U+202A to U+202E, U+206A to U+206F and U+FEFF.
func dropHFSIgnorable(r rune) rune {
	switch {
	case r >= 0x200c && r <= 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x206a && r <= 0x206f, r == 0xfeff:
		return -1
	}
	return r
}

// RefusedPlace is the one check of the places no launch option and no attached file may name: the root, the home
// directory itself, and any of RefusedDirectories or a path inside one. p is an absolute path, home the machine's
// home directory (empty when unknown, which leaves only the root's check). With foldCase the comparison ignores
// case, as on macOS. It returns the rule a refused path breaks, for the refusal's message, and whether it is refused.
func RefusedPlace(p, home string, foldCase bool) (string, bool) {
	p = path.Clean(p)
	if p == "/" {
		return "the root directory", true
	}
	if home == "" {
		return "", false
	}
	home = path.Clean(home)
	if foldCase {
		p, home = FoldCase(p), FoldCase(home)
	}
	if p == home {
		return "the home directory", true
	}
	for _, dir := range RefusedDirectories {
		full := path.Join(home, dir)
		if foldCase {
			full = FoldCase(full)
		}
		if p == full || strings.HasPrefix(p, full+"/") {
			return "~/" + dir + " or a path inside it", true
		}
	}
	return "", false
}
