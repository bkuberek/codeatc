package protocol

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// The routes of messaging (messaging.md, "Sending"; worker-protocol.md, "Messages"). The machine routes carry
// the daemon's Bearer credential; the POST carries the epoch in its body, the GET in the Lab-Epoch header. The
// owner routes are the browser's (console-api.md).
const (
	// PatternSendMessage is the route atcd forwards a send to, on behalf of a session or the owner.
	PatternSendMessage = "POST /v1/machines/{id}/messages"
	// PatternDirectory is the route atcd reads the addresses of the live sessions from.
	PatternDirectory = "GET /v1/machines/{id}/directory"

	// PathOwnerMessages is where the owner posts a message and reads one back (POST, and GET with an ID).
	PathOwnerMessages = "/v1/messages"
	// PathInbox is the owner's inbox.
	PathInbox = "/v1/inbox"
	// PathThreads lists threads, and PathThreads + "/{id}" reads one.
	PathThreads = "/v1/threads"
	// PathOwnerDirectory is the directory of addresses for the browser.
	PathOwnerDirectory = "/v1/directory"
	// PathInboxRead marks messages of the owner's inbox read.
	PathInboxRead = "/v1/inbox/read"
	// PathInboxMark closes messages of the owner's inbox without a reply: answered elsewhere, or dismissed.
	PathInboxMark = "/v1/inbox/mark"
	// PathInboxReply sends the owner's one answer to several messages of the inbox that one session sent.
	PathInboxReply = "/v1/inbox/reply"
)

// The ways the owner closes a message of the inbox without a reply (PathInboxMark).
const (
	// InboxAnswered says the owner answered elsewhere, such as in the session's terminal.
	InboxAnswered = "answered"
	// InboxDismissed says the message needs no answer.
	InboxDismissed = "dismissed"
)

// What PathInboxMark did to one message.
const (
	InboxMarked    = "marked"    // it awaited the owner, and is replied now
	InboxUnchanged = "unchanged" // it was replied already; nothing was written
	InboxSkipped   = "skipped"   // it does not await the owner: a notice of the console, or the request of a pending approval
	InboxNotFound  = "not_found" // no message of the inbox has the ID
)

// The sizes of the owner's inbox actions.
const (
	// MaxInboxMark is how many messages one PathInboxMark names.
	MaxInboxMark = 100
	// MaxInboxReply is how many messages one answer of PathInboxReply names.
	MaxInboxReply = 50
)

// InboxMark is the body of PathInboxMark.
type InboxMark struct {
	// IDs are the messages, 1 to MaxInboxMark of them; a repeated ID counts once.
	IDs []string `json:"ids"`
	// As is InboxAnswered or InboxDismissed.
	As string `json:"as"`
}

// Validate checks what no console state is needed for.
func (m InboxMark) Validate() error {
	if m.As != InboxAnswered && m.As != InboxDismissed {
		return fmt.Errorf("as is %s or %s", InboxAnswered, InboxDismissed)
	}
	return validInboxIDs(m.IDs, MaxInboxMark)
}

// InboxMarkResult is what PathInboxMark did to one message: InboxMarked, InboxUnchanged, InboxSkipped or
// InboxNotFound.
type InboxMarkResult struct {
	ID     string `json:"id"`
	Result string `json:"result"`
}

// InboxMarkReply is the answer of PathInboxMark: a result for each message, in the order of the request, and how
// many moved to replied.
type InboxMarkReply struct {
	Results []InboxMarkResult `json:"results"`
	Marked  int               `json:"marked"`
}

// InboxReply is the body of PathInboxReply: the owner's one answer to several messages of the inbox from one
// session.
type InboxReply struct {
	IncludeNotes bool `json:"include_notes,omitempty"`
	// ID is a ULID the browser generates, so that a retry sends once.
	ID string `json:"id,omitempty"`
	// IDs are the messages the answer answers, 1 to MaxInboxReply of them; a repeated ID counts once.
	IDs []string `json:"ids"`
	// Body is the owner's text. The console puts the line that names the messages before it.
	Body string `json:"body"`
	// Attachments are the IDs of the owner's uploads, as in a send.
	Attachments []string `json:"attachments,omitempty"`
}

// Validate checks what no console state is needed for.
func (b InboxReply) Validate() error {
	switch {
	case b.ID != "" && !ValidULID(b.ID):
		return errors.New("id is a ULID")
	case strings.TrimSpace(b.Body) == "":
		return errors.New("body is not empty")
	}
	if err := validInboxIDs(b.IDs, MaxInboxReply); err != nil {
		return err
	}
	return validAttachmentIDs(b.Attachments)
}

