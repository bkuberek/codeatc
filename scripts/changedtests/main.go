// Command changedtests lists the Go tests a branch added or changed, for the stress gate (scripts/stress.sh,
// CONTRIBUTING.md "Stress gate").
//
// It compares the working tree with the merge base of HEAD and a base ref (origin/main by default). A test counts as
// changed when a changed line falls inside its function, its doc comment included, or when it calls, directly or
// through other functions of its package's test files, a helper whose lines changed; with -direct, only when its own
// lines changed. A new test file counts whole.
// Changes outside test files are not traced: name the tests they touch with scripts/stress.sh -run.
//
// Each line of output is one package: its directory, its build tags (comma-separated, "-" for none) and a -run
// pattern that matches its changed tests, separated by tabs.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func main() {
	base := flag.String("base", "origin/main", "the ref the branch is compared with")
	ci := flag.Bool("ci", false, "add STRESS_PR_BODY names and exclude quarantined tests")
	direct := flag.Bool("direct", false, "only the tests whose own lines changed, not those that reach a changed helper")
	flag.Parse()
	if err := run(*base, *direct, *ci); err != nil {
		fmt.Fprintln(os.Stderr, "changedtests:", err)
		os.Exit(1)
	}
}

func run(base string, direct, ci bool) error {
	mergeBase, err := git("merge-base", base, "HEAD")
	if err != nil {
		return err
	}
	diff, err := git("diff", "--no-color", "--no-ext-diff", "-U0", "--diff-filter=AMR", strings.TrimSpace(mergeBase), "--", "*_test.go")
	if err != nil {
		return err
	}
	changed := parseDiff(diff)
	untracked, err := git("ls-files", "--others", "--exclude-standard", "--", "*_test.go")
	if err != nil {
		return err
	}
	for _, path := range strings.Fields(untracked) {
		changed[path] = wholeFile
	}
	selected := selectTests(changed, os.ReadFile, listTestFiles, direct)
	if ci {
		names, err := trailerNames(os.Getenv("STRESS_PR_BODY"))
		if err != nil {
			return err
		}
		var available []testPackage
		if len(names) > 0 {
			tracked, err := git("ls-files", "--", "*_test.go")
			if err != nil {
				return err
			}
			all := map[string]lineSet{}
			for _, path := range strings.Split(strings.TrimSpace(tracked), "\n") {
				all[path] = wholeFile
			}
			available = selectTests(all, os.ReadFile, listTestFiles, true)
		}
		quarantine, err := os.ReadFile("scripts/quarantine.txt")
		if err != nil {
			return err
		}
		selected, err = ciSelection(selected, available, names, string(quarantine))
		if err != nil {
			return err
		}
	}
	for _, pkg := range selected {
		tags := strings.Join(pkg.Tags, ",")
		if tags == "" {
			tags = "-"
		}
		fmt.Printf("./%s\t%s\t^(%s)$\n", pkg.Dir, tags, strings.Join(pkg.Tests, "|"))
	}
	return nil
}

