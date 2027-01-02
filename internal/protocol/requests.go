package protocol

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The routes of owner requests (owner-requests.md, "Routes"; worker-protocol.md, "Owner requests"). The machine
// routes carry the daemon's Bearer credential and the epoch in their body; the owner routes are the browser's.
const (
	// PatternAskRequest is the route atcd forwards atc_ask to.
	PatternAskRequest = "POST /v1/machines/{id}/requests"
	// PatternAnswerRequest, PatternEscalateRequest and PatternCancelRequest are the routes of atc_answer_request,
	// atc_escalate and atc_cancel_request.
	PatternAnswerRequest   = "POST /v1/machines/{id}/requests/{request_id}/answer"
	PatternEscalateRequest = "POST /v1/machines/{id}/requests/{request_id}/escalate"
	PatternCancelRequest   = "POST /v1/machines/{id}/requests/{request_id}/cancel"
	// PatternProgress is the route of atc_progress (work.md, "atc_progress").
	PatternProgress = "POST /v1/machines/{id}/progress"

	// PathRequests lists the requests for the browser (GET), PathRequests + "/{id}" reads one, and
	// PathRequests + "/{id}/answer" is the owner's answer (POST).
	PathRequests = "/v1/requests"
	// PathArtifactSuffix follows PathOwnerAttachments + "/{id}": the route that serves an HTML attachment for running
	// in its sandbox (messaging.md, "HTML artifacts").
	PathArtifactSuffix = "/artifact"
)

// The kinds of a request: the card's label and the Approvals page's filter, nothing else.
const (
	RequestDecision = "decision"
	RequestApproval = "approval"
	RequestCheck    = "check"
)

// RequestKinds lists the kinds of a request.
var RequestKinds = []string{RequestDecision, RequestApproval, RequestCheck}

// The states of a request (owner-requests.md, "States").
const (
	RequestStateAtCoordinator = "at_coordinator"
	RequestStateAtOwner       = "at_owner"
	RequestStateAnswered      = "answered"
	RequestStateExpired       = "expired"
	RequestStateCanceled      = "canceled"
)

// RequestOpen says whether a state is one of the two open ones.
func RequestOpen(state string) bool {
	return state == RequestStateAtCoordinator || state == RequestStateAtOwner
}

// Why a request was escalated, and why it was canceled.
const (
	EscalatedByCoordinator    = "coordinator"
	EscalatedCoordinatorEnded = "coordinator_ended"
	EscalatedCoordinatorGone  = "coordinator_changed"
	EscalatedUndelivered      = "undelivered"

	CanceledByAsker    = "asker"
	CanceledAskerEnded = "asker_ended"
)

// EscalatedBySystem is escalated_by of a request the console escalated by itself.
const EscalatedBySystem = "system"

// The limits of a request (owner-requests.md, "A request", "Files").
const (
	MaxRequestQuestion = 500
	MinRequestOptions  = 2
	MaxRequestOptions  = 6
	MaxRequestOption   = 64
	MaxRequestDetail   = 6000
	MaxRequestNote     = 800
	MaxRequestComment  = 2000
	// MaxRequestItem is the most bytes of the tracker item a request names.
	MaxRequestItem = 200

	MinRequestExpiry     = time.Minute
	MaxRequestExpiry     = 7 * 24 * time.Hour
	DefaultRequestExpiry = 24 * time.Hour

	// MaxRequestFiles is the most files a request carries, MaxRequestFileBytes the largest, and
	// MaxRequestFilesTotal the most all of them may hold.
	MaxRequestFiles      = MaxAttachments
	MaxRequestFileBytes  = MaxAttachmentBytes
	MaxRequestFilesTotal = 25 << 20
	// RequestFilesKeep is how long a request's files are kept after its expires_at.
	RequestFilesKeep = 7 * 24 * time.Hour
)