// InboxReplyReply is the answer of PathInboxReply: the answer of the send, and the messages the answer answers,
// oldest first, as its first line names them.
type InboxReplyReply struct {
	SendReply
	Answers []string `json:"answers"`
}

// AnswersLine is the first line of the owner's answer to several messages: their IDs, in full.
func AnswersLine(ids []string) string { return "Answers " + strings.Join(ids, ", ") }

func validInboxIDs(ids []string, most int) error {
	if len(ids) == 0 || len(ids) > most {
		return fmt.Errorf("ids names 1 to %d messages", most)
	}
	for _, id := range ids {
		if !ValidULID(id) {
			return errors.New("ids are message IDs")
		}
	}
	return nil
}

// The bounds of a message's lifetime (messaging.md, "Lifecycle"). A sender may shorten the default 24 hours
// or lengthen it to a week.
const (
	MinMessageExpiry     = time.Minute
	DefaultMessageExpiry = 24 * time.Hour
	MaxMessageExpiry     = 7 * 24 * time.Hour
	// MessageStaleAfter is how long a message may wait before the console flags it stale.
	MessageStaleAfter = 10 * time.Minute
)

// The address forms of messaging.md, "Addressing".
const (
	AddressLane        = "lane:"
	AddressName        = "name:"
	AddressCoordinator = "coordinator:"
	AddressProject     = "project:"
	AddressOwner       = "owner"
	// AddressConsole is the console itself, which a session's reply to a notice of the console reaches (messaging.md,
	// "Replies to notices of the console"). It is where such a reply is stored, never an address a sender writes.
	AddressConsole = "console"
)

// SendBody is what a sender says: the part of a send that no sender identity changes. The local socket takes
// it as its request, the owner's browser posts it, and the daemon forwards it inside a SendRequest.
type SendBody struct {
	// IncludeNotes explicitly includes browser-owned drafts; other callers ignore it.
	IncludeNotes bool `json:"include_notes,omitempty"`

	Item string `json:"item,omitempty"`
	// ID is a ULID the sender generates, so that a retry sends once. The console makes one when it is absent.
	ID string `json:"id,omitempty"`
	// To is exactly one address. It may be empty only with ReplyTo, which then names the sender of the message
	// replied to; a reply to a notice of the console goes to the console from a session, and to the session the notice
	// is about from the owner (messaging.md, "Replies to notices of the console").
	To string `json:"to,omitempty"`
	// Body is plain text of 1 to MaxMessageBody bytes.
	Body string `json:"body"`
	// ReplyTo is the ID of the message this one answers. It joins that message's thread.
	ReplyTo string `json:"reply_to,omitempty"`
	// Kind is instruction, notice or answer. The default is answer for a reply and instruction otherwise.
	Kind string `json:"kind,omitempty"`
	// ExpiresInMs is how long the message may wait to be admitted; the default is 24 hours.
	ExpiresInMs int64 `json:"expires_in_ms,omitempty"`
	// Attachments are the IDs of files the same sender uploaded (PathOwnerAttachments, PatternUploadAttachments),
	// at most MaxAttachments. The console attaches them to the message it stores.
	Attachments []string `json:"attachments,omitempty"`
}

// Validate checks what no console state is needed for.
func (b SendBody) Validate() error {
	if err := CheckRequestItem(b.Item); err != nil {
		return err
	}
	switch {
	case b.ID != "" && !ValidULID(b.ID):
		return errors.New("id is a ULID")
	case b.To == "" && b.ReplyTo == "":
		return errors.New("a message names an address in to, or the message it answers in reply_to")
	case b.To != "" && !ValidAddressForm(b.To):
		return errors.New("to is lane:<id>, handle:<handle> or a bare handle, name:<name>[@<machine>], coordinator:<project>, <role>:<project>, project:<project> or owner")
	case b.ReplyTo != "" && !ValidULID(b.ReplyTo):
		return errors.New("reply_to is a message ID")
	case strings.TrimSpace(b.Body) == "":
		return errors.New("body is not empty")
	case len(b.Body) > MaxMessageBody:
		return fmt.Errorf("body is at most %d bytes", MaxMessageBody)
	case !utf8.ValidString(b.Body) || strings.ContainsRune(b.Body, 0):
		return errors.New("body is UTF-8 text with no null character")
	case b.Kind != "" && !oneOf(b.Kind, MessageInstruction, MessageNotice, MessageAnswer):
		return errors.New("kind is instruction, notice or answer")
	case b.ExpiresInMs != 0 && (b.ExpiresInMs < MinMessageExpiry.Milliseconds() || b.ExpiresInMs > MaxMessageExpiry.Milliseconds()):
		return errors.New("expires_in is from 1 minute to 7 days")
	}
	return validAttachmentIDs(b.Attachments)
}

