//go:build linux

package processguard

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLinuxNonDumpableProcess(t *testing.T) {
	if os.Getenv("ATC_PROCESS_GUARD_HELPER") == "1" {
		if err := Harden(); err != nil {
			os.Exit(2)
		}
		value, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
		if err != nil || value != 0 {
			os.Exit(3)
		}
		fmt.Println("ready")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	if os.Geteuid() == 0 {
		t.Skip("root may read a non-dumpable process with CAP_SYS_PTRACE")
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestLinuxNonDumpableProcess$")
	cmd.Env = []string{"HOME=" + t.TempDir(), "ATC_PROCESS_GUARD_HELPER=1"}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatal("helper failed to disable dumpability")
	}
	file, err := os.Open("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/environ")
	if file != nil {
		_ = file.Close()
	}
	if !os.IsPermission(err) {
		t.Fatalf("expected permission refusal, got %v", err)
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
