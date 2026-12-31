package protocol_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// FoldCase compares names the way APFS does: by Unicode case folding, not only by lower case.
func TestFoldCaseFoldsEveryMemberOfACaseOrbit(t *testing.T) {
	for _, tc := range []struct{ a, b string }{
		{".aws", ".AWS"},
		{".aws", ".aw\u017f"},   // LATIN SMALL LETTER LONG S
		{".kube", ".\u212aube"}, // KELVIN SIGN
		{"auth.json", "AUTH.J\u017fON"},
		{"\u03c3", "\u03c2"}, // final and medial sigma
	} {
		if protocol.FoldCase(tc.a) != protocol.FoldCase(tc.b) {
			t.Errorf("FoldCase(%q) = %q, FoldCase(%q) = %q: want equal", tc.a, protocol.FoldCase(tc.a), tc.b, protocol.FoldCase(tc.b))
		}
	}
	if protocol.FoldCase("notes.txt") == protocol.FoldCase("notez.txt") {
		t.Error("FoldCase takes different names for one")
	}
}

func TestIsGitNameInAnyCase(t *testing.T) {
	for _, name := range []string{".git", ".GIT", ".Git", ".gIt"} {
		if !protocol.IsGitName(name) {
			t.Errorf("IsGitName(%q) = false", name)
		}
		if err := protocol.ValidBrowsePath(name + "/config"); err == nil {
			t.Errorf("ValidBrowsePath(%q) accepts it", name+"/config")
		}
	}
	for _, name := range []string{".github", "git", ".gitignore", "a.git"} {
		if protocol.IsGitName(name) {
			t.Errorf("IsGitName(%q) = true", name)
		}
	}
}

// With fold, a refused place spelled with a long s or a Kelvin sign is refused, as APFS opens it.
func TestRefusedPlaceFoldsUnicodeCase(t *testing.T) {
	home := "/home/user"
	for _, p := range []string{home + "/.aw\u017f/credentials", home + "/.\u212aube/config", home + "/.local/\u017ftate/atcd/credential"} {
		if _, refused := protocol.RefusedPlace(p, home, true); !refused {
			t.Errorf("RefusedPlace(%q, fold) = not refused", p)
		}
	}
}
