// Package fakeagent installs the fake provider CLI of the tests (internal/daemon/terminal/testdata/fakecli) under a
// provider's name, so that a test's atcd finds it as claude or codex, while the running process is never named
// either. Session discovery takes a process named claude for a Claude Code session (session-discovery.md, "Process
// identification"), so a fake that ran under that name would show up as an observed session in a real atcd on the
// machine that runs the tests.
package fakeagent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// EnvDir is the variable the script sets to dir, where the fake looks for its own switches (a signed-out file) as if
// it were installed there.
const EnvDir = "FAKEAGENT_DIR"

// Install writes dir/name, a script that runs fake with name as its argv[0], and returns its path. The script execs
// fake at once, so the process keeps its ID and takes fake's file name: the kernel names a process after the file it
// runs, not its argv[0]. fake's own file name must not be a provider's, nor node.
func Install(fake, dir, name string) (string, error) {
	switch base := filepath.Base(fake); base {
	case "claude", "codex", "node":
		return "", fmt.Errorf("the fake CLI is named %s, which session discovery takes for an agent", base)
	}
	if !filepath.IsAbs(fake) {
		return "", fmt.Errorf("the fake CLI's path %q is not absolute", fake)
	}
	path := filepath.Join(dir, name)
	script := "#!/bin/bash\nexport ATC_FAKE_AGENT=1\nexport " + EnvDir + "=" + quote(dir) + "\nexec -a " + quote(name) + " " + quote(fake) + " \"$@\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		return "", err
	}
	return path, nil
}

// quote is s in single quotes for the shell.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
