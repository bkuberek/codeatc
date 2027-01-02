package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// maxStdinBody bounds what `atc send -` reads, which is more than a body may be, so that a body that is too
// large is refused for its size and not cut.
const maxStdinBody = 64 << 10

const sendUsage = `usage: atc send --to <address> [--item <id>] [--reply <message-id>] [--kind instruction|notice|answer] [--expires-in 30m] [--attach <file>]... [--json] <body>
       atc send --reply <message-id> <body>       answers the sender of that message
       atc send --to <address> -                  reads the body from standard input

A reply to a notice of the console goes to the console when a session sends it, and, when the owner sends it, to the
session the console names for the notice, with the notice quoted. A session's --to owner --reply stays in the owner's
inbox except on notices explicitly marked as asking for acknowledgement (such as the idle-worker grace warning).
Those replies are recorded with the console, not the owner's inbox; to reach the owner, send without --reply.

--item links the message to a tracker item. Without it, a session uses its latest progress item; coordinators
link a message only when they explicitly name an item.

--attach adds a file to the message, up to 5 of 10 MiB each: a PNG, JPEG, WebP, GIF or HEIC image, a plain text,
markdown or HTML file, or a PDF. The recipient gets each as a path on its own machine. Files in ~/.ssh, ~/.config,
~/.claude, ~/.codex and the other credential directories, and .env*, *.key, *.pem, auth.json and id_* files, are
never attached.

An address is handle:<handle> (or the bare handle, such as codeatc-worker-3), lane:<id>, name:<name>[@<machine>],
coordinator:<project>, project:<project> or owner.
` + "`atc sessions`" + ` lists the addresses you can use.
`

// send is `atc send`. atcd decides who is sending, from this process: a session sends as itself, and the owner at
// an interactive shell sends as the owner.
func send(args []string, in io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atc send", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	item := flags.String("item", "", "the tracker item this message is about")
	to := flags.String("to", "", "the address")
	reply := flags.String("reply", "", "the ID of the message this answers")
	kind := flags.String("kind", "", "instruction, notice or answer")
	expires := flags.Duration("expires-in", 0, "how long the message may wait, such as 30m")
	asJSON := flags.Bool("json", false, "print the answer as JSON")
	var attach pathList
	flags.Var(&attach, "attach", "a file to attach, repeatable")
	words, err := parseInterspersed(flags, args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n%s", err, sendUsage)
		return exitUsage
	}
	text, err := bodyOf(words, in)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n%s", err, sendUsage)
		return exitUsage
	}
	body := protocol.SendBody{
		ID: protocol.NewULID(), Item: *item, To: *to, Body: text, ReplyTo: *reply, Kind: *kind, ExpiresInMs: expires.Milliseconds(),
	}
	if err := body.Validate(); err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n%s", err, sendUsage)
		return exitUsage
	}
	files, err := attach.absolute()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n%s", err, sendUsage)
		return exitUsage
	}
	client, err := localapi.NewDefaultClient()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n", err)
		return exitFailure
	}
	timeout := 30 * time.Second
	if len(files) > 0 {
		timeout = 6 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	sent, err := client.Send(ctx, localapi.SendRequest{SendBody: body, Attach: files})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %s\n", describeError(client, err))
		return exitFailure
	}
	if *asJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		_ = encoder.Encode(sent)
		return exitOK
	}
	_, _ = io.WriteString(stdout, sentText(sent))
	return exitOK
}

// pathList is the value of a flag that may be given more than once: the files of --attach.
type pathList []string

func (p *pathList) String() string { return strings.Join(*p, ",") }

func (p *pathList) Set(v string) error {
	if v == "" {
		return errors.New("--attach names a file")
	}
	*p = append(*p, v)
	return nil
}

// absolute is the files as absolute paths: atcd resolves nothing against the directory of the caller.
func (p pathList) absolute() ([]string, error) {
	if len(p) > protocol.MaxAttachments {
		return nil, fmt.Errorf("a message carries at most %d attachments", protocol.MaxAttachments)
	}
	out := make([]string, 0, len(p))
	for _, path := range p {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("--attach %s: %w", path, err)
		}
		out = append(out, abs)
	}
	return out, nil
}

