package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/version"
)

// joinAttempts is how many times `atcd join` calls a console that does not answer or fails in a way a retry may
// cure. A retry is the same registration: atcd generates the machine ID once (worker-protocol.md, "Register").
const joinAttempts = 6

// JoinOptions is everything `atcd join` needs.
type JoinOptions struct {
	// JoinString is the string the owner copied from the console. It is a credential until its token is spent,
	// so nothing here prints it.
	JoinString string
	// Name overrides the machine name, which is the short host name by default.
	Name  string
	Paths Paths
	// Version is atcd's version. The default is the build's.
	Version string
	// Timing scales the waits between attempts, for tests.
	Timing Timing
	// Dial builds the client of a console. The default is link.New.
	Dial func(link.ServerLink) (link.Link, error)
	// OS and Arch replace this host's in the registration. Only the demo sets them (demo.md, "Machines").
	OS, Arch string
}

// JoinResult says what `atcd join` did, without any secret.
type JoinResult struct {
	ConsoleURL string
	MachineID  string
	Name       string
}

// ShortHostName returns this machine's short host name as the console names machines: lowercase, the first
// label of the host name, with anything that is no letter, digit or hyphen turned into a hyphen.
func ShortHostName() (string, error) {
	host, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("read the host name: %w", err)
	}
	return shortName(host), nil
}

func shortName(host string) string { return protocol.MachineNameOfHost(host) }

// Join enrolls this machine: it exchanges the join string's token for a credential and writes the credential
// and the identity to the state directory, then returns. Its errors are *ExitError values with the status
// `atcd join` ends with: 2 when the join string, the token or the name is refused or the machine joined
// already, 3 when the console does not speak this protocol, and 1 for everything else.
func Join(ctx context.Context, opts JoinOptions) (JoinResult, error) {
	joinString, err := protocol.ParseJoinString(opts.JoinString)
	if err != nil {
		return JoinResult{}, &ExitError{Code: ExitJoinRefused, Err: err}
	}
	if err := opts.Paths.EnsureDir(); err != nil {
		return JoinResult{}, &ExitError{Code: ExitFailure, Err: err}
	}
	joined, err := opts.Paths.Joined()
	if err != nil {
		return JoinResult{}, &ExitError{Code: ExitFailure, Err: err}
	}
	if joined {
		return JoinResult{}, exitf(ExitJoinRefused,
			"this machine has joined a console already, and nothing changed: to join another, remove %s and %s first",
			opts.Paths.Identity, opts.Paths.Credential)
	}
	name, err := machineName(opts.Name)
	if err != nil {
		return JoinResult{}, &ExitError{Code: ExitJoinRefused, Err: err}
	}
	request := protocol.RegisterRequest{
		JoinToken: joinString.Token, MachineID: protocol.NewULID(), Name: name,
		OS: orDefault(opts.OS, runtime.GOOS), Arch: orDefault(opts.Arch, runtime.GOARCH), LabdVersion: orDefault(opts.Version, version.Version),
	}
	if err := request.Validate(); err != nil {
		return JoinResult{}, &ExitError{Code: ExitJoinRefused, Err: err}
	}
	dial := opts.Dial
	if dial == nil {
		dial = func(server link.ServerLink) (link.Link, error) { return link.New(server) }
	}
	client, err := dial(link.ServerLink{URL: joinString.ConsoleURL, CASHA256: joinString.CASHA256})
	if err != nil {
		return JoinResult{}, &ExitError{Code: ExitJoinRefused, Err: err}
	}
	response, err := register(ctx, client, request, opts.Timing)
	if err != nil {
		return JoinResult{}, err
	}
	if response.MachineID != request.MachineID || !protocol.ValidSecret(response.Credential) {
		return JoinResult{}, exitf(ExitFailure, "the console's answer to the registration is unusable: nothing was written, and the join token may be spent")
	}
	identity := Identity{ConsoleURL: joinString.ConsoleURL, CASHA256: joinString.CASHA256, MachineID: request.MachineID, Name: name}
	if err := opts.Paths.saveJoin(identity, response.Credential); err != nil {
		if errors.Is(err, errExists) {
			return JoinResult{}, exitf(ExitJoinRefused, "this machine joined a console while this join ran, and nothing was changed here: %v", err)
		}
		return JoinResult{}, &ExitError{Code: ExitFailure, Err: err}
	}
	return JoinResult{ConsoleURL: joinString.ConsoleURL, MachineID: request.MachineID, Name: name}, nil
}