// Refusal is Validate as the refusal a console or a daemon answers with: too_large for a body over the limit,
// which a sender can act on by writing a file instead, and invalid for anything else. It is nil for a body that
// passes.
func (b SendBody) Refusal() *Error {
	if err := CheckRequestItem(b.Item); err != nil {
		return err
	}
	if len(b.Body) > MaxMessageBody {
		return NewError(CodeTooLarge, "body is at most %d bytes, and this one is %d: write it to a file in the repository, or save it to Engram, and send a reference", MaxMessageBody, len(b.Body))
	}
	if err := b.Validate(); err != nil {
		return Invalid("%s", err)
	}
	return nil
}

// ValidAddressForm says whether a string has the shape of an address: a known form and a value after it, or a bare
// handle, which reads as handle:<address> (NormalizeAddress). Whether the value names something is the console's to
// say.
func ValidAddressForm(address string) bool {
	if address == AddressOwner {
		return true
	}
	if handle, ok := strings.CutPrefix(NormalizeAddress(address), AddressHandle); ok {
		return ValidHandle(handle) == nil
	}
	for _, prefix := range []string{AddressLane, AddressName, AddressCoordinator, AddressProject} {
		if value, ok := strings.CutPrefix(address, prefix); ok {
			return value != "" && len(value) <= 256 && !strings.ContainsAny(value, "\r\n\x00")
		}
	}
	// <role>:<project> (roles.md, "Addresses"): a role slug before the colon, which no other form has.
	if _, project, ok := SplitRoleAddress(address); ok {
		return len(project) <= 256 && !strings.ContainsAny(project, "\r\n\x00:")
	}
	return false
}

// NormalizeAddress reads an address with no ':' other than owner as handle:<address> (messaging.md, "Addressing": a
// bare handle), and leaves every other address as it is. A handle never holds ':' and is never owner, so the
// reading is never ambiguous.
func NormalizeAddress(address string) string {
	if address == AddressOwner || address == "" || strings.Contains(address, ":") {
		return address
	}
	return AddressHandle + address
}

// SendFrom is who the daemon says is sending. The daemon takes it from the socket's peer process; a session
// never chooses it.
type SendFrom struct {
	// Kind is session or owner.
	Kind string `json:"kind"`
	// LaneID and Generation name the session of a Kind session.
	LaneID     string `json:"lane_id,omitempty"`
	Generation int    `json:"generation,omitempty"`
}

// Validate checks the identity.
func (f SendFrom) Validate() error {
	switch f.Kind {
	case FromOwner:
		if f.LaneID != "" {
			return errors.New("the owner has no lane")
		}
	case FromSession:
		if !ValidULID(f.LaneID) {
			return errors.New("a session sender names its lane")
		}
	default:
		return errors.New("from.kind is session or owner")
	}
	return nil
}

// SendRequest is the body of PatternSendMessage.
type SendRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	SendBody
}

// Validate checks the request.
func (r SendRequest) Validate() error {
	if r.Epoch < 1 {
		return errors.New("epoch is the session's epoch")
	}
	if err := r.From.Validate(); err != nil {
		return err
	}
	return r.SendBody.Validate()
}

// SentMessage is one stored message of a send: one recipient.
type SentMessage struct {
	ID string `json:"id"`
	// To is the recipient as an address: lane:<id>, owner, or console for a reply to a notice of the console.
	To     string `json:"to"`
	LaneID string `json:"lane_id,omitempty"`
	State  string `json:"state"`
	// ExpiresAt is epoch milliseconds, 0 for a message to the owner or the console, which never expires.
	ExpiresAt int64 `json:"expires_at,omitempty"`
}

// SkippedRecipient is a session of a project broadcast that the console did not message, and why.
type SkippedRecipient struct {
	LaneID string `json:"lane_id"`
	Reason string `json:"reason"`
}

