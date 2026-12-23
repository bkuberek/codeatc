package setup_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/deploy"
	"github.com/bkuberek/codeatc/internal/setup"
	"github.com/bkuberek/codeatc/internal/setup/setuptest"
)

// sandboxHost is a host of the sandbox, on goos, with a service binary that writes what its env file set and sleeps.
func sandboxHost(t *testing.T, goos string) (*setuptest.Sandbox, *setup.Host, setup.Unit) {
	t.Helper()
	box := setuptest.New(t)
	box.Setenv(t)
	host := &setup.Host{GOOS: goos, Home: box.Home, UID: 501, Getenv: os.Getenv, Run: setup.ExecRunner,
		Sleep: func(context.Context, time.Duration) error { return nil }}
	binary := filepath.Join(box.Dir, "bin dir", "service")
	if err := os.MkdirAll(filepath.Dir(binary), 0o755); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(box.Dir, "probe")
	script := "#!/bin/sh\nprintf '%s %s %s' \"$ATC_PROBE\" \"$1\" \"$PATH\" > " + probe + "\nexec sleep 300\n"
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env, err := setup.ReadEnvFile(host.LabdServiceEnv(), deploy.Atcd.Marker(), deploy.Atcd.Writer)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Set("ATC_PROBE", "from-the-env-file"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Save(); err != nil {
		t.Fatal(err)
	}
	return box, host, setup.Unit{Service: deploy.Atcd, Binary: binary, EnvFile: env.Path(), Path: "/opt/tools:/usr/bin:/bin"}
}

// since returns the calls after the first n.
func since(calls []string, n int) []string { return slices.Clone(calls[min(n, len(calls)):]) }

func TestSystemdStartsAServiceOnceAndRestartsItOnAChange(t *testing.T) {
	requireLinuxShell(t)
	ctx := t.Context()
	box, host, unit := sandboxHost(t, "linux")

	outcome, err := host.Install(ctx, unit, true)
	if err != nil || outcome != setup.Started {
		t.Fatalf("install: %v, %v\n%s", outcome, err, box.ServiceLog("atcd.service"))
	}
	want := []string{"daemon-reload", "is-enabled atcd.service", "enable atcd.service", "is-active atcd.service", "start atcd.service"}
	if got := box.SystemdCalls(t); !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
	first := waitPID(t, box, "atcd.service")
	if got := waitFile(t, filepath.Join(box.Dir, "probe")); got != "from-the-env-file run /opt/tools:/usr/bin:/bin" {
		t.Errorf("the service ran with %q", got)
	}
	mode(t, host.UnitPath(deploy.Atcd), 0o644)

	// Nothing changed: nothing is written or restarted.
	n := len(box.SystemdCalls(t))
	if outcome, err := host.Install(ctx, unit, false); err != nil || outcome != setup.Running {
		t.Fatalf("again: %v, %v", outcome, err)
	}
	if got := since(box.SystemdCalls(t), n); !slices.Equal(got, []string{"is-enabled atcd.service", "is-active atcd.service"}) {
		t.Errorf("a run with nothing to do called %q", got)
	}
	// The env file changed: a restart.
	n = len(box.SystemdCalls(t))
	if outcome, err := host.Install(ctx, unit, true); err != nil || outcome != setup.Restarted {
		t.Fatalf("after a change: %v, %v", outcome, err)
	}
	if got := since(box.SystemdCalls(t), n); !slices.Equal(got, []string{"is-enabled atcd.service", "is-active atcd.service", "restart atcd.service"}) {
		t.Errorf("a restart called %q", got)
	}
	if second := waitPID(t, box, "atcd.service"); second == first {
		t.Error("the restart kept the process")
	}

	n = len(box.SystemdCalls(t))
	if removed, err := host.Uninstall(ctx, deploy.Atcd); err != nil || !removed {
		t.Fatalf("uninstall: %v, %v", removed, err)
	}
	if got := since(box.SystemdCalls(t), n); !slices.Equal(got, []string{"disable --now atcd.service", "daemon-reload"}) {
		t.Errorf("an uninstall called %q", got)
	}
	if _, running := box.PID("atcd.service"); running {
		t.Error("the service still runs")
	}
	if _, err := os.Stat(host.UnitPath(deploy.Atcd)); !os.IsNotExist(err) {
		t.Error("the unit is still there")
	}
	if removed, err := host.Uninstall(ctx, deploy.Atcd); err != nil || removed {
		t.Errorf("a second uninstall: %v, %v", removed, err)
	}
}

func TestSetupRefusesAUnitItDidNotWrite(t *testing.T) {
	requireLinuxShell(t)
	box, host, unit := sandboxHost(t, "linux")
	path := host.UnitPath(deploy.Atcd)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[Service]\nExecStart=/usr/bin/true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := host.Install(t.Context(), unit, true)
	if setup.Code(err) != setup.ExitFailure || !strings.Contains(err.Error(), "move it away first") {
		t.Fatalf("install over a foreign unit: %v", err)
	}
	_, err = host.Uninstall(t.Context(), deploy.Atcd)
	if setup.Code(err) != setup.ExitFailure {
		t.Fatalf("uninstall of a foreign unit: %v", err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "[Service]\nExecStart=/usr/bin/true\n" {
		t.Error("the foreign unit changed")
	}
	if calls := box.SystemdCalls(t); len(calls) != 0 {
		t.Errorf("the manager was called: %q", calls)
	}
}

func TestSystemdWithoutAUserManagerSaysSo(t *testing.T) {
	requireLinuxShell(t)
	_, host, unit := sandboxHost(t, "linux")
	t.Setenv("FAKE_SYSTEMD_NO_BUS", "1")
	_, err := host.Install(t.Context(), unit, true)
	if setup.Code(err) != setup.ExitFailure || !strings.Contains(err.Error(), "systemd user session") {
		t.Fatalf("no user manager: %v", err)
	}
}

func TestLaunchdLoadsAnAgentOnceAndReloadsItOnAChange(t *testing.T) {
	requireLinuxShell(t)
	ctx := t.Context()
	box, host, unit := sandboxHost(t, "darwin")
	plist := filepath.Join(box.Home, "Library", "LaunchAgents", "com.codeatc.atcd.plist")
	if host.UnitPath(deploy.Atcd) != plist {
		t.Fatalf("the agent goes to %s", host.UnitPath(deploy.Atcd))
	}
	target := "gui/501/com.codeatc.atcd"

	steps := []struct {
		name       string
		change     func()
		envChanged bool
		outcome    setup.Outcome
		calls      []string
	}{
		{"first", nil, true, setup.Started, []string{"print " + target, "bootstrap gui/501 " + plist}},
		{"nothing to do", nil, false, setup.Running, []string{"print " + target}},
		{"the env file changed", nil, true, setup.Restarted, []string{"print " + target, "kickstart -k " + target}},
		{"the unit changed", func() { unit.Path = "/opt/other:/usr/bin" }, false, setup.Restarted,
			[]string{"print " + target, "bootout " + target, "bootstrap gui/501 " + plist}},
	}
	for _, step := range steps {
		if step.change != nil {
			step.change()
		}
		n := len(box.LaunchdCalls(t))
		outcome, err := host.Install(ctx, unit, step.envChanged)
		if err != nil || outcome != step.outcome {
			t.Fatalf("%s: %v, %v", step.name, outcome, err)
		}
		if got := since(box.LaunchdCalls(t), n); !slices.Equal(got, step.calls) {
			t.Errorf("%s: calls %q, want %q", step.name, got, step.calls)
		}
	}
	raw, err := os.ReadFile(plist)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<string>" + unit.Binary + "</string>", "<string>/opt/other:/usr/bin</string>",
		"<string>" + filepath.Join(box.Home, "Library", "Logs", "atcd.log") + "</string>"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the plist lacks %s", want)
		}
	}
	if _, err := os.Stat(filepath.Join(box.Home, "Library", "Logs")); err != nil {
		t.Error("the log directory is missing")
	}

	n := len(box.LaunchdCalls(t))
	if removed, err := host.Uninstall(ctx, deploy.Atcd); err != nil || !removed {
		t.Fatalf("uninstall: %v, %v", removed, err)
	}
	if got := since(box.LaunchdCalls(t), n); !slices.Equal(got, []string{"print " + target, "bootout " + target}) {
		t.Errorf("uninstall called %q", got)
	}
	if _, err := os.Stat(plist); !os.IsNotExist(err) {
		t.Error("the plist is still there")
	}
}

func requireLinuxShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake service managers are shell scripts")
	}
}

func waitPID(t *testing.T, box *setuptest.Sandbox, unit string) int {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if pid, ok := box.PID(unit); ok {
			return pid
		}
	}
	t.Fatalf("%s does not run:\n%s", unit, box.ServiceLog(unit))
	return 0
}

func waitFile(t *testing.T, path string) string {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
			return string(raw)
		}
	}
	t.Fatalf("%s was not written", path)
	return ""
}
