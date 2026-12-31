package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunArtifactSuppliesUnmeasuredTest(t *testing.T) {
	t.Setenv("GH_REPO", "")
	selected := []test{{"./internal/alpha", "browser", "TestAlpha"}}
	path := filepath.Join(t.TempDir(), "go-test.json")
	if err := os.WriteFile(path, []byte(`{"Action":"pass","Package":"github.com/bkuberek/codeatc/internal/alpha","Test":"TestAlpha","Elapsed":12}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STRESS_DURATION_FILES", path+"\n"+path+"-missing")
	got, _ := loadDurations(selected)
	if got[selected[0]] != 30 {
		t.Fatalf("current-run fallback = %v", got)
	}
	m, err := measuredMatrix("./internal/alpha\tbrowser\t^(TestAlpha)$", got, nil)
	if err != nil || len(m.Include) != 2 {
		t.Fatalf("current-run plan = %+v, %v", m, err)
	}
}

func TestPlanLeavesRuntimeMargin(t *testing.T) {
	item := test{"./alpha", "browser", "TestAlpha"}
	m, err := measuredMatrix("./alpha\tbrowser\t^(TestAlpha)$", map[test]int{item: 110}, nil)
	if err != nil || len(m.Include) != 4 {
		t.Fatalf("1220 seconds must split at target %d: %+v, %v", planTarget, m, err)
	}
}

func TestMeasuredDurations(t *testing.T) {
	selected := []test{{"./internal/alpha", "browser", "TestAlpha"}}
	data := []byte(`{"Action":"pass","Package":"github.com/bkuberek/codeatc/internal/alpha","Test":"TestAlpha","Elapsed":2.1}`)
	got, err := measure(data, "", selected)
	if err != nil || got[selected[0]] != 6 {
		t.Fatalf("durations %v: %v", got, err)
	}
	for _, input := range []string{`{`, strings.Repeat("x", 1<<20)} {
		if _, err := measure([]byte(input), "", selected); err == nil {
			t.Fatal("accepted invalid stream")
		}
	}
	for _, input := range []string{
		`{"Action":"skip","Package":"github.com/bkuberek/codeatc/internal/alpha","Test":"TestAlpha","Elapsed":2}`,
		`{"Action":"pass","Package":"github.com/bkuberek/codeatc/internal/alpha","Test":"TestUnknown","Elapsed":2}`,
		`{"Action":"pass","Package":"github.com/bkuberek/codeatc/internal/alpha","Test":"TestAlpha","Elapsed":-2}`,
		`{"Action":"pass","Package":"github.com/bkuberek/codeatc/internal/alpha","Test":"TestAlpha","Elapsed":999999}`,
	} {
		got, err := measure([]byte(input), "", selected)
		if err != nil || len(got) != 0 {
			t.Fatalf("accepted %s: %v %v", input, got, err)
		}
	}
}
func TestMeasuredBrowserPlan(t *testing.T) {
	var names []string
	durations := map[test]int{}
	for _, name := range []string{"TestAlpha", "TestBeta", "TestGamma", "TestDelta", "TestEpsilon", "TestZeta", "TestEta", "TestTheta", "TestIota", "TestKappa"} {
		names = append(names, name)
		durations[test{"./internal/alpha", "browser", name}] = 5
	}
	durations[test{"./internal/alpha", "browser", "TestAlpha"}] = 285
	plan := "./internal/alpha\tbrowser\t^(" + strings.Join(names, "|") + ")$"
	if _, err := planMatrix(plan); err == nil {
		t.Fatal("defaults should exceed budget")
	}
	got, err := measuredMatrix(plan, durations, nil)
	if err != nil || len(got.Include) > 8 {
		t.Fatalf("measured plan: %v %v", got, err)
	}
}

func TestArtifactDurationNames(t *testing.T) {
	for _, name := range []string{"go-test-json-browser-sqlite-shard-1-attempt-2", "go-test-json-unit-none-attempt-2", "go-test-json-system-postgres-attempt-2"} {
		match := artifactName.FindStringSubmatch(name)
		if len(match) != 6 || match[5] != "2" {
			t.Fatalf("invalid capture: %v", match)
		}
	}
}

func TestMainDurationRunValidation(t *testing.T) {
	t.Setenv("GH_REPO", "example/repo")
	original := durationAPI
	t.Cleanup(func() { durationAPI = original })
	for _, response := range []string{`{`, `{"workflow_runs":[]}`, `{"workflow_runs":[{"id":1,"run_attempt":1,"event":"pull_request","head_branch":"main","conclusion":"success"}]}`} {
		durationAPI = func(context.Context, string) ([]byte, error) { return []byte(response), nil }
		if got := mainDurations([]test{{".", "", "TestAlpha"}}); len(got) != 0 {
			t.Fatalf("accepted invalid run: %v", got)
		}
	}
}

func TestMainDurationArtifacts(t *testing.T) {
	t.Setenv("GH_REPO", "example/repo")
	original := durationAPI
	t.Cleanup(func() { durationAPI = original })
	for _, tc := range []struct {
		name    string
		attempt int
		expired bool
		size    int64
		member  string
		want    int
	}{
		{"valid", 2, false, 100, "go-test.json", 2},
		{"wrong attempt", 1, false, 100, "go-test.json", 0},
		{"expired", 2, true, 100, "go-test.json", 0},
		{"oversized", 2, false, durationLimit + 1, "go-test.json", 0},
		{"negative size", 2, false, -1, "go-test.json", 0},
		{"nested", 2, false, 100, "nested/go-test.json", 0},
		{"traversal", 2, false, 100, "../go-test.json", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buffer bytes.Buffer
			writer := zip.NewWriter(&buffer)
			for _, member := range []string{tc.member, "decoy.json"} {
				f, err := writer.Create(member)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = io.WriteString(f, `{"Action":"pass","Package":"github.com/bkuberek/codeatc","Test":"TestAlpha","Elapsed":2}`); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			calls := 0
			durationAPI = func(_ context.Context, path string) ([]byte, error) {
				calls++
				switch calls {
				case 1:
					return []byte(`{"workflow_runs":[{"id":7,"run_attempt":2,"event":"push","head_branch":"main","conclusion":"success"}]}`), nil
				case 2:
					return []byte(fmt.Sprintf(`{"artifacts":[{"id":8,"name":"go-test-json-unit-none-attempt-%d","expired":%t,"size_in_bytes":%d}]}`, tc.attempt, tc.expired, tc.size)), nil
				case 3:
					return buffer.Bytes(), nil
				default:
					t.Fatalf("unexpected API request %s", path)
					return nil, nil
				}
			}
			item := test{".", "", "TestAlpha"}
			if got, _ := estimates(mainDurations([]test{item})); got[item] != tc.want {
				t.Fatalf("got %d want %d", got[item], tc.want)
			}
		})
	}
}

func TestDurationPackageIdentity(t *testing.T) {
	item := test{"./internal/alpha", "", "TestAlpha"}
	values, err := measure([]byte(`{"Action":"pass","Package":"example/repo/internal/alpha","Test":"TestAlpha","Elapsed":2}`), "", []test{item})
	if err != nil || len(values) != 0 {
		t.Fatalf("accepted other module: %v %v", values, err)
	}
}

// measure parses one report from a job against backend and returns its planned seconds a run.
func measure(data []byte, backend string, selected []test) (map[test]int, error) {
	values, err := parseDurations(data, backend, selected)
	planned, _ := estimates(values)
	return planned, err
}

// report is a go test -json pass line for a test in internal/alpha.
func report(name string, elapsed float64) string {
	return fmt.Sprintf(`{"Action":"pass","Package":"github.com/bkuberek/codeatc/internal/alpha","Test":%q,"Elapsed":%g}`+"\n", name, elapsed)
}

// Browser runs plan at 2.5 times their unloaded duration (X54). A Go test from a report whose job is unknown counts as
// measured on SQLite alone, so its first two seconds plan at 1.0 and the rest at 3.0 (X79).
func TestLoadFactorsByKind(t *testing.T) {
	selected := []test{{"./internal/alpha", "browser", "TestAlpha"}, {"./internal/alpha", "-", "TestBeta"}, {"./internal/alpha", "-", "TestGamma"}}
	got, err := measure([]byte(report("TestAlpha", 10)+report("TestBeta", 10)+report("TestGamma", 1.5)), "", selected)
	if err != nil || got[selected[0]] != 25 || got[selected[1]] != 26 || got[selected[2]] != 2 {
		t.Fatalf("durations %v: %v", got, err)
	}
}

// The artifact a report came from names its database, and runs read it from the report's directory.
func TestReportBackend(t *testing.T) {
	for name, want := range map[string]string{
		"go-test-json-unit-sqlite-attempt-1":              "sqlite",
		"go-test-json-system-postgres-attempt-2":          "postgres",
		"go-test-json-unit-none-attempt-1":                "other",
		"go-test-json-browser-postgres-shard-2-attempt-1": "postgres",
		"go-test-json-quarantine-sqlite-attempt-1":        "sqlite",
		"durations": "sqlite",
	} {
		if got := reportBackend(name); got != want {
			t.Errorf("reportBackend(%q) = %q, want %q", name, got, want)
		}
	}
}

// X79 review: only a Go test's SQLite time beyond its Postgres time plans at 3.0. The store test that overran took 14.21
// seconds on SQLite and 4.58 on Postgres; an integration test that waits on tmux and processes takes about as long on
// both and keeps 1.0, as do tests measured only without a database or only on Postgres. Only SQLite excess reserves.
func TestOnlySQLiteExcessPlansAtThreeTimes(t *testing.T) {
	backfill := test{"./internal/alpha", "-", "TestBackfill"}
	waits := test{"./internal/alpha", "-", "TestWaits"}
	noDatabase := test{"./internal/alpha", "-", "TestNoDatabase"}
	postgresOnly := test{"./internal/alpha", "-", "TestPostgresOnly"}
	selected := []test{backfill, waits, noDatabase, postgresOnly}
	directory := t.TempDir()
	var paths []string
	for artifact, data := range map[string]string{
		"go-test-json-unit-sqlite-attempt-1":   report("TestBackfill", 14.21) + report("TestWaits", 21.34),
		"go-test-json-unit-postgres-attempt-1": report("TestBackfill", 4.58) + report("TestWaits", 20.55) + report("TestPostgresOnly", 26.62),
		"go-test-json-unit-none-attempt-1":     report("TestNoDatabase", 13.47),
	} {
		path := filepath.Join(directory, artifact, "go-test.json")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	t.Setenv("GH_REPO", "")
	t.Setenv("STRESS_DURATION_FILES", strings.Join(paths, "\n"))
	planned, reserves := loadDurations(selected)
	want := map[test]int{backfill: 34, waits: 23, noDatabase: 14, postgresOnly: 27}
	wantReserves := map[test]int{backfill: 22, waits: 2}
	for _, item := range selected {
		if planned[item] != want[item] || reserves[item] != wantReserves[item] {
			t.Errorf("%s: planned %d reserve %d, want %d and %d", item.Name, planned[item], reserves[item], want[item], wantReserves[item])
		}
	}
}

// X79: the store test planned 14 runs at 15 seconds into one chunk and took 54 seconds a run there under load. At 34
// seconds a run and a 22-second reserve, its twenty runs and a build plan at 800 seconds, 1,240 with reserves, and 54
// seconds a run (1,200 seconds) finishes within the 1,320-second budget.
func TestLongGoTestPlansForItsLoadedDuration(t *testing.T) {
	item := test{"./internal/alpha", "-", "TestAlpha"}
	m, err := measuredMatrix("./internal/alpha\t-\t^(TestAlpha)$", map[test]int{item: 34}, map[test]int{item: 22})
	if err != nil || len(m.Include) != 2 {
		t.Fatalf("plan = %+v, %v", m, err)
	}
	if want := "./internal/alpha\t-\t^(TestAlpha)$\t20"; m.Include[0].Plan != want {
		t.Fatalf("chunk plan = %q, want %q", m.Include[0].Plan, want)
	}
}

// X79 review: a chunk holding SQLite-heavy runs fills only while its estimate plus their reserves stays within the
// budget. Twenty runs of the store test and twenty 5-second runs from another package plan at 1,020 seconds, within the
// target, but 1,460 with reserves: they split, so 54 seconds a run cannot push the other package past the deadline.
func TestReservesLowerTheTargetOfASQLiteHeavyChunk(t *testing.T) {
	heavy := test{"./internal/alpha", "-", "TestAlpha"}
	light := test{"./internal/beta", "-", "TestBeta"}
	plan := "./internal/alpha\t-\t^(TestAlpha)$\n./internal/beta\t-\t^(TestBeta)$"
	planned := map[test]int{heavy: 34, light: 5}
	if m, err := measuredMatrix(plan, planned, nil); err != nil || len(m.Include) != 2 {
		t.Fatalf("without reserves the runs share one chunk: %+v, %v", m, err)
	}
	m, err := measuredMatrix(plan, planned, map[test]int{heavy: 22})
	if err != nil || len(m.Include) != 4 {
		t.Fatalf("with reserves the runs split: %+v, %v", m, err)
	}
}

// A test this run measured slower than main plans at this run's duration, and one main measured slower keeps main's
// (X69: a change that slowed radar tests planned with main's older, faster numbers and overran its chunk).
func TestPlanUsesTheSlowerOfMainAndThisRun(t *testing.T) {
	slowed := test{"./internal/alpha", "browser", "TestSlowed"}
	steady := test{"./internal/alpha", "browser", "TestSteady"}
	onlyRun := test{"./internal/alpha", "browser", "TestNew"}
	got := combineDurations(map[test]int{slowed: 60, steady: 90}, map[test]int{slowed: 150, steady: 40, onlyRun: 30})
	if got[slowed] != 150 || got[steady] != 90 || got[onlyRun] != 30 {
		t.Fatalf("combined = %v", got)
	}
}
