package main

import "testing"

var proofRuns int

func TestOneRoundInTenFails(t *testing.T) {
	proofRuns++
	if proofRuns%10 == 0 {
		t.Fatal("intentional throwaway stress proof")
	}
}