func orDefault(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// machineName returns the name the machine registers under: the one given, or the short host name.
func machineName(given string) (string, error) {
	name := given
	if name == "" {
		host, err := ShortHostName()
		if err != nil {
			return "", err
		}
		name = host
	}
	if !protocol.ValidMachineName(name) {
		return "", fmt.Errorf("%q is no machine name: a name is a lowercase letter, then up to 31 letters, digits or hyphens; give one with --name", name)
	}
	if protocol.ReservedMachineName(name) {
		return "", fmt.Errorf("%q is no machine name: %s (give one with --name)", name, protocol.ReservedMachineNameMessage)
	}
	return name, nil
}

// register calls the console until it answers, and turns each refusal into the status and the sentence that
// the owner needs. A console that does not answer is called again with backoff.
func register(ctx context.Context, client link.Link, request protocol.RegisterRequest, timing Timing) (protocol.RegisterResponse, error) {
	backoff := link.Backoff{}
	for attempt := 1; ; attempt++ {
		response, err := client.Register(ctx, request)
		if err == nil {
			return response, nil
		}
		decision := link.Classify(err)
		switch decision.Action {
		case link.ActionCanceled:
			return protocol.RegisterResponse{}, exitf(ExitFailure, "join canceled")
		case link.ActionExitJoin:
			return protocol.RegisterResponse{}, &ExitError{Code: ExitJoinRefused, Err: joinRefusal(decision.Code, request.Name, err)}
		case link.ActionDrop:
			return protocol.RegisterResponse{}, &ExitError{Code: ExitJoinRefused, Err: fmt.Errorf("the console refused the registration: %w", err)}
		case link.ActionExitProtocol:
			return protocol.RegisterResponse{}, exitf(ExitProtocol,
				"the console does not speak this atcd's protocol: atcd speaks %d, the console accepts %d to %d", decision.Worker, decision.Oldest, decision.Newest)
		}
		if decision.Action == link.ActionWait && decision.Wait > time.Minute {
			return protocol.RegisterResponse{}, exitf(ExitFailure, "the console refuses more attempts for now: try again in %s", decision.Wait.Round(time.Minute))
		}
		if reason, ok := link.TrustFailure(err); ok {
			return protocol.RegisterResponse{}, exitf(ExitFailure, "atcd does not trust the console: %s", reason)
		}
		if attempt == joinAttempts {
			return protocol.RegisterResponse{}, exitf(ExitFailure, "the console did not accept the registration after %d attempts: %v", attempt, err)
		}
		if err := link.Sleep(ctx, timing.D(backoff.Failure(err))); err != nil {
			return protocol.RegisterResponse{}, exitf(ExitFailure, "join canceled")
		}
	}
}

// joinRefusal says in a sentence why the console refused a join, and what to do. It repeats nothing of the token.
func joinRefusal(code, name string, err error) error {
	switch code {
	case protocol.CodeBadJoinToken:
		return errors.New("the console does not know this join token: copy the join string again whole, or make a new one")
	case protocol.CodeJoinTokenExpired:
		return errors.New("this join token has expired: make a new join string in the console")
	case protocol.CodeJoinTokenRevoked:
		return errors.New("this join token was revoked: make a new join string in the console")
	case protocol.CodeJoinTokenUsed:
		return errors.New("this join token was used already: make a new join string in the console")
	case protocol.CodeNameTaken:
		return errors.New(protocol.NameTaken(name))
	case protocol.CodeNameMismatch:
		return fmt.Errorf("this join token is for a machine with another name, and this machine registered as %q: give its name with --name", name)
	}
	return err
}
