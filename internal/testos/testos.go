// Package testos declares that a test needs one operating system. The stress gate (scripts/stresscheck) recognizes the
// skip message Only writes, so a test that cannot run on the runner's OS is reported as "not stressed: needs <os>"
// instead of failing the gate; any other skip on every backend still fails it (docs/specs/deployment.md, "Pull-request
// stress gate").
package testos

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Marker starts the skip message Only writes. scripts/stresscheck matches it; keep the two in step.
const Marker = "os-only: needs "

// Skips reports the message Only skips with for a test that needs goos, and whether the running OS is not one of them.
func Skips(goos ...string) (string, bool) {
	return Marker + strings.Join(goos, ","), !slices.Contains(goos, runtime.GOOS)
}

// Only skips the test unless the OS is one of goos (runtime.GOOS values, for example "darwin").
func Only(t testing.TB, goos ...string) {
	t.Helper()
	if msg, skip := Skips(goos...); skip {
		t.Skip(msg)
	}
}
