// Package gobuild runs `go build` for tests, with the module and build caches of the user running the tests.
//
// A test that changes HOME to a temporary directory would otherwise make `go build` download every module into a
// cache under that directory, whose files Go makes read-only, so the cleanup of the directory fails. The caches
// are read once, when the test binary starts, before any test changes HOME.
package gobuild

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var (
	goPath   string
	modCache string
	buildDir string
)

func init() {
	goPath = lookPath()
	if goPath == "" {
		return
	}
	out, err := exec.Command(goPath, "env", "GOMODCACHE", "GOCACHE").Output()
	if err != nil {
		return
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 2 {
		modCache, buildDir = strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1])
	}
}

func lookPath() string {
	if path, err := exec.LookPath("go"); err == nil {
		return path
	}
	if root := os.Getenv("GOROOT"); root != "" {
		path := filepath.Join(root, "bin", "go")
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

// Tool returns the go command, or "" when there is none.
func Tool() string { return goPath }

// Command returns a `go build` of pkg into out, run in dir ("" for the current directory), with CGO off, the
// caches of the user running the tests and -modcacherw so that a download into a temporary directory can still be
// removed. It returns nil when there is no go command.
func Command(out, pkg, dir string) *exec.Cmd {
	if goPath == "" {
		return nil
	}
	cmd := exec.Command(goPath, "build", "-o", out, pkg)
	cmd.Dir = dir
	env := append(os.Environ(), "CGO_ENABLED=0")
	if modCache != "" {
		env = append(env, "GOMODCACHE="+modCache)
	}
	if buildDir != "" {
		env = append(env, "GOCACHE="+buildDir)
	}
	flags := strings.TrimSpace(os.Getenv("GOFLAGS") + " -modcacherw")
	cmd.Env = append(env, "GOFLAGS="+flags)
	return cmd
}
