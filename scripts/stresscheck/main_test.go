package main

import (
	"fmt"
	"slices"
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
func TestBalancedChunksPreserveBothBackendSelections(t *testing.T) {
	for _, count := range []int{0, 1, 10, 20} {
		plan := ""
		if count > 0 {
			plan = browserPlan(count)
		}
		m, err := planMatrix(plan)
		if err != nil {
			t.Fatal(err)
		}
		if count == 10 && len(m.Include) != 4 {
			t.Fatalf("ten browser tests need two chunks per backend: %+v", m)
		}
		for _, backend := range []string{"sqlite", "postgres"} {
			var got []test
			for _, job := range m.Include {
				if job.Backend == backend {
					items, err := parsePlan(job.Plan)
					if err != nil {
						t.Fatal(err)
					}
					got = append(got, items...)
				}
			}
			want, _ := parsePlan(plan)
			if len(got) != len(want) {
				t.Fatalf("%s: got %d tests, want %d", backend, len(got), len(want))
			}
			for _, item := range want {
				if !slices.Contains(got, item) {
					t.Fatalf("missing %+v", item)
				}
			}
		}
	}
}
func TestOversizedSelectionFailsWithCompleteList(t *testing.T) {
	plan := browserPlan(30)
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
