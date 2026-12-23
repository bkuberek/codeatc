package setup

import (
	"bytes"
	"flag"
	"strings"
	"testing"
)

// -h prints the usage and the flags on stdout and exits 0; a wrong flag prints the error, the usage and the flags on
// stderr and exits 2; a good command line goes on.
func TestParseFlagsAnswersHelpAndErrorsAsTheFlagPackageDoes(t *testing.T) {
	tests := []struct {
		args       []string
		code       int
		done       bool
		out, errOf string
	}{
		{[]string{"-h"}, ExitOK, true, "--purge", ""},
		{[]string{"--help"}, ExitOK, true, "also remove", ""},
		{[]string{"--bogus"}, ExitUsage, true, "", "flag provided but not defined: -bogus"},
		{[]string{"--purge=maybe"}, ExitUsage, true, "", "invalid boolean value"},
		{[]string{"--purge"}, ExitOK, false, "", ""},
	}
	for _, tt := range tests {
		fs := flag.NewFlagSet("x teardown", flag.ContinueOnError)
		fs.Bool("purge", false, "also remove the files")
		var stdout, stderr bytes.Buffer
		code, done := ParseFlags(fs, "x teardown [--purge]", tt.args, &stdout, &stderr)
		if code != tt.code || done != tt.done {
			t.Errorf("%q: code %d done %v", tt.args, code, done)
		}
		if !strings.Contains(stdout.String(), tt.out) || !strings.Contains(stderr.String(), tt.errOf) {
			t.Errorf("%q: stdout %q, stderr %q", tt.args, stdout.String(), stderr.String())
		}
		if tt.code == ExitUsage && !strings.Contains(stderr.String(), "usage: x teardown [--purge]") {
			t.Errorf("%q: the error carries no usage: %q", tt.args, stderr.String())
		}
		if tt.out != "" && (!strings.HasPrefix(stdout.String(), "usage: x teardown") || stderr.Len() > 0) {
			t.Errorf("%q: help went %q / %q", tt.args, stdout.String(), stderr.String())
		}
	}
}