func git(args ...string) (string, error) {
	var stderr bytes.Buffer
	cmd := exec.Command("git", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// lineSet is the changed lines of one file, on its new side. A nil set is the whole file.
type lineSet map[int]bool

// wholeFile marks a file whose every line is new.
var wholeFile lineSet

func (s lineSet) overlaps(from, to int) bool {
	if s == nil {
		return true
	}
	for line := from; line <= to; line++ {
		if s[line] {
			return true
		}
	}
	return false
}

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// parseDiff reads a unified diff with no context lines and returns, for each file, the lines of its new side that
// were added or changed. A hunk that only deletes marks the lines on both sides of the cut, which are in the same
// function when the deletion was inside one.
func parseDiff(diff string) map[string]lineSet {
	files := map[string]lineSet{}
	var current string
	scanner := bufio.NewScanner(strings.NewReader(diff))
	scanner.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if path, ok := strings.CutPrefix(line, "+++ b/"); ok {
			current = path
			if _, seen := files[current]; !seen {
				files[current] = lineSet{}
			}
			continue
		}
		m := hunkHeader.FindStringSubmatch(line)
		if m == nil || current == "" {
			continue
		}
		start, _ := strconv.Atoi(m[1])
		count := 1
		if m[2] != "" {
			count, _ = strconv.Atoi(m[2])
		}
		if count == 0 {
			files[current][start] = true
			files[current][start+1] = true
			continue
		}
		for l := start; l < start+count; l++ {
			files[current][l] = true
		}
	}
	return files
}

// testPackage is one package directory and build-tag set whose changed tests the gate runs.
type testPackage struct {
	Dir   string
	Tags  []string
	Tests []string
}

// listTestFiles returns the test files of a package directory.
func listTestFiles(dir string) ([]string, error) {
	return filepath.Glob(filepath.Join(dir, "*_test.go"))
}

// selectTests returns, per package and build-tag set, the tests the changed lines touch: those whose own lines changed
// and, unless direct, those that reach a changed helper.
func selectTests(changed map[string]lineSet, read func(string) ([]byte, error), list func(string) ([]string, error), direct bool) []testPackage {
	dirs := map[string]bool{}
	for path := range changed {
		if strings.HasSuffix(path, "_test.go") {
			dirs[filepath.Dir(path)] = true
		}
	}
	var out []testPackage
	for _, dir := range slices.Sorted(maps.Keys(dirs)) {
		paths, err := list(dir)
		if err != nil {
			continue
		}
		byTags := map[string]*testPackage{}
		var funcs []*function
		for _, path := range paths {
			src, err := read(path)
			if err != nil {
				continue
			}
			fs, tags, err := parseFile(path, src)
			if err != nil {
				fmt.Fprintf(os.Stderr, "changedtests: %s: %v\n", path, err)
				continue
			}
			if !buildsOnCI(path, src, tags) {
				continue
			}
			lines, touched := changed[filepath.ToSlash(path)]
			for _, f := range fs {
				f.tags = tags
				f.changed = touched && lines.overlaps(f.from, f.to)
			}
			funcs = append(funcs, fs...)
		}
		if !direct {
			propagate(funcs)
		}
		for _, f := range funcs {
			if !f.changed || !f.test {
				continue
			}
			key := strings.Join(f.tags, ",")
			pkg := byTags[key]
			if pkg == nil {
				pkg = &testPackage{Dir: filepath.ToSlash(dir), Tags: f.tags}
				byTags[key] = pkg
			}
			if !slices.Contains(pkg.Tests, f.name) {
				pkg.Tests = append(pkg.Tests, f.name)
			}
		}
		for _, key := range slices.Sorted(maps.Keys(byTags)) {
			pkg := byTags[key]
			slices.Sort(pkg.Tests)
			out = append(out, *pkg)
		}
	}
	return out
}

// function is one top-level declaration of a test file: a function, a method, or a var, const or type, with the
// names its body uses.
type function struct {
	name    string
	test    bool
	from    int
	to      int
	uses    map[string]bool
	tags    []string
	changed bool
}

// parseFile reads the top-level declarations of a test file and the build tags its //go:build line requires.
func parseFile(path string, src []byte) ([]*function, []string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, nil, err
	}
	var funcs []*function
	for _, decl := range file.Decls {
		from := fset.Position(decl.Pos()).Line
		to := fset.Position(decl.End()).Line
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Doc != nil {
				from = fset.Position(d.Doc.Pos()).Line
			}
			funcs = append(funcs, &function{name: d.Name.Name, test: isTest(d), from: from, to: to, uses: usedNames(d)})
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			if d.Doc != nil {
				from = fset.Position(d.Doc.Pos()).Line
			}
			for _, name := range declaredNames(d) {
				funcs = append(funcs, &function{name: name, from: from, to: to, uses: usedNames(d)})
			}
		}
	}
	return funcs, buildTags(file), nil
}

// isTest says whether a function is a test the go tool runs: TestXxx(t *testing.T), TestMain excluded.
func isTest(d *ast.FuncDecl) bool {
	name := d.Name.Name
	if d.Recv != nil || name == "TestMain" || !strings.HasPrefix(name, "Test") {
		return false
	}
	if rest := strings.TrimPrefix(name, "Test"); rest != "" {
		if r := rest[0]; r >= 'a' && r <= 'z' {
			return false
		}
	}
	params := d.Type.Params.List
	if len(params) != 1 {
		return false
	}
	star, ok := params[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "T"
}

func usedNames(node ast.Node) map[string]bool {
	uses := map[string]bool{}
	ast.Inspect(node, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			uses[id.Name] = true
		}
		return true
	})
	return uses
}

func declaredNames(d *ast.GenDecl) []string {
	var names []string
	for _, spec := range d.Specs {
		switch s := spec.(type) {
		case *ast.ValueSpec:
			for _, n := range s.Names {
				names = append(names, n.Name)
			}
		case *ast.TypeSpec:
			names = append(names, s.Name.Name)
		}
	}
	return names
}

// propagate marks every function that uses the name of a changed one, until nothing more changes: a test that calls a
// changed helper, or a helper of a helper, is changed too. Names are matched without their package or receiver, which
// can select a test that did not change; it never leaves out one that did.
func propagate(funcs []*function) {
	for {
		names := map[string]bool{}
		for _, f := range funcs {
			if f.changed && !f.test {
				names[f.name] = true
			}
		}
		grew := false
		for _, f := range funcs {
			if f.changed {
				continue
			}
			for name := range names {
				if f.uses[name] {
					f.changed, grew = true, true
					break
				}
			}
		}
		if !grew {
			return
		}
	}
}

