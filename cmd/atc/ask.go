package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/mcpserver"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const askUsage = `usage: atc ask [--json] --kind decision|approval|check --option <label> --option <label> [...]
               [--detail <text> | --detail-file <file>] [--file <path>]... [--expires-in <duration>] [--item <id>]
               <question>...

Asks a person a question you cannot settle yourself (owner-requests.md): your coordinator when one launched you, the
owner otherwise. Give 2 to 6 options, each short and each leading somewhere you can act; add "Not now" when waiting is
a real answer. The call returns at once with the request's ID and where it went, and the answer arrives later as a
message whose first line is [answer <request-id>] <option>.

--detail is markdown, at most 6000 bytes; --detail-file - reads it from standard input.
--file shows a file with the question (up to 5 of 10 MiB, 25 MiB together: an image, a PDF, a plain text, markdown or
HTML file). Each is copied when you ask. A relative path is read against your session's working directory.
--expires-in is how long the request waits: 1m to 168h, 24h by default.
--item names the tracker item the question is about (at most 200 bytes): a unit's ID, or an owner item of the
ledger's "Waiting on the owner" table. The owner then sees the question on that item in the Work page.
--json prints the console's answer. Only a session with a lane asks; the owner answers requests on the Approvals page.
`

// maxStdinDetail bounds what --detail-file reads, one byte over the limit of a detail so that a detail that is too
// large is refused for its size and not cut.
const maxStdinDetail = protocol.MaxRequestDetail + 1

// ask is `atc ask`: it makes the request's ID, so that a retry after a lost answer asks once, and atcd snapshots the
// files and forwards the ask as the session at the other end of the socket.
func ask(args []string, in io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		_, _ = io.WriteString(stdout, askUsage)
		return exitOK
	}
	flags := flag.NewFlagSet("atc ask", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	kind := flags.String("kind", "", "decision, approval or check")
	detail := flags.String("detail", "", "markdown with what the answerer needs to decide")
	detailFile := flags.String("detail-file", "", "a file holding the detail, or - for standard input")
	expires := flags.Duration("expires-in", 0, "how long the request waits for an answer, such as 2h")
	asJSON := flags.Bool("json", false, "print the answer as JSON")
	item := flags.String("item", "", "the tracker item the question is about")
	options, files := stringList{flag: "--option"}, stringList{flag: "--file"}
	flags.Var(&options, "option", "an answer the asker may choose, repeatable")
	flags.Var(&files, "file", "a file to show with the question, repeatable")
	words, err := parseInterspersed(flags, args)
	if err != nil {
		return askUsageError(stderr, err)
	}
	if *detail != "" && *detailFile != "" {
		return askUsageError(stderr, errors.New("give the detail with --detail or --detail-file, not both"))
	}
	if *detailFile != "" {
		if *detail, err = readDetail(*detailFile, in); err != nil {
			return askUsageError(stderr, err)
		}
	}
	req := protocol.RequestAsk{
		ID: protocol.NewULID(), Question: strings.Join(words, " "), Options: options.values, Detail: *detail, Kind: *kind, Item: *item,
	}
	if *expires < 0 {
		return askUsageError(stderr, errors.New("--expires-in is a duration such as 30m or 2h"))
	}
	if *expires > 0 {
		req.ExpiresInMs = max(expires.Milliseconds(), 1)
	}
	if err := protocol.CheckRequest(req); err != nil {
		return askUsageError(stderr, err)
	}
	if len(files.values) > protocol.MaxRequestFiles {
		return askUsageError(stderr, fmt.Errorf("a request carries at most %d files", protocol.MaxRequestFiles))
	}
	client, err := localapi.NewDefaultClient()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n", err)
		return exitFailure
	}
	timeout := 30 * time.Second
	if len(files.values) > 0 {
		timeout = 6 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// A relative path goes as written: atcd reads it against the session's working directory, not this one.
	reply, err := client.Ask(ctx, localapi.AskRequest{RequestAsk: req, Files: files.values})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %s\n", describeRequestError(client, err))
		return exitFailure
	}
	if *asJSON {
		printJSON(stdout, reply)
		return exitOK
	}
	_, _ = io.WriteString(stdout, mcpserver.AskText(reply))
	return exitOK
}

// stringList is the value of a flag that may be given more than once, and never empty.
type stringList struct {
	flag   string
	values []string
}

func (l *stringList) String() string { return strings.Join(l.values, ",") }

func (l *stringList) Set(v string) error {
	if v == "" {
		return errors.New(l.flag + " is not empty")
	}
	l.values = append(l.values, v)
	return nil
}

func askUsageError(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "atc: %v\n%s", err, askUsage)
	return exitUsage
}

// readDetail reads the detail from a file, or from standard input for "-", up to one byte over what a detail may
// hold. The last line feed is not part of the detail.
func readDetail(name string, in io.Reader) (string, error) {
	r := in
	if name != "-" {
		f, err := os.Open(name)
		if err != nil {
			return "", fmt.Errorf("--detail-file: %w", err)
		}
		defer f.Close()
		r = f
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxStdinDetail))
	if err != nil {
		return "", fmt.Errorf("read the detail: %w", err)
	}
	return strings.TrimRight(string(raw), "\n"), nil
}

// describeRequestError is describeError, and for an atcd that is older than the owner requests says so: its socket
// has no such route, so the answer is the router's plain 404, which is no error body of atcd's.
func describeRequestError(client *localapi.Client, err error) string {
	var refused *protocol.Error
	if errors.As(err, &refused) && refused.Status == http.StatusNotFound && refused.Detail.Code == protocol.CodeInternal {
		return "this machine's atcd is older than owner requests: upgrade atcd and restart it"
	}
	return describeError(client, err)
}
