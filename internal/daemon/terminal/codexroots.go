package terminal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Codex's workspace-write sandbox writes the working directory, each --add-dir, and the writable roots its own
// config adds: [sandbox_workspace_write] writable_roots, and /tmp and $TMPDIR unless exclude_slash_tmp and
// exclude_tmpdir_env_var say not. Checked on Linux with Codex 0.172.0: with ~/development among the owner's writable
// roots, a worker in its own workspace wrote a folder below ~/development that no --add-dir named. So leaving a read
// folder off --add-dir is not enough: atcd narrows those roots for the one process (folders.md, "Who writes").

// codexRoots is what a Codex config adds to the writable roots of workspace-write.
type codexRoots struct {
	roots                          []string
	excludeTmpdir, excludeSlashTmp bool
}

// readCodexRoots reads the [sandbox_workspace_write] table of a Codex config.toml (or its dotted keys at the top
// level). A missing file adds nothing. It reads only writable_roots, exclude_tmpdir_env_var and exclude_slash_tmp,
// and fails on a value of them it cannot read, so the caller narrows to nothing rather than guess.
func readCodexRoots(path string) (codexRoots, error) {
	var out codexRoots
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	table := ""
	lines := strings.Split(string(raw), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(stripComment(lines[i]))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			table = strings.Trim(strings.TrimSpace(strings.Trim(line, "[]")), `"`)
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if table == "" {
			rest, found := strings.CutPrefix(key, "sandbox_workspace_write.")
			if !found {
				continue
			}
			key = rest
		} else if table != "sandbox_workspace_write" {
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "writable_roots":
			// An array may span lines: read up to its closing bracket.
			for !closedArray(value) && i+1 < len(lines) {
				i++
				value += " " + strings.TrimSpace(stripComment(lines[i]))
			}
			roots, err := parseStringArray(value)
			if err != nil {
				return out, fmt.Errorf("%s: writable_roots: %w", path, err)
			}
			out.roots = roots
		case "exclude_tmpdir_env_var", "exclude_slash_tmp":
			if value != "true" && value != "false" {
				return out, fmt.Errorf("%s: %s is not a boolean", path, key)
			}
			if key == "exclude_tmpdir_env_var" {
				out.excludeTmpdir = value == "true"
			} else {
				out.excludeSlashTmp = value == "true"
			}
		}
	}
	return out, nil
}

// stripComment drops a # comment that is outside a string.
func stripComment(line string) string {
	var quote rune
	for i, r := range line {
		switch {
		case quote != 0 && r == quote && (quote == '\'' || i == 0 || line[i-1] != '\\'):
			quote = 0
		case quote == 0 && (r == '"' || r == '\''):
			quote = r
		case quote == 0 && r == '#':
			return line[:i]
		}
	}
	return line
}

// closedArray says whether an array value has its closing bracket outside a string.
func closedArray(value string) bool {
	_, err := parseStringArray(value)
	return err == nil || !strings.Contains(err.Error(), "unterminated")
}

// parseStringArray reads a TOML array of strings, basic ("...", with \\ and \" escapes) or literal ('...').
func parseStringArray(value string) ([]string, error) {
	s := strings.TrimSpace(value)
	if !strings.HasPrefix(s, "[") {
		return nil, errors.New("not an array")
	}
	s = s[1:]
	var out []string
	for {
		s = strings.TrimLeft(s, " \t,")
		switch {
		case s == "":
			return nil, errors.New("unterminated array")
		case s[0] == ']':
			if strings.TrimSpace(s[1:]) != "" {
				return nil, errors.New("text after the array")
			}
			return out, nil
		case s[0] == '\'':
			end := strings.IndexByte(s[1:], '\'')
			if end < 0 {
				return nil, errors.New("unterminated string")
			}
			out, s = append(out, s[1:1+end]), s[2+end:]
		case s[0] == '"':
			var b strings.Builder
			i := 1
			for ; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '\\' || s[i+1] == '"') {
					i++
				} else if s[i] == '\\' {
					return nil, errors.New("an escape atcd does not read")
				}
				b.WriteByte(s[i])
			}
			if i >= len(s) {
				return nil, errors.New("unterminated string")
			}
			out, s = append(out, b.String()), s[i+1:]
		default:
			return nil, errors.New("not a string")
		}
	}
}

// codexConfig is the config.toml the session's Codex reads: $CODEX_HOME's, else the one in atcd's home's .codex.
func (h *Handler) codexConfig(vars *variables) string {
	if home := vars.values["CODEX_HOME"]; filepath.IsAbs(home) {
		return filepath.Join(home, "config.toml")
	}
	return filepath.Join(h.cfg.Home, ".codex", "config.toml")
}

// tomlString writes s as a TOML basic string.
func tomlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// codexReadOnlyFolders are the -c arguments that keep a Codex process in workspace-write from writing its read
// folders (folders.md, "Who writes"), and the warnings of what cannot be kept: a read folder inside the working
// directory or a directory given with --add-dir, which Codex writes whatever its config says. config is the Codex
// config's path, tmpdir the session's $TMPDIR. A config that cannot be read narrows the roots to none.
func codexReadOnlyFolders(config, tmpdir, cwd string, writable, readOnly []string) (args, warnings []string) {
	if len(readOnly) == 0 {
		return nil, nil
	}
	roots, err := readCodexRoots(config)
	unread := err != nil
	holds := func(root, dir string) bool {
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		return protocol.Holds(filepath.Clean(root), dir)
	}
	var kept []string
	narrowed := unread
	for _, root := range roots.roots {
		holdsOne := false
		for _, dir := range readOnly {
			if filepath.IsAbs(root) && holds(root, dir) {
				holdsOne = true
			}
		}
		if holdsOne {
			narrowed = true
			continue
		}
		kept = append(kept, root)
	}
	if narrowed {
		list := make([]string, 0, len(kept))
		for _, root := range kept {
			list = append(list, tomlString(root))
		}
		args = append(args, "-c", "sandbox_workspace_write.writable_roots=["+strings.Join(list, ",")+"]")
	}
	for _, dir := range readOnly {
		if !roots.excludeSlashTmp && holds("/tmp", dir) {
			args = append(args, "-c", "sandbox_workspace_write.exclude_slash_tmp=true")
			roots.excludeSlashTmp = true
		}
		if !roots.excludeTmpdir && tmpdir != "" && filepath.IsAbs(tmpdir) && holds(tmpdir, dir) {
			args = append(args, "-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true")
			roots.excludeTmpdir = true
		}
	}
	for _, dir := range readOnly {
		within := holds(cwd, dir)
		for _, w := range writable {
			within = within || holds(w, dir)
		}
		if within {
			warnings = append(warnings, protocol.WarningReadFolderWritable)
			break
		}
	}
	return args, warnings
}
