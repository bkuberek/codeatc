// Package localapi is the request API that atcd serves to `atc` and `atc mcp` on its Unix socket
// (security.md, "Local socket"; messaging.md, "Sending"). It holds the socket's location, the JSON shapes
// of the answers, and the client that `atc` calls them with. It imports nothing of atcd's, so `atc` links
// no journal and no console client.
//
// The API is HTTP over the socket: each route answers one JSON body, and a refusal answers the error
// envelope of the worker protocol. atcd identifies the process at the other end of the socket from the
// socket's peer credentials, and every answer that depends on who is asking says so with a Caller.
package localapi

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bkuberek/codeatc/internal/compat"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Names of the daemon's local state.
const (
	// EnvStateDir overrides the state directory, for tests.
	EnvStateDir = "ATCD_STATE_DIR"
	// SocketFile is the file name of the socket in the state directory.
	SocketFile = "atcd.sock"
	// OldSocketFile is the socket of labd, atcd's name before the rename to CodeATC.
	OldSocketFile = "labd.sock"
	// IdentityFile and CredentialFile are the files of a machine that joined a console, in the state directory.
	IdentityFile   = "identity.json"
	CredentialFile = "credential"
)

// The routes of the local API.
const (
	// PathStatus answers GET with the daemon's Status.
	PathStatus = "/v1/status"
	// PathWhoami answers GET with the Caller that atcd identifies at the other end of the socket.
	PathWhoami = "/v1/whoami"
	// PathSend answers POST of a SendRequest with the protocol.SendReply of the send. atcd decides who the
	// sender is, from the peer process, uploads the files it attaches, and forwards the send to the console
	// (messaging.md, "Sending").
	PathSend = "/v1/send"
	// PathSessions answers GET with the protocol.Directory: the sessions and the addresses that reach them.
	PathSessions = "/v1/sessions"
	// PathWaiting answers GET with the Waiting messages of the calling session: what atcd holds for it that no turn
	// of the session has taken yet (messaging.md, "Waiting messages"). POST answers the same, but only the messages
	// it has not answered a POST with before, and remembers them, so a hook that asks after every tool call names
	// each message once.
	PathWaiting = "/v1/waiting"
)

// StateDir returns the daemon's state directory: ATCD_STATE_DIR when it is set, else ~/.local/state/atcd.
func StateDir() (string, error) {
	if dir := compat.Getenv(EnvStateDir); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", fmt.Errorf("%s is not a usable path: %w", EnvStateDir, err)
		}
		return abs, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home directory: %w", err)
	}
	return filepath.Join(home, ".local", "state", "atcd"), nil
}

// SocketPath returns the path of atcd's socket. When it is not there, ATCD_STATE_DIR is unset and the socket of
// labd, atcd's name before the rename to CodeATC, is, it is that one: a labd that runs until the owner restarts it
// (deployment.md, "Old directories").
func SocketPath() (string, error) {
	dir, err := StateDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, SocketFile)
	if _, err := os.Lstat(path); err == nil || compat.Getenv(EnvStateDir) != "" {
		return path, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		old := filepath.Join(compat.DaemonStateDir(home).Old, OldSocketFile)
		if _, err := os.Lstat(old); err == nil && compat.MayTouch(old) {
			return old, nil
		}
	}
	return path, nil
}

// SendRequest is the body of PathSend: a send, and the files to attach to it by their absolute paths on this
// machine (messaging.md, "Attachments"). atcd checks and uploads the files, and the send names them by the IDs the
// console gives; a send through the socket never names attachment IDs itself.
type SendRequest struct {
	protocol.SendBody
	Attach []string `json:"attach,omitempty"`
}

// Waiting is the answer of PathWaiting.
type Waiting struct {
	Messages []WaitingMessage `json:"messages"`
}

// WaitingMessage is a message that atcd holds for the calling session and that no turn of the session has taken
// yet: one not handed off yet, or one handed off (to `codex queue`, which delivers it when the current turn ends)
// and not admitted yet.
type WaitingMessage struct {
	Body string `json:"body,omitempty"`
	ID   string `json:"id"`
	// From is the sender as the message's first line names it (messaging.md, "What the recipient sees"), empty
	// when atcd no longer knows it.
	From string `json:"from,omitempty"`
	Kind string `json:"kind,omitempty"`
	// HandedOff says the provider's mechanism took the message, and the session receives it when its turn ends.
	HandedOff bool `json:"handed_off"`
}

