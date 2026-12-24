package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// RequestClient is what the owner-request tools call: atcd's local socket. *localapi.Client implements it.
type RequestClient interface {
	Ask(ctx context.Context, req localapi.AskRequest) (protocol.AskReply, error)
	AnswerRequest(ctx context.Context, requestID string, body protocol.RequestAnswerBody) (protocol.RequestActionReply, error)
	EscalateRequest(ctx context.Context, requestID string, body protocol.RequestEscalateBody) (protocol.RequestActionReply, error)
	CancelRequest(ctx context.Context, requestID string) (protocol.RequestActionReply, error)
}

var _ RequestClient = (*localapi.Client)(nil)

// The arguments of the owner-request tools (owner-requests.md, "Tools and commands").
const (
	askSchema = `{"type":"object","properties":{
"question":{"type":"string","description":"The question, one line of plain text, at most 500 bytes."},
"options":{"type":"array","items":{"type":"string"},"minItems":2,"maxItems":6,"description":"2 to 6 short answers (each at most 64 bytes, no leading or trailing space, none twice ignoring case). Each must lead somewhere you can act on; add \"Not now\" when waiting is a real answer."},
"kind":{"type":"string","enum":["decision","approval","check"],"description":"decision: a choice between ways to go. approval: permission to do something. check: a look at something only a person can see, such as a physical device. It sets the card's label and nothing else."},
"detail":{"type":"string","description":"Optional markdown with what the owner needs to decide, at most 6000 bytes. The owner's page renders it safely: raw HTML, images and tables show as text."},
"expires_in":{"type":"string","description":"How long the request waits for an answer, such as 2h. The default is 24h; 1m to 168h."},
"item":{"type":"string","description":"Optional: the tracker item the question is about, at most 200 bytes: a unit's ID, or an owner item of the ledger's Waiting on the owner table. The owner then sees the question on that item in the Work page."},
"files":{"type":"array","items":{"type":"string"},"maxItems":5,"description":"Files to show with the question, by path (absolute, or relative to your own working directory): at most 5 of 10 MiB each and 25 MiB together, PNG, JPEG, WebP, GIF or HEIC images, PDF, plain text, markdown or HTML (a prototype runs in a sandbox). They are copied when you ask, so later edits do not change what the owner sees. Never attach a credential."}},
"required":["question","options","kind"]}`
	answerRequestSchema = `{"type":"object","properties":{
"request_id":{"type":"string","description":"The request's id, from the first line of the message that brought it: [request <request_id> ...]."},
"option":{"type":"string","description":"One of the request's labels, exactly or ignoring case."},
"comment":{"type":"string","description":"Optional plain text for the asker, at most 2000 bytes."}},
"required":["request_id","option"]}`
	escalateSchema = `{"type":"object","properties":{
"request_id":{"type":"string","description":"The request's id, from the first line of the message that brought it: [request <request_id> ...]."},
"note":{"type":"string","description":"Optional plain text for the owner: why you pass it on, at most 800 bytes."}},
"required":["request_id"]}`
	cancelRequestSchema = `{"type":"object","properties":{
"request_id":{"type":"string","description":"The id of your own open request, from atc_ask."}},
"required":["request_id"]}`
)

