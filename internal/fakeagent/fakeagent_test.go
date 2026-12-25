package fakeagent

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The wrapper runs the fake with the provider's name as argv[0], and the process is named after the fake's file:
// a copy of bash stands in for the fake.
func TestTheFakeRunsUnderTheProvidersArgvButNotItsName(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	shell, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "atc-fake-agent")
	raw, err := os.ReadFile(shell)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fake, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	path, err := Install(fake, dir, "claude")
	if err != nil || path != filepath.Join(dir, "claude") {
		t.Fatalf("Install = %q, %v", path, err)
	}
	cmd := exec.Command(path, "-c", "while :; do :; done")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	proc := "/proc/" + strconv.Itoa(cmd.Process.Pid)
	deadline := time.Now().Add(5 * time.Second)
	for {
		comm, _ := os.ReadFile(proc + "/comm")
		cmdline, _ := os.ReadFile(proc + "/cmdline")
		argv0, _, _ := bytes.Cut(cmdline, []byte{0})
		if name := strings.TrimSpace(string(comm)); len(argv0) > 0 && (name == "atc-fake-agen" || name == "atc-fake-agent") {
			if string(argv0) != "claude" {
				t.Errorf("argv[0] is %q", argv0)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the process is named %q, argv[0] %q", comm, argv0)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestInstallRefusesAFakeNamedLikeAnAgent(t *testing.T) {
	for _, name := range []string{"claude", "codex", "node"} {
		if _, err := Install("/tmp/x/"+name, t.TempDir(), "claude"); err == nil {
			t.Errorf("a fake named %s was installed", name)
		}
	}
	if _, err := Install("fakecli", t.TempDir(), "claude"); err == nil {
		t.Error("a relative fake was installed")
	}
}
