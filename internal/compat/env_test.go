package compat_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/compat"
)

func TestOldAndNewNames(t *testing.T) {
	for name, old := range map[string]string{
		"ATC_TOWER_DATABASE_URL": "LAB_CONSOLE_DATABASE_URL", "ATCD_STATE_DIR": "LABD_STATE_DIR", "ATC_HANDLE": "LAB_HANDLE",
		"ATC_TEST_DATABASE_URL": "LAB_TEST_DATABASE_URL", "PATH": "", "ATC_": "", "ATCD": "",
	} {
		if got := compat.OldName(name); got != old {
			t.Errorf("OldName(%s) = %q, want %q", name, got, old)
		}
		if old != "" && compat.NewName(old) != name {
			t.Errorf("NewName(%s) = %q, want %q", old, compat.NewName(old), name)
		}
	}
	if got := compat.Names("ATCD_JOIN"); len(got) != 2 || got[1] != "LABD_JOIN" {
		t.Errorf("Names = %q", got)
	}
	if got := compat.Names("HOME"); len(got) != 1 {
		t.Errorf("Names(HOME) = %q", got)
	}
	if got := compat.OldMarker("Written by atcd setup"); got != "Written by labd setup" {
		t.Errorf("OldMarker = %q", got)
	}
	if got := compat.OldMarker("Written by atc-tower setup"); got != "Written by lab-console setup" {
		t.Errorf("OldMarker = %q", got)
	}
}

// An old variable is read with one warning that names the new one, and the new one wins over it.
func TestAnOldVariableIsReadWithAWarningAndTheNewOneWins(t *testing.T) {
	vars := map[string]string{"LABD_STATE_DIR": "/old", "LAB_CONSOLE_LISTEN": "127.0.0.1:1", "ATC_TOWER_LISTEN": "127.0.0.1:2"}
	var out strings.Builder
	getenv := compat.Wrap(func(name string) string { return vars[name] }, &out, "atcd")
	for range 3 {
		if got := getenv("ATCD_STATE_DIR"); got != "/old" {
			t.Fatalf("ATCD_STATE_DIR = %q", got)
		}
	}
	if out.String() != "atcd: LABD_STATE_DIR is deprecated: set ATCD_STATE_DIR\n" {
		t.Errorf("warnings %q", out.String())
	}
	out.Reset()
	if got := getenv("ATC_TOWER_LISTEN"); got != "127.0.0.1:2" || out.Len() != 0 {
		t.Errorf("ATC_TOWER_LISTEN = %q, warned %q", got, out.String())
	}
	if got := getenv("ATCD_LOG_LEVEL"); got != "" || out.Len() != 0 {
		t.Errorf("an unset variable = %q, warned %q", got, out.String())
	}
}