// parseInterspersed parses flags that may come before, between and after the words of the body, which is how a
// person types it: atc send --to owner "done" --json. A lone -- ends the flags.
func parseInterspersed(flags *flag.FlagSet, args []string) ([]string, error) {
	var words []string
	for len(args) > 0 {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		rest := flags.Args()
		if endedAtTerminator(flags, args[:len(args)-len(rest)]) {
			// A lone "--" ended the flags: everything after it is the body, whatever it looks like.
			return append(words, rest...), nil
		}
		args = rest
		if len(args) == 0 {
			break
		}
		if args[0] == "-" || !strings.HasPrefix(args[0], "-") {
			words = append(words, args[0])
			args = args[1:]
			continue
		}
		break
	}
	return append(words, args...), nil
}

// bodyOf is the body from the words of the command line, or from standard input for a lone "-".
func bodyOf(words []string, in io.Reader) (string, error) {
	if len(words) == 1 && words[0] == "-" {
		raw, err := io.ReadAll(io.LimitReader(in, maxStdinBody))
		if err != nil {
			return "", fmt.Errorf("read the body from standard input: %w", err)
		}
		return strings.TrimRight(string(raw), "\n"), nil
	}
	if len(words) == 0 {
		return "", errors.New("a message needs a body")
	}
	return strings.Join(words, " "), nil
}

// sentText says what a send stored, one line for each recipient.
func sentText(sent protocol.SendReply) string {
	var b strings.Builder
	for _, m := range sent.Messages {
		fmt.Fprintf(&b, "sent %s to %s (%s)\n", m.ID, m.To, m.State)
		if m.To == protocol.AddressConsole {
			b.WriteString("Recorded with the console, not the owner's inbox. Only acknowledgement notices redirect an explicit owner address here; other notices keep replies addressed to owner in its inbox. To reach the owner, send without --reply (MCP: omit reply_to).\n")
		}
	}
	if len(sent.Messages) > 0 {
		fmt.Fprintf(&b, "thread %s\n", sent.ThreadID)
	}
	for _, s := range sent.Skipped {
		fmt.Fprintf(&b, "skipped lane:%s: %s\n", s.LaneID, s.Reason)
	}
	if sent.Attached > 0 {
		fmt.Fprintf(&b, "attached %d file(s)\n", sent.Attached)
	}
	if sent.Redacted {
		b.WriteString("note: text that looks like a credential was replaced before the message was stored\n")
	}
	if sent.Duplicate {
		b.WriteString("note: the console already had this message\n")
	}
	return b.String()
}

// describeError says what a refusal of atcd or the console means for the person at the keyboard.
func describeError(client *localapi.Client, err error) string {
	if errors.Is(err, localapi.ErrNotRunning) {
		return fmt.Sprintf("atcd is not running on this machine: nothing listens on %s", client.Socket())
	}
	var refused *protocol.Error
	if !errors.As(err, &refused) {
		return err.Error()
	}
	text := refused.Detail.Message
	if refused.RetryAfter > 0 {
		text += fmt.Sprintf(" (try again in %s)", refused.RetryAfter.Round(time.Second))
	}
	return refused.Detail.Code + ": " + text
}

// endedAtTerminator says whether the arguments a Parse call consumed end with the "--" that terminates the flags, and
// not with a "--" that is the value of a flag such as --to. It walks the words forward, because the word before the
// "--" may itself be the value of an earlier flag (--to --kind --).
func endedAtTerminator(flags *flag.FlagSet, consumed []string) bool {
	for i := 0; i < len(consumed); i++ {
		word := consumed[i]
		if word == "--" {
			return i == len(consumed)-1
		}
		if !strings.HasPrefix(word, "-") || strings.Contains(word, "=") {
			continue
		}
		if f := flags.Lookup(strings.TrimLeft(word, "-")); f != nil {
			if b, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !b.IsBoolFlag() {
				i++ // the next word is this flag's value, whatever it spells
			}
		}
	}
	return false
}