// ErrNotRunning says nothing listens on atcd's socket: atcd is not running, or this is not the machine's
// state directory.
var ErrNotRunning = errors.New("atcd is not running")

// CallerKind says who atcd takes the process at the other end of the socket to be.
type CallerKind string

// The kinds of caller (messaging.md, "Sending").
const (
	// CallerSession is a process inside a known session: an agent. It never chooses its own identity.
	CallerSession CallerKind = "session"
	// CallerOwner is an interactive shell of the owner that is no part of a session.
	CallerOwner CallerKind = "owner"
	// CallerRefused is any other process. It may read the daemon's status and nothing that acts as someone.
	CallerRefused CallerKind = "refused"
)

// Caller is the identity atcd found for a request.
type Caller struct {
	Kind CallerKind `json:"kind"`
	// PID is the process that connected to the socket, from the socket's peer credentials.
	PID int `json:"pid"`
	// The fields below name the session of a CallerSession: the agent process that the caller descends from.
	LaneID     string `json:"lane_id,omitempty"`
	Generation int    `json:"generation,omitempty"`
	Provider   string `json:"provider,omitempty"`
	SessionPID int    `json:"session_pid,omitempty"`
	// Reason says why a CallerRefused was refused.
	Reason string `json:"reason,omitempty"`
}

// Link states of the daemon's connection to the console.
const (
	// LinkConnecting is the state before the first session opens.
	LinkConnecting = "connecting"
	// LinkConnected says the last heartbeat was answered.
	LinkConnected = "connected"
	// LinkUnreachable says the console does not answer, and atcd keeps retrying with backoff.
	LinkUnreachable = "unreachable"
	// LinkCredentialRefused says the console refused the machine's credential: join again.
	LinkCredentialRefused = "credential_refused"
)

// Status is what `atc status` shows.
type Status struct {
	Version   string `json:"version"`
	PID       int    `json:"pid"`
	StartedAt int64  `json:"started_at"`
	Machine   struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"machine"`
	Console ConsoleStatus `json:"console"`
	Events  EventsStatus  `json:"events"`
	// Sessions is how many live sessions discovery reports. Discovery says whether discovery is running, and
	// DiscoveryComplete whether it has seen the whole machine (the process table and every tmux socket); it
	// is running but not complete while the machine is still being read, or when a tool it needs is missing.
	Sessions          int        `json:"sessions"`
	Discovery         bool       `json:"discovery"`
	DiscoveryComplete bool       `json:"discovery_complete"`
	OTLP              OTLPStatus `json:"otlp"`
	Warnings          []string   `json:"warnings,omitempty"`
	Caller            Caller     `json:"caller"`
}

// ConsoleStatus is the state of the link to the console.
type ConsoleStatus struct {
	URL string `json:"url"`
	// State is one of the Link constants.
	State string `json:"state"`
	// Since is when the state began, in epoch milliseconds.
	Since int64 `json:"since"`
	// Error is the last failure, without any credential. Empty when the link works.
	Error           string `json:"error,omitempty"`
	Epoch           int64  `json:"epoch,omitempty"`
	Protocol        int    `json:"protocol,omitempty"`
	LastHeartbeatAt int64  `json:"last_heartbeat_at,omitempty"`
	DesiredRev      int64  `json:"desired_rev"`
}

// EventsStatus is the journal's state.
type EventsStatus struct {
	// LastSeq is the newest sequence number journaled, Confirmed the console's high-water mark, and
	// Pending how many journaled events the console has not confirmed.
	LastSeq   int64 `json:"last_seq"`
	Confirmed int64 `json:"confirmed"`
	Pending   int64 `json:"pending"`
}

// OTLPStatus is the telemetry receiver's state.
type OTLPStatus struct {
	Addr      string `json:"addr"`
	Listening bool   `json:"listening"`
}
