package testos_test

import (
	"runtime"
	"testing"

	"github.com/bkuberek/codeatc/internal/testos"
)

func TestSkipsOnlyOnOtherSystems(t *testing.T) {
	msg, skip := testos.Skips(runtime.GOOS)
	if skip {
		t.Fatalf("the running OS %s should not skip: %s", runtime.GOOS, msg)
	}
	msg, skip = testos.Skips("plan9", "nowhere")
	if !skip || msg != "os-only: needs plan9,nowhere" {
		t.Fatalf("got %q, skip=%v", msg, skip)
	}
}

func TestOnlyRunsOnTheNamedSystem(t *testing.T) {
	testos.Only(t, runtime.GOOS)
}
