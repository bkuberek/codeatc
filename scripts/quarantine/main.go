// Command quarantine validates and selects the dated per-test quarantine (deployment.md).
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

const browser = "internal/integration/browser"
const usage = "usage: quarantine check [--labels] | required PACKAGES -- COMMAND | run sqlite|postgres -- COMMAND"

type entry struct{ pkg, test, issue string }
type packageData struct {
	Dir, ImportPath, ForTest        string
	TestGoFiles, XTestGoFiles, Deps []string
}
type runner struct {
	output func([]string) ([]byte, error)
	call   func([]string) (int, error)
}

func main() {
	r := runner{output: commandOutput, call: commandCall}
	code, err := run(os.Args[1:], r)
	if err != nil {
		fmt.Fprintln(os.Stderr, "quarantine:", err)
		code = 1
	}
	os.Exit(code)
}

func commandOutput(args []string) ([]byte, error) {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

func commandCall(args []string) (int, error) {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return max(1, exit.ExitCode()), nil
	}
	return 0, err
}

func run(args []string, r runner) (int, error) {
	data, err := os.ReadFile("scripts/quarantine.txt")
	if err != nil {
		return 1, err
	}
	rows, err := entries(string(data), time.Now().UTC())
	if err != nil {
		return 1, err
	}
	if len(args) == 0 {
		return 1, errors.New(usage)
	}
	if args[0] == "check" {
		return 0, r.check(rows, slices.Contains(args[1:], "--labels"))
	}
	split := slices.Index(args, "--")
	if split < 1 || split == len(args)-1 {
		return 1, errors.New(usage)
	}
	options, command := args[1:split], args[split+1:]
	switch {
	case args[0] == "required":
		return r.required(rows, command, options)
	case args[0] == "run" && len(options) == 1 && (options[0] == "sqlite" || options[0] == "postgres"):
		return r.quarantined(rows, command, options[0])
	default:
		return 1, errors.New(usage)
	}
}

func matches(pattern, value string) bool {
	return regexp.MustCompile("^(?:" + pattern + ")$").MatchString(value)
}

func entries(text string, today time.Time) ([]entry, error) {
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	var rows []entry
	for i, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		fields := strings.Fields(line)
		fail := func(message string) ([]entry, error) { return nil, fmt.Errorf("line %d: %s", i+1, message) }
		if len(fields) != 5 {
			return fail("expected package test issue owner expiry")
		}
		checks := []struct{ pattern, value, message string }{
			{"[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)*", fields[0], "expected a module-relative package"},
			{"Test(?:[A-Z0-9_][A-Za-z0-9_]*)", fields[1], "expected an exact top-level test, never a package or pattern"},
			{"[1-9][0-9]*", fields[2], "expected a positive issue number"},
			{"[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})", fields[3], "expected an owner login"},
			{"[0-9]{4}-[0-9]{2}-[0-9]{2}", fields[4], "expected YYYY-MM-DD expiry"},
		}
		for _, check := range checks {
			if !matches(check.pattern, check.value) {
				return fail(check.message)
			}
		}
		if fields[4][:4] == "0000" {
			return nil, errors.New("year 0 is out of range")
		}
		if month := fields[4][5:7]; month == "00" || month > "12" {
			return nil, errors.New("month must be in 1..12")
		}
		date, err := time.Parse("2006-01-02", fields[4])
		if err != nil {
			return nil, errors.New("day is out of range for month")
		}
		if date.Before(today) || date.After(today.AddDate(0, 0, 7)) {
			return fail("expiry must be today through seven days ahead (UTC)")
		}
		row := entry{fields[0], fields[1], fields[2]}
		for _, old := range rows {
			if old.pkg == row.pkg && old.test == row.test {
				return fail("duplicate package/test")
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (r runner) packageInfo(pkg string) (packageData, bool, error) {
	args := []string{"go", "list", "-json", "-deps", "-test"}
	if pkg == browser {
		args = append(args, "-tags", "browser")
	}
	output, err := r.output(append(args, "./"+pkg))
	if err != nil {
		return packageData{}, false, err
	}
	return decodePackage(pkg, output)
}

func decodePackage(pkg string, output []byte) (packageData, bool, error) {
	dir, err := filepath.Abs(pkg)
	if err != nil {
		return packageData{}, false, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(output)))
	var target packageData
	database := false
	for {
		var info packageData
		err := decoder.Decode(&info)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return target, false, err
		}
		if info.Dir == dir && info.ForTest == "" && !strings.HasSuffix(info.ImportPath, ".test") {
			target = info
		}
		if strings.HasSuffix(info.ImportPath, ".test") {
			for _, dep := range info.Deps {
				if strings.HasSuffix(dep, "/internal/store/storetest") {
					database = true
				}
			}
		}
	}
	if target.Dir == "" {
		return target, false, fmt.Errorf("%s: no such package", pkg)
	}
	return target, database, nil
}

func existingTests(info packageData) (map[string]bool, error) {
	tests := map[string]bool{}
	for _, name := range append(slices.Clone(info.TestGoFiles), info.XTestGoFiles...) {
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(info.Dir, name), nil, 0)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") || fn.Body == nil || fn.Type.Params.NumFields() != 1 {
				continue
			}
			star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			selector, ok := star.X.(*ast.SelectorExpr)
			if ok && selector.Sel.Name == "T" {
				tests[fn.Name.Name] = true
			}
		}
	}
	return tests, nil
}

