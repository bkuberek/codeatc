// Package deploy_test checks the service units against what docs/specs/deployment.md requires of them: the
// templates that setup renders, and the reference units that a host copies. It keeps a later edit from
// dropping a setting that a restart of atcd depends on.
package deploy_test

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/deploy"
)

// unit is a systemd unit: its sections, each with its settings in file order.
type unit map[string][]string

func readUnit(t *testing.T, path string) unit {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	parsed := unit{}
	section := ""
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			section = line[1 : len(line)-1]
		default:
			parsed[section] = append(parsed[section], line)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return parsed
}

func (u unit) has(section, setting string) bool {
	for _, line := range u[section] {
		if line == setting {
			return true
		}
	}
	return false
}

func TestLabdServiceKeepsTmuxAliveAndRestarts(t *testing.T) {
	u := readUnit(t, "systemd/atcd.service")
	for section, settings := range map[string][]string{
		"Unit": {"After=network-online.target", "StartLimitBurst=10"},
		"Service": {
			"ExecStart=%h/.local/share/mise/shims/atcd run", // exactly this, with no flags
			"KillMode=process", // without it a restart of atcd ends every tmux session (spike S4)
			"Restart=always",
			"RestartSec=5",
			"Environment=PATH=%h/.local/share/mise/shims:/usr/local/bin:/usr/bin:/bin", // a user unit's PATH has no shims
		},
		"Install": {"WantedBy=default.target"},
	} {
		for _, setting := range settings {
			if !u.has(section, setting) {
				t.Errorf("atcd.service lacks %q in [%s]", setting, section)
			}
		}
	}
}

func TestConsoleServiceRestartsAndNeedsNoKillMode(t *testing.T) {
	u := readUnit(t, "systemd/atc-tower.service")
	for _, setting := range []string{"Restart=always", "RestartSec=5", "EnvironmentFile=%h/.config/atc-tower/env", `Environment="ATC_TOWER_SECRETS_FILE=%h/.config/atc-tower/secrets"`, "ExecStart=%h/.local/share/mise/shims/atc-tower serve"} {
		if !u.has("Service", setting) {
			t.Errorf("atc-tower.service lacks %q", setting)
		}
	}
	for _, line := range u["Service"] {
		if strings.HasPrefix(line, "KillMode=") {
			t.Errorf("atc-tower.service sets %s: it starts no tmux server, so the default is right", line)
		}
	}
	if !u.has("Unit", "StartLimitBurst=30") {
		t.Error("atc-tower.service lacks its start limit")
	}
}

// plistDict reads the top-level dict of a property list into key to a short description of its value: the text of a
// string, "true" or "false", the digits of an integer, or "array" and "dict".
func plistDict(t *testing.T, path string) map[string]string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoder := xml.NewDecoder(file)
	decoder.Strict = false
	var (
		values = map[string]string{}
		depth  int
		key    string
		text   strings.Builder
	)
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch tok := token.(type) {
		case xml.StartElement:
			text.Reset()
			if tok.Name.Local == "dict" || tok.Name.Local == "array" {
				if depth == 1 && key != "" {
					values[key] = tok.Name.Local
					key = ""
				}
				depth++
			}
			if depth == 1 && (tok.Name.Local == "true" || tok.Name.Local == "false") && key != "" {
				values[key] = tok.Name.Local
				key = ""
			}
		case xml.CharData:
			text.Write(tok)
		case xml.EndElement:
			switch {
			case depth == 1 && tok.Name.Local == "key":
				key = strings.TrimSpace(text.String())
			case depth == 1 && (tok.Name.Local == "string" || tok.Name.Local == "integer") && key != "":
				values[key] = strings.TrimSpace(text.String())
				key = ""
			case tok.Name.Local == "dict" || tok.Name.Local == "array":
				depth--
			}
		}
	}
	return values
}

