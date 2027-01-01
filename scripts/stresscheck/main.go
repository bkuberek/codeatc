// Command stresscheck plans CI stress chunks and verifies coverage across both databases.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// maxChunks is the most stress chunks per backend (proposal 0008, raised from four by the owner on 2026-12-27).
const maxChunks = 8

const planTarget = 1100

// chunkBudget is a chunk's execution budget in seconds (deployment.md, "Pull-request stress gate"). A chunk's estimate plus
// the reserves of the runs it holds stays within it, so a chunk of SQLite-heavy runs fits on the slower runner (X79).
const chunkBudget = 1320

type test struct{ Package, Tags, Name string }
type job struct {
	Chunk   int    `json:"chunk"`
	Backend string `json:"backend"`
	Plan    string `json:"plan"`
}
type matrix struct {
	Include []job `json:"include"`
}
type result struct {
	Package, Name, Backend   string
	Rounds, Pass, Skip, Fail int
	// OSOnly names the systems a test needs when every skip of it carried the internal/testos marker.
	OSOnly string `json:"os_only,omitempty"`
}

var packagePattern = regexp.MustCompile(`^\./[A-Za-z0-9._/-]+$`)
var tagsPattern = regexp.MustCompile(`^(-|[A-Za-z0-9_]+(,[A-Za-z0-9_]+)*)$`)

// osOnlyPattern matches a whole log line that is the skip message internal/testos.Only writes: "    file_test.go:9: os-only: needs darwin".
var osOnlyPattern = regexp.MustCompile(`^\s+[^\s:]+:[0-9]+: os-only: needs ([a-z0-9,]+)\s*$`)

var namePattern = regexp.MustCompile(`^Test[A-Z0-9_][A-Za-z0-9_]*$`)

func parsePlan(plan string) ([]test, error) {
	var selected []test
	for _, line := range strings.Split(plan, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 3 || !packagePattern.MatchString(fields[0]) || !tagsPattern.MatchString(fields[1]) || !strings.HasPrefix(fields[2], "^(") || !strings.HasSuffix(fields[2], ")$") {
			return nil, fmt.Errorf("invalid plan: %s", line)
		}
		for _, name := range strings.Split(fields[2][2:len(fields[2])-2], "|") {
			if !namePattern.MatchString(name) {
				return nil, fmt.Errorf("invalid test: %s", name)
			}
			item := test{fields[0], fields[1], name}
			if !slices.Contains(selected, item) {
				selected = append(selected, item)
			}
		}
	}
	return selected, nil
}
func browser(tags string) bool { return slices.Contains(strings.Split(tags, ","), "browser") }
func rounds(tags string) int {
	if browser(tags) {
		return 10
	}
	return 20
}