// RequestAsk is what atc_ask asks: the body of the machine route, without the epoch and the sender.
type RequestAsk struct {
	// ID is a ULID atc makes, so that a retry asks once. It is the thread's too.
	ID       string   `json:"id"`
	Question string   `json:"question"`
	Options  []string `json:"options"`
	Detail   string   `json:"detail,omitempty"`
	Kind     string   `json:"kind"`
	// ExpiresInMs is how long the request waits for an answer; 24 hours when 0.
	ExpiresInMs int64 `json:"expires_in_ms,omitempty"`
	// Attachments are the IDs of the files atcd uploaded as the asker.
	Attachments []string `json:"attachments,omitempty"`
	// Item is the tracker item the request is about, as the tracker names it (work.md, "Owner requests on an item").
	Item string `json:"item,omitempty"`
}

// Expiry is how long the request waits for an answer.
func (a RequestAsk) Expiry() time.Duration {
	if a.ExpiresInMs == 0 {
		return DefaultRequestExpiry
	}
	return time.Duration(a.ExpiresInMs) * time.Millisecond
}

// CheckRequest checks the shape of a request (owner-requests.md, "A request"): atc, atcd's socket and the console all
// call it. It answers 400 invalid, or 413 too_large for a size, and nil for a request that may be asked.
func CheckRequest(a RequestAsk) *Error {
	if !ValidULID(a.ID) {
		return Invalid("id is a ULID")
	}
	if err := CheckQuestion(a.Question); err != nil {
		return err
	}
	if err := CheckOptions(a.Options); err != nil {
		return err
	}
	if err := CheckDetail(a.Detail); err != nil {
		return err
	}
	if !oneOf(a.Kind, RequestKinds...) {
		return Invalid("kind is decision, approval or check")
	}
	if a.ExpiresInMs != 0 {
		if d := a.Expiry(); d < MinRequestExpiry || d > MaxRequestExpiry {
			return Invalid("expires_in is 1 minute to 7 days (168h)")
		}
	}
	if err := CheckRequestItem(a.Item); err != nil {
		return err
	}
	if len(a.Attachments) > MaxRequestFiles {
		return Invalid("a request carries at most %d files", MaxRequestFiles)
	}
	if err := validAttachmentIDs(a.Attachments); err != nil {
		return Invalid("%s", err)
	}
	return nil
}

// CheckRequestItem checks the item a request names: empty, or 1 to 200 bytes of UTF-8 on one line.
func CheckRequestItem(item string) *Error {
	switch {
	case item == "":
		return nil
	case strings.TrimSpace(item) == "":
		return Invalid("item is the tracker item's ID, not blank")
	case len(item) > MaxRequestItem:
		return NewError(CodeTooLarge, "item is at most %d bytes, and is %d", MaxRequestItem, len(item))
	case !utf8.ValidString(item):
		return Invalid("item is UTF-8")
	case hasControl(item, ""):
		return Invalid("item is one line with no control character")
	}
	return nil
}

// CheckQuestion checks a question: 1 to 500 bytes of UTF-8 on one line.
func CheckQuestion(q string) *Error {
	switch {
	case strings.TrimSpace(q) == "":
		return Invalid("the question is not empty")
	case len(q) > MaxRequestQuestion:
		return NewError(CodeTooLarge, "the question is at most %d bytes, and is %d", MaxRequestQuestion, len(q))
	case !utf8.ValidString(q):
		return Invalid("the question is UTF-8")
	case hasControl(q, ""):
		return Invalid("the question is one line of plain text, with no control character")
	}
	return nil
}

// CheckOptions checks the labels of a request: 2 to 6, each 1 to 64 bytes with no control character and no leading
// or trailing space, and distinct ignoring case.
func CheckOptions(options []string) *Error {
	if len(options) < MinRequestOptions || len(options) > MaxRequestOptions {
		return Invalid("a request has %d to %d options, and this one has %d", MinRequestOptions, MaxRequestOptions, len(options))
	}
	seen := make(map[string]bool, len(options))
	for _, o := range options {
		switch {
		case o == "":
			return Invalid("an option is not empty")
		case len(o) > MaxRequestOption:
			return NewError(CodeTooLarge, "an option is at most %d bytes, and %q is %d", MaxRequestOption, o, len(o))
		case !utf8.ValidString(o):
			return Invalid("an option is UTF-8")
		case hasControl(o, ""):
			return Invalid("an option has no control character")
		case strings.TrimSpace(o) != o:
			return Invalid("the option %q starts or ends with a space", o)
		}
		key := strings.ToLower(o)
		if seen[key] {
			return Invalid("the option %q is given twice (ignoring case)", o)
		}
		seen[key] = true
	}
	return nil
}

