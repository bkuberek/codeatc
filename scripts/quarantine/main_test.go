package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var today = time.Date(2030, 1, 10, 0, 0, 0, 0, time.UTC)

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v; want %#v", got, want)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEmpty(t *testing.T) {
	rows, err := entries("# comment\n\n", today)
	equal(t, err, nil)
	equal(t, len(rows), 0)
}

func TestValidWindowInclusive(t *testing.T) {
	for _, date := range []string{"2030-01-10", "2030-01-17"} {
		t.Run(date, func(t *testing.T) {
			rows, err := entries("internal/alpha TestOne 123 alpha "+date, today)
			equal(t, err, nil)
			equal(t, rows, []entry{{"internal/alpha", "TestOne", "123"}})
		})
	}
}

func TestRejectPolicyViolations(t *testing.T) {
	for _, row := range []string{
		"internal/alpha TestOne 123 alpha 2030-01-09", "internal/alpha TestOne 123 alpha 2030-01-18",
		"internal/alpha TestOne alpha 2030-01-11", "internal/alpha TestOne - alpha 2030-01-11",
		"internal/alpha TestOne 0 alpha 2030-01-11", "internal/alpha TestOne 123 2030-01-11",
		"internal/alpha .* 123 alpha 2030-01-11", "internal/alpha TestOne/sub 123 alpha 2030-01-11",
		"../alpha TestOne 123 alpha 2030-01-11", "internal/alpha TestOne 123 alpha 2030-02-30",
	} {
		t.Run(row, func(t *testing.T) {
			if _, err := entries(row, today); err == nil {
				t.Fatal("accepted invalid entry")
			}
		})
	}
}

func TestDuplicate(t *testing.T) {
	row := "internal/alpha TestOne 123 alpha 2030-01-11\n"
	_, err := entries(row+row, today)
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("got %v", err)
	}
}

func TestPackageDiscoveryDoesNotReplaceSourceWithTestMain(t *testing.T) {
	dir, err := filepath.Abs("internal/alpha")
	if err != nil {
		t.Fatal(err)
	}
	source := packageData{Dir: dir, ImportPath: "example/repo/internal/alpha", TestGoFiles: []string{"alpha_test.go"}}
	variant := packageData{Dir: dir, ImportPath: source.ImportPath + " [example/repo/internal/alpha.test]", ForTest: source.ImportPath}
	binary := packageData{Dir: dir, ImportPath: source.ImportPath + ".test", Deps: []string{"example/repo/internal/store/storetest"}}
	var output strings.Builder
	for _, info := range []packageData{source, variant, binary} {
		data, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		output.Write(data)
		output.WriteByte('\n')
	}
	r := runner{output: func(args []string) ([]byte, error) {
		equal(t, args, []string{"go", "list", "-json", "-deps", "-test", "./internal/alpha"})
		return []byte(output.String()), nil
	}}
	got, database, err := r.packageInfo("internal/alpha")
	equal(t, err, nil)
	equal(t, got, source)
	equal(t, database, true)
}

func TestExistingTestsIgnoreCommentsLiteralsAndMethods(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "alpha_test.go"), "package alpha\n// func TestComment(t *testing.T) {}\n/* func TestBlock(t *testing.T) {} */\nvar literal = `func TestLiteral(t *testing.T) {}`\nfunc TestOne(t *testing.T) {}\nfunc TestTwo(*testing.T) {}\nfunc (r Receiver) TestMethod(t *testing.T) {}\n")
	got, err := existingTests(packageData{Dir: dir, TestGoFiles: []string{"alpha_test.go"}})
	equal(t, err, nil)
	equal(t, got, map[string]bool{"TestOne": true, "TestTwo": true})
}

