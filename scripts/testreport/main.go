// Command testreport runs go test with -json for a CI test job (deployment.md, "Continuous integration"). It keeps
// the JSON stream in a file, which the job uploads for the CI failure ledger, prints to its own output what go test
// without -json would, and summarizes the run: the tests that failed and the 10 slowest.
//
//	go run ./scripts/testreport -json FILE [-title TITLE] -- go test -json ARGS...
//
// The summary goes to the log, and as Markdown to the file $GITHUB_STEP_SUMMARY names when it is set. The exit status
// is the command's.
package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
)

// slowest is how many tests the summary lists by duration.
const slowest = 10

func main() {
	jsonPath := flag.String("json", "", "the file to write the go test -json stream to")
	title := flag.String("title", "Tests", "the heading of the summary")
	flag.Parse()
	if *jsonPath == "" || flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: testreport -json FILE [-title TITLE] -- go test -json ARGS...")
		os.Exit(2)
	}
	// An interrupt reaches go test through the process group; this process keeps reading until go test has
	// printed its last line and exited.
	signal.Ignore(os.Interrupt, syscall.SIGTERM)
	code, err := run(*jsonPath, *title, flag.Args(), os.Getenv("GITHUB_STEP_SUMMARY"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "testreport:", err)
	}
	os.Exit(code)
}

// run runs the command, writes its standard output to jsonPath and the human view of it to standard output, and
// returns the command's exit status. A failure of the report itself is returned with the status, never instead of it.
func run(jsonPath, title string, command []string, summaryPath string) (int, error) {
	out, err := os.Create(jsonPath)
	if err != nil {
		return 2, err
	}
	defer out.Close()

	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 2, err
	}
	if err := cmd.Start(); err != nil {
		return 2, err
	}

	r := newReport(os.Stdout, modulePath())
	readErr := r.read(io.TeeReader(stdout, out))
	if readErr != nil {
		_, _ = io.Copy(io.Discard, stdout)
	}
	waitErr := cmd.Wait()

	code := 0
	if exit := (*exec.ExitError)(nil); errors.As(waitErr, &exit) {
		code = exit.ExitCode()
		if code < 0 { // killed by a signal
			code = 1
		}
	} else if waitErr != nil {
		code = 1
	}

	r.writeText(os.Stdout)
	errs := []error{readErr}
	if summaryPath != "" {
		errs = append(errs, appendFile(summaryPath, r.markdown(title)))
	}
	return code, errors.Join(errs...)
}

