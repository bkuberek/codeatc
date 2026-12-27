package main

import (
	"strings"
	"testing"
)

func TestMeasuredDurations(t *testing.T) {
	selected := []test{{"./internal/alpha", "browser", "TestAlpha"}}
	data := []byte(`{"Action":"pass","Package":"example/repo/internal/alpha","Test":"TestAlpha","Elapsed":2.1}`)
	got, err := parseDurations(data, selected)
	if err != nil || got[selected[0]] != 4 {
		t.Fatalf("durations %v: %v", got, err)
	}
	for _, input := range []string{`{`, strings.Repeat("x", 1<<20)} {
		if _, err := parseDurations([]byte(input), selected); err == nil {
			t.Fatal("accepted invalid stream")
		}
	}
	for _, input := range []string{
		`{"Action":"skip","Package":"example/repo/internal/alpha","Test":"TestAlpha","Elapsed":2}`,
		`{"Action":"pass","Package":"example/repo/internal/alpha","Test":"TestUnknown","Elapsed":2}`,
		`{"Action":"pass","Package":"example/repo/internal/alpha","Test":"TestAlpha","Elapsed":-2}`,
		`{"Action":"pass","Package":"example/repo/internal/alpha","Test":"TestAlpha","Elapsed":999999}`,
	} {
		got, err := parseDurations([]byte(input), selected)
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
	got, err := measuredMatrix(plan, durations)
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