// buildTags returns the tags a file's //go:build line requires, sorted: each tag of its expression, other than
// operating systems, architectures and Go versions, without which the expression is false.
func buildTags(file *ast.File) []string {
	for _, group := range file.Comments {
		if group.Pos() > file.Package {
			break
		}
		for _, c := range group.List {
			if !constraint.IsGoBuild(c.Text) {
				continue
			}
			expr, err := constraint.Parse(c.Text)
			if err != nil {
				return nil
			}
			var candidates []string
			expr.Eval(func(tag string) bool {
				if !implicitTag(tag) && !slices.Contains(candidates, tag) {
					candidates = append(candidates, tag)
				}
				return true
			})
			var tags []string
			for _, t := range candidates {
				if !expr.Eval(func(tag string) bool { return tag != t }) {
					tags = append(tags, t)
				}
			}
			slices.Sort(tags)
			return tags
		}
	}
	return nil
}

func implicitTag(tag string) bool {
	switch tag {
	case "linux", "darwin", "windows", "freebsd", "openbsd", "netbsd", "unix", "amd64", "arm64", "386", "arm", "cgo", "gc", "race":
		return true
	}
	return strings.HasPrefix(tag, "go1.")
}

// trailerNames accepts data, never regular expressions or executable shell fragments.
func trailerNames(body string) ([]string, error) {
	var names []string
	valid := regexp.MustCompile(`^Test[A-Z0-9_][A-Za-z0-9_]*$`)
	for _, line := range strings.Split(body, "\n") {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), "Stress-Tests:")
		if !ok {
			continue
		}
		fields := strings.Fields(strings.ReplaceAll(value, ",", " "))
		if len(fields) == 0 {
			return nil, fmt.Errorf("empty Stress-Tests trailer")
		}
		for _, name := range fields {
			if !valid.MatchString(name) {
				return nil, fmt.Errorf("invalid Stress-Tests name (expected an exact Go test name)")
			}
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names, nil
}

// ciSelection unions explicit additions with changed tests, then removes quarantined package/test pairs.
// The quarantine command in lint owns validation of the dated five-field format and issue labels.
func ciSelection(changed, available []testPackage, names []string, quarantine string) ([]testPackage, error) {
	selected := map[string]*testPackage{}
	add := func(pkg testPackage, test string) {
		key := pkg.Dir + "\t" + strings.Join(pkg.Tags, ",")
		if selected[key] == nil {
			selected[key] = &testPackage{Dir: pkg.Dir, Tags: pkg.Tags}
		}
		if !slices.Contains(selected[key].Tests, test) {
			selected[key].Tests = append(selected[key].Tests, test)
		}
	}
	for _, pkg := range changed {
		for _, test := range pkg.Tests {
			add(pkg, test)
		}
	}
	for _, name := range names {
		found := false
		for _, pkg := range available {
			if slices.Contains(pkg.Tests, name) {
				add(pkg, name)
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("Stress-Tests: no existing test %s", name)
		}
	}
	skipped := map[string]bool{}
	for _, line := range strings.Split(quarantine, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 5 {
			return nil, fmt.Errorf("invalid quarantine entry: expected five fields")
		}
		skipped[fields[0]+"\t"+fields[1]] = true
	}
	var result []testPackage
	for _, key := range slices.Sorted(maps.Keys(selected)) {
		pkg := selected[key]
		pkg.Tests = slices.DeleteFunc(pkg.Tests, func(test string) bool { return skipped[pkg.Dir+"\t"+test] })
		slices.Sort(pkg.Tests)
		if len(pkg.Tests) > 0 {
			result = append(result, *pkg)
		}
	}
	return result, nil
}

// ciGOOS and ciGOARCH are the platform the CI stress jobs run on.
const ciGOOS, ciGOARCH = "linux", "amd64"

// buildsOnCI says whether a test file is part of its package on the CI platform, with the build tags the gate passes
// it and -race: a file such as ps_darwin_test.go, or one whose //go:build line needs another operating system, has
// no tests there, so selecting them leaves the stress results incomplete. A file it cannot judge is kept.
func buildsOnCI(path string, src []byte, tags []string) bool {
	ctx := build.Default
	ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = ciGOOS, ciGOARCH, true
	ctx.BuildTags = append(slices.Clone(tags), "race")
	ctx.OpenFile = func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(src)), nil }
	ok, err := ctx.MatchFile(filepath.Dir(path), filepath.Base(path))
	return err != nil || ok
}