func appendFile(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// modulePath is the module path in ./go.mod, which the summary trims from package paths, or "" without one.
func modulePath() string {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(data)) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`)
		}
	}
	return ""
}

// event is one line of go test -json (go doc test2json).
type event struct {
	Action     string
	Package    string
	Test       string
	Elapsed    float64
	Output     string
	ImportPath string // build-output and build-fail events
}

type testKey struct{ pkg, test string }

type result struct {
	testKey
	elapsed float64
}

type report struct {
	w      io.Writer
	module string
	// buffered holds the output of each running test, printed only if the test fails, as go test without -v does.
	buffered map[testKey][]string
	paused   map[testKey]bool
	order    []testKey // the order tests started, to print unfinished ones in order
	failed   []result  // tests that failed, and packages that failed with no failed test, in the order they ended
	finished []result  // top-level tests that passed or failed
}

func newReport(w io.Writer, module string) *report {
	return &report{w: w, module: module, buffered: map[testKey][]string{}, paused: map[testKey]bool{}}
}

// read handles each line of a go test -json stream. A line that is not a JSON event is printed as it is.
func (r *report) read(in io.Reader) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		var e event
		if len(line) == 0 || line[0] != '{' || json.Unmarshal(line, &e) != nil {
			fmt.Fprintf(r.w, "%s\n", line)
			continue
		}
		r.handle(e)
	}
	// Tests that never ended, because the stream stopped: their output may be why.
	for _, k := range r.order {
		r.flush(k)
	}
	return sc.Err()
}

func (r *report) handle(e event) {
	k := testKey{e.Package, e.Test}
	switch {
	case e.Action == "build-output":
		fmt.Fprint(r.w, e.Output)
	case e.Test == "" && e.Action == "output":
		fmt.Fprint(r.w, e.Output)
	case e.Test == "" && e.Action == "fail":
		// A package that stopped with tests still running, by a panic or a timeout: those tests failed, the
		// innermost of them counted, and their output may say why. A package that failed with no test failed or
		// running, a failed build say, counts as one failure.
		var open []testKey
		for _, o := range r.order {
			if o.pkg == e.Package && !r.paused[o] {
				open = append(open, o)
			}
		}
		for _, o := range open {
			r.flush(o)
			if !slices.ContainsFunc(open, func(c testKey) bool { return strings.HasPrefix(c.test, o.test+"/") }) {
				r.failed = append(r.failed, result{testKey: o})
			}
		}
		if !slices.ContainsFunc(r.failed, func(f result) bool { return f.pkg == e.Package }) {
			r.failed = append(r.failed, result{k, e.Elapsed})
		}
	case e.Test == "" && (e.Action == "pass" || e.Action == "skip"):
		for _, open := range r.order {
			if open.pkg == e.Package {
				r.drop(open)
			}
		}
	case e.Test == "":
	case e.Action == "run":
		if _, ok := r.buffered[k]; !ok {
			r.buffered[k] = nil
			r.order = append(r.order, k)
		}
	case e.Action == "pause":
		r.paused[k] = true
	case e.Action == "cont":
		delete(r.paused, k)
	case e.Action == "output":
		if _, ok := r.buffered[k]; !ok {
			r.order = append(r.order, k)
		}
		r.buffered[k] = append(r.buffered[k], e.Output)
	case e.Action == "fail":
		r.flush(k)
		// Only the innermost failure: a test fails when one of its subtests does, and the subtest is the one to
		// look at.
		r.failed = slices.DeleteFunc(r.failed, func(f result) bool {
			return f.pkg == e.Package && strings.HasPrefix(e.Test, f.test+"/")
		})
		if !slices.ContainsFunc(r.failed, func(f result) bool {
			return f.pkg == e.Package && strings.HasPrefix(f.test, e.Test+"/")
		}) {
			r.failed = append(r.failed, result{k, e.Elapsed})
		}
		r.finish(k, e.Elapsed)
	case e.Action == "pass" || e.Action == "skip":
		r.drop(k)
		if e.Action == "pass" {
			r.finish(k, e.Elapsed)
		}
	}
}

func (r *report) finish(k testKey, elapsed float64) {
	if !strings.Contains(k.test, "/") {
		r.finished = append(r.finished, result{k, elapsed})
	}
}

func (r *report) flush(k testKey) {
	for _, line := range r.buffered[k] {
		fmt.Fprint(r.w, line)
	}
	r.drop(k)
}

func (r *report) drop(k testKey) {
	delete(r.buffered, k)
	delete(r.paused, k)
	r.order = slices.DeleteFunc(r.order, func(o testKey) bool { return o == k })
}

func (r *report) slowest() []result {
	sorted := slices.Clone(r.finished)
	slices.SortStableFunc(sorted, func(a, b result) int { return cmp.Compare(b.elapsed, a.elapsed) })
	return sorted[:min(len(sorted), slowest)]
}

func (r *report) pkg(p string) string {
	if r.module != "" {
		if rest, ok := strings.CutPrefix(p, r.module+"/"); ok {
			return rest
		}
		if p == r.module {
			return "."
		}
	}
	return p
}

func (r *report) name(res result) string {
	if res.test == "" {
		return "(package)"
	}
	return res.test
}

func (r *report) writeText(w io.Writer) {
	fmt.Fprintf(w, "\n%d failed:\n", len(r.failed))
	for _, f := range r.failed {
		fmt.Fprintf(w, "  %s %s\n", r.pkg(f.pkg), r.name(f))
	}
	fmt.Fprintln(w, "slowest tests:")
	for _, s := range r.slowest() {
		fmt.Fprintf(w, "  %7.1fs  %s %s\n", s.elapsed, r.pkg(s.pkg), s.test)
	}
}

func (r *report) markdown(title string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### %s\n\n", cell(title))
	if len(r.failed) == 0 {
		b.WriteString("No test failed.\n\n")
	} else {
		fmt.Fprintf(&b, "**Failed (%d)**\n\n| Package | Test | Seconds |\n|---|---|---:|\n", len(r.failed))
		for _, f := range r.failed {
			fmt.Fprintf(&b, "| `%s` | `%s` | %.1f |\n", cell(r.pkg(f.pkg)), cell(r.name(f)), f.elapsed)
		}
		b.WriteString("\n")
	}
	b.WriteString("**Slowest tests**\n\n| Package | Test | Seconds |\n|---|---|---:|\n")
	for _, s := range r.slowest() {
		fmt.Fprintf(&b, "| `%s` | `%s` | %.1f |\n", cell(r.pkg(s.pkg)), cell(s.test), s.elapsed)
	}
	b.WriteString("\n")
	return b.String()
}

// cell keeps a value on one line of a Markdown table cell in a code span.
var cellReplacer = strings.NewReplacer("|", `\|`, "`", "'", "\n", " ", "\r", " ")

func cell(s string) string { return cellReplacer.Replace(s) }
