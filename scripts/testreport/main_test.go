package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A go test -json stream of one package: a passing test that logs, a test with a passing and a failing subtest, and a
// skipped test.
const mixedRun = `{"Action":"start","Package":"example.com/tr"}
{"Action":"run","Package":"example.com/tr","Test":"TestOK"}
{"Action":"output","Package":"example.com/tr","Test":"TestOK","Output":"=== RUN   TestOK\n"}
{"Action":"output","Package":"example.com/tr","Test":"TestOK","Output":"    a_test.go:3: quiet\n"}
{"Action":"output","Package":"example.com/tr","Test":"TestOK","Output":"--- PASS: TestOK (0.02s)\n"}
{"Action":"pass","Package":"example.com/tr","Test":"TestOK","Elapsed":0.02}
{"Action":"run","Package":"example.com/tr","Test":"TestParent"}
{"Action":"output","Package":"example.com/tr","Test":"TestParent","Output":"=== RUN   TestParent\n"}
{"Action":"run","Package":"example.com/tr","Test":"TestParent/good"}
{"Action":"output","Package":"example.com/tr","Test":"TestParent/good","Output":"    a_test.go:5: fine\n"}
{"Action":"pass","Package":"example.com/tr","Test":"TestParent/good","Elapsed":0}
{"Action":"run","Package":"example.com/tr","Test":"TestParent/bad_case"}
{"Action":"output","Package":"example.com/tr","Test":"TestParent/bad_case","Output":"    a_test.go:6: noisy\n"}
{"Action":"output","Package":"example.com/tr","Test":"TestParent/bad_case","Output":"    a_test.go:6: boom\n"}
{"Action":"output","Package":"example.com/tr","Test":"TestParent/bad_case","Output":"--- FAIL: TestParent/bad_case (0.00s)\n"}
{"Action":"fail","Package":"example.com/tr","Test":"TestParent/bad_case","Elapsed":0.01}
{"Action":"output","Package":"example.com/tr","Test":"TestParent","Output":"--- FAIL: TestParent (0.00s)\n"}
{"Action":"fail","Package":"example.com/tr","Test":"TestParent","Elapsed":0.01}
{"Action":"run","Package":"example.com/tr","Test":"TestSkip"}
{"Action":"output","Package":"example.com/tr","Test":"TestSkip","Output":"    a_test.go:8: why\n"}
{"Action":"skip","Package":"example.com/tr","Test":"TestSkip","Elapsed":0}
{"Action":"output","Package":"example.com/tr","Output":"FAIL\n"}
{"Action":"output","Package":"example.com/tr","Output":"FAIL\texample.com/tr\t0.207s\n"}
{"Action":"fail","Package":"example.com/tr","Elapsed":0.209}
`

func readStream(t *testing.T, stream string) (*report, string) {
	t.Helper()
	var out strings.Builder
	r := newReport(&out, "example.com/tr")
	if err := r.read(strings.NewReader(stream)); err != nil {
		t.Fatal(err)
	}
	return r, out.String()
}

func failedNames(r *report) []string {
	var names []string
	for _, f := range r.failed {
		names = append(names, r.pkg(f.pkg)+" "+r.name(f))
	}
	return names
}

func TestOnlyTheFailedTestsPrintTheirOutput(t *testing.T) {
	r, out := readStream(t, mixedRun)
	for _, want := range []string{"noisy", "boom", "--- FAIL: TestParent/bad_case", "--- FAIL: TestParent (", "FAIL\texample.com/tr\t0.207s"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"quiet", "fine", "why"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("output has %q, the log of a test that did not fail:\n%s", unwanted, out)
		}
	}
	if got, want := failedNames(r), []string{". TestParent/bad_case"}; !reflect.DeepEqual(got, want) {
		t.Errorf("failed = %q, want only the innermost failure %q", got, want)
	}
}

func TestATimeoutCountsTheTestsThatWereRunning(t *testing.T) {
	stream := `{"Action":"run","Package":"example.com/tr","Test":"TestDone"}
{"Action":"pass","Package":"example.com/tr","Test":"TestDone","Elapsed":0.1}
{"Action":"run","Package":"example.com/tr","Test":"TestHang"}
{"Action":"output","Package":"example.com/tr","Test":"TestHang","Output":"=== RUN   TestHang\n"}
{"Action":"run","Package":"example.com/tr","Test":"TestHang/inner"}
{"Action":"output","Package":"example.com/tr","Test":"TestHang/inner","Output":"    b_test.go:3: before\n"}
{"Action":"output","Package":"example.com/tr","Test":"TestHang/inner","Output":"panic: test timed out after 1s\n"}
{"Action":"output","Package":"example.com/tr","Output":"FAIL\texample.com/tr\t1.241s\n"}
{"Action":"fail","Package":"example.com/tr","Elapsed":1.241}
`
	r, out := readStream(t, stream)
	if !strings.Contains(out, "panic: test timed out") || !strings.Contains(out, "before") {
		t.Errorf("output lacks the running test's log:\n%s", out)
	}
	if got, want := failedNames(r), []string{". TestHang/inner"}; !reflect.DeepEqual(got, want) {
		t.Errorf("failed = %q, want %q", got, want)
	}
}

