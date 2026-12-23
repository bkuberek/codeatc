// Package toolpath finds the external tools atcd runs (tmux, git, codex, claude, ps, lsof). A service manager
// starts atcd with a bare PATH (launchd's is /usr/bin:/bin:/usr/sbin:/sbin), which holds neither Homebrew's tmux
// nor the mise shims, so every lookup tries the PATH first and then the usual tool directories.
package toolpath

import (
	"os"
	"path/filepath"
	"sync"
)

// Fallbacks returns the directories tried after the PATH, in order, for a user whose home directory is home.
func Fallbacks(home string) []string {
	var dirs []string
	if home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "share", "mise", "shims"), filepath.Join(home, ".local", "bin"))
	}
	return append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin", "/usr/bin", "/bin")
}

// Dirs returns the directories to search: the absolute entries of path, then Fallbacks(home), without repeats.
func Dirs(path, home string) []string {
	var dirs []string
	seen := map[string]bool{}
	add := func(dir string) {
		if dir != "" && filepath.IsAbs(dir) && !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	for _, dir := range filepath.SplitList(path) {
		add(dir)
	}
	for _, dir := range Fallbacks(home) {
		add(dir)
	}
	return dirs
}

// Executable says whether path is a regular file that someone may execute.
func Executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// Look returns the first executable called name in dirs.
func Look(dirs []string, name string) (string, bool) {
	for _, dir := range dirs {
		if path := filepath.Join(dir, name); Executable(path) {
			return path, true
		}
	}
	return "", false
}

// Resolve returns the path of the tool name, looked up on this process's PATH and then in the fallback
// directories, or name itself when it is found nowhere (the caller's exec then fails with its usual error). A
// name that holds a path separator is returned as it is.
func Resolve(name string) string {
	if filepath.Base(name) != name {
		return name
	}
	home, _ := os.UserHomeDir()
	if path, ok := Look(Dirs(os.Getenv("PATH"), home), name); ok {
		return path
	}
	return name
}

// Cache remembers where each tool was found, so that a lookup is one stat after the first. A path that stops
// being executable (an upgrade replaced it) is looked for again, and a tool that was not found is looked for
// again on the next call. The zero value is ready to use.
type Cache struct {
	mu    sync.Mutex
	found map[string]string
}

// Find returns the path of the tool name in dirs.
func (c *Cache) Find(dirs []string, name string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if path, ok := c.found[name]; ok {
		if Executable(path) {
			return path, true
		}
		delete(c.found, name)
	}
	path, ok := Look(dirs, name)
	if ok {
		if c.found == nil {
			c.found = map[string]string{}
		}
		c.found[name] = path
	}
	return path, ok
}
