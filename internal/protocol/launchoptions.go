package protocol

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// The typed launch options (terminal.md, "Launch options"): extra directories for Claude Code and Codex, and
// allowlisted Codex settings. Nothing else a launch names reaches the CLI's command line: there are no free-form
// arguments at any entry point, because one would get around the project's permission mode.

// MaxAddDirs is how many extra directories a launch may name.
const MaxAddDirs = 8

// MaxRootMarkers bounds the list of project_root_markers, and MaxRootMarker one marker's length in bytes.
const (
	MaxRootMarkers = 16
	MaxRootMarker  = 64
)

// CodexKeyProjectRootMarkers is the one key of the codex_config allowlist today.
const CodexKeyProjectRootMarkers = "project_root_markers"

// rootMarker is the shape of one project root marker: a file or directory name.
var rootMarker = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)

// CodexConfig is a launch's codex_config: allowlisted keys of Codex's configuration, each with its typed value. A
// value decoded from JSON is the JSON's form ([]any for a list); Validate checks it and TOML renders it.
type CodexConfig map[string]any

// codexSetting is one key of the allowlist: how its value is checked, whether events record it, and how it is
// written as TOML.
type codexSetting struct {
	// check returns the value in its typed form, or why it is refused.
	check func(v any) (any, error)
	// recorded says that session.launch_requested records the value, not only the key.
	recorded bool
	// toml writes the checked value as TOML.
	toml func(v any) string
	// list says the value is a list, which `atc launch --codex-config <key>=<a>,<b>` gives comma-separated.
	list bool
}

// codexAllowlist is terminal.md's allowlist table. A key joins it only with its typed value and its reason there,
// and never one of the refused groups (sandboxing, approvals and permissions, the model provider, MCP servers,
// tools, hooks and plugins, shell and environment, instructions, profiles and storage).
var codexAllowlist = map[string]codexSetting{
	CodexKeyProjectRootMarkers: {check: checkRootMarkers, recorded: true, toml: tomlStrings, list: true},
}

