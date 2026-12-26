package daemon

import (
	"context"
	"testing"
	"time"
)

func TestHostCPUTicksMoveForward(t *testing.T) {
	first, err := hostCPUTicks()
	if err != nil {
		t.Fatalf("host_statistics: %v", err)
	}
	firstBusy, firstTotal := first.times()
	if firstTotal == firstBusy {
		t.Fatalf("ticks = %v: the cores were never idle since boot", first)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		time.Sleep(50 * time.Millisecond)
		next, err := hostCPUTicks()
		if err != nil {
			t.Fatalf("host_statistics: %v", err)
		}
		busy, total := next.times()
		// Modulo 2^32 like the counters: a few seconds of ticks, never a counter that went backwards.
		busyMoved, totalMoved := busy-firstBusy, total-firstTotal
		if busyMoved > totalMoved || totalMoved > 1<<24 {
			t.Fatalf("ticks went from %v to %v", first, next)
		}
		if totalMoved > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the ticks did not move in 5 seconds: %v", next)
		}
	}
}

func TestReadCPUGivesAShareFromTheSecondCall(t *testing.T) {
	var st cpuState
	first, err := readCPU(context.Background(), &st)
	if err != nil || first != nil {
		t.Fatalf("first call = %v, %v; want no share and no error", first, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		time.Sleep(50 * time.Millisecond)
		share, err := readCPU(context.Background(), &st)
		if err != nil {
			t.Fatalf("readCPU: %v", err)
		}
		if share != nil {
			if *share < 0 || *share > 100 {
				t.Fatalf("share = %v, want 0 to 100", *share)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no share in 5 seconds")
		}
	}
}

func TestReadCPUIsCheap(t *testing.T) {
	var st cpuState
	start := time.Now()
	for range 10 {
		if _, err := readCPU(context.Background(), &st); err != nil {
			t.Fatalf("readCPU: %v", err)
		}
	}
	// Ten calls take well under a millisecond, and a process like top takes seconds; the bound leaves room for a
	// loaded machine and the race detector.
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("10 calls took %v", elapsed)
	}
}