// CheckDetail checks a detail: at most 6,000 bytes of UTF-8 markdown, no control character but the line feed and the
// tab.
func CheckDetail(d string) *Error {
	return checkText("the detail", d, MaxRequestDetail)
}

// CheckNote checks an escalation's note: at most 800 bytes, no control character but the line feed and the tab.
func CheckNote(n string) *Error { return checkText("the note", n, MaxRequestNote) }

// CheckComment checks an answer's comment: at most 2,000 bytes, no control character but the line feed and the tab.
func CheckComment(c string) *Error { return checkText("the comment", c, MaxRequestComment) }

func checkText(what, s string, most int) *Error {
	switch {
	case len(s) > most:
		return NewError(CodeTooLarge, "%s is at most %d bytes, and is %d", what, most, len(s))
	case !utf8.ValidString(s):
		return Invalid("%s is UTF-8", what)
	case hasControl(s, "\n\t"):
		return Invalid("%s has no control character but the line feed and the tab", what)
	}
	return nil
}

// hasControl says whether s holds a control character other than those in allowed.
func hasControl(s, allowed string) bool {
	for _, r := range s {
		if unicode.IsControl(r) && !strings.ContainsRune(allowed, r) {
			return true
		}
	}
	return false
}

// MatchOption finds the option an answer names: exactly, else ignoring case. It returns the index, and false when
// none matches.
func MatchOption(options []string, option string) (int, bool) {
	for i, o := range options {
		if o == option {
			return i, true
		}
	}
	for i, o := range options {
		if strings.EqualFold(o, option) {
			return i, true
		}
	}
	return 0, false
}

// NoSuchOption is the refusal of an answer that names none of the labels.
func NoSuchOption(options []string, option string) *Error {
	return Invalid("%q is none of the request's options: answer with one of %s", option, quoteAll(options))
}

func quoteAll(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(q, ", ")
}

// AskRequest is the body of PatternAskRequest.
type AskRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	RequestAsk
}

// AskReply is the answer of an ask: 201, or 200 with Duplicate for a repeat of the same ID.
type AskReply struct {
	RequestID string `json:"request_id"`
	ThreadID  string `json:"thread_id"`
	State     string `json:"state"`
	// To is coordinator:<slug> or owner.
	To        string `json:"to"`
	ExpiresAt int64  `json:"expires_at"`
	Redacted  bool   `json:"redacted,omitempty"`
	Duplicate bool   `json:"duplicate,omitempty"`
}

// RequestAnswerBody is the answer of a request by its coordinator; the owner's is OwnerAnswerBody.
type RequestAnswerBody struct {
	// IncludeNotes explicitly includes browser-owned drafts; other callers ignore it.
	IncludeNotes bool   `json:"include_notes,omitempty"`
	Option       string `json:"option"`
	Comment      string `json:"comment,omitempty"`
}

// Check checks the shape of an answer.
func (b RequestAnswerBody) Check() *Error {
	if strings.TrimSpace(b.Option) == "" {
		return Invalid("option names one of the request's labels")
	}
	if len(b.Option) > MaxRequestOption*4 {
		return Invalid("option names one of the request's labels")
	}
	return CheckComment(b.Comment)
}

// The source of an owner's answer or decision (notifications.md, "Answering from an alert"): empty for any other
// answer, AnswerSourceNotification for a button of a Web Push alert. The console records it in the event.
const AnswerSourceNotification = "notification"

// CheckAnswerSource checks the source an answer or a decision names.
func CheckAnswerSource(source string) *Error {
	if source != "" && source != AnswerSourceNotification {
		return Invalid("source is %q or absent", AnswerSourceNotification)
	}
	return nil
}

// The choices of an alert's buttons: an owner request's answer by what it means, which the console maps to one of the
// request's options itself.
const (
	ChoiceApprove = "approve"
	ChoiceDeny    = "deny"
)

// The whole labels, ignoring case, that ApproveDenyOptions reads as approving and as refusing.
var (
	approvingLabels = []string{"approve", "yes", "accept", "go ahead", "ok"}
	refusingLabels  = []string{"deny", "no", "reject", "decline"}
)