func TestLaunchAgentKeepsTmuxAliveAndRestarts(t *testing.T) {
	const path = "launchd/com.codeatc.atcd.plist"
	got := plistDict(t, path)
	for key, want := range map[string]string{
		"Label":                "com.codeatc.atcd",
		"RunAtLoad":            "true",
		"KeepAlive":            "true",
		"AbandonProcessGroup":  "true",
		"ThrottleInterval":     "5",
		"ProgramArguments":     "array",
		"EnvironmentVariables": "dict",
	} {
		if got[key] != want {
			t.Errorf("%s is %q, want %q", key, got[key], want)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"/Users/user/.local/share/mise/shims/atcd</string>", "<string>run</string>",
		// launchd's own PATH holds neither Homebrew's tmux nor the mise shims.
		"<string>/Users/user/.local/share/mise/shims:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the plist lacks %q", want)
		}
	}
	if plutil, err := exec.LookPath("plutil"); err == nil {
		if out, err := exec.Command(plutil, "-lint", path).CombinedOutput(); err != nil {
			t.Errorf("plutil -lint: %v\n%s", err, out)
		}
	}
}

// The templates (deployment.md, "Setup and teardown", Units): every setting of the table holds in what setup renders,
// for Linux and for macOS.

// params are the inputs of a rendering, with a path that holds a space and a %, which must survive.
func params(dir string) deploy.Params {
	return deploy.Params{
		Binary:  dir + "/bin 100%/lab$tool",
		EnvFile: dir + "/config 100%/env",
		Path:    dir + "/bin 100%:/usr/bin:/bin",
		Home:    dir + "/home & co",
		LogFile: dir + "/home & co/Library/Logs/x.log",
	}
}

func renderUnit(t *testing.T, s deploy.Service, p deploy.Params) (unit, []byte) {
	t.Helper()
	raw, err := deploy.Render("linux", s, p)
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/" + s.UnitName()
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return readUnit(t, path), raw
}

func TestRenderedSystemdUnitsHoldTheTable(t *testing.T) {
	p := params("/opt/x")
	for _, tt := range []struct {
		service      deploy.Service
		want         map[string][]string
		killMode     bool
		firstComment string
	}{
		{deploy.Console, map[string][]string{
			"Unit":    {"StartLimitBurst=30", "StartLimitIntervalSec=300"},
			"Service": {"Restart=always", "RestartSec=5"},
			"Install": {"WantedBy=default.target"},
		}, false, "# Written by atc-tower setup"},
		{deploy.Atcd, map[string][]string{
			"Unit":    {"StartLimitBurst=10", "StartLimitIntervalSec=60"},
			"Service": {"Restart=always", "RestartSec=5", "KillMode=process"},
			"Install": {"WantedBy=default.target"},
		}, true, "# Written by atcd setup"},
	} {
		t.Run(tt.service.Name, func(t *testing.T) {
			u, raw := renderUnit(t, tt.service, p)
			if !strings.HasPrefix(string(raw), tt.firstComment) {
				t.Errorf("the unit does not start with %q", tt.firstComment)
			}
			for section, settings := range tt.want {
				for _, setting := range settings {
					if !u.has(section, setting) {
						t.Errorf("lacks %q in [%s]", setting, section)
					}
				}
			}
			hasKillMode := false
			for _, line := range u["Service"] {
				hasKillMode = hasKillMode || strings.HasPrefix(line, "KillMode=")
			}
			if hasKillMode != tt.killMode {
				t.Errorf("KillMode set: %v, want %v (only atcd starts a tmux server)", hasKillMode, tt.killMode)
			}
			exec := systemdWords(t, u.value(t, "Service", "ExecStart"), true)
			if want := []string{p.Binary, tt.service.Command}; !slices.Equal(exec, want) {
				t.Errorf("ExecStart runs %q, want %q", exec, want)
			}
			if got := strings.ReplaceAll(u.value(t, "Service", "EnvironmentFile"), "%%", "%"); got != p.EnvFile {
				t.Errorf("EnvironmentFile is %q, want %q", got, p.EnvFile)
			}
			if env := systemdWords(t, u.value(t, "Service", "Environment"), false); !slices.Equal(env, []string{"PATH=" + p.Path}) {
				t.Errorf("Environment is %q, want PATH=%s", env, p.Path)
			}
		})
	}
}

