// Package work is the part of atcd that reads a project's tracker for the console's Work view (work.md): a
// daemon.DesiredHandler that serves the work relays desired state asks for, with one Reader per tracker kind. A
// reader never reads a credential, opens a network connection, or writes.
package work

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/daemon/work/files"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// Reader reads one tracker. Phase E adds a reader per API tracker behind the same interface.
type Reader interface {
	// Snapshot reads every item, without bodies.
	Snapshot(ctx context.Context) (snapshot, error)
	// Item reads one item with its body and checklist.
	Item(ctx context.Context, id string) (protocol.WorkItem, error)
}

// ReadError is a failed read with its code (work.md, "The work relay").
type ReadError struct{ Code, Message string }

func (e *ReadError) Error() string { return e.Code + ": " + e.Message }

func readErr(code, message string) *ReadError { return &ReadError{Code: code, Message: message} }

// codeOf is an error's code and message for an error frame.
func codeOf(err error) (string, string) {
	var re *ReadError
	if errors.As(err, &re) {
		return re.Code, re.Message
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return protocol.WorkErrParseFailed, "the read took too long"
	}
	return protocol.WorkErrParseFailed, clip(err.Error(), 200)
}

// Env is what a reader needs from the machine.
type Env struct {
	// Rules are the attachment path check's, which the file reader applies too.
	Rules attachpath.Rules
	// BdPath finds bd; the default looks it up on the PATH of atcd.
	BdPath func() (string, bool)
	// Environ is the environment of a bd run before DO_NOT_TRACK and BD_NON_INTERACTIVE; the default is atcd's.
	Environ []string
	Now     func() time.Time
}

func (e Env) withDefaults() Env {
	if e.BdPath == nil {
		e.BdPath = func() (string, bool) {
			p, err := exec.LookPath("bd")
			return p, err == nil
		}
	}
	if e.Environ == nil {
		e.Environ = os.Environ()
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	return e
}

// NewReader returns the reader of a work relay's read, over the checkout it names.
func NewReader(read protocol.WorkRead, env Env) (Reader, error) {
	env = env.withDefaults()
	config, err := protocol.ValidateTracker(read.Kind, read.Ref, read.Config)
	if err != nil {
		return nil, readErr(protocol.CodeInvalid, err.Error())
	}
	if info, err := os.Stat(read.CheckoutPath); err != nil || !info.IsDir() {
		return nil, readErr(protocol.WorkErrCheckoutMissing, "the checkout "+read.CheckoutPath+" is not on this machine")
	}
	switch read.Kind {
	case protocol.TrackerBeads:
		bin, ok := env.BdPath()
		if !ok {
			return nil, readErr(protocol.WorkErrBdMissing, "bd is not installed on this machine")
		}
		return withHeads(&beadsReader{
			bin: bin, checkout: read.CheckoutPath, now: env.Now,
			states: states{defaults: beadsStates, owner: config.StateMap}, env: bdEnviron(env.Environ),
		}, read), nil
	case protocol.TrackerFiles:
		fr, err := files.New(read.CheckoutPath, env.Rules)
		if err != nil {
			return nil, readErr(protocol.WorkErrCheckoutMissing, "the checkout "+read.CheckoutPath+" is not a directory")
		}
		return withHeads(&filesReader{files: fr, ref: read.Ref, config: config, states: states{defaults: defaultStates, owner: config.StateMap}}, read), nil
	}
	return nil, readErr(protocol.CodeInvalid, "atcd reads no tracker of kind "+read.Kind)
}

// bdEnviron is atcd's environment with bd's usage metrics off and no prompt, and without a BEADS_ACTOR, which a read
// does not need.
func bdEnviron(base []string) []string {
	out := make([]string, 0, len(base)+2)
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "DO_NOT_TRACK", "BD_NON_INTERACTIVE", "BEADS_ACTOR":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "DO_NOT_TRACK=1", "BD_NON_INTERACTIVE=1")
}