// ApproveDenyOptions maps an owner request's options to approve and deny: exactly two options, one of them a whole
// approving label and the other a whole refusing label, ignoring case. Any other options map to nothing, so an alert
// never guesses which option a button means.
func ApproveDenyOptions(options []string) (approve, deny int, ok bool) {
	if len(options) != 2 {
		return 0, 0, false
	}
	is := func(o string, labels []string) bool {
		for _, l := range labels {
			if strings.EqualFold(strings.TrimSpace(o), l) {
				return true
			}
		}
		return false
	}
	switch {
	case is(options[0], approvingLabels) && is(options[1], refusingLabels):
		return 0, 1, true
	case is(options[1], approvingLabels) && is(options[0], refusingLabels):
		return 1, 0, true
	}
	return 0, 0, false
}

// OwnerAnswerBody is the owner's answer of a request: an option by its label, or a choice (approve or deny) that the
// console maps to one of the request's options with ApproveDenyOptions, which an alert's button sends. Source is
// where the answer came from.
type OwnerAnswerBody struct {
	// IncludeNotes selects browser-owned annotation drafts for the answer.
	IncludeNotes bool   `json:"include_notes,omitempty"`
	Option       string `json:"option,omitempty"`
	Comment      string `json:"comment,omitempty"`
	Choice       string `json:"choice,omitempty"`
	Source       string `json:"source,omitempty"`
}

// Check checks the shape of an owner's answer: an option or a choice, not both.
func (b OwnerAnswerBody) Check() *Error {
	if err := CheckAnswerSource(b.Source); err != nil {
		return err
	}
	if b.Choice != "" {
		if b.Option != "" {
			return Invalid("an answer names an option or a choice, not both")
		}
		if b.Choice != ChoiceApprove && b.Choice != ChoiceDeny {
			return Invalid("choice is %q or %q", ChoiceApprove, ChoiceDeny)
		}
		return CheckComment(b.Comment)
	}
	return RequestAnswerBody{Option: b.Option, Comment: b.Comment}.Check()
}

// RequestEscalateBody is a coordinator's escalation.
type RequestEscalateBody struct {
	Note string `json:"note,omitempty"`
}

// AnswerRequestRequest, EscalateRequestRequest and CancelRequestRequest are the bodies of the machine routes.
type AnswerRequestRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	RequestAnswerBody
}

type EscalateRequestRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	RequestEscalateBody
}

type CancelRequestRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
}

// RequestActionReply is the answer of an answer, an escalation or a cancel.
type RequestActionReply struct {
	RequestID string `json:"request_id"`
	State     string `json:"state"`
	Option    string `json:"option,omitempty"`
}

// CheckEpochFrom checks the epoch and the sender every machine route of a request carries.
func CheckEpochFrom(epoch int64, from SendFrom) *Error {
	if epoch < 1 {
		return Invalid("epoch is the session's epoch")
	}
	if err := from.Validate(); err != nil {
		return Invalid("%s", err)
	}
	return nil
}

// OwnerAtShell is the refusal of every request route for the owner at a shell (decision A13).
func OwnerAtShell() *Error {
	return NewError(CodeForbidden, "answer requests on the console's Approvals page: an agent can pass for the owner here")
}

// OwnerAsksNone is the refusal of an ask by the owner at a shell.
func OwnerAsksNone() *Error {
	return NewError(CodeForbidden, "the owner answers requests and asks none")
}

// The first words of the lines of a request's messages (owner-requests.md, "Messages of a request").
const (
	RequestWordRequest   = "request"
	RequestWordEscalated = "escalated"
	RequestWordAnswer    = "answer"
	RequestWordExpired   = "expired"
	RequestWordCanceled  = "canceled"
)

