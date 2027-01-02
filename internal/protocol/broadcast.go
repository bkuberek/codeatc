package protocol

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// The owner's broadcasts and a session's conversation with the owner (messaging.md, "Owner broadcasts" and
// "Conversation with a session"; console-api.md, "Broadcasts"). They are routes of the owner's browser only: no
// route of atcd's local socket and no MCP tool carries them.
const (
	// PathBroadcasts lists the owner's broadcasts (GET), sends one (POST), and with "/{id}" reads one (GET).
	PathBroadcasts = "/v1/broadcasts"
	// PathBroadcastPreview resolves a selection and stores nothing.
	PathBroadcastPreview = PathBroadcasts + "/preview"
	// PathSessionMessages is a session's conversation with the owner, by lane ID or handle.
	PathSessionMessages = "/v1/sessions/{lane_id}/messages"
)

// The limits of an owner broadcast (messaging.md, "Guards").
const (
	// MaxBroadcastRecipients is how many sessions one broadcast reaches.
	MaxBroadcastRecipients = 50
	// MaxBroadcastsPerWindow is how many broadcasts the owner sends in BroadcastRateWindow.
	MaxBroadcastsPerWindow = 30
	// BroadcastRateWindow is the window of MaxBroadcastsPerWindow.
	BroadcastRateWindow = time.Hour
)

// CodeRecipientsChanged refuses a broadcast whose confirmed recipients are no longer the sessions that would receive.
const CodeRecipientsChanged = "recipients_changed"

// The role filters of a broadcast's selection.
const (
	BroadcastRoleAll          = "all"
	BroadcastRoleCoordinators = "coordinators"
	BroadcastRoleWorkers      = "workers"
	BroadcastRoleRoles        = "roles"
	BroadcastRoleDriven       = "driven"
)

// The codes of a session a broadcast skips.
const (
	// SkipNotStarted is a session whose launch no machine has started.
	SkipNotStarted = "not_started"
	// SkipNoRoute is a live session no delivery route reaches.
	SkipNoRoute = "no_route"
	// SkipEnded is a chosen session that has ended.
	SkipEnded = "ended"
	// SkipNotFound is a chosen lane ID or handle that names no session.
	SkipNotFound = "not_found"
)

// broadcastStates are the states a filter may name: the live discovery states. No message can be meant for a
// pending launch or an ended session.
var broadcastStates = []string{StateStarting, StateWorking, StateWaitingForInput, StateIdle}

// maxLaneRef bounds a chosen lane ID or handle.
const maxLaneRef = 64

// BroadcastSelect is which sessions a broadcast is for: a filter, or chosen sessions (Lanes), never both. Empty
// strings and empty lists are an absent field.
type BroadcastSelect struct {
	Role     string `json:"role,omitempty"`
	RoleSlug string `json:"role_slug,omitempty"`
	Project  string `json:"project,omitempty"`
	// Stream is a stream of Project, by slug: only its sessions (messaging.md, "Owner broadcasts").
	Stream        string   `json:"stream,omitempty"`
	Machine       string   `json:"machine,omitempty"`
	States        []string `json:"states,omitempty"`
	IncludeNested bool     `json:"include_nested,omitempty"`
	Lanes         []string `json:"lanes,omitempty"`
}

// Chosen says the selection names sessions instead of filtering them.
func (s BroadcastSelect) Chosen() bool { return len(s.Lanes) > 0 }

