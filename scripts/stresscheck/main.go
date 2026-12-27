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
}

var packagePattern = regexp.MustCompile(`^\./[A-Za-z0-9._/-]+$`)
var tagsPattern = regexp.MustCompile(`^(-|[A-Za-z0-9_]+(,[A-Za-z0-9_]+)*)$`)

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
func formatPlan(selected []test) string {
	groups := map[string][]string{}
	for _, t := range selected {
		key := t.Package + "\t" + t.Tags
		groups[key] = append(groups[key], t.Name)
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var lines []string
	for _, key := range keys {
		slices.Sort(groups[key])
		lines = append(lines, key+"\t^("+strings.Join(groups[key], "|")+")$")
	}
	return strings.Join(lines, "\n")
}
func planMatrix(plan string) (matrix, error) {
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
	for count := 1; count <= min(4, len(selected)); count++ {
		chunks := make([][]test, count)
		costs := make([]int, count)
		for _, t := range selected {
			index := slices.Index(costs, slices.Min(costs))
			cost := 20
			if browser(t.Tags) {
				cost = 240
			}
			built := slices.ContainsFunc(chunks[index], func(other test) bool { return other.Package == t.Package && other.Tags == t.Tags })
			if !built {
				cost += 120
			}
			costs[index] += cost
			chunks[index] = append(chunks[index], t)
		}
		if slices.Max(costs) > 1320 {
			continue
		}
		m := matrix{Include: []job{}}
		for i, chunk := range chunks {
			for _, backend := range []string{"sqlite", "postgres"} {
				m.Include = append(m.Include, job{i, backend, formatPlan(chunk)})
			}
		}
		return m, nil
	}
	if len(selected) > 0 {
		return matrix{}, fmt.Errorf("selection exceeds four chunks per backend; complete selection:\n%s", plan)
	}
	return matrix{Include: []job{}}, nil
}
func record(output, plan, backend string, count int) ([]result, error) {
	if backend != "sqlite" && backend != "postgres" {
		return nil, fmt.Errorf("invalid backend %q", backend)
	}
	selected, err := parsePlan(plan)
	if err != nil {
		return nil, err
	}
	var rows []result
	for _, t := range selected {
		r := result{Package: t.Package, Name: t.Name, Backend: backend, Rounds: count}
		for _, line := range strings.Split(output, "\n") {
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
		rows = append(rows, r)
	}
	return rows, nil
}
func verify(plan string, rows []result) error {
	selected, err := parsePlan(plan)
	if err != nil {
		return err
	}
	var problems []error
	for _, t := range selected {
		seen := map[string]bool{}
		passed := false
		complete := true
		failed := false
		for _, r := range rows {
			if r.Package != t.Package || r.Name != t.Name {
				continue
			}
			if seen[r.Backend] || (r.Backend != "sqlite" && r.Backend != "postgres") {
				complete = false
			}
			seen[r.Backend] = true
			if r.Rounds != rounds(t.Tags) || r.Pass < 0 || r.Skip < 0 || r.Fail < 0 || r.Pass+r.Skip+r.Fail != r.Rounds {
				complete = false
			}
			passed = passed || r.Pass == rounds(t.Tags)
			failed = failed || r.Fail > 0
		}
		reason := ""
		switch {
		case !complete || !seen["sqlite"] || !seen["postgres"]:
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
	return errors.Join(problems...)
}
func readResults(directory string) ([]result, error) {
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
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			var r result
			if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
				return err
			}
			if !strings.HasPrefix(filepath.Base(path), "results-"+r.Backend+"-") {
				return fmt.Errorf("result backend disagrees with filename: %s", filepath.Base(path))
			}
			rows = append(rows, r)
		}
		return scanner.Err()
	})
	return rows, err
}
func run(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: stresscheck plan FILE | verify PLAN DIRECTORY | record LOG PACKAGE TAGS PATTERN ROUNDS DESTINATION BACKEND")
	}
	switch args[0] {
	case "plan":
		data, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		m, err := planMatrix(string(data))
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
		rows, err := readResults(args[2])
		if err != nil {
			return err
		}
		if err := verify(string(data), rows); err != nil {
			return err
		}
		fmt.Println("stress: all selected tests passed on at least one backend, with no failures")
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
