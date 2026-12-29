package proc

import (
	"context"
	"strings"
)

// LaneEnvironment is the complete allowlist retained from a process environment.
type LaneEnvironment struct {
	LaneID     string
	Generation string
	Project    string
	Role       string
	// CodexHome is CODEX_HOME, and CodexHomeSet says the variable is present. Managed child cleanup uses it to tell
	// a lane's private Codex helper from the user's shared one.
	CodexHome    string
	CodexHomeSet bool
}

// LaneEnvironmentSource is optional; unreadable environments leave discovery unchanged.
type LaneEnvironmentSource interface {
	LaneEnvironment(context.Context, int) (LaneEnvironment, error)
}

// OwnerSource is optional: it reads the user a process runs as.
type OwnerSource interface {
	Owner(context.Context, int) (int, error)
}

// ParseLaneEnvironment copies only the managed lane allowlist, so retained
// metadata cannot keep the complete input environment buffer alive.
func ParseLaneEnvironment(data string) LaneEnvironment {
	var out LaneEnvironment
	for entry := range strings.SplitSeq(data, "\x00") {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case "ATC_LANE_ID":
			out.LaneID = strings.Clone(value)
		case "ATC_GENERATION":
			out.Generation = strings.Clone(value)
		case "ATC_PROJECT":
			out.Project = strings.Clone(value)
		case "ATC_ROLE":
			out.Role = strings.Clone(value)
		case "CODEX_HOME":
			out.CodexHome, out.CodexHomeSet = strings.Clone(value), true
		}
	}
	return out
}

func (s *testFiltered) LaneEnvironment(ctx context.Context, pid int) (LaneEnvironment, error) {
	if err := ctx.Err(); err != nil {
		return LaneEnvironment{}, err
	}
	s.mu.Lock()
	for key, observation := range s.decisions {
		if key.pid == pid && observation.laneKnown {
			s.mu.Unlock()
			return observation.lane, nil
		}
	}
	s.mu.Unlock()
	if reader, ok := s.Source.(LaneEnvironmentSource); ok {
		return reader.LaneEnvironment(ctx, pid)
	}
	return LaneEnvironment{}, ErrGone
}

// Owner forwards to the wrapped source.
func (s *testFiltered) Owner(ctx context.Context, pid int) (int, error) {
	if reader, ok := s.Source.(OwnerSource); ok {
		return reader.Owner(ctx, pid)
	}
	return 0, ErrGone
}
