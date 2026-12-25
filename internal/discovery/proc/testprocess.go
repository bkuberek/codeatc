package proc

import (
	"context"
	"path/filepath"
	"strings"
)

// Production excludes test providers without changing the process source used by
// launch management or explicitly supplied integration fixtures.
func Production() Source { return testFiltered{Source: System()} }

type testFiltered struct{ Source }

func (s testFiltered) Table(ctx context.Context) (*Table, error) {
	table, err := s.Source.Table(ctx)
	if err != nil {
		return nil, err
	}
	reader, ok := s.Source.(interface {
		TestProcess(context.Context, int) bool
	})
	if !ok {
		return table, nil
	}
	excluded := map[int]bool{}
	for _, p := range table.All() {
		if (p.Comm == "claude" || p.Comm == "codex" || p.Comm == "node") && reader.TestProcess(ctx, p.PID) {
			excluded[p.PID] = true
			for _, pid := range table.Descendants(p.PID) {
				excluded[pid] = true
			}
		}
	}
	var kept []Proc
	for _, p := range table.All() {
		if !excluded[p.PID] {
			kept = append(kept, p)
		}
	}
	return NewTable(kept), nil
}

// TestEnvironment inspects only marker names and the socket field, never values
// of other environment variables. Both NUL-delimited procfs and ps output work.
func TestEnvironment(environment string) bool {
	for _, entry := range strings.FieldsFunc(environment, func(r rune) bool { return r == 0 || r == ' ' || r == '\n' }) {
		if strings.HasPrefix(entry, "ATC_FAKE_AGENT=") {
			return true
		}
		if tmux, ok := strings.CutPrefix(entry, "TMUX="); ok {
			socket, _, _ := strings.Cut(tmux, ",")
			name := filepath.Base(socket)
			if name == "labtest" || name == "queue-launch" || strings.HasPrefix(name, "lab-test-") {
				return true
			}
		}
	}
	return false
}