func checkFixture(t *testing.T) (runner, []entry) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.Mkdir("alpha", 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, "alpha/alpha_test.go", "package alpha\nfunc TestOne(t *testing.T) {}\n")
	dir, err := filepath.Abs("alpha")
	if err != nil {
		t.Fatal(err)
	}
	r := runner{output: func(_ []string) ([]byte, error) {
		return json.Marshal(packageData{Dir: dir, ImportPath: "example/repo/alpha", TestGoFiles: []string{"alpha_test.go"}})
	}}
	return r, []entry{{"alpha", "TestOne", "123"}}
}

func TestNonexistentTest(t *testing.T) {
	r, rows := checkFixture(t)
	rows[0].test = "TestAbsent"
	err := r.check(rows, false)
	if err == nil || !strings.Contains(err.Error(), "no existing") {
		t.Fatalf("got %v", err)
	}
}

func TestLabelsRequireFlakeAndRejectBugOrPR(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"flake", `{"labels":[{"name":"flake"}]}`, true},
		{"bug", `{"labels":[{"name":"bug"},{"name":"flake"}]}`, false},
		{"untriaged", `{"labels":[{"name":"untriaged"}]}`, false},
		{"pull request", `{"labels":[{"name":"flake"}],"pull_request":{}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, rows := checkFixture(t)
			t.Setenv("GITHUB_REPOSITORY", "example/repo")
			original := r.output
			calls := 0
			r.output = func(args []string) ([]byte, error) {
				if args[0] != "gh" {
					return original(args)
				}
				calls++
				equal(t, args, []string{"gh", "api", "repos/example/repo/issues/123"})
				return []byte(tc.body), nil
			}
			err := r.check(rows, true)
			if tc.valid && err != nil {
				t.Fatal(err)
			}
			if !tc.valid && (err == nil || !strings.Contains(err.Error(), "requires a flake")) {
				t.Fatalf("got %v", err)
			}
			equal(t, calls, 1)
		})
	}
}

func recordingRunner(t *testing.T, calls *[][]string) runner {
	t.Helper()
	return runner{output: func(args []string) ([]byte, error) {
		if reflect.DeepEqual(args, []string{"go", "list", "-m"}) {
			return []byte("example/repo\n"), nil
		}
		pkg := strings.TrimPrefix(args[len(args)-1], "./")
		dir, err := filepath.Abs(pkg)
		if err != nil {
			return nil, err
		}
		return json.Marshal(packageData{Dir: dir, ImportPath: "example/repo/" + pkg})
	}, call: func(args []string) (int, error) { *calls = append(*calls, args); return 0, nil }}
}

func TestEmptyRequiredIsUnchangedAndQuarantineRunsNothing(t *testing.T) {
	var calls [][]string
	r := recordingRunner(t, &calls)
	code, err := r.required(nil, []string{"go", "test", "-race"}, []string{"./internal/alpha"})
	equal(t, err, nil)
	equal(t, code, 0)
	equal(t, calls, [][]string{{"go", "test", "-race", "./internal/alpha"}})
	calls = nil
	code, err = r.quarantined(nil, []string{"go", "test"}, "sqlite")
	equal(t, err, nil)
	equal(t, code, 0)
	equal(t, len(calls), 0)
}

func TestRequiredSkipIsAnchoredAndPackageScoped(t *testing.T) {
	var calls [][]string
	r := recordingRunner(t, &calls)
	original := r.call
	r.call = func(args []string) (int, error) {
		_, _ = original(args)
		if len(calls) == 1 {
			return 1, nil
		}
		return 0, nil
	}
	code, err := r.required([]entry{{"internal/alpha", "TestOne", "123"}}, []string{"go", "test", "-json"}, []string{"example/repo/internal/alpha", "example/repo/internal/beta"})
	equal(t, err, nil)
	equal(t, code, 1)
	equal(t, calls, [][]string{{"go", "test", "-json", "-skip", "^(TestOne)$", "example/repo/internal/alpha"}, {"go", "test", "-json", "example/repo/internal/beta"}})
}

func TestBrowserSkip(t *testing.T) {
	var calls [][]string
	r := recordingRunner(t, &calls)
	_, err := r.required([]entry{{browser, "TestOne", "123"}}, []string{"go", "test", "-tags", "browser"}, []string{"./" + browser + "/"})
	equal(t, err, nil)
	equal(t, calls, [][]string{{"go", "test", "-tags", "browser", "-skip", "^(TestOne)$", "./" + browser + "/"}})
}

func TestQuarantineRunsOnlyExactTestsWithBrowserTagAndKeepsFailures(t *testing.T) {
	var calls [][]string
	r := recordingRunner(t, &calls)
	original := r.call
	r.call = func(args []string) (int, error) {
		_, _ = original(args)
		if len(calls) == 1 {
			return 1, nil
		}
		return 0, nil
	}
	code, err := r.quarantined([]entry{{"internal/alpha", "TestOne", "123"}, {browser, "TestTwo", "124"}}, []string{"go", "test", "-json"}, "sqlite")
	equal(t, err, nil)
	equal(t, code, 1)
	equal(t, calls, [][]string{{"go", "test", "-json", "-run", "^(TestOne)$", "./internal/alpha"}, {"go", "test", "-json", "-tags", "browser", "-run", "^(TestTwo)$", "./" + browser}})
}

func TestPostgresOnlyStoreAndBrowser(t *testing.T) {
	var calls [][]string
	r := recordingRunner(t, &calls)
	original := r.output
	r.output = func(args []string) ([]byte, error) {
		data, err := original(args)
		if strings.HasSuffix(args[len(args)-1], "beta") {
			data = append(data, []byte(`{"ImportPath":"example/repo/internal/beta.test","Deps":["example/repo/internal/store/storetest"]}`)...)
		}
		return data, err
	}
	_, err := r.quarantined([]entry{{"internal/alpha", "TestOne", "123"}, {"internal/beta", "TestTwo", "124"}, {browser, "TestThree", "125"}}, []string{"go", "test"}, "postgres")
	equal(t, err, nil)
	equal(t, calls, [][]string{{"go", "test", "-run", "^(TestTwo)$", "./internal/beta"}, {"go", "test", "-tags", "browser", "-run", "^(TestThree)$", "./" + browser}})
}

func TestWorkflowKeepsQuarantineNonRequiredAndLedgerRecognizesIt(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	ci := string(data)
	for _, want := range []string{"needs: [go, browser, select, plan, stress]", "name: quarantine (${{ matrix.backend }})", "go-test-json-quarantine-${{ matrix.backend }}-attempt-", "go run ./scripts/quarantine check --labels"} {
		if !strings.Contains(ci, want) {
			t.Fatalf("workflow missing %q", want)
		}
	}
	// Only the diagnostic upload of the go test -json stream may continue on error (X42); the tests themselves must
	// fail the job.
	step := ""
	for _, line := range strings.Split(ci[strings.Index(ci, "  quarantine:"):strings.Index(ci, "  select:")], "\n") {
		if strings.HasPrefix(line, "      - ") {
			step = line
		}
		if strings.Contains(line, "continue-on-error") && step != "      - name: upload the go test -json stream" {
			t.Fatalf("quarantine suppresses failure in step %q", step)
		}
	}
	data, err = os.ReadFile("../../.github/workflows/ci-failures.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "^(unit|system|browser|quarantine)") {
		t.Fatal("ledger misses quarantine")
	}
}

func TestRequiredCombinesShardAndQuarantineSkips(t *testing.T) {
	for _, flags := range [][]string{{"-skip", "^(TestTwo)$"}, {"-skip=^(TestTwo)$"}} {
		var calls [][]string
		r := recordingRunner(t, &calls)
		command := append([]string{"go", "test", "-run", "^Test"}, flags...)
		_, err := r.required([]entry{{browser, "TestOne", "123"}}, command, []string{"./" + browser})
		equal(t, err, nil)
		equal(t, calls, [][]string{{"go", "test", "-run", "^Test", "-skip", "^(TestTwo)$|^(TestOne)$", "./" + browser}})
	}
}
