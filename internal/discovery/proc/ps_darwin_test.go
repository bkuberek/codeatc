package proc_test

import (
	"context"
	"os"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

func TestParseLsofNamesAndHolders(t *testing.T) {
	out := "p53872\nn/Users/user/.codex/thread-writer-locks/a.lock\nn/Users/user/.codex/thread-writer-locks/b.lock\nn/dev/null\np7970\nn/Users/user/.codex/thread-writer-locks/c.lock\n"
	src := proc.NewPS(func(_ context.Context, _ []string, name string, _ ...string) ([]byte, error) {
		if name != "lsof" {
			t.Errorf("ran %s", name)
		}
		return []byte(out), nil
	})
	got, err := src.OpenFiles(context.Background(), []int{53872, 7970}, "/Users/user/.codex/thread-writer-locks")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]int{
		"/Users/user/.codex/thread-writer-locks/a.lock": {53872},
		"/Users/user/.codex/thread-writer-locks/b.lock": {53872},
		"/Users/user/.codex/thread-writer-locks/c.lock": {7970},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("holders = %v", got)
	}
}

func TestSystemReadsThisProcess(t *testing.T) {
	src := proc.System()
	ctx := context.Background()
	table, err := src.Table(ctx)
	if err != nil {
		t.Fatal(err)
	}
	self, ok := table.Get(os.Getpid())
	if !ok {
		t.Fatalf("the process table does not hold this process (%d of %d rows)", os.Getpid(), table.Len())
	}
	if time.Since(self.Start) < 0 || time.Since(self.Start) > time.Hour {
		t.Errorf("this process started at %v, which is not within the last hour of a test run", self.Start)
	}
	if !proc.SameStart(self.StartKey, self) {
		t.Errorf("a process's own start key %q does not match it", self.StartKey)
	}
	cwd, err := src.Cwd(ctx, os.Getpid())
	want, _ := os.Getwd()
	if err != nil || cwd == "" || want == "" {
		t.Errorf("cwd = %q, %v", cwd, err)
	}
	cpu, err := src.CPU(ctx, []int{os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cpu[os.Getpid()]; !ok {
		t.Errorf("cpu = %v", cpu)
	}
	if _, err := src.Flags(ctx, os.Getpid()); err != nil {
		t.Errorf("flags: %v", err)
	}
}

func TestPSLaneEnvironmentChecksUserAndDropsArguments(t *testing.T) {
	for _, own := range []bool{true, false} {
		reads := 0
		src := proc.NewPS(func(_ context.Context, _ []string, name string, args ...string) ([]byte, error) {
			if name != "ps" {
				t.Fatal("unexpected command")
			}
			if args[1] == "uid=" {
				uid := os.Getuid()
				if !own {
					uid++
				}
				return []byte(strconv.Itoa(uid)), nil
			}
			reads++
			if args[1] == "args=" {
				return []byte("/opt/bin/claude ATC_LANE_ID=argument"), nil
			}
			return []byte("/opt/bin/claude ATC_LANE_ID=argument ATC_LANE_ID=01JF4000000000000000000001 ATC_PROJECT=example ATC_ROLE=reviewer IGNORED=placeholder"), nil
		})
		got, err := src.(proc.LaneEnvironmentSource).LaneEnvironment(t.Context(), 42)
		if own {
			if err != nil || got.Project != "example" || got.LaneID != "01JF4000000000000000000001" {
				t.Fatal("same-user environment unavailable")
			}
		} else if err == nil || reads != 0 {
			t.Fatal("environment read for another user")
		}
	}
}
