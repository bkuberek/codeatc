package proc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLaneEnvironmentFixtures(t *testing.T) {
	want := LaneEnvironment{LaneID: "01JF4000000000000000000001", Project: "example", Role: "reviewer"}
	for _, name := range []string{"linux", "darwin"} {
		t.Run(name, func(t *testing.T) {
			extension := ".txt"
			if name == "darwin" {
				extension = ".json"
			}
			data, err := os.ReadFile(filepath.Join("testdata", "lane-"+name+extension))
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
				var fixture struct {
					Args        []string `json:"args"`
					Environment []string `json:"environment"`
				}
				if err := json.Unmarshal(data, &fixture); err != nil {
					t.Fatal(err)
				}
				environment, err := processArgsEnvironment(processArgsFixture(fixture.Args, fixture.Environment))
				if err != nil {
					t.Fatal(err)
				}
				got = ParseLaneEnvironment(string(environment))
			}
			if got != want {
				t.Fatalf("allowlisted environment differs")
			}
		})
	}
}

func TestLaneEnvironmentDoesNotReadArgumentsOrSimilarNames(t *testing.T) {
	if got := ParseLaneEnvironment("ATC_LANE_ID=alpha\x00ATC_GENERATION=2\x00OTHER_ATC_GENERATION=3\x00"); got.LaneID != "alpha" || got.Generation != "2" {
		t.Fatal("launch generation was not retained exactly")
	}
	if got := ParseLaneEnvironment("CODEX_HOME=/tmp/alpha\x00OTHER_CODEX_HOME=/tmp/beta\x00"); got.CodexHome != "/tmp/alpha" || !got.CodexHomeSet {
		t.Fatalf("CODEX_HOME was not retained exactly: %+v", got)
	}
	if got := ParseLaneEnvironment("CODEX_HOME=\x00"); got.CodexHome != "" || !got.CodexHomeSet {
		t.Fatal("an empty CODEX_HOME did not read as set")
	}
	if got := ParseLaneEnvironment("OTHER_ATC_LANE_ID=ignored\x00ATC_LANE_ID_SUFFIX=ignored\x00PROMPT=ATC_PROJECT=ignored\x00OTHER_CODEX_HOME=ignored\x00"); got != (LaneEnvironment{}) {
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

func TestProcfsOwnerReadsProcessDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "42"), 0o700); err != nil {
		t.Fatal(err)
	}
	uid, err := (Procfs{Root: root}).Owner(t.Context(), 42)
	if err != nil || uid != os.Getuid() {
		t.Fatalf("owner = %d, %v", uid, err)
	}
	if _, err := (Procfs{Root: root}).Owner(t.Context(), 43); !errors.Is(err, ErrGone) {
		t.Fatalf("gone process: %v", err)
	}
}
