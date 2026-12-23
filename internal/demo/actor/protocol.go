package actor

import (
	"crypto/sha256"
	"fmt"
)

// The director's routes on its socket, which actors call (demo.md, "Agent actors").
//
//	POST /actor/next    Hello → []Step: the actor's next steps; it waits up to 20 seconds for some
//	POST /actor/result  Result: what a call step returned
//	POST /actor/input   Input: a line typed into the actor's pane
//	POST /actor/queue   Queued: a message `codex queue` delivered to a thread

// Hello is how an actor names itself to the director.
type Hello struct {
	Lane       string `json:"lane"`
	Generation string `json:"generation"`
	Provider   string `json:"provider"`
	SessionID  string `json:"session_id"`
	PID        int    `json:"pid"`
	CWD        string `json:"cwd"`
}

// The operations of a step.
const (
	// OpPrint prints Text as it is, line by line.
	OpPrint = "print"
	// OpUser shows Text as a prompt the session received.
	OpUser = "user"
	// OpSay shows Text as the agent's answer.
	OpSay = "say"
	// OpTool shows a tool call: Title, and Text as its result.
	OpTool = "tool"
	// OpDiff shows an edit of the file Title, with Text as the diff.
	OpDiff = "diff"
	// OpWork shows a spinner with Text for Millis.
	OpWork = "work"
	// OpIdle shows the input box of an idle session.
	OpIdle = "idle"
	// OpClear clears the pane.
	OpClear = "clear"
	// OpAdmit shows Text as a message the session took, and records it as admitted.
	OpAdmit = "admit"
	// OpCall calls atcd's local socket as the session: Call names the route, Body is its request.
	OpCall = "call"
	// OpExit prints Text and exits with Code.
	OpExit = "exit"
)

// The calls an actor makes on atcd's socket.
const (
	CallSend     = "send"
	CallAsk      = "ask"
	CallProgress = "progress"
	CallLaunch   = "launch"
	CallEscalate = "escalate"
)

// Escalate is the body of an escalate call: a coordinator hands a worker's request to the owner.
type Escalate struct {
	Request string `json:"request"`
	Note    string `json:"note,omitempty"`
}

// Step is one thing an actor does.
type Step struct {
	Op     string `json:"op"`
	Text   string `json:"text,omitempty"`
	Title  string `json:"title,omitempty"`
	Millis int    `json:"millis,omitempty"`
	Code   int    `json:"code,omitempty"`
	// ID names a call, so that its Result can be matched to it.
	ID   string `json:"id,omitempty"`
	Call string `json:"call,omitempty"`
	Body any    `json:"body,omitempty"`
}

// Result is what a call returned: its answer as JSON, or its error.
type Result struct {
	Lane   string `json:"lane"`
	ID     string `json:"id"`
	Answer []byte `json:"answer,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Input is a line typed into an actor's pane.
type Input struct {
	Lane string `json:"lane"`
	Text string `json:"text"`
}

// Queued is a message for a Codex thread.
type Queued struct {
	Thread  string `json:"thread"`
	Message string `json:"message"`
}

// ThreadOf is the Codex thread of a lane: a version 4 UUID made from the lane, so that the director and the actor
// agree on it without telling each other.
func ThreadOf(lane string) string {
	sum := sha256.Sum256([]byte("atc-demo-thread:" + lane))
	sum[6] = sum[6]&0x0f | 0x40
	sum[8] = sum[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}
