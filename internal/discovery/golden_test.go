package discovery_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery"
)

// TestGolden plays every fixture case through the engine and compares the events it emits with the case's
// expected.json, exactly. Run `go test ./internal/discovery -run TestGolden -update` after a change that
// should alter the output, and read the diff of the goldens before committing.
func TestGolden(t *testing.T) {
	for _, c := range listCases(t) {
		t.Run(c.name, func(t *testing.T) {
			got := marshalGolden(t, runCase(t, c))
			path := filepath.Join(c.dir, "expected.json")
			if *update {
				if err := os.WriteFile(path, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to write it)", err)
			}
			if string(got) != string(want) {
				t.Errorf("events differ from %s; run with -update and read the diff.\n--- got\n%s", path, firstDifference(string(want), string(got)))
			}
		})
	}
}

// firstDifference shows the first lines where two texts part, with a few lines around.
func firstDifference(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range min(len(w), len(g)) {
		if w[i] != g[i] {
			lo := max(0, i-3)
			hi := min(len(g), i+6)
			return "line " + strconv.Itoa(i+1) + "\nwant: " + w[i] + "\ngot:  " + g[i] + "\n" + strings.Join(g[lo:hi], "\n")
		}
	}
	return "one text is a prefix of the other"
}

// TestFixtureTreeAndTestedVersionsAgree checks that tested_versions.go lists exactly the versions the
// captured fixture sets hold: a captured set whose version is not listed would never be warned about, and a
// listed version with no fixture claims coverage nobody has.
func TestFixtureTreeAndTestedVersionsAgree(t *testing.T) {
	captured := map[discovery.TestedVersion]bool{}
	for _, c := range listCases(t) {
		if !c.meta.Synthetic {
			captured[discovery.TestedVersion{Provider: c.meta.Provider, Version: c.meta.Version, OS: c.meta.OS}] = true
		}
	}
	for v := range captured {
		if !discovery.Tested(v.Provider, v.Version) {
			t.Errorf("fixtures hold %s %s on %s, but tested_versions.go does not list it", v.Provider, v.Version, v.OS)
		}
	}
	for _, v := range discovery.TestedVersions {
		if !captured[v] {
			t.Errorf("tested_versions.go lists %+v, which has no captured fixture", v)
		}
	}
}

// TestEveryCaseHasAGolden catches a case added without its expected.json.
func TestEveryCaseHasAGolden(t *testing.T) {
	for _, c := range listCases(t) {
		if _, err := os.Stat(filepath.Join(c.dir, "expected.json")); err != nil {
			t.Errorf("%s has no expected.json", c.name)
		}
	}
}
