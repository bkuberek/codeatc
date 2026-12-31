package protocol_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// specLines reads a spec of the repository as lines.
func specLines(t *testing.T, name string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "specs", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(raw), "\n")
}

var (
	backticked = regexp.MustCompile("`([^`]+)`")
	eventName  = regexp.MustCompile(`^[a-z_]+\.[a-z_]+$`)
)

// section returns the lines from the heading line to the next heading of the same or a higher level.
func section(lines []string, heading string) []string {
	level := len(heading) - len(strings.TrimLeft(heading, "#"))
	var out []string
	in := false
	for _, line := range lines {
		if strings.TrimSpace(line) == heading {
			in = true
			continue
		}
		if in && strings.HasPrefix(line, "#") {
			n := len(line) - len(strings.TrimLeft(line, "#"))
			if n <= level {
				break
			}
		}
		if in {
			out = append(out, line)
		}
	}
	return out
}

// firstCell returns the text of the first cell of a table row, and false for any other line.
func firstCell(line string) (string, bool) {
	if !strings.HasPrefix(line, "| ") {
		return "", false
	}
	cells := strings.Split(line, "|")
	if len(cells) < 3 {
		return "", false
	}
	return strings.TrimSpace(cells[1]), true
}

// The event types of the Go catalog and of the table in data-model.md are the same set.
func TestEventCatalogMatchesTheSpecTable(t *testing.T) {
	var fromSpec []string
	for _, line := range section(specLines(t, "data-model.md"), "## Event catalog") {
		cell, ok := firstCell(line)
		if !ok {
			continue
		}
		for _, match := range backticked.FindAllStringSubmatch(cell, -1) {
			if eventName.MatchString(match[1]) {
				fromSpec = append(fromSpec, match[1])
			}
		}
	}
	slices.Sort(fromSpec)
	fromSpec = slices.Compact(fromSpec)
	if len(fromSpec) == 0 {
		t.Fatal("no event types read from data-model.md")
	}
	if got := protocol.EventTypes(); !slices.Equal(got, fromSpec) {
		t.Errorf("Go catalog and data-model.md differ\nGo only: %v\nspec only: %v", diff(got, fromSpec), diff(fromSpec, got))
	}
}

func diff(a, b []string) []string {
	var out []string
	for _, s := range a {
		if !slices.Contains(b, s) {
			out = append(out, s)
		}
	}
	return out
}

// Each error code of the spec's table travels with the status the table names.
func TestErrorStatusesMatchTheSpecTable(t *testing.T) {
	checked := 0
	for _, line := range section(specLines(t, "worker-protocol.md"), "## Common rules") {
		cells := strings.Split(line, "|")
		if len(cells) < 4 {
			continue
		}
		status, err := strconv.Atoi(strings.TrimSpace(cells[1]))
		if err != nil {
			continue
		}
		for _, match := range backticked.FindAllStringSubmatch(cells[2], -1) {
			code := match[1]
			if got := protocol.StatusOf(code); got != status {
				t.Errorf("code %s: spec says %d, StatusOf says %d", code, status, got)
			}
			checked++
		}
	}
	if checked < 14 {
		t.Errorf("read only %d codes from the table", checked)
	}
}

// The text frame types of the Go decoders are the ones of the spec's table.
func TestRelayFrameTypesMatchTheSpecTable(t *testing.T) {
	var fromSpec []string
	for _, line := range section(specLines(t, "worker-protocol.md"), "## On-demand relay WebSocket") {
		cells := strings.Split(line, "|")
		if len(cells) < 4 || (!strings.Contains(cells[1], "to `atcd`") && !strings.Contains(cells[1], "to console")) {
			continue
		}
		for _, match := range backticked.FindAllStringSubmatch(cells[2], -1) {
			fromSpec = append(fromSpec, match[1])
		}
	}
	want := []string{
		protocol.FrameResize, protocol.FrameSize, protocol.FrameExit, protocol.FrameScreen, protocol.FrameLane, protocol.FrameInput,
		protocol.FrameScrollback, protocol.FrameScrollbackResult, protocol.FrameAck, protocol.FrameError, protocol.FrameSummary,
		protocol.FrameRefresh, protocol.FrameItem, protocol.FrameWorkSnapshot, protocol.FrameItemResult, protocol.FrameFolderCheck,
		protocol.FrameRoots, protocol.FrameRootsResult, protocol.FrameList, protocol.FrameListResult, protocol.FrameRead,
		protocol.FrameFileHead, protocol.FrameFileChunk, protocol.FrameProvidersResult, protocol.FrameLoginPrompt,
		protocol.FrameLoginCode, protocol.FrameLoginCancel, protocol.FrameLoginResult, protocol.FrameCloneProgress, protocol.FrameCloneResult,
		protocol.FrameCommandEnter,
	}
	slices.Sort(fromSpec)
	slices.Sort(want)
	if !slices.Equal(fromSpec, want) {
		t.Errorf("frame types differ: spec %v, Go %v", fromSpec, want)
	}
}
