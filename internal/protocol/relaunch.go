package protocol

import (
	"errors"
	"fmt"
	"strings"
)

// PatternLabRelaunch is the route atcd forwards atc_relaunch to: a coordinator starts the next generation of an ended
// worker it launched, resuming its conversation or not (coordinators.md, "How the console applies this", Relaunch).
const PatternLabRelaunch = "POST /v1/machines/{id}/relaunches"

// MaxLaunchPrompt is the longest opening prompt of a launch or a relaunch, in bytes.
const MaxLaunchPrompt = 256 << 10

// LabRelaunch is what `atc_relaunch` asks for. The lane's launch options carry over: the tool takes none.
type LabRelaunch struct {
	// LaunchID makes the request idempotent; the tool makes one per call.
	LaunchID string `json:"launch_id,omitempty"`
	// LaneID is the worker's lane ID or handle.
	LaneID string `json:"lane_id"`
	// Resume continues the last generation's conversation.
	Resume bool `json:"resume,omitempty"`
	// Prompt is the opening prompt. Absent, a resume sends none and a plain relaunch repeats the last one.
	Prompt *string `json:"prompt,omitempty"`
	// ExpiresInMs is how long the launch may wait for the machine: 10 minutes by default.
	ExpiresInMs int64 `json:"expires_in_ms,omitempty"`
}

// Validate checks what no console state is needed for.
func (l LabRelaunch) Validate() error {
	switch {
	case l.LaunchID != "" && !ValidULID(l.LaunchID):
		return errors.New("launch_id is a ULID")
	case !ValidLaneRef(l.LaneID):
		return errors.New("lane_id is the lane ID or the handle of the worker to relaunch")
	case l.ExpiresInMs < 0:
		return errors.New("expires_in_ms is a positive number of milliseconds")
	case l.Prompt != nil && len(*l.Prompt) > MaxLaunchPrompt:
		return fmt.Errorf("the prompt is longer than %d bytes", MaxLaunchPrompt)
	case l.Prompt != nil && strings.ContainsRune(*l.Prompt, 0):
		return errors.New("the prompt holds a null character")
	}
	return nil
}

// LabRelaunchRequest is the body of PatternLabRelaunch.
type LabRelaunchRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	LabRelaunch
}

// Validate checks the request.
func (r LabRelaunchRequest) Validate() error {
	if err := validCaller(r.Epoch, r.From); err != nil {
		return err
	}
	return r.LabRelaunch.Validate()
}
