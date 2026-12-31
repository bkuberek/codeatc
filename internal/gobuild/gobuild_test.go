package gobuild

import (
	"strings"
	"testing"
)

func TestCommandKeepsCachesAfterHomeChanges(t *testing.T) {
	if Tool() == "" {
		t.Skip("no go command")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	cmd := Command("out", "./x", "")
	env := strings.Join(cmd.Env, "\n")
	for _, want := range []string{"GOMODCACHE=" + modCache, "GOCACHE=" + buildDir, "-modcacherw", "CGO_ENABLED=0"} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %q", want)
		}
	}
	if modCache == "" || strings.HasPrefix(modCache, home) {
		t.Errorf("module cache %q is not the real one", modCache)
	}
}
