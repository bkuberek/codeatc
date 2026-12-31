package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/setup"
)

func TestSetupRejectsInvalidMetricsConfiguration(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{envForwardEndpoint, "not-a-url"}, {envCcusage, "relative-command"},
		{envOTLPAddr, "0.0.0.0:7319"}, {envOTLPAddr, "127.0.0.1:invalid"}, {envOTLPAddr, "127.0.0.1:65536"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			t.Setenv(envOTLPAddr, "")
			t.Setenv(envForwardEndpoint, "")
			t.Setenv(envCcusage, "")
			t.Setenv(tc.key, tc.value)
			h, err := setup.NewHost()
			if err != nil {
				t.Fatal(err)
			}
			paths := daemon.PathsIn(filepath.Join(home, "state"))
			if _, err = newMetrics(paths, os.Getenv); err == nil && tc.key != envOTLPAddr {
				t.Fatal("run accepted invalid fixture")
			}
			if _, err = serviceEnv(h, paths); err == nil || !strings.Contains(err.Error(), tc.key) || strings.Contains(err.Error(), tc.value) {
				t.Fatalf("setup must reject %s without exposing its value", tc.key)
			}
			if _, err = os.Stat(h.LabdServiceEnv()); !os.IsNotExist(err) {
				t.Fatal("setup wrote configuration")
			}
		})
	}
}