func TestRenderedLaunchAgentsHoldTheTable(t *testing.T) {
	p := params("/opt/x")
	for _, tt := range []struct {
		service deploy.Service
		label   string
		abandon bool
	}{
		{deploy.Console, "com.codeatc.tower", false},
		{deploy.Atcd, "com.codeatc.atcd", true},
	} {
		t.Run(tt.service.Name, func(t *testing.T) {
			raw, err := deploy.Render("darwin", tt.service, p)
			if err != nil {
				t.Fatal(err)
			}
			if lines := strings.SplitN(string(raw), "\n", 3); len(lines) < 2 || !strings.Contains(lines[1], tt.service.Marker()) {
				t.Errorf("the line after the XML declaration does not name %q", tt.service.Marker())
			}
			if tt.service.PlistName() != tt.label+".plist" {
				t.Errorf("the plist is %s", tt.service.PlistName())
			}
			plist := decodePlist(t, raw)
			for key, want := range map[string]any{
				"Label": tt.label, "RunAtLoad": true, "KeepAlive": true, "ThrottleInterval": "5",
				"WorkingDirectory": p.Home, "StandardOutPath": p.LogFile, "StandardErrorPath": p.LogFile,
			} {
				if plist[key] != want {
					t.Errorf("%s is %v, want %v", key, plist[key], want)
				}
			}
			if _, set := plist["AbandonProcessGroup"]; set != tt.abandon || (set && plist["AbandonProcessGroup"] != true) {
				t.Errorf("AbandonProcessGroup is %v, want it set: %v", plist["AbandonProcessGroup"], tt.abandon)
			}
			args, _ := plist["ProgramArguments"].([]any)
			want := []any{"/bin/sh", "-c", `set -a; . "$0"; set +a; exec "$1" ` + tt.service.Command, p.EnvFile, p.Binary}
			if !slices.Equal(args, want) {
				t.Errorf("ProgramArguments are %q, want %q", args, want)
			}
			if env, _ := plist["EnvironmentVariables"].(map[string]any); env["PATH"] != p.Path {
				t.Errorf("PATH is %v, want %s", env["PATH"], p.Path)
			}
			if plutil, err := exec.LookPath("plutil"); err == nil {
				path := t.TempDir() + "/" + tt.service.PlistName()
				if err := os.WriteFile(path, raw, 0o600); err != nil {
					t.Fatal(err)
				}
				if out, err := exec.Command(plutil, "-lint", path).CombinedOutput(); err != nil {
					t.Errorf("plutil -lint: %v\n%s", err, out)
				}
			}
		})
	}
}