func TestAFailedBuildCountsThePackage(t *testing.T) {
	stream := `{"ImportPath":"example.com/tr/sub [example.com/tr/sub.test]","Action":"build-output","Output":"./c.go:2:12: undefined: undefined\n"}
{"ImportPath":"example.com/tr/sub [example.com/tr/sub.test]","Action":"build-fail"}
{"Action":"start","Package":"example.com/tr/sub"}
{"Action":"output","Package":"example.com/tr/sub","Output":"FAIL\texample.com/tr/sub [build failed]\n"}
{"Action":"fail","Package":"example.com/tr/sub","Elapsed":0,"FailedBuild":"example.com/tr/sub [example.com/tr/sub.test]"}
`
	r, out := readStream(t, stream)
	if !strings.Contains(out, "undefined: undefined") {
		t.Errorf("output lacks the build error:\n%s", out)
	}
	if got, want := failedNames(r), []string{"sub (package)"}; !reflect.DeepEqual(got, want) {
		t.Errorf("failed = %q, want %q", got, want)
	}
}

func TestALineThatIsNotAnEventIsPrinted(t *testing.T) {
	_, out := readStream(t, "go: downloading example.com/x v1.0.0\n{not json\n")
	if out != "go: downloading example.com/x v1.0.0\n{not json\n" {
		t.Errorf("output = %q", out)
	}
}

func TestTheSummaryListsTheTenSlowestTopLevelTests(t *testing.T) {
	var b strings.Builder
	for i := range 12 {
		fmt.Fprintf(&b, `{"Action":"pass","Package":"example.com/tr/p","Test":"Test%02d","Elapsed":%d}`+"\n", i, i)
	}
	b.WriteString(`{"Action":"pass","Package":"example.com/tr/p","Test":"Test11/sub","Elapsed":99}` + "\n")
	r, _ := readStream(t, b.String())
	md := r.markdown("unit (sqlite)")

	if !strings.HasPrefix(md, "### unit (sqlite)\n\nNo test failed.\n") {
		t.Errorf("summary does not start with its title and no failures:\n%s", md)
	}
	var listed []string
	for line := range strings.Lines(md) {
		if strings.HasPrefix(line, "| `p` |") {
			listed = append(listed, strings.Split(line, "`")[3])
		}
	}
	want := []string{"Test11", "Test10", "Test09", "Test08", "Test07", "Test06", "Test05", "Test04", "Test03", "Test02"}
	if !reflect.DeepEqual(listed, want) {
		t.Errorf("slowest = %q, want %q", listed, want)
	}
}

func TestTheSummaryListsTheFailures(t *testing.T) {
	r, _ := readStream(t, mixedRun)
	md := r.markdown("browser (postgres)")
	if !strings.Contains(md, "**Failed (1)**") || !strings.Contains(md, "| `.` | `TestParent/bad_case` | 0.0 |") {
		t.Errorf("summary lacks the failure:\n%s", md)
	}
}

func TestACellCannotBreakTheTable(t *testing.T) {
	if got, want := cell("a|b`c\nd"), `a\|b'c d`; got != want {
		t.Errorf("cell = %q, want %q", got, want)
	}
}

func TestRunKeepsTheStreamAndTheExitStatus(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "test.json")
	summary := filepath.Join(dir, "summary.md")
	if err := os.WriteFile(summary, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stream := `{"Action":"fail","Package":"example.com/tr","Test":"TestX","Elapsed":1}` + "\n"
	script := "printf '%s' \"$1\"; echo to-stderr >&2; exit 3"

	code, err := run(jsonPath, "unit (no database)", []string{"sh", "-c", script, "sh", stream}, summary)
	if err != nil {
		t.Fatal(err)
	}
	if code != 3 {
		t.Errorf("exit status = %d, want the command's 3", code)
	}
	if got, err := os.ReadFile(jsonPath); err != nil || string(got) != stream {
		t.Errorf("JSON file = %q, %v; want the command's output %q", got, err, stream)
	}
	got, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(got), "before\n### unit (no database)\n") || !strings.Contains(string(got), "`TestX`") {
		t.Errorf("summary file = %q, want the old content followed by the summary", got)
	}
}

func TestRunReportsACommandThatCannotStart(t *testing.T) {
	code, err := run(filepath.Join(t.TempDir(), "test.json"), "x", []string{filepath.Join(t.TempDir(), "missing")}, "")
	if code != 2 || err == nil {
		t.Errorf("run = %d, %v; want 2 and an error", code, err)
	}
}

func TestTimeoutDoesNotBlamePausedParallelTests(t *testing.T) {
	for _, name := range []string{"paused", "resumed"} {
		t.Run(name, func(t *testing.T) {
			stream, err := os.ReadFile(filepath.Join("testdata", name+"-timeout.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			r, _ := readStream(t, string(stream))
			if got, want := failedNames(r), []string{". TestHang"}; !reflect.DeepEqual(got, want) {
				t.Errorf("failed = %q, want %q", got, want)
			}
		})
	}
}
