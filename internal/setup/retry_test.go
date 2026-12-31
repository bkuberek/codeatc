package setup_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/deploy"
	"github.com/bkuberek/codeatc/internal/setup"
)

func TestInstallRetriesFailedApply(t *testing.T) {
	for _, failed := range []string{"daemon-reload", "restart atcd.service", "before-install", "external-secrets"} {
		t.Run(failed, func(t *testing.T) {
			var calls []string
			fail := false
			h := &setup.Host{GOOS: "linux", Home: t.TempDir(), Getenv: func(string) string { return "" }}
			h.Run = func(_ context.Context, _ string, args ...string) ([]byte, int, error) {
				call := strings.Join(args[1:], " ")
				calls = append(calls, call)
				if fail && call == failed {
					fail = false
					return nil, 1, nil
				}
				if strings.HasPrefix(call, "is-active") {
					return []byte("active"), 0, nil
				}
				return nil, 0, nil
			}
			u := setup.Unit{Service: deploy.Atcd, Binary: "/opt/tools/atcd", EnvFile: h.LabdServiceEnv(), Path: "/usr/bin:/bin"}
			env, err := setup.ReadEnvFile(u.EnvFile, deploy.Atcd.Marker(), deploy.Atcd.Writer)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = env.Save(); err != nil {
				t.Fatal(err)
			}
			if _, err = h.Install(t.Context(), u, false); err != nil {
				t.Fatal(err)
			}
			fail = true
			if failed == "external-secrets" {
				env, err = setup.ReadEnvFile(filepath.Join(t.TempDir(), "secrets"), deploy.Atcd.Marker(), deploy.Atcd.Writer)
				if err != nil {
					t.Fatal(err)
				}
			}
			if failed == "daemon-reload" {
				u.Binary = "/opt/new/atcd"
			} else {
				if err = env.Set("ATC_PROBE", "changed"); err != nil {
					t.Fatal(err)
				}
				if _, err = env.SaveForService(u.EnvFile); err != nil {
					t.Fatal(err)
				}
			}
			if failed != "before-install" && failed != "external-secrets" {
				if _, err = h.Install(t.Context(), u, failed != "daemon-reload"); err == nil {
					t.Fatal("expected apply failure")
				}
			}
			calls = nil
			retry := *h
			outcome, err := retry.Install(t.Context(), u, false)
			if err != nil || outcome != setup.Restarted {
				t.Fatalf("retry: %s, %v; calls %v", outcome, err, calls)
			}
			if failed == "daemon-reload" && !strings.Contains(strings.Join(calls, ";"), "daemon-reload") {
				t.Fatal("retry skipped reload")
			}
			if outcome, err = retry.Install(t.Context(), u, false); err != nil || outcome != setup.Running {
				t.Fatalf("completed retry: %s, %v", outcome, err)
			}
			if _, err = os.Stat(filepath.Join(filepath.Dir(u.EnvFile), ".pending-apply")); !os.IsNotExist(err) {
				t.Fatalf("pending env marker remains: %v", err)
			}
			if _, err = os.Stat(filepath.Join(filepath.Dir(u.EnvFile), ".pending-apply-unit")); !os.IsNotExist(err) {
				t.Fatalf("pending unit marker remains: %v", err)
			}
		})
	}
}

func pendingHost(t *testing.T) (*setup.Host, setup.Unit) {
	t.Helper()
	h := &setup.Host{GOOS: "linux", Home: t.TempDir(), Getenv: func(string) string { return "" }}
	h.Run = func(_ context.Context, _ string, args ...string) ([]byte, int, error) {
		if strings.HasPrefix(strings.Join(args[1:], " "), "is-active") {
			return []byte("active"), 0, nil
		}
		return nil, 0, nil
	}
	return h, setup.Unit{Service: deploy.Atcd, Binary: "/opt/tools/atcd", EnvFile: h.LabdServiceEnv(), Path: "/usr/bin:/bin"}
}

func writeMarkers(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("pending\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func assertGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s remains: %v", p, err)
		}
	}
}

func TestUninstallClearsPendingMarkers(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		h, u := pendingHost(t)
		dir := filepath.Dir(u.EnvFile)
		unitMarker, envMarker := filepath.Join(dir, ".pending-apply-unit"), filepath.Join(dir, ".pending-apply")
		if foreign {
			unit := h.UnitPath(u.Service)
			if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(unit, []byte("[Unit]\nDescription=someone else's\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		} else if _, err := h.Install(t.Context(), u, true); err != nil {
			t.Fatal(err)
		}
		writeMarkers(t, unitMarker, envMarker)
		_, err := h.Uninstall(t.Context(), u.Service)
		if foreign == (err == nil) {
			t.Fatalf("foreign=%v: uninstall error %v", foreign, err)
		}
		assertGone(t, unitMarker, envMarker)
	}
}

func TestInstallMovesUnitMarkerFromServiceDirectory(t *testing.T) {
	h, u := pendingHost(t)
	old := h.UnitPath(u.Service) + ".pending-apply"
	writeMarkers(t, old)
	if _, err := h.Install(t.Context(), u, false); err != nil {
		t.Fatal(err)
	}
	assertGone(t, old, filepath.Join(filepath.Dir(u.EnvFile), ".pending-apply-unit"))
}
