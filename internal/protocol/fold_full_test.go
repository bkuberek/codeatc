package protocol_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// APFS folds case with Unicode full case folding: "ß" is "ss" and a ligature is its letters.
func TestFoldCaseAppliesFullCaseFolding(t *testing.T) {
	for _, tc := range []struct{ a, b string }{
		{".ssh", ".\u00dfh"},                           // LATIN SMALL LETTER SHARP S
		{".ssh", ".\u1e9eh"},                           // LATIN CAPITAL LETTER SHARP S
		{".local/state/atcd", ".local/\ufb06ate/atcd"}, // LATIN SMALL LIGATURE ST
		{".local/state/atcd", ".local/\ufb05ate/atcd"}, // LATIN SMALL LIGATURE LONG S T
		{"config", "con\ufb01g"},                       // LATIN SMALL LIGATURE FI
		{".kube", ".\u212aube"},                        // KELVIN SIGN
		{"\u03c3\u03c3", "\u03c2\u03a3"},               // final, medial and capital sigma
	} {
		if protocol.FoldCase(tc.a) != protocol.FoldCase(tc.b) {
			t.Errorf("FoldCase(%q) = %q, FoldCase(%q) = %q: want equal", tc.a, protocol.FoldCase(tc.a), tc.b, protocol.FoldCase(tc.b))
		}
	}
}

// A refused place spelled with "ß" or a ligature is refused under fold, as APFS opens it.
func TestRefusedPlaceRefusesFullCaseFoldingAliases(t *testing.T) {
	home := "/home/user"
	for _, p := range []string{
		home + "/.\u00dfh",
		home + "/.\u00dfh/id_ed25519",
		home + "/.local/\ufb06ate/atcd",
		home + "/.con\ufb01g/gh",
		home + "/.\u212aube",
	} {
		if _, refused := protocol.RefusedPlace(p, home, true); !refused {
			t.Errorf("RefusedPlace(%q, fold) = not refused", p)
		}
		if err := protocol.RefusedLaunchPath(p, home, true); err == nil {
			t.Errorf("RefusedLaunchPath(%q, fold) = not refused", p)
		}
		if _, refused := protocol.RefusedFolderPlace(p, home, true); !refused {
			t.Errorf("RefusedFolderPlace(%q, fold) = not refused", p)
		}
	}
	if _, refused := protocol.RefusedFolderPlaceAtRoot(home+"/development/.worktree\u00df/x", home, true, home+"/development/.worktreess"); !refused {
		t.Error("RefusedFolderPlaceAtRoot does not fold the worktree root fully")
	}
}

// HFS+ ignores some code points in a name, so ".g\u200cit" is .git there.
func TestIsGitNameIgnoresTheCodePointsHFSPlusIgnores(t *testing.T) {
	for _, name := range []string{".g\u200cit", "\u200d.git", ".gi\u200et", ".git\u200f", ".g\u202ait", ".G\u202eIT", ".g\u206ait", ".g\u206fit", "\ufeff.git"} {
		if !protocol.IsGitName(name) {
			t.Errorf("IsGitName(%q) = false", name)
		}
		if err := protocol.ValidBrowsePath(name + "/config"); err == nil {
			t.Errorf("ValidBrowsePath(%q) accepts it", name+"/config")
		}
	}
	if protocol.IsGitName(".g\u200bit") { // ZERO WIDTH SPACE, which HFS+ keeps
		t.Error("IsGitName ignores U+200B")
	}
}
