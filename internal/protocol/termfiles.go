package protocol

import (
	"errors"
	"time"
)

// File deliveries (release F4, terminal.md, "Files from the browser"): the owner's files from the terminal page,
// fetched by atcd and typed as paths at the prompt of a session's or a machine terminal's pane.

// FeatureTerminalFiles: the file_deliveries item (terminal.md, "Files from the browser").
const FeatureTerminalFiles = "terminal_files"

// The owner's routes of file deliveries.
const (
	PatternSessionFiles  = "POST /v1/sessions/{lane_id}/files"
	PatternTerminalFiles = "POST /v1/terminals/{terminal_id}/files"
	PatternFileDelivery  = "GET /v1/file-deliveries/{id}"
)

// The error codes of file deliveries.
const (
	CodeTerminalFilesUnsupported = "terminal_files_unsupported"
	CodeDeliveryIDConflict       = "delivery_id_conflict"
)

// The limits of a file delivery.
const (
	// FileDeliveryExpiry is how long a delivery waits for its machine's atcd.
	FileDeliveryExpiry = 2 * time.Minute
	// MaxFileDeliveryDetail is the longest detail of terminal.files_failed.
	MaxFileDeliveryDetail = 512
)

// The states of a file delivery, and the codes of terminal.files_failed.
const (
	DeliveryPending   = "pending"
	DeliveryDelivered = "delivered"
	DeliveryFailed    = "failed"

	DeliveryExpired     = "expired"
	DeliveryFetchFailed = "fetch_failed"
	DeliveryNoPane      = "no_pane"
	DeliveryTypeFailed  = "type_failed"
)

// The events of file deliveries.
const (
	EventTerminalFilesRequested = "terminal.files_requested"
	EventTerminalFilesDelivered = "terminal.files_delivered"
	EventTerminalFilesFailed    = "terminal.files_failed"
)

// FileDeliveryItem asks atcd to fetch the files of a delivery and type their paths into a pane: the pane of a
// session (LaneID and Generation) or of a machine terminal (TerminalID), named as a relay names it.
type FileDeliveryItem struct {
	DeliveryID  string       `json:"delivery_id"`
	TerminalID  string       `json:"terminal_id,omitempty"`
	LaneID      string       `json:"lane_id,omitempty"`
	Generation  int          `json:"generation,omitempty"`
	TmuxSocket  string       `json:"tmux_socket,omitempty"`
	TmuxConsole bool         `json:"tmux_console,omitempty"`
	TmuxTarget  string       `json:"tmux_target,omitempty"`
	Files       []Attachment `json:"files"`
	ExpiresAt   int64        `json:"expires_at"`
}

// Validate checks the item: one pane, 1 to MaxAttachments files, each as a message's.
func (f FileDeliveryItem) Validate() error {
	switch {
	case !ValidULID(f.DeliveryID):
		return errors.New("delivery_id is a ULID")
	case f.ExpiresAt < 1:
		return errors.New("expires_at is epoch milliseconds")
	case (f.LaneID == "") == (f.TerminalID == ""):
		return errors.New("a file delivery names a lane or a terminal")
	case f.LaneID != "" && (!ValidULID(f.LaneID) || f.Generation < 1):
		return errors.New("a file delivery to a session names a lane ULID and its generation")
	case f.TerminalID != "" && (!ValidULID(f.TerminalID) || f.Generation != 0):
		return errors.New("a file delivery to a terminal names a terminal ULID and no generation")
	case !f.TmuxConsole && (f.TmuxSocket == "" || f.TmuxTarget == ""):
		return errors.New("a pane on another tmux server names its socket and target")
	case len(f.Files) < 1 || len(f.Files) > MaxAttachments:
		return errors.New("a file delivery carries 1 to 5 files")
	}
	for _, a := range f.Files {
		if err := a.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// FileDeliveryEvent is implemented by the payloads atcd uploads about a delivery. Their subject is the event's
// lane, or else the terminal they name.
type FileDeliveryEvent interface {
	DeliveryRef() (deliveryID, terminalID string)
}

// TerminalFilesRequested is the data of terminal.files_requested, which the console writes for the owner.
type TerminalFilesRequested struct {
	DeliveryID string `json:"delivery_id"`
	MachineID  string `json:"machine_id"`
	LaneID     string `json:"lane_id,omitempty"`
	Generation int    `json:"generation,omitempty"`
	TerminalID string `json:"terminal_id,omitempty"`
	FileCount  int    `json:"file_count"`
	TotalBytes int64  `json:"total_bytes"`
}

// TerminalFilesDelivered is the data of terminal.files_delivered: atcd typed the paths. It names no file.
type TerminalFilesDelivered struct {
	DeliveryID string `json:"delivery_id"`
	TerminalID string `json:"terminal_id,omitempty"`
	FileCount  int    `json:"file_count"`
	TotalBytes int64  `json:"total_bytes"`
}

// DeliveryRef is the delivery the event is about, and its terminal.
func (t TerminalFilesDelivered) DeliveryRef() (string, string) { return t.DeliveryID, t.TerminalID }

// Validate requires the delivery and its counts.
func (t TerminalFilesDelivered) Validate() error {
	switch {
	case !ValidULID(t.DeliveryID):
		return errors.New("delivery_id is a ULID")
	case t.TerminalID != "" && !ValidULID(t.TerminalID):
		return errors.New("terminal_id is a ULID")
	case t.FileCount < 1 || t.FileCount > MaxAttachments || t.TotalBytes < 1:
		return errors.New("file_count is 1 to 5 and total_bytes positive")
	}
	return nil
}

// TerminalFilesFailed is the data of terminal.files_failed. Detail never names a path.
type TerminalFilesFailed struct {
	DeliveryID string `json:"delivery_id"`
	TerminalID string `json:"terminal_id,omitempty"`
	Code       string `json:"code"`
	Detail     string `json:"detail,omitempty"`
}

// DeliveryRef is the delivery the event is about, and its terminal.
func (t TerminalFilesFailed) DeliveryRef() (string, string) { return t.DeliveryID, t.TerminalID }

// Validate requires the delivery and a known code.
func (t TerminalFilesFailed) Validate() error {
	switch {
	case !ValidULID(t.DeliveryID):
		return errors.New("delivery_id is a ULID")
	case t.TerminalID != "" && !ValidULID(t.TerminalID):
		return errors.New("terminal_id is a ULID")
	case !oneOf(t.Code, DeliveryExpired, DeliveryFetchFailed, DeliveryNoPane, DeliveryTypeFailed):
		return errors.New("code is not a file delivery failure code")
	case len(t.Detail) > MaxFileDeliveryDetail:
		return errors.New("detail is at most 512 bytes")
	}
	return nil
}
