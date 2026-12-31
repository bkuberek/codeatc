package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const durationLimit = 64 << 20

var artifactName = regexp.MustCompile(`^go-test-json-(browser-(sqlite|postgres)-shard-[12]|(unit|system)-(sqlite|postgres|none))-attempt-([0-9]+)$`)

// boundedOutput refuses oversized responses before they can grow memory without bound.
type boundedOutput struct{ bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > durationLimit {
		return 0, fmt.Errorf("duration response too large")
	}
	return b.Buffer.Write(p)
}

var durationAPI = func(ctx context.Context, path string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gh", "api", path)
	var out boundedOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "stress: duration API request failed")
		return nil, err
	}
	return out.Bytes(), nil
}

// timings holds a test's longest unloaded duration in one CI run's reports, by the database its job ran against.
// Reports from jobs without a database count as other; a report whose job is unknown counts as SQLite's, the
// conservative reading (see estimate).
type timings struct{ sqlite, postgres, other float64 }

// reportBackend names the database of the job an artifact came from: sqlite, postgres, or other.
func reportBackend(artifact string) string {
	match := artifactName.FindStringSubmatch(artifact)
	switch {
	case match == nil:
		return "sqlite"
	case match[2] != "":
		return match[2]
	case match[4] == "none":
		return "other"
	default:
		return match[4]
	}
}

// addTimings keeps, for each test, the longest duration either set holds for each database.
func addTimings(into, from map[test]timings) {
	for t, v := range from {
		w := into[t]
		into[t] = timings{max(w.sqlite, v.sqlite), max(w.postgres, v.postgres), max(w.other, v.other)}
	}
}

// estimates turns one run's timings into planning estimates and reserves, in whole seconds.
func estimates(measured map[test]timings) (planned, reserves map[test]int) {
	planned, reserves = make(map[test]int, len(measured)), make(map[test]int, len(measured))
	for t, v := range measured {
		planned[t] = int(math.Ceil(estimate(t, v)))
		if r := int(math.Ceil(reserve(t, v))); r > 0 {
			reserves[t] = r
		}
	}
	return planned, reserves
}

func parseDurations(data []byte, backend string, selected []test) (map[test]timings, error) {
	result := map[test]timings{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var e struct {
			Action, Package, Test string
			Elapsed               float64
		}
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil {
			fmt.Fprintln(os.Stderr, "stress: invalid duration report JSON")
			return nil, err
		}
		if e.Action != "pass" || e.Elapsed <= 0 || e.Elapsed > 1320 || math.IsNaN(e.Elapsed) || math.IsInf(e.Elapsed, 0) {
			continue
		}
		for _, t := range selected {
			if e.Test == t.Name && e.Package == "github.com/bkuberek/codeatc"+strings.TrimPrefix(t.Package, ".") {
				v := result[t]
				switch backend {
				case "postgres":
					v.postgres = max(v.postgres, e.Elapsed)
				case "other":
					v.other = max(v.other, e.Elapsed)
				default:
					v.sqlite = max(v.sqlite, e.Elapsed)
				}
				result[t] = v
			}
		}
	}
	return result, scanner.Err()
}

// loadDurations returns each selected test's planned seconds a run and its reserve (see reserve).
func loadDurations(selected []test) (planned, reserves map[test]int) {
	mainPlanned, mainReserves := estimates(mainDurations(selected))
	runPlanned, runReserves := estimates(runDurations(selected))
	return combineDurations(mainPlanned, runPlanned), combineDurations(mainReserves, runReserves)
}

// combineDurations keeps, for each test, the larger of main's and this run's measurement, so a change that slows a test
// plans with its own, slower duration (X69). A run can only make its own plan more conservative.
func combineDurations(onMain, thisRun map[test]int) map[test]int {
	result := make(map[test]int, len(onMain)+len(thisRun))
	for t, v := range onMain {
		result[t] = v
	}
	for t, v := range thisRun {
		result[t] = max(result[t], v)
	}
	return result
}

func runDurations(selected []test) map[test]timings {
	measured := map[test]timings{}
	paths := strings.Split(os.Getenv("STRESS_DURATION_FILES"), "\n")
	for _, path := range paths {
		if path == "" {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "stress: duration source unavailable or invalid")
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, durationLimit+1))
		_ = f.Close()
		if err != nil || len(data) > durationLimit {
			continue
		}
		// Each report sits in a directory named for its artifact, which names the database its job ran against.
		values, err := parseDurations(data, reportBackend(filepath.Base(filepath.Dir(path))), selected)
		if err != nil {
			fmt.Fprintln(os.Stderr, "stress: duration source unavailable or invalid")
			continue
		}
		addTimings(measured, values)
	}
	fmt.Fprintf(os.Stderr, "stress: current run measured %d selected tests\n", len(measured))
	return measured
}