// Validate checks what no console state is needed for.
func (s BroadcastSelect) Validate() error {
	if s.Chosen() {
		if s.Role != "" || s.RoleSlug != "" || s.Project != "" || s.Stream != "" || s.Machine != "" || len(s.States) > 0 || s.IncludeNested {
			return errors.New("lanes goes with no other field of select")
		}
		if len(s.Lanes) > MaxBroadcastRecipients {
			return fmt.Errorf("lanes names 1 to %d sessions", MaxBroadcastRecipients)
		}
		seen := make(map[string]bool, len(s.Lanes))
		for _, lane := range s.Lanes {
			if lane == "" || len(lane) > maxLaneRef || strings.ContainsAny(lane, "\r\n\x00") {
				return errors.New("lanes are lane IDs or handles")
			}
			if seen[strings.ToUpper(lane)] {
				return errors.New("a session is named twice in lanes")
			}
			seen[strings.ToUpper(lane)] = true
		}
		return nil
	}
	switch s.Role {
	case "", BroadcastRoleAll, BroadcastRoleCoordinators, BroadcastRoleWorkers, BroadcastRoleRoles, BroadcastRoleDriven:
	default:
		return errors.New("role is all, coordinators, workers, roles or driven")
	}
	switch {
	case s.RoleSlug != "" && s.Role != BroadcastRoleRoles:
		return errors.New("role_slug goes with the role roles")
	case s.RoleSlug != "" && !ValidRoleSlug(s.RoleSlug):
		return errors.New("role_slug is a role's slug")
	case s.Stream != "" && s.Project == "":
		return errors.New("stream goes with the project it belongs to")
	case s.Stream != "" && !ValidStreamSlug(s.Stream):
		return errors.New("stream is a stream's slug")
	case len(s.Project) > 256 || len(s.Machine) > 256 || strings.ContainsAny(s.Project+s.Machine, "\r\n\x00"):
		return errors.New("project and machine are names or IDs")
	}
	for _, state := range s.States {
		if !oneOf(state, broadcastStates...) {
			return errors.New("states are starting, working, waiting_for_input and idle")
		}
	}
	return nil
}

// BroadcastSelectRecord is the selection as message.broadcast_sent keeps it: the names the owner gave, and what
// they resolved to.
type BroadcastSelectRecord struct {
	Role          string   `json:"role,omitempty"`
	RoleSlug      string   `json:"role_slug,omitempty"`
	ProjectID     string   `json:"project_id,omitempty"`
	Project       string   `json:"project,omitempty"`
	StreamID      string   `json:"stream_id,omitempty"`
	Stream        string   `json:"stream,omitempty"`
	MachineID     string   `json:"machine_id,omitempty"`
	Machine       string   `json:"machine,omitempty"`
	States        []string `json:"states,omitempty"`
	IncludeNested bool     `json:"include_nested,omitempty"`
	Lanes         []string `json:"lanes,omitempty"`
}

// Select is the record as the owner reads it: the project's slug and the machine's name.
func (r BroadcastSelectRecord) Select() BroadcastSelect {
	return BroadcastSelect{
		Role: r.Role, RoleSlug: r.RoleSlug, Project: r.Project, Stream: r.Stream, Machine: r.Machine, States: r.States,
		IncludeNested: r.IncludeNested, Lanes: r.Lanes,
	}
}

// BroadcastPreviewRequest is the body of PathBroadcastPreview.
type BroadcastPreviewRequest struct {
	Select BroadcastSelect `json:"select"`
}

