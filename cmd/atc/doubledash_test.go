package main

import (
	"flag"
	"io"
	"reflect"
	"strings"
	"testing"
)

// A lone "--" ends the flags for every command that takes free text: what follows is the body, whatever it looks like.
func TestDoubleDashBodyKeepsItsFlagLookingWords(t *testing.T) {
	f := startFakeLabd(t)
	status, _, stderr := atc("send", "--to", "owner", "--", "I", "will", "run", "--to", "project:demo", "next")
	if status != exitOK {
		t.Fatalf("status %d, stderr %q", status, stderr)
	}
	if got := f.bodies()[0]; got.To != "owner" || got.Body != "I will run --to project:demo next" {
		t.Errorf("sent to %q with body %q", got.To, got.Body)
	}
}

func TestDoubleDashBodyKeepsANegativeNumber(t *testing.T) {
	f := startFakeLabd(t)
	status, _, stderr := atc("send", "--to", "owner", "--", "the", "delta", "is", "-5")
	if status != exitOK {
		t.Fatalf("status %d, stderr %q", status, strings.SplitN(stderr, "\n", 2)[0])
	}
	if got := f.bodies()[0]; got.Body != "the delta is -5" {
		t.Errorf("body %q", got.Body)
	}
}

func TestDoubleDashEndsFlagsForProgress(t *testing.T) {
	p := startProgressLabd(t)
	status, _, stderr := atc("progress", "--item", "bd-1", "--", "fixed", "the", "--state", "flag")
	if status != exitOK {
		t.Fatalf("status %d, stderr %q", status, strings.SplitN(stderr, "\n", 2)[0])
	}
	if got := p.bodies[0]; got.Note != "fixed the --state flag" || got.State != "" {
		t.Errorf("atcd got %+v", got)
	}
}

// A flag whose value is "--" is not the terminator: the words after it are still parsed for flags.
func TestParseInterspersedDoubleDash(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		to   string
		json bool
		want []string
	}{
		{"terminator then flag-looking words", []string{"--to", "a", "--", "x", "--to", "b"}, "a", false, []string{"x", "--to", "b"}},
		{"words before the terminator", []string{"hi", "--json", "--", "--to", "b"}, "", true, []string{"hi", "--to", "b"}},
		{"terminator after a boolean flag", []string{"--json", "--", "x", "-5"}, "", true, []string{"x", "-5"}},
		{"-- as a flag value", []string{"--to", "--", "hello", "--json"}, "--", true, []string{"hello"}},
		{"-- as an =value", []string{"--to=--", "hello", "--json"}, "--", true, []string{"hello"}},
		{"-- after a flag value that spells a flag", []string{"--to", "--kind", "--", "x", "--to", "b"}, "--kind", false, []string{"x", "--to", "b"}},
		{"-- after a flag value that spells a flag with one dash", []string{"--to", "-reply", "--", "x", "--to", "b"}, "-reply", false, []string{"x", "--to", "b"}},
		{"-- after a flag value that spells the same flag", []string{"--to", "--to", "--", "x", "--to", "b"}, "--to", false, []string{"x", "--to", "b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := flag.NewFlagSet("t", flag.ContinueOnError)
			flags.SetOutput(io.Discard)
			to := flags.String("to", "", "")
			flags.String("kind", "", "")
			flags.String("reply", "", "")
			j := flags.Bool("json", false, "")
			got, err := parseInterspersed(flags, tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if *to != tc.to || *j != tc.json || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("to %q json %v words %q", *to, *j, got)
			}
		})
	}
}