func mainDurations(selected []test) map[test]timings {
	result := map[test]timings{}
	repo := os.Getenv("GH_REPO")
	if repo == "" || len(selected) == 0 {
		return result
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	data, err := durationAPI(ctx, "repos/"+repo+"/actions/workflows/ci.yml/runs?event=push&branch=main&status=success&per_page=1")
	if err != nil {
		fmt.Fprintln(os.Stderr, "stress: duration source unavailable or invalid")
		return result
	}
	// Explicit wire fields keep verification independent of the API's query filters.
	var wire struct {
		Runs []struct {
			ID         int64  `json:"id"`
			Attempt    int    `json:"run_attempt"`
			Event      string `json:"event"`
			Branch     string `json:"head_branch"`
			Conclusion string `json:"conclusion"`
		} `json:"workflow_runs"`
	}
	if json.Unmarshal(data, &wire) != nil || len(wire.Runs) != 1 {
		fmt.Fprintln(os.Stderr, "stress: invalid duration run response")
		return result
	}
	run := wire.Runs[0]
	if run.Attempt <= 0 || run.ID <= 0 || run.Event != "push" || run.Branch != "main" || run.Conclusion != "success" {
		return result
	}
	data, err = durationAPI(ctx, fmt.Sprintf("repos/%s/actions/runs/%d/artifacts?per_page=100", repo, run.ID))
	if err != nil {
		fmt.Fprintln(os.Stderr, "stress: duration source unavailable or invalid")
		return result
	}
	var artifacts struct {
		Artifacts []struct {
			ID      int64
			Name    string
			Size    int64 `json:"size_in_bytes"`
			Expired bool
		}
	}
	if json.Unmarshal(data, &artifacts) != nil {
		fmt.Fprintln(os.Stderr, "stress: invalid duration artifact response")
		return result
	}
	for _, a := range artifacts.Artifacts {
		match := artifactName.FindStringSubmatch(a.Name)
		if match == nil || match[5] != strconv.Itoa(run.Attempt) || a.Expired || a.ID <= 0 || a.Size < 0 || a.Size > durationLimit {
			continue
		}
		data, err = durationAPI(ctx, fmt.Sprintf("repos/%s/actions/artifacts/%d/zip", repo, a.ID))
		if err != nil {
			fmt.Fprintln(os.Stderr, "stress: duration source unavailable or invalid")
			continue
		}
		archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			fmt.Fprintln(os.Stderr, "stress: duration source unavailable or invalid")
			continue
		}
		for _, f := range archive.File {
			if f.Name != "go-test.json" || f.UncompressedSize64 > durationLimit {
				continue
			}
			reader, err := f.Open()
			if err != nil {
				fmt.Fprintln(os.Stderr, "stress: duration source unavailable or invalid")
				continue
			}
			stream, err := io.ReadAll(io.LimitReader(reader, durationLimit+1))
			_ = reader.Close()
			if err != nil || len(stream) > durationLimit {
				continue
			}
			values, err := parseDurations(stream, reportBackend(a.Name), selected)
			if err != nil {
				fmt.Fprintln(os.Stderr, "stress: duration source unavailable or invalid")
				continue
			}
			addTimings(result, values)
		}
	}
	fmt.Fprintf(os.Stderr, "stress: duration source main push run %d; measured %d selected tests\n", run.ID, len(result))
	return result
}

// estimate turns a test's unloaded CI durations into a planning estimate for a run under the stress gate's CPU load and
// race detector. Browser tests slow down most: on SQLite they took about twice their unloaded time (X54), so they plan
// at 2.5 times their longer backend duration.
//
// Go tests plan at their longest duration (1.0, X54: short tests finished at 15 to 75% of 1.5 times their duration from
// CI jobs where packages already compete for the CPU), plus twice their SQLite excess: the time their SQLite run took
// beyond their Postgres run and beyond two seconds, which therefore plans at 3.0 (X79). That excess is work the
// pure-Go SQLite engine does inside the race-instrumented test binary, which slows with the binary's share of the
// gate's two loaded CPUs: a test that spent 11 of its 14 to 15 seconds there ran 1.7 to 3.8 times its unit time. Time
// both databases share is mostly waiting on processes, tmux, sockets and timers, which load slows far less: the
// integration tests take 14 to 21 seconds on either database and keep 1.0, so a large selection of them still fits in
// eight chunks. A test with no Postgres duration plans all its time beyond two seconds at 3.0, and one measured only
// without a database plans at 1.0.
//
// 3.0 is not the worst case. The slower runner took 54 seconds a run of a test planned at 34 (14.21 seconds on SQLite,
// 4.58 on Postgres): twenty such runs overrun their estimate by 400 seconds, more than the 220 seconds between the
// 1,100-second chunk target and the 1,320-second budget. So each Go run also carries a reserve (see reserve), and the
// planner fills a chunk only while its estimate plus its runs' reserves stays within the budget.
func estimate(t test, v timings) float64 {
	longest := max(v.sqlite, v.postgres, v.other)
	if browser(t.Tags) {
		return longest * 2.5
	}
	return longest + 2*sqliteExcess(v)
}

// reserve is how far a run may overrun its estimate on the slower runner: its SQLite excess at worstSQLiteFactor
// instead of 3.0. 5.2 covers the 54 seconds a run X79 saw (14.21 + 4.2 × 9.63 = 54.7). Browser tests and Go tests with
// no SQLite excess reserve nothing.
func reserve(t test, v timings) float64 {
	if browser(t.Tags) {
		return 0
	}
	return (worstSQLiteFactor - 3) * sqliteExcess(v)
}

// worstSQLiteFactor is the slowdown of a Go test's SQLite excess on the slower runner under the gate's load (X79).
const worstSQLiteFactor = 5.2

// sqliteExcess is the part of a Go test's SQLite duration that is in-process database work (see estimate).
func sqliteExcess(v timings) float64 {
	return max(0, v.sqlite-max(v.postgres, goSteadySeconds))
}

// goSteadySeconds is how much of a Go test's SQLite duration always plans at its measured time (X79).
const goSteadySeconds = 2