// AddRequestTools registers atc_ask, atc_answer_request, atc_escalate and atc_cancel_request. atcd forwards each as
// the session it finds at the socket, and the console decides who may do what: any session with a lane asks, and
// only the request's coordinator answers or escalates. describe turns a refusal into the words a model can act on.
func AddRequestTools(s *Server, client RequestClient, describe func(error) string) {
	s.Add(Tool{
		Name: "atc_ask",
		Description: "Ask a person a question you cannot settle yourself: a design choice, an approval, or a check of something only a person can see " +
			"(a physical device, how a screen looks). Ask only for what your task and your instructions do not settle. It goes to your coordinator when one " +
			"launched you, and to the owner otherwise; the owner answers with one click. Give 2 to 6 short options that each lead somewhere you can act " +
			"on, and \"Not now\" when waiting is a real answer. The call returns at once with the request's id and where it went: go on with other work, " +
			"or end your turn. The answer arrives later as a message whose first line is `[answer <request_id>] <option>`, in the request's thread. " +
			"A request waits 24 hours by default; you may have 3 open and make 10 in an hour; cancel one with atc_cancel_request. files shows files " +
			"with the question (copied now). Name a file the owner should open as a code span holding its path (`docs/design.html`), relative to your " +
			"working directory or absolute: the owner opens it, as it is now, in the console's Files view. Never put a secret in the question, the " +
			"options, the detail or a file.",
		InputSchema: json.RawMessage(askSchema),
		Handler:     func(ctx context.Context, args json.RawMessage) Result { return labAsk(ctx, client, describe, args) },
	})
	s.Add(Tool{
		Name: "atc_answer_request",
		Description: "Answer a request that was passed to you as the coordinator it went to (a message whose first line is `[request <request_id> · ...]`) by choosing one " +
			"of its options. Answer only what your task and the owner's instructions settle; otherwise pass it on with atc_escalate. " +
			"A reply with atc_send does not answer a request.",
		InputSchema: json.RawMessage(answerRequestSchema),
		Handler: func(ctx context.Context, args json.RawMessage) Result {
			return labAnswerRequest(ctx, client, describe, args)
		},
	})
	s.Add(Tool{
		Name: "atc_escalate",
		Description: "Pass a request that waits on you, as the coordinator it went to, to the owner, with an optional note on why. " +
			"The asker is told, and the owner answers on the Approvals page.",
		InputSchema: json.RawMessage(escalateSchema),
		Handler: func(ctx context.Context, args json.RawMessage) Result {
			return labEscalate(ctx, client, describe, args)
		},
	})
	s.Add(Tool{
		Name:        "atc_cancel_request",
		Description: "Cancel your own open request, when you no longer need its answer. Nobody is asked again; a request that is closed already says how.",
		InputSchema: json.RawMessage(cancelRequestSchema),
		Handler: func(ctx context.Context, args json.RawMessage) Result {
			return labCancelRequest(ctx, client, describe, args)
		},
	})
}

func failed(text string) Result { return Result{Text: text, IsError: true} }

func decode(args json.RawMessage, v any) error {
	if len(args) == 0 || string(args) == "null" {
		return nil
	}
	return json.Unmarshal(args, v)
}

// ExpiryMs reads a duration such as 2h as the milliseconds of a request's expiry. A duration that is positive but
// under a millisecond becomes 1 ms, which the shape check refuses as under a minute, and not the default.
func ExpiryMs(text string) (int64, error) {
	d, err := time.ParseDuration(text)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q is not a duration such as 30m or 2h", text)
	}
	return max(d.Milliseconds(), 1), nil
}

func labAsk(ctx context.Context, client RequestClient, describe func(error) string, raw json.RawMessage) Result {
	var in struct {
		Question  string   `json:"question"`
		Options   []string `json:"options"`
		Detail    string   `json:"detail"`
		Kind      string   `json:"kind"`
		ExpiresIn string   `json:"expires_in"`
		Files     []string `json:"files"`
		Item      string   `json:"item"`
	}
	if err := decode(raw, &in); err != nil {
		return failed("the arguments are question, detail, kind, expires_in and item, strings, options, a list of labels, and files, a list of paths")
	}
	ask := protocol.RequestAsk{ID: protocol.NewULID(), Question: in.Question, Options: in.Options, Detail: in.Detail, Kind: in.Kind, Item: in.Item}
	if in.ExpiresIn != "" {
		millis, err := ExpiryMs(in.ExpiresIn)
		if err != nil {
			return failed("expires_in is a duration such as 30m or 2h")
		}
		ask.ExpiresInMs = millis
	}
	if err := protocol.CheckRequest(ask); err != nil {
		return failed(err.Error())
	}
	if len(in.Files) > protocol.MaxRequestFiles {
		return failed(fmt.Sprintf("a request carries at most %d files", protocol.MaxRequestFiles))
	}
	reply, err := client.Ask(ctx, localapi.AskRequest{RequestAsk: ask, Files: in.Files})
	if err != nil {
		return failed(describe(err))
	}
	return Result{Text: strings.TrimRight(AskText(reply), "\n")}
}

