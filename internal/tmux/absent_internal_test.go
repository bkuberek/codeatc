package tmux

import "testing"

// A failed connect means no server only when the socket file is not there; any other reason is a read that did not
// finish, and no session may end on it (session-discovery.md, "tmux sockets").
func TestOnlyAMissingSocketReadsAsAbsent(t *testing.T) {
	for text, want := range map[string]bool{
		"no server running on /tmp/tmux-1000/codeatc":                                   true,
		"error connecting to /tmp/tmux-1000/codeatc (No such file or directory)":        true,
		"can't find session: =atc-example-worker-1":                                     true,
		"server exited unexpectedly":                                                    true,
		"no current target":                                                             true,
		"error connecting to /tmp/tmux-1000/codeatc (Resource temporarily unavailable)": false,
		"error connecting to /tmp/tmux-1000/codeatc (Interrupted system call)":          false,
		"error connecting to /tmp/tmux-1000/codeatc (Permission denied)":                false,
		"lost server": false,
	} {
		if got := isAbsent(text); got != want {
			t.Errorf("isAbsent(%q) = %v, want %v", text, got, want)
		}
	}
}
