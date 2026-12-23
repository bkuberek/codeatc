package daemon

import "testing"

func TestParseLsofHolder(t *testing.T) {
	for _, tt := range []struct{ name, out, want string }{
		{"a listener", "p4242\ncropeshiftd\n", "ropeshiftd (pid 4242)"},
		{"a pid with no command", "p4242\n", "pid 4242"},
		{"two listeners names the first", "p1\ncone\np2\nctwo\n", "one (pid 1)"},
		{"nothing", "", ""},
	} {
		if got := parseLsofHolder(tt.out); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
