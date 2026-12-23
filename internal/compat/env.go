// Package compat keeps the names from before the rename to CodeATC working until v1.0.0 (deployment.md, "Renamed
// from Lab Console"): the old environment variables here, the old directories in dirs.go.
package compat

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// The prefixes of the variables, new and old (deployment.md, "Old environment names").
var prefixes = [][2]string{{"ATC_TOWER_", "LAB_CONSOLE_"}, {"ATCD_", "LABD_"}, {"ATC_", "LAB_"}}

// OldName is the name a variable had before the rename: name with its new prefix swapped for the old one. It is
// empty for a name with none of the new prefixes.
func OldName(name string) string {
	for _, p := range prefixes {
		if rest, ok := strings.CutPrefix(name, p[0]); ok && rest != "" {
			return p[1] + rest
		}
	}
	return ""
}

// Names is name and its old name, when it has one: the names a filter of variables drops together.
func Names(name string) []string {
	if old := OldName(name); old != "" {
		return []string{name, old}
	}
	return []string{name}
}

// Warning is what a binary says when it reads a variable by its old name.
func Warning(old, name string) string { return old + " is deprecated: set " + name }

// Env reads variables by their new names, and by the old name when the new one is unset or empty, saying so once
// per variable.
type Env struct {
	lookup  func(string) string
	out     io.Writer
	program string

	mu     sync.Mutex
	warned map[string]bool
}

// NewEnv is an Env over lookup that warns on out, each line starting with the program's name.
func NewEnv(lookup func(string) string, out io.Writer, program string) *Env {
	return &Env{lookup: lookup, out: out, program: program, warned: map[string]bool{}}
}

// Getenv is the variable's value: the new name's, else the old name's, with a warning the first time.
func (e *Env) Getenv(name string) string {
	if value := e.lookup(name); value != "" {
		return value
	}
	old := OldName(name)
	if old == "" {
		return ""
	}
	value := e.lookup(old)
	if value != "" {
		e.warn(old, name)
	}
	return value
}

func (e *Env) warn(old, name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.warned[old] || e.out == nil {
		return
	}
	e.warned[old] = true
	_, _ = fmt.Fprintf(e.out, "%s: %s\n", e.program, Warning(old, name))
}

// Wrap is NewEnv(lookup, out, program).Getenv, for a caller that is handed its environment as a function.
func Wrap(lookup func(string) string, out io.Writer, program string) func(string) string {
	if lookup == nil {
		lookup = os.Getenv
	}
	return NewEnv(lookup, out, program).Getenv
}

var process = sync.OnceValue(func() *Env { return NewEnv(os.Getenv, os.Stderr, filepath.Base(os.Args[0])) })

// Getenv reads the process's environment as Env does, warning on standard error.
func Getenv(name string) string { return process().Getenv(name) }

// NewName is the name a variable of an old prefix has now, empty for a name with none of them. The old prefixes
// overlap (LAB_CONSOLE_ starts with LAB_), so the longest is tried first.
func NewName(old string) string {
	for _, p := range prefixes {
		if rest, ok := strings.CutPrefix(old, p[1]); ok && rest != "" {
			return p[0] + rest
		}
	}
	return ""
}

// OldMarker is the header that the setup of the binary's old name wrote in place of marker ("Written by labd setup"
// for "Written by atcd setup"), so that setup and teardown own a file the old setup wrote. It is empty for any
// other marker.
func OldMarker(marker string) string {
	for _, w := range [][2]string{{"atc-tower setup", "lab-console setup"}, {"atcd setup", "labd setup"}} {
		if before, ok := strings.CutSuffix(marker, w[0]); ok {
			return before + w[1]
		}
	}
	return ""
}
