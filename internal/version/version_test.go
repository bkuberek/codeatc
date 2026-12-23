package version

import "testing"

func TestString(t *testing.T) {
	got := String("atcd")
	want := "atcd " + Version + " (commit " + Commit + ", built " + Date + ")"
	if got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}
