package proc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLaneEnvironmentFixtures(t *testing.T) {
	want := LaneEnvironment{LaneID: "01JF4000000000000000000001", Project: "example", Role: "reviewer"}
	for _, name := range []string{"linux", "darwin"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", "lane-"+name+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			var got LaneEnvironment
			if name == "linux" {
				data = bytes.ReplaceAll(data, []byte("\n"), []byte{0})
				root := t.TempDir()
				if err := os.Mkdir(filepath.Join(root, "42"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "42", "environ"), data, 0o600); err != nil {
					t.Fatal(err)
				}
				got, err = (Procfs{Root: root}).LaneEnvironment(t.Context(), 42)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				got = ParsePSLaneEnvironment(string(data), "/opt/bin/claude --print ATC_LANE_ID=argument")
			}
			if got != want {
				t.Fatalf("allowlisted environment differs")
			}
		})
	}
}

func TestLaneEnvironmentDoesNotReadArgumentsOrSimilarNames(t *testing.T) {
	for _, input := range []string{
		"/opt/bin/claude ATC_LANE_ID=argument",
		"/opt/bin/codex ATC_LANE_ID=argument HOME=/home/user",
	} {
		if got := ParsePSLaneEnvironment(input, "/opt/bin/claude ATC_LANE_ID=argument"); got != (LaneEnvironment{}) {
			t.Fatal("arguments became environment")
		}
	}
	if got := ParseLaneEnvironment("OTHER_ATC_LANE_ID=ignored\x00ATC_LANE_ID_SUFFIX=ignored\x00PROMPT=ATC_PROJECT=ignored\x00"); got != (LaneEnvironment{}) {
		t.Fatal("a non-allowlisted entry was retained")
	}
	if _, err := (Procfs{Root: t.TempDir()}).LaneEnvironment(t.Context(), 42); !errors.Is(err, ErrGone) {
		t.Fatalf("unreadable process: %v", err)
	}
}

func TestProductionWrapperPreservesLaneEnvironment(t *testing.T) {
	s := testFiltered{Source: laneSource{Static: &Static{}}}
	got, err := s.LaneEnvironment(t.Context(), 42)
	if err != nil || got.Project != "example" {
		t.Fatalf("wrapper lost lane metadata")
	}
}

type laneSource struct{ *Static }

func (laneSource) LaneEnvironment(_ context.Context, _ int) (LaneEnvironment, error) {
	return LaneEnvironment{Project: "example"}, nil
}
