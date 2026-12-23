// Package deploy renders the service units that `atc-tower setup` and `atcd setup` install (docs/specs/deployment.md,
// "Setup and teardown", Units): a systemd user unit on Linux and a LaunchAgent on macOS, from the templates in
// templates/, which both binaries embed. The reference units in systemd/ and launchd/ are examples to copy by hand and are
// not rendered.
package deploy

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"text/template"
)

//go:embed templates
var templates embed.FS

// Service is one of the two services setup installs.
type Service struct {
	// Name is the service's name: its systemd unit is Name.service.
	Name string
	// Command is the binary's command the service runs, with no flags.
	Command string
	// Writer is the command that writes the service's files, which their first comment names.
	Writer string
	// label is the last part of the LaunchAgent's label.
	label string
	// prefix is the label's prefix when it is not LabelPrefix.
	prefix string
}

// The services setup installs.
var (
	// Console is `atc-tower serve`, installed by `atc-tower setup`.
	Console = Service{Name: "atc-tower", Command: "serve", Writer: "atc-tower setup", label: "tower"}
	// Atcd is `atcd run`, installed by `atcd setup`.
	Atcd = Service{Name: "atcd", Command: "run", Writer: "atcd setup", label: "atcd"}
)

// LabelPrefix is the reverse-DNS prefix of the LaunchAgents' labels.
const LabelPrefix = "com.codeatc."

// OldLabelPrefix is the labels' prefix before the rename to CodeATC.
const OldLabelPrefix = "io.github.bkuberek.lab-console."

// The services as the setup of the binaries' old names installed them, before the rename to CodeATC: setup and
// teardown remove them until v1.0.0 (deployment.md, "Old service units").
var (
	oldConsole = Service{Name: "lab-console", Command: "serve", Writer: "lab-console setup", label: "console", prefix: OldLabelPrefix}
	oldAtcd    = Service{Name: "labd", Command: "run", Writer: "labd setup", label: "labd", prefix: OldLabelPrefix}
)

// Old is the service under its name before the rename to CodeATC, and ok false for a service that had none.
func (s Service) Old() (old Service, ok bool) {
	switch s.Name {
	case Console.Name:
		return oldConsole, true
	case Atcd.Name:
		return oldAtcd, true
	}
	return Service{}, false
}

// Marker is the text of the first comment of every file the service's setup writes: setup overwrites, and teardown
// removes, only a file that carries it.
func (s Service) Marker() string { return "Written by " + s.Writer }

// UnitName is the file name of the service's systemd user unit.
func (s Service) UnitName() string { return s.Name + ".service" }

// Label is the label of the service's LaunchAgent.
func (s Service) Label() string {
	if s.prefix != "" {
		return s.prefix + s.label
	}
	return LabelPrefix + s.label
}

// PlistName is the file name of the service's LaunchAgent.
func (s Service) PlistName() string { return s.Label() + ".plist" }

// LogName is the file name of the LaunchAgent's log in ~/Library/Logs.
func (s Service) LogName() string { return s.Name + ".log" }

// FileName is the name of the service's unit file on an operating system.
func (s Service) FileName(goos string) string {
	if goos == "darwin" {
		return s.PlistName()
	}
	return s.UnitName()
}

// Params are what a rendered unit names. Every path is absolute: launchd expands neither ~ nor $HOME, and a systemd
// specifier would make a unit depend on the manager that reads it.
type Params struct {
	// Binary is the binary's path as it was started, made absolute without resolving symbolic links, so that a mise
	// shim or a Homebrew link stays in the unit and an upgrade needs no new setup.
	Binary string
	// EnvFile is the service's environment file.
	EnvFile string
	// Path is the PATH of the service.
	Path string
	// Home is the home directory, the working directory of a LaunchAgent.
	Home string
	// LogFile is where a LaunchAgent's standard output and error go. systemd's journal needs none.
	LogFile string
	// Label is the LaunchAgent's label; empty is the service's Label.
	Label string
}

// ErrParam is a value that no unit can hold: a relative path, or a control character.
var ErrParam = errors.New("deploy: a value cannot go in a unit")

// Render returns the unit of the service for an operating system: a LaunchAgent for darwin, a systemd user unit
// for any other.
func Render(goos string, s Service, p Params) ([]byte, error) {
	if p.Label == "" {
		p.Label = s.Label()
	}
	if err := p.check(goos); err != nil {
		return nil, err
	}
	var (
		name string
		data map[string]string
	)
	if goos == "darwin" {
		name = "templates/launchd/" + s.label + ".plist"
		data = map[string]string{
			"Label": xmlText(p.Label), "Binary": xmlText(p.Binary), "EnvFile": xmlText(p.EnvFile),
			"Path": xmlText(p.Path), "Home": xmlText(p.Home), "LogFile": xmlText(p.LogFile),
		}
	} else {
		name = "templates/systemd/" + s.Name + ".service"
		data = map[string]string{
			"Binary":  systemdWord(p.Binary, false),
			"EnvFile": systemdSpecifiers(p.EnvFile),
			"Path":    systemdWord("PATH="+p.Path, false),
		}
	}
	tmpl, err := template.ParseFS(templates, name)
	if err != nil {
		return nil, fmt.Errorf("deploy: %w", err)
	}
	var out bytes.Buffer
	if err := tmpl.Option("missingkey=error").Execute(&out, data); err != nil {
		return nil, fmt.Errorf("deploy: %w", err)
	}
	return out.Bytes(), nil
}

// check refuses what a unit cannot hold.
func (p Params) check(goos string) error {
	paths := map[string]string{"the binary": p.Binary, "the environment file": p.EnvFile}
	if goos == "darwin" {
		paths["the home directory"] = p.Home
		paths["the log file"] = p.LogFile
	}
	for what, path := range paths {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("%w: %s is not an absolute path", ErrParam, what)
		}
	}
	for what, value := range map[string]string{
		"the binary": p.Binary, "the environment file": p.EnvFile, "PATH": p.Path, "the home directory": p.Home,
		"the log file": p.LogFile, "the label": p.Label,
	} {
		if strings.ContainsFunc(value, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return fmt.Errorf("%w: %s holds a control character", ErrParam, what)
		}
	}
	return nil
}

// systemdSpecifiers escapes the specifiers of a systemd setting that reads no quotes, such as EnvironmentFile=.
func systemdSpecifiers(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// systemdWord quotes one word of a setting that systemd splits and unquotes, such as ExecStart= and Environment=:
// in double quotes, with a backslash before a backslash or a double quote and % written %%. Where systemd expands
// variables, in the arguments of ExecStart=, $ is written $$; the executable's path is not expanded (systemd 255 runs
// a $$ there as written), and the units' only argument is a command without one.
func systemdWord(s string, expands bool) string {
	replacements := []string{`\`, `\\`, `"`, `\"`, "%", "%%"}
	if expands {
		replacements = append(replacements, "$", "$$")
	}
	return `"` + strings.NewReplacer(replacements...).Replace(s) + `"`
}

// xmlText escapes the text of an XML element.
func xmlText(s string) string {
	var out strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			out.WriteString("&amp;")
		case '<':
			out.WriteString("&lt;")
		case '>':
			out.WriteString("&gt;")
		case '"':
			out.WriteString("&quot;")
		case '\'':
			out.WriteString("&apos;")
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}
