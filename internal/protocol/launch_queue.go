package protocol

import (
	"errors"
	"time"
)

// Queue policy block codes also describe the scope of a waiting entry.
const (
	BlockProjectPolicy    = "project_policy"
	BlockApprovalRequired = CodeApprovalRequired
)

// QueueTTL validates the opt-in launch waiting period.
func QueueTTL(queue bool, ttl string) (time.Duration, error) {
	if !queue {
		if ttl != "" {
			return 0, errors.New("ttl requires queue")
		}
		return 0, nil
	}
	if ttl == "" {
		return 30 * time.Minute, nil
	}
	d, err := time.ParseDuration(ttl)
	if err != nil || d < time.Minute || d > 24*time.Hour {
		return 0, errors.New("ttl is a duration from 1m to 24h")
	}
	return d, nil
}

// QueueEntry is a public queue listing; opening prompts stay in private launch storage.
type QueueEntry struct {
	ID              string        `json:"id"`
	LaunchID        string        `json:"launch_id"`
	ProjectID       string        `json:"project_id"`
	MachineID       *string       `json:"machine_id"`
	Machine         string        `json:"machine"`
	Label           string        `json:"label"`
	RequestedByKind string        `json:"requested_by_kind"`
	RequestedByID   string        `json:"requested_by_id"`
	RequestedBy     string        `json:"requested_by"`
	CreatedAt       int64         `json:"created_at"`
	ExpiresAt       int64         `json:"expires_at"`
	LastReasons     []LaunchBlock `json:"last_reasons"`
}

// LabQueue lists or cancels launches. A coordinator's project is implicit.
type LabQueue struct {
	Project string `json:"project,omitempty"`
	Machine string `json:"machine,omitempty"`
	ID      string `json:"id,omitempty"`
}

// LabQueueRequest carries the daemon's authenticated caller.
type LabQueueRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	LabQueue
}

// Validate checks the forwarded identity and cancellation ID.
func (r LabQueueRequest) Validate() error {
	if err := validCaller(r.Epoch, r.From); err != nil {
		return err
	}
	if r.ID != "" && !ValidULID(r.ID) {
		return errors.New("id is a queue ULID")
	}
	return nil
}

// QueueReply is shared by queue list and cancellation tools.
type QueueReply struct {
	Entries  []QueueEntry `json:"entries"`
	ID       string       `json:"id,omitempty"`
	Canceled bool         `json:"canceled,omitempty"`
}

const PatternLabQueue = "POST /v1/machines/{id}/launch-queue"

// LaunchQueueEvent excludes opening prompts from the event log.
type LaunchQueueEvent struct {
	QueueID   string        `json:"queue_id"`
	LaunchID  string        `json:"launch_id,omitempty"`
	MachineID *string       `json:"machine_id,omitempty"`
	ExpiresAt int64         `json:"expires_at,omitempty"`
	Reason    string        `json:"reason,omitempty"`
	LaneID    *string       `json:"lane_id,omitempty"`
	Reasons   []LaunchBlock `json:"reasons,omitempty"`
}