// SendReply says what a send stored.
type SendReply struct {
	ThreadID    string             `json:"thread_id"`
	BroadcastID string             `json:"broadcast_id,omitempty"`
	Messages    []SentMessage      `json:"messages"`
	Skipped     []SkippedRecipient `json:"skipped,omitempty"`
	// Redacted says the console replaced text that looked like a credential before it stored the body.
	Redacted bool `json:"redacted,omitempty"`
	// Duplicate says the console already held this message: it was a retry.
	Duplicate bool `json:"duplicate,omitempty"`
	// Attached is how many files the message carries.
	Attached int `json:"attached,omitempty"`
}

// DirectorySession is one live session as a sender sees it among the addresses it can use.
type DirectorySession struct {
	LaneID string `json:"lane_id"`
	// Handle is the session's handle (terminal.md, "Session handles").
	Handle   string `json:"handle,omitempty"`
	Name     string `json:"name,omitempty"`
	Provider string `json:"provider"`
	Machine  string `json:"machine"`
	Project  string `json:"project,omitempty"`
	// Stream is the slug of the project's stream the session works for, absent for none.
	Stream string `json:"stream,omitempty"`
	// Lead is 1 for an on-demand lead and 2 for a sub-lead of the stream, absent for any other session.
	Lead  int    `json:"lead,omitempty"`
	Role  string `json:"role"`
	Kind  string `json:"kind"`
	State string `json:"state"`
	// StateReason says why the session is in its state, such as awaiting_input or awaiting_permission for
	// waiting_for_input, which a coordinator tells apart before it answers with atc_answer.
	StateReason string `json:"state_reason,omitempty"`
	// ContextPct is how full the session's context window is, from its newest usage snapshot; absent when no
	// snapshot says. A coordinator compacts a worker whose context is high with atc_command.
	ContextPct *float64 `json:"context_pct,omitempty"`
	// ContextUsedTokens is the same snapshot's context in tokens: a coordinator gives a finished worker its next task only
	// while it is under the project's reuse_below_tokens (coordinators.md, "Rules in the coordinator brief").
	ContextUsedTokens *int64 `json:"context_used_tokens,omitempty"`
	// CanReceive says whether atcd has a way to put a message into the session. Route names the first one.
	CanReceive bool   `json:"can_receive"`
	Route      string `json:"route,omitempty"`
	// Addresses are the addresses that reach this session alone, best first: coordinator:<project> for a
	// coordinator (coordinator:<project>/<stream> for a stream's), handle:<handle>, name:<name>[@<machine>] when the name is unique among live sessions, and lane:<id>.
	Addresses []string `json:"addresses"`
	// Tier is the tier the session was launched at (coordinators.md, "Tiers"); empty when it named or resolved none.
	Tier string `json:"tier,omitempty"`
	// EscalatedFrom is the handle (else the lane ID) of the failed attempt this session escalated to a higher tier
	// (coordinators.md, "Escalation"); empty for every other session.
	EscalatedFrom string `json:"escalated_from,omitempty"`
	// Self is true for the session that asks. The daemon sets it; the console never does.
	Self bool `json:"self,omitempty"`
}

// DirectoryProject is one project with the addresses that reach groups of its sessions.
type DirectoryProject struct {
	Slug        string `json:"slug"`
	Broadcast   string `json:"broadcast"`
	Coordinator string `json:"coordinator,omitempty"`
	Live        int    `json:"live"`
	Paused      bool   `json:"paused,omitempty"`
	// Roles are the project's roles with their addresses (roles.md, "Addresses"), absent when it has none.
	Roles []DirectoryRole `json:"roles,omitempty"`
	// Streams are the project's streams with their addresses (messaging.md, "Addressing"), absent when it has none.
	Streams []DirectoryStream `json:"streams,omitempty"`
}

// DirectoryStream is one stream of a project as the directory lists it: Coordinator, coordinator:<project>/<stream>,
// while a coordinator answers it; Broadcast, project:<project>/<stream>, its live sessions.
type DirectoryStream struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Coordinator string `json:"coordinator,omitempty"`
	Broadcast   string `json:"broadcast"`
	// Live counts the stream's live sessions.
	Live int `json:"live"`
}

// DirectoryRole is one role of a project as the directory lists it: whom a coordinator can ask.
type DirectoryRole struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Address     string `json:"address"`
	Description string `json:"description,omitempty"`
	Lifecycle   string `json:"lifecycle"`
	// Live counts the role's live sessions.
	Live int `json:"live"`
}

// Directory is the answer of PatternDirectory: every address a sender can use now.
type Directory struct {
	Sessions []DirectorySession `json:"sessions"`
	Projects []DirectoryProject `json:"projects"`
	// Owner is the owner's address, always "owner".
	Owner string `json:"owner"`
}