// The shell of a LaunchAgent sources the env file and executes the binary, whatever their paths hold.
func TestTheLaunchAgentShellLoadsTheEnvFileAndRunsTheBinary(t *testing.T) {
	dir := t.TempDir()
	p := params(dir)
	for _, path := range []string{p.Binary, p.EnvFile} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(p.EnvFile, []byte("# Written by atcd setup\nATC_PROBE='a $b \"c\"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Binary, []byte("#!/bin/sh\nprintf '%s|%s' \"$ATC_PROBE\" \"$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := deploy.Render("darwin", deploy.Atcd, p)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := decodePlist(t, raw)["ProgramArguments"].([]any)
	var argv []string
	for _, a := range args {
		argv = append(argv, a.(string))
	}
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	if err != nil || string(out) != `a $b "c"|run` {
		t.Errorf("the agent's command printed %q (%v)", out, err)
	}
}

func TestRenderRefusesWhatNoUnitHolds(t *testing.T) {
	good := params("/opt/x")
	for name, p := range map[string]deploy.Params{
		"a relative binary":     {Binary: "atcd", EnvFile: good.EnvFile, Path: good.Path, Home: good.Home, LogFile: good.LogFile},
		"a newline in the path": {Binary: good.Binary, EnvFile: good.EnvFile, Path: "/bin\n/usr/bin", Home: good.Home, LogFile: good.LogFile},
		"a relative env file":   {Binary: good.Binary, EnvFile: "env", Path: good.Path, Home: good.Home, LogFile: good.LogFile},
	} {
		for _, goos := range []string{"linux", "darwin"} {
			if _, err := deploy.Render(goos, deploy.Atcd, p); !errors.Is(err, deploy.ErrParam) {
				t.Errorf("%s on %s: %v", name, goos, err)
			}
		}
	}
}

// value returns the one value of a setting in a section.
func (u unit) value(t *testing.T, section, key string) string {
	t.Helper()
	var values []string
	for _, line := range u[section] {
		if k, v, ok := strings.Cut(line, "="); ok && k == key {
			values = append(values, v)
		}
	}
	if len(values) != 1 {
		t.Fatalf("[%s] has %d %s=", section, len(values), key)
	}
	return values[0]
}

// systemdWords splits a setting's value as systemd does for ExecStart= and Environment=: specifiers first (only %%
// is expected), then words in double quotes with C escapes, then, where expands, $$ for $ in every word but the
// first, the executable, which systemd does not expand.
func systemdWords(t *testing.T, value string, expands bool) []string {
	t.Helper()
	if strings.Contains(strings.ReplaceAll(value, "%%", ""), "%") {
		t.Fatalf("an unescaped specifier in %q", value)
	}
	value = strings.ReplaceAll(value, "%%", "%")
	var (
		words  []string
		word   strings.Builder
		inWord bool
		quoted bool
	)
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c == '\\' && i+1 < len(value):
			i++
			word.WriteByte(value[i])
			inWord = true
		case c == '"':
			quoted = !quoted
			inWord = true
		case c == ' ' && !quoted:
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if quoted {
		t.Fatalf("an unbalanced quote in %q", value)
	}
	if inWord {
		words = append(words, word.String())
	}
	if expands {
		for i, w := range words {
			if i == 0 {
				continue
			}
			if strings.Contains(strings.ReplaceAll(w, "$$", ""), "$") {
				t.Fatalf("an unescaped $ in %q", w)
			}
			words[i] = strings.ReplaceAll(w, "$$", "$")
		}
	}
	return words
}

// decodePlist reads a property list: a dict is a map, an array a slice, true and false are bools, and a string or an
// integer is its text.
func decodePlist(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	decoder.Strict = false
	var parse func(start xml.StartElement) any
	parse = func(start xml.StartElement) any {
		switch start.Name.Local {
		case "true", "false":
			_ = decoder.Skip()
			return start.Name.Local == "true"
		case "string", "integer", "key":
			var text string
			if err := decoder.DecodeElement(&text, &start); err != nil {
				t.Fatal(err)
			}
			return text
		}
		var (
			dict  = map[string]any{}
			array []any
			key   string
		)
		for {
			token, err := decoder.Token()
			if err != nil {
				t.Fatal(err)
			}
			switch tok := token.(type) {
			case xml.StartElement:
				v := parse(tok)
				switch {
				case start.Name.Local == "array":
					array = append(array, v)
				case tok.Name.Local == "key":
					key, _ = v.(string)
				default:
					dict[key] = v
				}
			case xml.EndElement:
				if start.Name.Local == "array" {
					return array
				}
				return dict
			}
		}
	}
	for {
		token, err := decoder.Token()
		if err != nil {
			t.Fatal(err)
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "dict" {
			dict, _ := parse(start).(map[string]any)
			return dict
		}
	}
}

// The labels are com.codeatc.tower and com.codeatc.atcd; the services before the rename keep their own, which setup
// removes (deployment.md, "Old service units").
func TestTheLabelsAndTheOldServices(t *testing.T) {
	for _, tt := range []struct {
		s                deploy.Service
		label, old, unit string
	}{
		{deploy.Console, "com.codeatc.tower", "io.github.bkuberek.lab-console.console", "lab-console.service"},
		{deploy.Atcd, "com.codeatc.atcd", "io.github.bkuberek.lab-console.labd", "labd.service"},
	} {
		old, ok := tt.s.Old()
		if tt.s.Label() != tt.label || !ok || old.Label() != tt.old || old.UnitName() != tt.unit {
			t.Errorf("%s: label %s, old %s %s", tt.s.Name, tt.s.Label(), old.Label(), old.UnitName())
		}
	}
}