// RequestTime is how a request's message writes a time: UTC, to the minute.
func RequestTime(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04Z") }

// RequestText is what a request's message shows of it.
type RequestText struct {
	ID        string
	Kind      string
	ExpiresAt int64
	Question  string
	Options   []string
	Detail    string
	// Escalated is the line of the owner's copy of an escalated request, without its line feed; empty otherwise.
	Escalated string
	// ForCoordinator adds the last line, which tells the coordinator how to answer.
	ForCoordinator bool
}

// RequestBody is the body of the message that carries a request.
func RequestBody(t RequestText) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s %s · %s · expires %s]\n%s\n\nOptions:\n", RequestWordRequest, t.ID, t.Kind, RequestTime(t.ExpiresAt), t.Question)
	for i, o := range t.Options {
		fmt.Fprintf(&b, "%d. %s\n", i+1, o)
	}
	if t.Detail != "" {
		fmt.Fprintf(&b, "\nDetail:\n%s\n", strings.TrimRight(t.Detail, "\n"))
	}
	if t.Escalated != "" {
		fmt.Fprintf(&b, "\n%s\n", t.Escalated)
	}
	if t.ForCoordinator {
		fmt.Fprintf(&b, "\nAnswer with atc_answer_request (request_id %s, option: one of the labels above), or pass it to the owner with atc_escalate. A reply with atc send does not answer it.\n", t.ID)
	}
	return b.String()
}

// EscalatedLine is the line of the owner's copy of a request a coordinator escalated.
func EscalatedLine(coordinatorAddress, note string) string {
	if note == "" {
		return "Escalated by " + coordinatorAddress + "."
	}
	return "Escalated by " + coordinatorAddress + ": " + note
}

// SystemEscalatedLine is the line of the owner's copy of a request the console escalated.
func SystemEscalatedLine(reason string) string {
	return "Escalated by the console: " + EscalationReasonText(reason) + "."
}

// EscalationReasonText says why the console escalated a request.
func EscalationReasonText(reason string) string {
	switch reason {
	case EscalatedCoordinatorEnded:
		return "the coordinator ended before answering"
	case EscalatedCoordinatorGone:
		return "the project's coordinator changed"
	case EscalatedUndelivered:
		return "the request could not be delivered to the coordinator"
	}
	return "the coordinator passed it on"
}

// AnswerBody is the answer's message to the asker, and the coordinator's copy of the owner's answer. by is "the
// owner" or the coordinator's address.
func AnswerBody(id, option, by, comment string) string {
	body := fmt.Sprintf("[%s %s] %s\nAnswered by %s.\n", RequestWordAnswer, id, option, by)
	if comment != "" {
		body += "Comment: " + comment + "\n"
	}
	return body
}

// EscalatedBody is the asker's notice of an escalation.
func EscalatedBody(id string, bySystem bool) string {
	who := "The coordinator"
	if bySystem {
		who = "The console"
	}
	return fmt.Sprintf("[%s %s]\n%s passed your request to the owner.\n", RequestWordEscalated, id, who)
}

// ExpiredBody is the notice of a request no one answered in time.
func ExpiredBody(id string, expiresAt int64) string {
	return fmt.Sprintf("[%s %s]\nNo answer came before %s.\n", RequestWordExpired, id, RequestTime(expiresAt))
}

// CanceledBody is the coordinator's notice of a request its asker canceled, or whose asker ended.
func CanceledBody(id, reason string) string {
	why := "The asker canceled it."
	if reason == CanceledAskerEnded {
		why = "The asker's session ended."
	}
	return fmt.Sprintf("[%s %s]\n%s\n", RequestWordCanceled, id, why)
}

// RequestFirstLine reads the first line of a request's message: its word and its request ID, and for an answer the
// option. ok is false for any other line.
func RequestFirstLine(body string) (word, id, rest string, ok bool) {
	line, _, _ := strings.Cut(body, "\n")
	if !strings.HasPrefix(line, "[") {
		return "", "", "", false
	}
	end := strings.IndexByte(line, ']')
	if end < 0 {
		return "", "", "", false
	}
	inner := line[1:end]
	word, inner, ok = strings.Cut(inner, " ")
	if !ok {
		return "", "", "", false
	}
	id, _, _ = strings.Cut(inner, " ")
	switch word {
	case RequestWordRequest, RequestWordEscalated, RequestWordAnswer, RequestWordExpired, RequestWordCanceled:
	default:
		return "", "", "", false
	}
	if !ValidULID(id) {
		return "", "", "", false
	}
	return word, id, strings.TrimPrefix(line[end+1:], " "), true
}
