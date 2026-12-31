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
			if _, err = os.Stat(h.UnitPath(u.Service) + ".pending-apply"); !os.IsNotExist(err) {
				t.Fatalf("pending unit marker remains: %v", err)
			}
		})
	}
}
