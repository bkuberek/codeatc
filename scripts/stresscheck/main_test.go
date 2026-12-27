package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func browserPlan(count int) string {
	var names []string
	for i := range count {
		names = append(names, fmt.Sprintf("TestAlpha%d", i))
	}
	return "./alpha\tbrowser\t^(" + strings.Join(names, "|") + ")$"
}
func chunkCounts(t *testing.T, plan string) map[test]int {
	t.Helper()
	counts := map[test]int{}
	for _, line := range strings.Split(plan, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 {
			t.Fatalf("chunk missing count: %q", line)
		}
		count, err := strconv.Atoi(fields[3])
		if err != nil || count < 1 {
			t.Fatalf("invalid count: %q", line)
		}
		items, err := parsePlan(strings.Join(fields[:3], "\t"))
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			counts[item] += count
		}
	}
	return counts
}
func TestBalancedChunksPreserveBothBackendSelections(t *testing.T) {
	for _, count := range []int{0, 1} {
		plan := ""
		if count > 0 {
			plan = browserPlan(count)
		}
		m, err := planMatrix(plan)
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Include) != count*6 {
			t.Fatalf("%d browser tests: %+v", count, m)
		}
		for _, backend := range []string{"sqlite", "postgres"} {
			got := map[test]int{}
			for _, job := range m.Include {
				if job.Backend != backend {
					continue
				}
				for item, runs := range chunkCounts(t, job.Plan) {
					got[item] += runs
				}
			}
			want, _ := parsePlan(plan)
			if len(got) != len(want) {
				t.Fatalf("%s: got %v, want %v", backend, got, want)
			}
			for _, item := range want {
				if got[item] != rounds(item.Tags) {
					t.Fatalf("%+v: got %d runs", item, got[item])
				}
			}
		}
	}
}
func TestSplitPlanAndVerification(t *testing.T) {
	plan := browserPlan(2)
	selected, _ := parsePlan(plan)
	durations := map[test]int{}
	for _, item := range selected {
		durations[item] = 180
	}
	m, err := measuredMatrix(plan, durations)
	if err != nil {
		t.Fatal(err)
	}
	var rows []result
	var shares []int
	for _, job := range m.Include {
		for item, runs := range chunkCounts(t, job.Plan) {
			rows = append(rows, result{Package: item.Package, Name: item.Name, Backend: job.Backend, Rounds: runs, Pass: runs})
			if item.Name == "TestAlpha0" && job.Backend == "sqlite" {
				shares = append(shares, runs)
			}
		}
	}
	if !slices.Equal(shares, []int{3, 3, 2, 2}) {
		t.Fatalf("shares = %v", shares)
	}
	if err := verify(plan, rows); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"failed share", "missing share", "duplicate share", "partial share", "zero share", "invalid backend", "negative", "all skipped", "mixed backends"} {
		t.Run(kind, func(t *testing.T) {
			bad := slices.Clone(rows)
			switch kind {
			case "failed share":
				bad[0].Pass--
				bad[0].Fail++
			case "missing share":
				bad = bad[1:]
			case "duplicate share":
				bad = append(bad, bad[0])
			case "partial share":
				bad[0].Pass--
			case "zero share":
				bad[0].Rounds = 0
				bad[0].Pass = 0
			case "invalid backend":
				bad[0].Backend = "alpha"
			case "negative":
				bad[0].Skip = -1
				bad[0].Pass++
			case "all skipped":
				for i := range bad {
					bad[i].Skip = bad[i].Pass
					bad[i].Pass = 0
				}
			case "mixed backends":
				for i := range bad {
					if (bad[i].Backend == "sqlite" && i < len(bad)/2) || (bad[i].Backend == "postgres" && i >= len(bad)/2) {
						bad[i].Pass--
						bad[i].Skip++
					}
				}
			}
			if err := verify(plan, bad); err == nil {
				t.Fatalf("accepted %s", kind)
			}
		})
	}
}
func TestOversizedSelectionFailsWithCompleteList(t *testing.T) {
	plan := browserPlan(3)
	_, err := planMatrix(plan)
	if err == nil || !strings.Contains(err.Error(), plan) {
		t.Fatalf("error = %v", err)
	}
}
func TestCoverageRequiresCompleteBackendPassAndNoFailures(t *testing.T) {
	plan := "./alpha\t-\t^(TestAlpha)$"
	good := []result{{Package: "./alpha", Name: "TestAlpha", Backend: "sqlite", Rounds: 20, Pass: 20}, {Package: "./alpha", Name: "TestAlpha", Backend: "postgres", Rounds: 20, Skip: 20}}
	if err := verify(plan, good); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]result{"missing": good[:1], "duplicate": {good[0], good[0]}}
	for _, kind := range []string{"skip", "failure", "partial", "mixed"} {
		rows := slices.Clone(good)
		switch kind {
		case "skip":
			rows[0].Pass = 0
			rows[0].Skip = 20
		case "failure":
			rows[1].Skip = 19
			rows[1].Fail = 1
		case "partial":
			rows[1].Skip = 19
		case "mixed":
			rows[0].Pass = 19
			rows[0].Skip = 1
		}
		cases[kind] = rows
	}
	for name, rows := range cases {
		t.Run(name, func(t *testing.T) {
			if err := verify(plan, rows); err == nil || !strings.Contains(err.Error(), "TestAlpha") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}
func TestRecordCountsOnlyExactTopLevelNames(t *testing.T) {
	output := "--- PASS: TestAlpha (0.00s)\n    --- PASS: TestAlpha/sub (0.00s)\n--- SKIP: TestBeta (0.00s)\n"
	rows, err := record(output, "./alpha\t-\t^(TestAlpha|TestBeta)$", "sqlite", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Pass != 1 || rows[1].Skip != 1 {
		t.Fatalf("rows = %+v", rows)
	}
}
func TestInvalidPlansFail(t *testing.T) {
	for _, plan := range []string{"broken", "./alpha\t-\t^(TestAlpha|)$", "./alpha\t-\t^(TestAlpha.*)$"} {
		if _, err := parsePlan(plan); err == nil {
			t.Fatalf("accepted %q", plan)
		}
	}
}

func TestPlanRejectsUnsafePackageAndTags(t *testing.T) {
	for _, plan := range []string{"alpha\t-\t^(TestAlpha)$", "./alpha;exit\t-\t^(TestAlpha)$", "./alpha\t-tag\t^(TestAlpha)$", "./alpha\tbrowser;exit\t^(TestAlpha)$"} {
		if _, err := parsePlan(plan); err == nil {
			t.Fatalf("accepted invalid plan %q", plan)
		}
	}
}

func TestChunkGroupsOnlyEqualRepetitions(t *testing.T) {
	selected := map[test]int{
		{"./alpha", "-", "TestAlpha"}: 3,
		{"./alpha", "-", "TestBeta"}:  2,
		{"./alpha", "-", "TestGamma"}: 3,
	}
	plan := formatChunk(selected)
	if plan != "./alpha\t-\t^(TestBeta)$\t2\n./alpha\t-\t^(TestAlpha|TestGamma)$\t3" {
		t.Fatalf("plan = %q", plan)
	}
	got := chunkCounts(t, plan)
	for item, count := range selected {
		if got[item] != count {
			t.Fatalf("%v: got %d, want %d", item, got[item], count)
		}
	}
}

func TestGoRepetitionsRemainTwenty(t *testing.T) {
	m, err := planMatrix("./alpha\t-\t^(TestAlpha|TestBeta)$")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Include) != 2 {
		t.Fatalf("matrix = %+v", m)
	}
	for _, job := range m.Include {
		for item, count := range chunkCounts(t, job.Plan) {
			if count != 20 {
				t.Fatalf("%v: %d runs", item, count)
			}
		}
	}
}

func TestReadResultsRejectsDuplicateChunkRows(t *testing.T) {
	dir := t.TempDir()
	row := "{\"Package\":\"./alpha\",\"Name\":\"TestAlpha\",\"Backend\":\"sqlite\",\"Rounds\":5,\"Pass\":5}\n"
	path := filepath.Join(dir, "results-sqlite-0.jsonl")
	if err := os.WriteFile(path, []byte(row+row), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readResults(dir); err == nil {
		t.Fatal("accepted duplicate row in one chunk")
	}
	if err := os.WriteFile(path, []byte(row), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "results-sqlite-1.jsonl"), []byte(row), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := readResults(dir)
	if err != nil || len(rows) != 2 {
		t.Fatalf("separate chunks: %v, %v", rows, err)
	}
}