// CodexAllowlist lists the keys codex_config takes, in order.
func CodexAllowlist() []string {
	keys := make([]string, 0, len(codexAllowlist))
	for k := range codexAllowlist {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// stringList reads a list of strings in its JSON form ([]any) or its Go form ([]string).
func stringList(v any) ([]string, bool) {
	switch list := v.(type) {
	case []string:
		return list, true
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

func checkRootMarkers(v any) (any, error) {
	markers, ok := stringList(v)
	if !ok {
		return nil, errors.New("codex_config.project_root_markers is a list of file or directory names")
	}
	if len(markers) < 1 || len(markers) > MaxRootMarkers {
		return nil, fmt.Errorf("codex_config.project_root_markers lists 1 to %d names", MaxRootMarkers)
	}
	for _, m := range markers {
		if len(m) > MaxRootMarker || !rootMarker.MatchString(m) || m == "." || m == ".." {
			return nil, fmt.Errorf("codex_config.project_root_markers: %q is not a file or directory name of 1 to %d bytes of A-Z a-z 0-9 . _ + -", m, MaxRootMarker)
		}
	}
	return markers, nil
}

// tomlStrings writes a list of strings as a TOML array of basic strings: ["a","b"].
func tomlStrings(v any) string {
	list, _ := stringList(v)
	quoted := make([]string, len(list))
	for i, s := range list {
		quoted[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
	}
	return "[" + strings.Join(quoted, ",") + "]"
}

// LaunchOptions are a launch's typed options, as every entry point that launches takes them.
type LaunchOptions struct {
	Effort      string      `json:"effort,omitempty"`
	AddDirs     []string    `json:"add_dirs,omitempty"`
	CodexConfig CodexConfig `json:"codex_config,omitempty"`
}

// Empty says the launch names no option.
func (o LaunchOptions) Empty() bool {
	return o.Effort == "" && len(o.AddDirs) == 0 && len(o.CodexConfig) == 0
}

// ValidateLaunchOptions checks what needs no machine: each extra directory's shape, at most MaxAddDirs of them and
// no two alike, and that codex_config names only allowlisted keys with values of their type. A provider that is
// not empty is checked too: codex_config is Codex's only. atc, atcd's socket, atcd's desired state and the console
// all run it; the console adds the places no path may name and a coordinator's scope.
func ValidateLaunchOptions(o LaunchOptions, provider string) error {
	if err := ValidateEffort(provider, o.Effort); err != nil {
		return err
	}
	if len(o.AddDirs) > MaxAddDirs {
		return fmt.Errorf("add_dirs names at most %d directories", MaxAddDirs)
	}
	for i, dir := range o.AddDirs {
		if err := ValidDirectory(dir); err != nil {
			return fmt.Errorf("add_dirs: %q: %s", dir, strings.TrimPrefix(err.Error(), "directory "))
		}
		if slices.Contains(o.AddDirs[:i], dir) {
			return fmt.Errorf("add_dirs names %s twice", dir)
		}
	}
	if len(o.CodexConfig) > 0 && provider == ProviderClaude {
		return errors.New("codex_config is for a Codex launch only")
	}
	for _, key := range sortedKeys(o.CodexConfig) {
		setting, ok := codexAllowlist[key]
		if !ok {
			return fmt.Errorf("codex_config: the key %q is not allowed; the allowlist is %s", key, strings.Join(CodexAllowlist(), ", "))
		}
		if _, err := setting.check(o.CodexConfig[key]); err != nil {
			return err
		}
	}
	return nil
}

func sortedKeys(c CodexConfig) []string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// CodexConfigArguments are the `-c <key>=<value>` arguments of a validated codex_config, in key order, each value
// written as TOML.
func CodexConfigArguments(c CodexConfig) []string {
	var args []string
	for _, key := range sortedKeys(c) {
		setting, ok := codexAllowlist[key]
		if !ok {
			continue
		}
		args = append(args, "-c", key+"="+setting.toml(c[key]))
	}
	return args
}

// RecordedCodexConfig is what session.launch_requested records of a codex_config: every key, with the value of each
// the allowlist marks as recorded (all of them today), else null. It is nil for no config.
func RecordedCodexConfig(c CodexConfig) map[string]any {
	if len(c) == 0 {
		return nil
	}
	out := make(map[string]any, len(c))
	for key, value := range c {
		if setting, ok := codexAllowlist[key]; ok && setting.recorded {
			if typed, err := setting.check(value); err == nil {
				out[key] = typed
				continue
			}
		}
		out[key] = nil
	}
	return out
}

// RefusedLaunchPath is the place rule for one extra directory: RefusedPlace on the machine's home, with the message
// a 403 forbidden names.
func RefusedLaunchPath(p, home string, foldCase bool) error {
	if rule, refused := RefusedPlace(p, home, foldCase); refused {
		return NewError(CodeForbidden, "add_dirs: %s is %s, which no launch may name", p, rule)
	}
	return nil
}

// Holds says whether the directory dir is held by root: it is root or lies below it. Both are clean absolute paths;
// a path that only shares a prefix with root (root /a/b, dir /a/bc) is not held.
func Holds(root, dir string) bool {
	root, dir = path.Clean(root), path.Clean(dir)
	return dir == root || root == "/" || strings.HasPrefix(dir, root+"/")
}

// ParseCodexConfigFlags builds a typed codex_config from `--codex-config <key>=<value>` flags: a list value is
// comma-separated. A key off the allowlist, a pair with no `=` and a key named twice are refused; the values are
// checked by ValidateLaunchOptions. Nothing of the text reaches the CLI as it was written.
func ParseCodexConfigFlags(pairs []string) (CodexConfig, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	out := CodexConfig{}
	for _, pair := range pairs {
		key, value, ok := strings.Cut(pair, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fmt.Errorf("--codex-config takes <key>=<value>, not %q", pair)
		}
		setting, allowed := codexAllowlist[key]
		if !allowed {
			return nil, fmt.Errorf("codex_config: the key %q is not allowed; the allowlist is %s", key, strings.Join(CodexAllowlist(), ", "))
		}
		if _, twice := out[key]; twice {
			return nil, fmt.Errorf("--codex-config names %s twice", key)
		}
		if setting.list {
			var items []any
			for _, item := range strings.Split(value, ",") {
				items = append(items, strings.TrimSpace(item))
			}
			out[key] = items
			continue
		}
		out[key] = value
	}
	return out, nil
}