func labAnswerRequest(ctx context.Context, client RequestClient, describe func(error) string, raw json.RawMessage) Result {
	var in struct {
		RequestID string `json:"request_id"`
		Option    string `json:"option"`
		Comment   string `json:"comment"`
	}
	if err := decode(raw, &in); err != nil {
		return failed("the arguments are request_id, option and comment, all strings")
	}
	if !protocol.ValidULID(in.RequestID) {
		return failed("request_id is the request's id, a ULID")
	}
	body := protocol.RequestAnswerBody{Option: in.Option, Comment: in.Comment}
	if err := body.Check(); err != nil {
		return failed(err.Error())
	}
	reply, err := client.AnswerRequest(ctx, in.RequestID, body)
	if err != nil {
		return failed(describe(err))
	}
	return Result{Text: strings.TrimRight(ActionText(reply), "\n")}
}

func labEscalate(ctx context.Context, client RequestClient, describe func(error) string, raw json.RawMessage) Result {
	var in struct {
		RequestID string `json:"request_id"`
		Note      string `json:"note"`
	}
	if err := decode(raw, &in); err != nil {
		return failed("the arguments are request_id and note, both strings")
	}
	if !protocol.ValidULID(in.RequestID) {
		return failed("request_id is the request's id, a ULID")
	}
	if err := protocol.CheckNote(in.Note); err != nil {
		return failed(err.Error())
	}
	reply, err := client.EscalateRequest(ctx, in.RequestID, protocol.RequestEscalateBody{Note: in.Note})
	if err != nil {
		return failed(describe(err))
	}
	return Result{Text: strings.TrimRight(ActionText(reply), "\n")}
}

func labCancelRequest(ctx context.Context, client RequestClient, describe func(error) string, raw json.RawMessage) Result {
	var in struct {
		RequestID string `json:"request_id"`
	}
	if err := decode(raw, &in); err != nil {
		return failed("the argument is request_id, a string")
	}
	if !protocol.ValidULID(in.RequestID) {
		return failed("request_id is the request's id, a ULID")
	}
	reply, err := client.CancelRequest(ctx, in.RequestID)
	if err != nil {
		return failed(describe(err))
	}
	return Result{Text: strings.TrimRight(ActionText(reply), "\n")}
}

// AskText says what the console did with an ask: its ID, where it went and until when it waits, and how the answer
// comes. `atc ask` prints it too.
func AskText(r protocol.AskReply) string {
	var b strings.Builder
	fmt.Fprintf(&b, "asked %s: it waits at %s (%s) until %s\n", r.RequestID, r.To, strings.ReplaceAll(r.State, "_", " "), protocol.RequestTime(r.ExpiresAt))
	fmt.Fprintf(&b, "The answer arrives as a message whose first line is [answer %s] <option>.\n", r.RequestID)
	if r.Redacted {
		b.WriteString("note: text that looks like a credential was replaced before the request was stored\n")
	}
	if r.Duplicate {
		b.WriteString("note: the console already had this request\n")
	}
	return b.String()
}

// ActionText says what an answer, an escalation or a cancel did to a request.
func ActionText(r protocol.RequestActionReply) string {
	switch r.State {
	case protocol.RequestStateAnswered:
		return fmt.Sprintf("answered %s: %s\n", r.RequestID, r.Option)
	case protocol.RequestStateAtOwner:
		return fmt.Sprintf("escalated %s: it waits on the owner now\n", r.RequestID)
	case protocol.RequestStateCanceled:
		return fmt.Sprintf("canceled %s\n", r.RequestID)
	}
	return fmt.Sprintf("request %s is %s\n", r.RequestID, r.State)
}
