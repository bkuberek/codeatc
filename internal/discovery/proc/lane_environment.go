package proc

import (
	"context"
	"strings"
)

// LaneEnvironment is the complete allowlist retained from a process environment.
type LaneEnvironment struct {
	LaneID  string
	Project string
	Role    string
}

// LaneEnvironmentSource is optional; unreadable environments leave discovery unchanged.
type LaneEnvironmentSource interface {
	LaneEnvironment(context.Context, int) (LaneEnvironment, error)
}

// ParseLaneEnvironment discards every entry except the three managed lane keys.
func ParseLaneEnvironment(data string) LaneEnvironment {
	var out LaneEnvironment
	for entry := range strings.SplitSeq(data, "\x00") {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case "ATC_LANE_ID":
			out.LaneID = value
		case "ATC_PROJECT":
			out.Project = value
		case "ATC_ROLE":
			out.Role = value
		}
	}
	return out
}

func (s testFiltered) LaneEnvironment(ctx context.Context, pid int) (LaneEnvironment, error) {
	if reader, ok := s.Source.(LaneEnvironmentSource); ok {
		return reader.LaneEnvironment(ctx, pid)
	}
	return LaneEnvironment{}, ErrGone
}

// ParsePSLaneEnvironment removes the argument prefix before inspecting ps assignments.
// A changed command line or unavailable suffix yields no attribution.
func ParsePSLaneEnvironment(command, args string) LaneEnvironment {
	suffix, ok := strings.CutPrefix(strings.TrimSpace(command), strings.TrimSpace(args))
	if !ok || suffix == "" || (suffix[0] != ' ' && suffix[0] != '\t') {
		return LaneEnvironment{}
	}
	return ParseLaneEnvironment(strings.Join(strings.Fields(suffix), "\x00"))
}