func packages(rows []entry) []string {
	var result []string
	for _, row := range rows {
		if !slices.Contains(result, row.pkg) {
			result = append(result, row.pkg)
		}
	}
	sort.Strings(result)
	return result
}

func (r runner) check(rows []entry, labels bool) error {
	for _, pkg := range packages(rows) {
		info, _, err := r.packageInfo(pkg)
		if err != nil {
			return err
		}
		tests, err := existingTests(info)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.pkg == pkg && !tests[row.test] {
				return fmt.Errorf("%s: no existing top-level test %s", pkg, row.test)
			}
		}
	}
	if !labels || len(rows) == 0 {
		return nil
	}
	repo := os.Getenv("GITHUB_REPOSITORY")
	if !matches("[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repo) {
		return errors.New("invalid repository")
	}
	var issues []string
	for _, row := range rows {
		if !slices.Contains(issues, row.issue) {
			issues = append(issues, row.issue)
		}
	}
	sort.Strings(issues)
	for _, issue := range issues {
		output, err := r.output([]string{"gh", "api", "repos/" + repo + "/issues/" + issue})
		if err != nil {
			return err
		}
		var info struct {
			Labels      []struct{ Name string }
			PullRequest json.RawMessage `json:"pull_request"`
		}
		if err := json.Unmarshal(output, &info); err != nil {
			return err
		}
		var names []string
		for _, label := range info.Labels {
			names = append(names, label.Name)
		}
		if info.PullRequest != nil || !slices.Contains(names, "flake") || slices.Contains(names, "bug") {
			return fmt.Errorf("issue %s: quarantine requires a flake issue, never a bug or pull request", issue)
		}
	}
	return nil
}

func pattern(rows []entry, pkg string) string {
	var tests []string
	for _, row := range rows {
		if row.pkg == pkg {
			tests = append(tests, row.test)
		}
	}
	sort.Strings(tests)
	if len(tests) == 0 {
		return ""
	}
	return "^(" + strings.Join(tests, "|") + ")$"
}

func (r runner) required(rows []entry, command, pkgs []string) (int, error) {
	if len(rows) == 0 {
		return r.call(append(slices.Clone(command), pkgs...))
	}
	output, err := r.output([]string{"go", "list", "-m"})
	if err != nil {
		return 1, err
	}
	module := strings.TrimSpace(string(output))
	type group struct {
		skip string
		pkgs []string
	}
	var groups []group
	for _, pkg := range pkgs {
		relative := strings.TrimSuffix(strings.TrimPrefix(pkg, "./"), "/")
		if module != "" {
			relative = strings.TrimPrefix(relative, module+"/")
		}
		skip := pattern(rows, relative)
		index := slices.IndexFunc(groups, func(g group) bool { return g.skip == skip })
		if index < 0 {
			groups = append(groups, group{skip: skip})
			index = len(groups) - 1
		}
		groups[index].pkgs = append(groups[index].pkgs, pkg)
	}
	status := 0
	for _, group := range groups {
		args := slices.Clone(command)
		if group.skip != "" {
			var skip []string
			var filtered []string
			for i := 0; i < len(args); i++ {
				switch {
				case args[i] == "-skip" && i+1 < len(args):
					i++
					skip = append(skip, args[i])
				case strings.HasPrefix(args[i], "-skip="):
					skip = append(skip, strings.TrimPrefix(args[i], "-skip="))
				default:
					filtered = append(filtered, args[i])
				}
			}
			skip = append(skip, group.skip)
			args = append(filtered, "-skip", strings.Join(skip, "|"))
		}
		code, err := r.call(append(args, group.pkgs...))
		if err != nil {
			return 1, err
		}
		if code != 0 {
			status = code
		}
	}
	return status, nil
}

func (r runner) quarantined(rows []entry, command []string, backend string) (int, error) {
	status := 0
	for _, pkg := range packages(rows) {
		_, database, err := r.packageInfo(pkg)
		if err != nil {
			return 1, err
		}
		if backend == "postgres" && !database && pkg != browser {
			continue
		}
		args := slices.Clone(command)
		if pkg == browser {
			args = append(args, "-tags", "browser")
		}
		code, err := r.call(append(args, "-run", pattern(rows, pkg), "./"+pkg))
		if err != nil {
			return 1, err
		}
		if code != 0 {
			status = code
		}
	}
	return status, nil
}
