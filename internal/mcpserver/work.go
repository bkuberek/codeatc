package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// WorkClient is what atc_progress calls: atcd's local socket. *localapi.Client implements it.
type WorkClient interface {
	Progress(ctx context.Context, body protocol.ProgressBody) (protocol.ProgressReply, error)
}

const progressSchema = `{"type":"object","properties":{
"item":{"type":"string","description":"The item you work on, in the project's tracker's ID form: a Beads issue (bd-42), a task file's ID (T9-coordinators, B4), or a short name of your task when the project has no tracker. Give it when you start and when you move to another item."},
"state":{"type":"string","enum":["in_progress","in_review","blocked","done"],"description":"How the item goes, in your words: in_progress, in_review (a pull request waits for review), blocked, or done."},
"note":{"type":"string","description":"One line of plain text for the owner, at most 200 bytes, with no control character (a line break, a tab, a null) and no line or paragraph separator, such as \"PR #41 open\" or \"waiting on the API key\". Leave it out to clear the last one. Never put a secret in it."},
"done":{"type":"integer","minimum":0,"description":"The steps of the item you have finished. Give it with total when you know your step count; a call without them keeps the last ones, and another item clears them."},
"total":{"type":"integer","minimum":1,"description":"The steps the item has in all, at least 1 and at least done. Given with done."}},
"required":[]}`

// AddWorkTools registers atc_progress (work.md, "atc_progress").
func AddWorkTools(s *Server, client WorkClient, describe func(error) string) {
	s.Add(Tool{
		Name: "atc_progress",
		Description: "Say which item you work on and how it goes, for the owner's Work view: the item (when you start it or move to another), " +
			"a state (in_progress, in_review, blocked, done), a one-line note, and the steps done of a total when you know your step count. " +
			"Call it at each milestone; a call that repeats what you said " +
			"changes nothing. It does not change the tracker: update the item with the tracker's own tools as your instructions say. " +
			"At most 60 calls an hour.",
		InputSchema: json.RawMessage(progressSchema),
		Handler: func(ctx context.Context, args json.RawMessage) Result {
			var in protocol.ProgressBody
			if err := decode(args, &in); err != nil {
				return failed("the arguments are item, state and note, strings, and done and total, whole numbers")
			}
			if err := in.Check(); err != nil {
				return failed(err.Error())
			}
			reply, err := client.Progress(ctx, in)
			if err != nil {
				return failed(describe(err))
			}
			return Result{Text: strings.TrimRight(ProgressText(reply), "\n")}
		},
	})
}

// ProgressText says what the console holds for the session after atc_progress.
func ProgressText(r protocol.ProgressReply) string {
	item, state := r.Item, strings.ReplaceAll(r.State, "_", " ")
	if item == "" {
		item = "no item"
	}
	if state == "" {
		state = "no state"
	}
	line := fmt.Sprintf("%s: %s", item, state)
	if r.Done != nil && r.Total != nil {
		line += fmt.Sprintf(" (%d of %d)", *r.Done, *r.Total)
	}
	if r.Note != "" {
		line += " — " + r.Note
	}
	if !r.Changed {
		return line + " (unchanged)\n"
	}
	return line + "\n"
}
