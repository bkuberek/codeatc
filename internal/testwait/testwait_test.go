package testwait_test

import (
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/testwait"
)

func TestUntilReturnsOnceTheConditionHolds(t *testing.T) {
	calls := 0
	if !testwait.Until(time.Minute, time.Microsecond, func() bool { calls++; return calls == 3 }) {
		t.Fatal("the condition held on the third call")
	}
	if calls != 3 {
		t.Fatalf("%d calls, want 3: Until stops at the first true", calls)
	}
}

func TestUntilChecksOnceMoreAfterTheGuard(t *testing.T) {
	calls := 0
	if testwait.Until(0, time.Microsecond, func() bool { calls++; return false }) {
		t.Fatal("a condition that never holds was reported met")
	}
	if calls != 1 {
		t.Fatalf("%d calls with a guard already passed, want 1", calls)
	}
	if !testwait.Until(0, time.Microsecond, func() bool { return true }) {
		t.Fatal("a condition met at the first check was reported unmet")
	}
}
