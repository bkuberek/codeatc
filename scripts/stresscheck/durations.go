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

func parseDurations(data []byte, selected []test) (map[test]int, error) {
	result := map[test]int{}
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
				result[t] = max(result[t], int(math.Ceil(estimate(t, e.Elapsed))))
			}
		}
	}
	return result, scanner.Err()
}
func loadDurations(selected []test) map[test]int {
	return combineDurations(mainDurations(selected), runDurations(selected))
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

func runDurations(selected []test) map[test]int {
	result := map[test]int{}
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
		values, err := parseDurations(data, selected)
		if err != nil {
			fmt.Fprintln(os.Stderr, "stress: duration source unavailable or invalid")
			continue
		}
		for t, v := range values {
			result[t] = max(result[t], v)
		}
	}
	fmt.Fprintf(os.Stderr, "stress: current run measured %d selected tests\n", len(result))
	return result
}

func mainDurations(selected []test) map[test]int {
	result := map[test]int{}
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
			values, err := parseDurations(stream, selected)
			if err != nil {
				fmt.Fprintln(os.Stderr, "stress: duration source unavailable or invalid")
				continue
			}
			for t, v := range values {
				result[t] = max(result[t], v)
			}
		}
	}
	fmt.Fprintf(os.Stderr, "stress: duration source main push run %d; measured %d selected tests\n", run.ID, len(result))
	return result
}

// estimate turns an unloaded CI duration into a planning estimate for a run under the stress gate's CPU load and race
// detector. Browser tests slow down most: on SQLite they took about twice their unloaded time (X54), so they plan at
// 2.5 times it. Short Go tests finished at 15 to 75% of 1.5 times their duration from CI jobs where packages already
// compete for the CPU, so their first two seconds plan at 1.0. Time beyond that plans at 3.0: a long Go test is
// usually CPU-bound, and the stress gate's two loaded CPUs slowed one that spent 14 seconds in SQLite migrations 1.7 to
// 3.8 times (X79).
func estimate(t test, elapsed float64) float64 {
	if browser(t.Tags) {
		return elapsed * 2.5
	}
	return elapsed + 2*max(0, elapsed-goSteadySeconds)
}

// goSteadySeconds is how much of a Go test's unloaded duration plans at its measured time (X79).
const goSteadySeconds = 2