// formatChunk groups tests only when their assigned repetition counts agree.
func formatChunk(selected map[test]int) string {
	groups := map[string][]string{}
	for t, count := range selected {
		key := t.Package + "\t" + t.Tags + "\t" + strconv.Itoa(count)
		groups[key] = append(groups[key], t.Name)
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var lines []string
	for _, key := range keys {
		fields := strings.Split(key, "\t")
		slices.Sort(groups[key])
		lines = append(lines, fields[0]+"\t"+fields[1]+"\t^("+strings.Join(groups[key], "|")+")$\t"+fields[2])
	}
	return strings.Join(lines, "\n")
}
func planMatrix(plan string) (matrix, error) { return measuredMatrix(plan, nil, nil) }

// measuredMatrix plans chunks from each test's estimated seconds a run and its reserve (see reserve in durations.go).
func measuredMatrix(plan string, durations, reserves map[test]int) (matrix, error) {
	selected, err := parsePlan(plan)
	if err != nil {
		return matrix{}, err
	}
	slices.SortFunc(selected, func(a, b test) int {
		if browser(a.Tags) != browser(b.Tags) {
			if browser(a.Tags) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Package+"\t"+a.Tags+"\t"+a.Name, b.Package+"\t"+b.Tags+"\t"+b.Name)
	})
	if len(selected) == 0 {
		return matrix{Include: []job{}}, nil
	}
	for count := 1; count <= maxChunks; count++ {
		chunks := make([]map[test]int, count)
		costs, reserved := make([]int, count), make([]int, count)
		for i := range chunks {
			chunks[i] = map[test]int{}
		}
		for _, t := range selected {
			for range rounds(t.Tags) {
				cost := 10
				if browser(t.Tags) {
					cost = 240
				}
				if measured := durations[t]; measured > 0 {
					cost = measured
				}
				spare := reserves[t]
				// Each package and tag set costs a build in every chunk that runs it, so a run goes where its package
				// is already built if it fits there, else to the fitting chunk that ends cheapest, else to the cheapest.
				// A run fits when the chunk stays within the target and, with its runs' reserves, within the budget.
				index, bestRank, bestTotal := 0, 3, 0
				for i := range chunks {
					built := false
					for other := range chunks[i] {
						if other.Package == t.Package && other.Tags == t.Tags {
							built = true
							break
						}
					}
					total := costs[i] + cost
					if !built {
						total += 120
					}
					rank := 2
					if total <= planTarget && total+reserved[i]+spare <= chunkBudget {
						rank = 1
						if built {
							rank = 0
						}
					}
					if rank < bestRank || rank == bestRank && total < bestTotal {
						index, bestRank, bestTotal = i, rank, total
					}
				}
				costs[index] = bestTotal
				reserved[index] += spare
				chunks[index][t]++
			}
		}
		over := false
		for i := range costs {
			over = over || costs[i] > planTarget || costs[i]+reserved[i] > chunkBudget
		}
		if over {
			continue
		}
		m := matrix{Include: []job{}}
		for i, chunk := range chunks {
			if len(chunk) == 0 {
				continue
			}
			fmt.Fprintf(os.Stderr, "stress: chunk %d estimated %d seconds (target %d), %d with reserves (budget %d)\n", i, costs[i], planTarget, costs[i]+reserved[i], chunkBudget)
			for _, backend := range []string{"sqlite", "postgres"} {
				m.Include = append(m.Include, job{i, backend, formatChunk(chunk)})
			}
		}
		return m, nil
	}
	return matrix{}, fmt.Errorf("selection exceeds eight chunks per backend; complete selection:\n%s", plan)
}
func record(output, plan, backend string, count int) ([]result, error) {
	if backend != "sqlite" && backend != "postgres" {
		return nil, fmt.Errorf("invalid backend %q", backend)
	}
	selected, err := parsePlan(plan)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(output, "\n")
	var rows []result
	for _, t := range selected {
		r := result{Package: t.Package, Name: t.Name, Backend: backend, Rounds: count}
		for _, line := range lines {
			if strings.HasPrefix(line, "--- PASS: "+t.Name+" (") {
				r.Pass++
			}
			if strings.HasPrefix(line, "--- SKIP: "+t.Name+" (") {
				r.Skip++
			}
			if strings.HasPrefix(line, "--- FAIL: "+t.Name+" (") {
				r.Fail++
			}
		}
		if needs, ok := skipNeeds(lines)[t.Name]; ok && r.Skip > 0 && len(needs) == r.Skip && uniform(needs) {
			r.OSOnly = needs[0]
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// skipNeeds returns, for each test with a skipped round in a go test -v log, the declared OS of each skipped round: ""
// for a round whose skip reason is not the internal/testos message. A round's reason is the log line Go prints just before
// its "--- SKIP" line (t.Skip logs its message and then stops the test), never an earlier t.Log line.
func skipNeeds(lines []string) map[string][]string {
	needs := map[string][]string{}
	for i, line := range lines {
		rest, ok := strings.CutPrefix(line, "--- SKIP: ")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(rest, " (")
		declared := ""
		if i > 0 {
			if m := osOnlyPattern.FindStringSubmatch(lines[i-1]); m != nil {
				declared = m[1]
			}
		}
		needs[name] = append(needs[name], declared)
	}
	return needs
}

// uniform reports whether every round declared the same, non-empty OS. This is the one rule both stresscheck record and
// scripts/stress.sh (through "stresscheck osonly") apply.
func uniform(needs []string) bool {
	for _, n := range needs {
		if n == "" || n != needs[0] {
			return false
		}
	}
	return len(needs) > 0
}

// logNeeds returns the OS a go test -v log's skipped tests need when every skipped round of every test declared one and
// the rounds of a test agree, as a sorted comma-separated list; "" when any skip is ordinary or the rounds disagree.
func logNeeds(output string) string {
	var systems []string
	for _, needs := range skipNeeds(strings.Split(output, "\n")) {
		if !uniform(needs) {
			return ""
		}
		if !slices.Contains(systems, needs[0]) {
			systems = append(systems, needs[0])
		}
	}
	slices.Sort(systems)
	return strings.Join(systems, ",")
}
func verify(plan string, rows []result) error {
	_, err := verifyNotes(plan, rows)
	return err
}

// verifyNotes is verify plus a note for each test left out of the gate because it needs another operating system.
func verifyNotes(plan string, rows []result) ([]string, error) {
	selected, err := parsePlan(plan)
	if err != nil {
		return nil, err
	}
	var notes []string
	var problems []error
	for _, t := range selected {
		totals := map[string]result{}
		complete := true
		failed := false
		osNeeds, allSkipped := "", true
		for _, r := range rows {
			if r.Package != t.Package || r.Name != t.Name {
				continue
			}
			if (r.Backend != "sqlite" && r.Backend != "postgres") || r.Rounds < 1 || r.Pass < 0 || r.Skip < 0 || r.Fail < 0 || r.Rounds > rounds(t.Tags) || r.Pass > r.Rounds || r.Skip > r.Rounds || r.Fail > r.Rounds || r.Pass+r.Skip+r.Fail != r.Rounds {
				complete = false
				continue
			}
			total := totals[r.Backend]
			total.Rounds += r.Rounds
			total.Pass += r.Pass
			totals[r.Backend] = total
			failed = failed || r.Fail > 0
			if r.Skip != r.Rounds || r.OSOnly == "" || osNeeds != "" && osNeeds != r.OSOnly {
				allSkipped = false
			}
			osNeeds = r.OSOnly
		}
		passed := false
		for _, backend := range []string{"sqlite", "postgres"} {
			total := totals[backend]
			complete = complete && total.Rounds == rounds(t.Tags)
			passed = passed || total.Pass == rounds(t.Tags)
		}
		reason := ""
		switch {
		case complete && !failed && !passed && allSkipped && osNeeds != "":
			// Every round skipped on every backend for a declared OS reason: nothing to stress here (internal/testos).
			notes = append(notes, fmt.Sprintf("stress: not stressed: needs %s: %s %s", osNeeds, t.Package, t.Name))
		case !complete:
			reason = "missing or incomplete backend results"
		case failed:
			reason = "failed on a backend"
		case !passed:
			reason = "skipped on every backend or did not pass every round on either"
		}
		if reason != "" {
			problems = append(problems, fmt.Errorf("%s %s: %s", t.Package, t.Name, reason))
		}
	}
	return notes, errors.Join(problems...)
}
func readResults(directory string) ([]result, error) {
	data, err := os.ReadFile(filepath.Join(directory, "attempt"))
	if err != nil {
		return nil, err
	}
	p, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || p < 1 {
		return nil, errors.New("invalid planning attempt")
	}
	data, err = os.ReadFile(filepath.Join(directory, "matrix.json"))
	if err != nil {
		return nil, err
	}
	var m matrix
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	planned := map[string]bool{}
	for _, j := range m.Include {
		planned[fmt.Sprintf("%s-%d", j.Backend, j.Chunk)] = true
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	pattern := regexp.MustCompile(`^stress-results-attempt-([1-9][0-9]*)-(sqlite|postgres)-(0|[1-9][0-9]*)$`)
	latest := map[string]int{}
	chosen := map[string][]result{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		match := pattern.FindStringSubmatch(entry.Name())
		if match == nil {
			return nil, fmt.Errorf("malformed result directory: %s", entry.Name())
		}
		n, err := strconv.Atoi(match[1])
		if err != nil {
			return nil, err
		}
		key := match[2] + "-" + match[3]
		path := filepath.Join(directory, entry.Name())
		files, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			if file.IsDir() || file.Name() != "results-"+key+".jsonl" {
				return nil, fmt.Errorf("result file disagrees with directory: %s", file.Name())
			}
		}
		rows, err := readChunkResults(path)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.Backend != match[2] {
				return nil, errors.New("result backend disagrees with directory")
			}
		}
		if n >= p && planned[key] && n > latest[key] {
			latest[key] = n
			chosen[key] = rows
		}
	}
	var rows []result
	for key := range planned {
		if latest[key] == 0 {
			return nil, fmt.Errorf("missing planned chunk: %s", key)
		}
		rows = append(rows, chosen[key]...)
	}
	return rows, nil
}
func readChunkResults(directory string) ([]result, error) {
	var rows []result
	err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		seen := map[string]bool{}
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			var r result
			if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
				return err
			}
			if !strings.HasPrefix(filepath.Base(path), "results-"+r.Backend+"-") {
				return fmt.Errorf("result backend disagrees with filename: %s", filepath.Base(path))
			}
			key := r.Package + "\t" + r.Name
			if seen[key] {
				return fmt.Errorf("duplicate test result in chunk: %s %s", r.Package, r.Name)
			}
			seen[key] = true
			rows = append(rows, r)
		}
		return scanner.Err()
	})
	return rows, err
}
func run(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: stresscheck plan FILE | verify PLAN DIRECTORY | osonly LOG | record LOG PACKAGE TAGS PATTERN ROUNDS DESTINATION BACKEND")
	}
	switch args[0] {
	case "plan":
		data, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		selected, err := parsePlan(string(data))
		if err != nil {
			return err
		}
		planned, reserves := loadDurations(selected)
		m, err := measuredMatrix(string(data), planned, reserves)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(m)
	case "verify":
		if len(args) != 3 {
			return errors.New("verify requires plan and results directory")
		}
		data, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		selected, err := parsePlan(string(data))
		if err != nil {
			return err
		}
		if len(selected) == 0 {
			return nil
		}
		rows, err := readResults(args[2])
		if err != nil {
			return err
		}
		notes, err := verifyNotes(string(data), rows)
		for _, note := range notes {
			fmt.Println(note)
		}
		if err != nil {
			return err
		}
		fmt.Println("stress: all selected tests passed on at least one backend, with no failures")
		return nil
	case "osonly":
		// stress.sh: prints the OS every skipped test of a log needs, or nothing (and exits 1) when any skip is ordinary.
		data, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		needs := logNeeds(string(data))
		if needs == "" {
			return errors.New("not every skip declares one OS")
		}
		fmt.Println(needs)
		return nil
	case "record":
		if len(args) != 8 {
			return errors.New("record requires log, package, tags, pattern, rounds, destination and backend")
		}
		data, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		count, err := strconv.Atoi(args[5])
		if err != nil || count < 1 {
			return errors.New("invalid round count")
		}
		rows, err := record(string(data), strings.Join(args[2:5], "\t"), args[7], count)
		if err != nil {
			return err
		}
		file, err := os.OpenFile(args[6], os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer file.Close()
		for _, row := range rows {
			if err := json.NewEncoder(file).Encode(row); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "stress: FAILED:", err)
		os.Exit(1)
	}
}
