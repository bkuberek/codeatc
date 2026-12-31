package main

import (
	"encoding/json"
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
	m, err := measuredMatrix(plan, durations, nil)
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
	if len(shares) != 2 || shares[0]+shares[1] != 10 {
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
				// Every share skips one round, so neither backend passes every round of any test.
				for i := range bad {
					bad[i].Pass--
					bad[i].Skip++
				}
			}
			if err := verify(plan, bad); err == nil {
				t.Fatalf("accepted %s", kind)
			}
		})
	}
}
func TestOversizedSelectionFailsWithCompleteList(t *testing.T) {
	plan := browserPlan(5)
	_, err := planMatrix(plan)
	if err == nil || !strings.Contains(err.Error(), plan) {
		t.Fatalf("error = %v", err)
	}
}

// Three unmeasured browser tests (30 runs at 240 s) no longer fit four chunks, and fit eight.
func TestASelectionBeyondFourChunksUsesUpToEight(t *testing.T) {
	m, err := planMatrix(browserPlan(3))
	if err != nil {
		t.Fatal(err)
	}
	chunks := map[int]bool{}
	for _, j := range m.Include {
		chunks[j.Chunk] = true
	}
	if len(chunks) <= 4 || len(chunks) > maxChunks {
		t.Fatalf("chunks = %d", len(chunks))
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
	if _, err := readChunkResults(dir); err == nil {
		t.Fatal("accepted duplicate row in one chunk")
	}
	if err := os.WriteFile(path, []byte(row), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "results-sqlite-1.jsonl"), []byte(row), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := readChunkResults(dir)
	if err != nil || len(rows) != 2 {
		t.Fatalf("separate chunks: %v, %v", rows, err)
	}
}

func TestResultAttempts(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		planning, chunks     int
		staleOnly, malformed bool
	}{
		{"single chunk rerun", 1, 3, false, false},
		{"replan", 2, 2, false, false},
		{"old results only", 2, 2, true, false},
		{"malformed directory", 1, 3, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(path, data string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(dir, "attempt"), fmt.Sprint(tc.planning))
			m := matrix{}
			for _, backend := range []string{"sqlite", "postgres"} {
				for chunk := 0; chunk < tc.chunks; chunk++ {
					m.Include = append(m.Include, job{Chunk: chunk, Backend: backend})
				}
			}
			data, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(dir, "matrix.json"), string(data))
			for _, backend := range []string{"sqlite", "postgres"} {
				for chunk := 0; chunk < 3; chunk++ {
					attempts := []int{1}
					if !tc.staleOnly && tc.planning == 2 && chunk < tc.chunks {
						attempts = append(attempts, 2)
					}
					if tc.planning == 1 && chunk == 1 {
						attempts = append(attempts, 2)
					}
					for _, attempt := range attempts {
						name := fmt.Sprintf("stress-results-attempt-%d-%s-%d", attempt, backend, chunk)
						path := filepath.Join(dir, name)
						if err := os.Mkdir(path, 0700); err != nil {
							t.Fatal(err)
						}
						count := 20 / tc.chunks
						if chunk == tc.chunks-1 {
							count = 20 - count*(tc.chunks-1)
						}
						row := result{Package: "./alpha", Name: "TestAlpha", Backend: backend, Rounds: count, Pass: count}
						if tc.planning == 1 && chunk == 1 && attempt == 1 {
							row.Pass = 0
							row.Fail = count
						}
						data, err := json.Marshal(row)
						if err != nil {
							t.Fatal(err)
						}
						write(filepath.Join(path, fmt.Sprintf("results-%s-%d.jsonl", backend, chunk)), string(data)+"\n")
					}
				}
			}
			if tc.malformed {
				if err := os.Mkdir(filepath.Join(dir, "stress-results-attempt-0-sqlite-0"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			rows, err := readResults(dir)
			if tc.staleOnly || tc.malformed {
				if err == nil {
					t.Fatal("accepted invalid results")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := verify("./alpha\t-\t^(TestAlpha)$", rows); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The radar command center's selection (X52): five packages, ten browser tests and 27 Go tests, with estimates from
// its CI run. Spreading every package over every chunk cost a build each and left it over eight chunks.
func TestManyPackagesFitByGroupingRunsWherePackagesAreBuilt(t *testing.T) {
	browserCosts := []int{185, 36, 17, 17, 10, 9, 8, 7, 7, 6}
	var names []string
	for i := range browserCosts {
		names = append(names, fmt.Sprintf("TestRadar%d", i))
	}
	var goNames []string
	for i := range 24 {
		goNames = append(goNames, fmt.Sprintf("TestBroadcast%d", i))
	}
	plan := "./cmd/atc\t-\t^(TestCommand)$\n" +
		"./internal/console/messaging\t-\t^(" + strings.Join(goNames, "|") + ")$\n" +
		"./internal/console/webui\t-\t^(TestScripts)$\n" +
		"./internal/daemon\t-\t^(TestSocket)$\n" +
		"./internal/integration/browser\tbrowser\t^(" + strings.Join(names, "|") + ")$"
	selected, err := parsePlan(plan)
	if err != nil {
		t.Fatal(err)
	}
	durations := map[test]int{}
	for _, item := range selected {
		durations[item] = 3
		for i, name := range names {
			if item.Name == name {
				durations[item] = browserCosts[i]
			}
		}
		switch item.Name {
		case "TestBroadcast0":
			durations[item] = 16
		case "TestBroadcast1":
			durations[item] = 14
		}
	}
	m, err := measuredMatrix(plan, durations, nil)
	if err != nil {
		t.Fatal(err)
	}
	chunks := map[int]bool{}
	for _, j := range m.Include {
		chunks[j.Chunk] = true
	}
	if len(chunks) > maxChunks {
		t.Fatalf("chunks = %d", len(chunks))
	}
}

const osOnlyLog = "=== RUN   TestMac\n    mac_test.go:9: os-only: needs darwin\n--- SKIP: TestMac (0.00s)\n"

func TestRecordMarksASkipForADeclaredOS(t *testing.T) {
	plan := "./alpha\t-\t^(TestMac|TestOther)$"
	rows, err := record(osOnlyLog+"    other_test.go:3: no tmux\n--- SKIP: TestOther (0.00s)\n", plan, "sqlite", 1)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].OSOnly != "darwin" || rows[1].OSOnly != "" {
		t.Fatalf("rows = %+v", rows)
	}
	// One unmarked skip spoils the mark.
	rows, err = record(osOnlyLog+"    other_test.go:3: no tmux\n--- SKIP: TestMac (0.00s)\n", plan, "sqlite", 2)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].Skip != 2 || rows[0].OSOnly != "" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestAnOSOnlyTestIsNotStressedButAnyOtherSkipStillFails(t *testing.T) {
	plan := "./alpha\t-\t^(TestMac)$"
	skipped := func(backend, needs string) result {
		return result{Package: "./alpha", Name: "TestMac", Backend: backend, Rounds: 20, Skip: 20, OSOnly: needs}
	}
	notes, err := verifyNotes(plan, []result{skipped("sqlite", "darwin"), skipped("postgres", "darwin")})
	if err != nil || len(notes) != 1 || notes[0] != "stress: not stressed: needs darwin: ./alpha TestMac" {
		t.Fatalf("notes = %q, err = %v", notes, err)
	}
	for name, rows := range map[string][]result{
		"unmarked":  {skipped("sqlite", ""), skipped("postgres", "")},
		"one side":  {skipped("sqlite", "darwin"), skipped("postgres", "")},
		"different": {skipped("sqlite", "darwin"), skipped("postgres", "windows")},
		"missing":   {skipped("sqlite", "darwin")},
		"failed":    {skipped("sqlite", "darwin"), {Package: "./alpha", Name: "TestMac", Backend: "postgres", Rounds: 20, Fail: 1, Skip: 19, OSOnly: "darwin"}},
	} {
		t.Run(name, func(t *testing.T) {
			notes, err := verifyNotes(plan, rows)
			if err == nil || len(notes) != 0 {
				t.Fatalf("notes = %q, err = %v", notes, err)
			}
		})
	}
}

// A t.Log line that carries the marker, followed by an ordinary skip, is an ordinary skip (review of CI17).
func TestAMarkerInEarlierLogOutputDoesNotExemptAnOrdinarySkip(t *testing.T) {
	plan := "./alpha\t-\t^(TestMac)$"
	log := "=== RUN   TestMac\n    alpha_test.go:3: os-only: needs darwin\n    alpha_test.go:4: no tmux\n--- SKIP: TestMac (0.00s)\n"
	rows, err := record(log+log, plan, "sqlite", 2)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].Skip != 2 || rows[0].OSOnly != "" {
		t.Fatalf("rows = %+v", rows)
	}
	if got := logNeeds(log + log); got != "" {
		t.Fatalf("logNeeds = %q", got)
	}
}

// The rounds of one test must declare the same OS, in the verifier's input and in the local script's rule alike.
func TestRoundsOfOneTestMustDeclareTheSameOS(t *testing.T) {
	plan := "./alpha\t-\t^(TestMac)$"
	darwin := "=== RUN   TestMac\n    mac_test.go:9: os-only: needs darwin\n--- SKIP: TestMac (0.00s)\n"
	windows := "=== RUN   TestMac\n    mac_test.go:9: os-only: needs windows\n--- SKIP: TestMac (0.00s)\n"
	rows, err := record(darwin+windows, plan, "sqlite", 2)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].Skip != 2 || rows[0].OSOnly != "" {
		t.Fatalf("rows = %+v", rows)
	}
	for name, log := range map[string]string{
		"mixed OS":        darwin + windows,
		"ordinary round":  darwin + "=== RUN   TestMac\n    mac_test.go:3: no tmux\n--- SKIP: TestMac (0.00s)\n",
		"no skip":         "--- PASS: TestMac (0.00s)\n",
		"marker not last": "=== RUN   TestMac\n    mac_test.go:3: os-only: needs darwin\n    mac_test.go:4: other\n--- SKIP: TestMac (0.00s)\n",
	} {
		if got := logNeeds(log); got != "" {
			t.Errorf("%s: logNeeds = %q", name, got)
		}
	}
	if got := logNeeds(darwin + darwin); got != "darwin" {
		t.Fatalf("logNeeds = %q", got)
	}
}