// BroadcastRecipient is a session that would receive a broadcast.
type BroadcastRecipient struct {
	LaneID   string `json:"lane_id"`
	Handle   string `json:"handle"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	Project  string `json:"project,omitempty"`
	Machine  string `json:"machine"`
	Provider string `json:"provider"`
	State    string `json:"state"`
	Route    string `json:"route,omitempty"`
	// Paused says the session's project is paused: it receives, because a pause holds what its sessions send.
	Paused bool `json:"paused,omitempty"`
	// Unreachable says the session's machine is: its message waits, queued, for the machine until it expires.
	Unreachable bool `json:"unreachable,omitempty"`
}

// BroadcastSkipped is a session a broadcast does not message, with a code and a sentence.
type BroadcastSkipped struct {
	// LaneID is the session's lane ID, or the text the request gave for a SkipNotFound.
	LaneID string `json:"lane_id"`
	Handle string `json:"handle,omitempty"`
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// BroadcastRate says how many broadcasts the owner sent in the window and, at the limit, when the next may go.
type BroadcastRate struct {
	Used         int   `json:"used"`
	Max          int   `json:"max"`
	RetryAfterMs int64 `json:"retry_after_ms"`
}

// BroadcastPreview is the answer of PathBroadcastPreview, and the preview a refused send carries.
type BroadcastPreview struct {
	Recipients []BroadcastRecipient `json:"recipients"`
	Skipped    []BroadcastSkipped   `json:"skipped"`
	Count      int                  `json:"count"`
	Cap        int                  `json:"cap"`
	OverCap    bool                 `json:"over_cap"`
	HandsOff   bool                 `json:"hands_off"`
	Rate       BroadcastRate        `json:"rate"`
}

// BroadcastRequest is the body of POST PathBroadcasts.
type BroadcastRequest struct {
	// ID is a ULID the browser makes for the broadcast and keeps for every try. It becomes the broadcast_id.
	ID     string          `json:"id"`
	Select BroadcastSelect `json:"select"`
	// Recipients are the lane IDs of the preview the owner confirmed.
	Recipients  []string `json:"recipients"`
	Body        string   `json:"body"`
	Kind        string   `json:"kind,omitempty"`
	ExpiresInMs int64    `json:"expires_in_ms,omitempty"`
	Attachments []string `json:"attachments,omitempty"`
	// ReplyTo is refused: a broadcast answers nothing.
	ReplyTo string `json:"reply_to,omitempty"`
}

// maxConfirmed bounds the confirmed recipients, which may run past the cap of a send the console then refuses.
const maxConfirmed = 1000

// Refusal checks what no console state is needed for: too_large for a body over the limit, invalid for anything else.
// It is nil for a request that passes.
func (r BroadcastRequest) Refusal() *Error {
	switch {
	case !ValidULID(r.ID):
		return Invalid("id is a ULID the browser makes for this broadcast")
	case r.ReplyTo != "":
		return Invalid("a broadcast replies to nothing")
	case r.Kind != "" && !oneOf(r.Kind, MessageInstruction, MessageNotice):
		return Invalid("kind is instruction or notice")
	case len(r.Recipients) == 0 || len(r.Recipients) > maxConfirmed:
		return Invalid("recipients are the lane IDs of the sessions the owner confirmed")
	}
	seen := make(map[string]bool, len(r.Recipients))
	for _, lane := range r.Recipients {
		if !ValidULID(lane) || seen[lane] {
			return Invalid("recipients are lane IDs, each named once")
		}
		seen[lane] = true
	}
	if err := r.Select.Validate(); err != nil {
		return Invalid("%s", err)
	}
	// The message part is checked as a send's, to the owner's own address, which any send accepts in form.
	return SendBody{Body: r.Body, To: AddressOwner, Kind: r.Kind, ExpiresInMs: r.ExpiresInMs, Attachments: r.Attachments}.Refusal()
}

// BroadcastReply is the answer of POST PathBroadcasts.
type BroadcastReply struct {
	BroadcastID string             `json:"broadcast_id"`
	Messages    []SentMessage      `json:"messages"`
	Skipped     []BroadcastSkipped `json:"skipped,omitempty"`
	Redacted    bool               `json:"redacted,omitempty"`
	Attached    int                `json:"attached,omitempty"`
	// Duplicate says the console already held this broadcast: it was a retry.
	Duplicate bool `json:"duplicate,omitempty"`
}

// BroadcastSent is the data of message.broadcast_sent: what a broadcast was, and never its body or a file's name.
type BroadcastSent struct {
	Select BroadcastSelectRecord `json:"select"`
	// Recipients are the lane IDs, and MessageIDs their rows, in the same order.
	Recipients []string           `json:"recipients"`
	MessageIDs []string           `json:"message_ids"`
	Skipped    []BroadcastSkipped `json:"skipped,omitempty"`
	Kind       string             `json:"kind"`
	// BodyBytes is the size of the body after redaction.
	BodyBytes int   `json:"body_bytes"`
	Attached  int   `json:"attached,omitempty"`
	Redacted  bool  `json:"redacted,omitempty"`
	ExpiresAt int64 `json:"expires_at"`
}

// PathSessionDigest is the owner's Deliver now (messaging.md, "Digest"): POST flushes the messages the console holds
// for a coordinator's digest, and answers {"digest_id", "held"}: the digest's ID, null when nothing was held, and
// what is still held, 0.
const PathSessionDigest = "/v1/sessions/{lane_id}/digest"
