package main

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseDiffKeepsTheNewSideOfEachHunk(t *testing.T) {
	diff := strings.Join([]string{
		"diff --git a/pkg/a_test.go b/pkg/a_test.go",
		"--- a/pkg/a_test.go",
		"+++ b/pkg/a_test.go",
		"@@ -3 +3,2 @@ func TestOne(t *testing.T) {",
		"@@ -10,2 +11 @@ func TestTwo(t *testing.T) {",
		"@@ -20,3 +20,0 @@ func TestThree(t *testing.T) {",
		"diff --git a/pkg/b_test.go b/pkg/b_test.go",
		"+++ b/pkg/b_test.go",
		"@@ -0,0 +1,2 @@",
	}, "\n")
	got := parseDiff(diff)
	want := map[string]lineSet{
		"pkg/a_test.go": {3: true, 4: true, 11: true, 20: true, 21: true},
		"pkg/b_test.go": {1: true, 2: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseDiff = %v, want %v", got, want)
	}
}

const plainFile = `package pkg

import "testing"

func helper() int { return 1 }

func deeper() int { return helper() }

// TestUsesHelper calls the helper.
func TestUsesHelper(t *testing.T) {
	_ = helper()
}

func TestUsesDeeper(t *testing.T) {
	_ = deeper()
}

func TestAlone(t *testing.T) {
	t.Log("alone")
}

func TestMain(m *testing.M) {}

func Testlowercase(t *testing.T) {}

func BenchmarkX(b *testing.B) {}
`

const browserFile = `//go:build browser && !windows

package pkg

import "testing"

func TestInABrowser(t *testing.T) {
	_ = helper()
}
`

const darwinNamedFile = `package pkg

import "testing"

func TestOnlyOnDarwinByName(t *testing.T) {
	_ = helper()
}
`

const darwinTaggedFile = `//go:build darwin

package pkg

import "testing"

func TestOnlyOnDarwinByTag(t *testing.T) {
	_ = helper()
}
`

func selectFrom(t *testing.T, changed map[string]lineSet, direct bool) []testPackage {
	t.Helper()
	files := map[string]string{
		"pkg/a_test.go": plainFile, "pkg/browser_test.go": browserFile,
		"pkg/ps_darwin_test.go": darwinNamedFile, "pkg/mac_test.go": darwinTaggedFile,
	}
	read := func(path string) ([]byte, error) {
		src, ok := files[path]
		if !ok {
			return nil, errors.New("no such file")
		}
		return []byte(src), nil
	}
	list := func(string) ([]string, error) {
		return []string{"pkg/a_test.go", "pkg/browser_test.go", "pkg/ps_darwin_test.go", "pkg/mac_test.go"}, nil
	}
	return selectTests(changed, read, list, direct)
}

func TestAChangedLineSelectsTheTestAroundIt(t *testing.T) {
	// Line 20 is inside TestAlone; line 9 is TestUsesHelper's doc comment.
	got := selectFrom(t, map[string]lineSet{"pkg/a_test.go": {20: true, 9: true}}, false)
	want := []testPackage{{Dir: "pkg", Tests: []string{"TestAlone", "TestUsesHelper"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("selected %+v, want %+v", got, want)
	}
}

func TestAChangedHelperSelectsEveryTestThatReachesIt(t *testing.T) {
	// Line 5 is helper: TestUsesHelper calls it, TestUsesDeeper through deeper, and the browser test in its own file
	// with its own build tag.
	got := selectFrom(t, map[string]lineSet{"pkg/a_test.go": {5: true}}, false)
	want := []testPackage{
		{Dir: "pkg", Tests: []string{"TestUsesDeeper", "TestUsesHelper"}},
		{Dir: "pkg", Tags: []string{"browser"}, Tests: []string{"TestInABrowser"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("selected %+v, want %+v", got, want)
	}
}

func TestANewFileSelectsAllItsTestsAndNothingElse(t *testing.T) {
	got := selectFrom(t, map[string]lineSet{"pkg/browser_test.go": wholeFile}, false)
	want := []testPackage{{Dir: "pkg", Tags: []string{"browser"}, Tests: []string{"TestInABrowser"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("selected %+v, want %+v", got, want)
	}
}

func TestOnlyFunctionsTheGoToolRunsAsTestsAreSelected(t *testing.T) {
	// TestMain, Testlowercase and BenchmarkX change, and none is a test to stress.
	got := selectFrom(t, map[string]lineSet{"pkg/a_test.go": {23: true, 25: true, 27: true}}, false)
	if len(got) != 0 {
		t.Errorf("selected %+v, want nothing", got)
	}
}

func TestDirectLeavesOutTheTestsThatOnlyReachAChangedHelper(t *testing.T) {
	// Line 5 is helper, line 20 is inside TestAlone.
	got := selectFrom(t, map[string]lineSet{"pkg/a_test.go": {5: true, 20: true}}, true)
	want := []testPackage{{Dir: "pkg", Tests: []string{"TestAlone"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("selected %+v, want %+v", got, want)
	}
}

func TestTrailerNames(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		want       []string
		bad        bool
	}{
		{"none", "docs only", nil, false},
		{"combined", "description\nStress-Tests: TestAlpha, TestBeta\nStress-Tests: TestAlpha\r\n", []string{"TestAlpha", "TestBeta"}, false},
		{"empty", "Stress-Tests:", nil, true},
		{"shell", "Stress-Tests: TestAlpha;$(touch /tmp/alpha)", nil, true},
		{"pattern", "Stress-Tests: Test.*", nil, true},
		{"subtest", "Stress-Tests: TestAlpha/child", nil, true},
		{"lowercase", "Stress-Tests: Testalpha", nil, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := trailerNames(tt.body)
			if (err != nil) != tt.bad || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, %v; want %v, bad=%v", got, err, tt.want, tt.bad)
			}
		})
	}
}

func TestCISelectionAddsNamesAndExcludesOnlyQuarantinedPairs(t *testing.T) {
	changed := []testPackage{{Dir: "pkg", Tests: []string{"TestAlpha", "TestBeta"}}}
	available := []testPackage{
		{Dir: "pkg", Tests: []string{"TestAlpha", "TestBeta"}},
		{Dir: "browser", Tags: []string{"browser"}, Tests: []string{"TestAlpha"}},
	}
	got, err := ciSelection(changed, available, []string{"TestAlpha"}, "# quarantine\npkg TestAlpha 1 alpha 2026-12-26\n")
	want := []testPackage{
		{Dir: "browser", Tags: []string{"browser"}, Tests: []string{"TestAlpha"}},
		{Dir: "pkg", Tests: []string{"TestBeta"}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v; want %+v", got, err, want)
	}
	if _, err := ciSelection(changed, available, []string{"TestMissing"}, ""); err == nil {
		t.Fatal("accepted nonexistent name")
	}
	if _, err := ciSelection(changed, available, nil, "invalid"); err == nil {
		t.Fatal("accepted malformed quarantine")
	}
	got, err = ciSelection(changed[:1], nil, nil, "pkg TestAlpha 1 alpha 2026-12-26\npkg TestBeta 2 beta 2026-12-26")
	if err != nil || len(got) != 0 {
		t.Fatalf("all quarantined: %v, %v", got, err)
	}
}

func TestTestsThatDoNotBuildOnTheCIPlatformAreLeftOut(t *testing.T) {
	// A changed darwin-only file, by its name or by its build line, has no tests on the Linux runners, and the helper
	// both of them call selects only the tests that build there.
	got := selectFrom(t, map[string]lineSet{"pkg/ps_darwin_test.go": wholeFile, "pkg/mac_test.go": wholeFile}, false)
	if len(got) != 0 {
		t.Errorf("selected %+v, want nothing", got)
	}
	got = selectFrom(t, map[string]lineSet{"pkg/a_test.go": {5: true}}, false)
	for _, p := range got {
		for _, name := range p.Tests {
			if strings.HasPrefix(name, "TestOnlyOnDarwin") {
				t.Errorf("selected %s, which does not build on %s/%s", name, ciGOOS, ciGOARCH)
			}
		}
	}
}
