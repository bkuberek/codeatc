// Copied from RopeShift internal/api/client.go at a830cb4 (Client, Do, readError).
// Copied from RopeShift internal/api/worker.go at a830cb4 (Register, OpenSession, Heartbeat, Desired, Upload, Watch).
// Copied from RopeShift internal/adapters/workerlink/http.go at a830cb4 (the link over the client).
// Copied from RopeShift internal/ports/worker_link.go at a830cb4 (Link).

// Package link is atcd's HTTP client of the worker protocol: register, open a session, heartbeat, read
// desired state, follow the watch stream, upload events and open relay sockets. It also holds what both ends of
// a relay socket share (the keepalive), the retry backoff and the table that tells atcd what to do with each
// refusal (worker-protocol.md, "Common rules" and "Retry, backoff and sleep").
//
// The console never uses this client against a machine: it only answers. Its tests, and those of atcd, use
// it against an httptest server, so both ends are checked against the same code.
package link

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// ErrUnreachable means nothing answered, so the caller learned nothing about the console.
var ErrUnreachable = errors.New("console unreachable")

// maxAnswer bounds an answer the client reads whole before it decodes it.
const maxAnswer = 16 << 20

// Link is atcd's side of the worker protocol. The console publishes desired state and atcd converges on
// it, so a lost notification costs latency and never correctness. A Client implements it, and atcd's tests
// of its loops use a fake.
type Link interface {
	// Register exchanges a join token for a machine credential. A retry by the same machine ID issues a
	// new credential, because the first answer may have been lost.
	Register(ctx context.Context, req protocol.RegisterRequest) (protocol.RegisterResponse, error)
	// OpenSession opens a new epoch and negotiates the protocol.
	OpenSession(ctx context.Context, req protocol.SessionRequest) (protocol.SessionResponse, error)
	// Heartbeat is the liveness proof, the resource report and the revision exchange. It checks the nonce
	// of the answer.
	Heartbeat(ctx context.Context, req protocol.HeartbeatRequest) (protocol.HeartbeatResponse, error)
	// Desired reads desired state, or an unchanged answer when since is the console's revision.
	Desired(ctx context.Context, epoch, since int64) (protocol.DesiredState, error)
	// Watch streams revision hints until the context ends or the stream dies. A hint carries no state.
	Watch(ctx context.Context, epoch, after int64) (<-chan int64, error)
	// Upload sends events in order and returns the high-water mark.
	Upload(ctx context.Context, req protocol.UploadRequest) (protocol.UploadReply, error)
	// DialRelay opens the relay socket that desired state asked for.
	DialRelay(ctx context.Context, epoch int64, relayID string) (*websocket.Conn, error)
	// SendMessage forwards a send that a session or the owner made on this machine (messaging.md, "Sending"). The
	// request carries the epoch.
	SendMessage(ctx context.Context, req protocol.SendRequest) (protocol.SendReply, error)
	// Directory reads the addresses of the live sessions.
	Directory(ctx context.Context, epoch int64) (protocol.Directory, error)
	// UploadAttachments uploads the files of a send before it is forwarded, and DownloadAttachment fetches a file
	// of a message to a session of this machine (worker-protocol.md, "Attachments").
	UploadAttachments(ctx context.Context, epoch int64, from protocol.SendFrom, files []Upload) (protocol.Attachments, error)
	DownloadAttachment(ctx context.Context, epoch int64, id string, w io.Writer, limit int64) error
	// Hosts, LabLaunch, LabStop, LabCommand, LabScreen, LabAnswer, LabProject and LabSwitch forward the coordinator tools and the owner's
	// kill switches (coordinators.md, "Tools"; worker-protocol.md, "Coordination"). The POSTs carry the epoch in their
	// body.
	Hosts(ctx context.Context, epoch int64) (protocol.Hosts, error)
	LabQueue(ctx context.Context, req protocol.LabQueueRequest) (protocol.QueueReply, error)
	LabLaunch(ctx context.Context, req protocol.LabLaunchRequest) (protocol.LabLaunchReply, error)
	LabStop(ctx context.Context, req protocol.LabStopRequest) (protocol.LabStopReply, error)
	LabCommand(ctx context.Context, req protocol.LabCommandRequest) (protocol.LabCommandReply, error)
	LabScreen(ctx context.Context, req protocol.LabScreenRequest) (protocol.LabScreenReply, error)
	LabAnswer(ctx context.Context, req protocol.LabAnswerRequest) (protocol.LabAnswerReply, error)
	LabProject(ctx context.Context, req protocol.LabProjectRequest) (protocol.ProjectSettings, error)
	LabSwitch(ctx context.Context, req protocol.LabSwitchRequest) (protocol.Switches, error)
	// Schedules and Schedule read the owner's schedules, without the actions' bodies and prompts (schedules.md,
	// "Reading from a shell or an agent"). They act as no one and carry the epoch in Lab-Epoch.
	Schedules(ctx context.Context, epoch int64) (protocol.ScheduleList, error)
	Schedule(ctx context.Context, epoch int64, schedule string, runs int) (protocol.ScheduleDetail, error)
	// LabRelaunch forwards atc_relaunch, a coordinator's relaunch of a worker it launched.
	LabRelaunch(ctx context.Context, req protocol.LabRelaunchRequest) (protocol.LabLaunchReply, error)
	// AskRequest, AnswerRequest, EscalateRequest and CancelRequest forward the owner-request tools (owner-requests.md,
	// "Tools and commands"; worker-protocol.md, "Owner requests"). Each carries the epoch and the sender in its body.
	AskRequest(ctx context.Context, req protocol.AskRequest) (protocol.AskReply, error)
	AnswerRequest(ctx context.Context, requestID string, req protocol.AnswerRequestRequest) (protocol.RequestActionReply, error)
	EscalateRequest(ctx context.Context, requestID string, req protocol.EscalateRequestRequest) (protocol.RequestActionReply, error)
	CancelRequest(ctx context.Context, requestID string, req protocol.CancelRequestRequest) (protocol.RequestActionReply, error)
	// Progress forwards atc_progress (work.md, "atc_progress").
	Progress(ctx context.Context, req protocol.ProgressRequest) (protocol.ProgressReply, error)
}

// Client is the HTTP link to a console. It is safe for concurrent use.
type Client struct {
	http       *http.Client
	base       string
	credential string
	machineID  string
	timeout    time.Duration
	watchIdle  time.Duration
}

var _ Link = (*Client)(nil)

// Option adjusts a Client.
type Option func(*Client)

// WithRequestTimeout sets the limit of every call except the watch stream and relays. The default is
// protocol.RequestTimeout.
func WithRequestTimeout(d time.Duration) Option { return func(c *Client) { c.timeout = d } }

// WithWatchIdle sets how long the watch stream may be silent before it counts as dead. The default is
// protocol.WatchDeadAfter.
func WithWatchIdle(d time.Duration) Option { return func(c *Client) { c.watchIdle = d } }

// New returns the client of a link to a console, which follows no redirect and reads no proxy from the
// environment. It refuses a URL atcd may not reach and a fingerprint that does not fit it, with a sentence
// that repeats neither. The client carries no identity until WithIdentity.
func New(link ServerLink, options ...Option) (*Client, error) {
	httpClient, base, err := newHTTPClient(link)
	if err != nil {
		return nil, err
	}
	c := &Client{http: httpClient, base: base, timeout: protocol.RequestTimeout, watchIdle: protocol.WatchDeadAfter}
	for _, option := range options {
		option(c)
	}
	return c, nil
}

// WithIdentity returns a client that identifies a machine on every call with its credential.
func (c *Client) WithIdentity(machineID, credential string) *Client {
	copied := *c
	copied.machineID, copied.credential = machineID, credential
	return &copied
}

// Close releases idle connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// BaseURL returns the console's base URL as the client keeps it.
func (c *Client) BaseURL() string { return c.base }

// call is one request of the protocol.
type call struct {
	method string
	path   string
	epoch  int64 // sent in the Lab-Epoch header when not zero
	in     any
	out    any
}

// do runs one call within the request timeout.
func (c *Client) do(ctx context.Context, k call) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	var body io.Reader
	if k.in != nil {
		raw, err := json.Marshal(k.in)
		if err != nil {
			return err
		}
		raw = protocol.ScrubNUL(raw)
		if len(raw) > protocol.MaxBodyBytes {
			return protocol.NewError(protocol.CodeTooLarge, "the request is larger than %d bytes", protocol.MaxBodyBytes)
		}
		body = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, k.method, c.base+k.path, body)
	if err != nil {
		return err
	}
	if k.in != nil {
		request.Header.Set("Content-Type", protocol.MediaJSON)
	}
	c.authorize(request.Header, k.epoch)
	response, err := c.http.Do(request)
	if err != nil {
		return c.transportError(ctx, err)
	}
	defer response.Body.Close()
	if response.StatusCode >= http.StatusBadRequest {
		return readError(response)
	}
	if k.out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxAnswer)).Decode(k.out); err != nil {
		if ctx.Err() != nil {
			return c.transportError(ctx, ctx.Err())
		}
		return fmt.Errorf("the console's answer is not what this route answers: %w", err)
	}
	return nil
}

// authorize sets the bearer credential and the epoch on a request.
func (c *Client) authorize(header http.Header, epoch int64) {
	if c.credential != "" {
		header.Set("Authorization", "Bearer "+c.credential)
	}
	if epoch != 0 {
		header.Set(protocol.HeaderEpoch, strconv.FormatInt(epoch, 10))
	}
}

// transportError separates a call the caller ended from one nothing answered.
func (c *Client) transportError(ctx context.Context, err error) error {
	if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	return fmt.Errorf("%w: %w", ErrUnreachable, err)
}

// readError decodes the error body of a response, reading at most maxAnswer bytes of it. A body that is cut,
// or is no error body, leaves the status line as the error, with the code a status of that class means.
func readError(response *http.Response) error {
	refused := &protocol.Error{Status: response.StatusCode}
	var body protocol.ErrorBody
	if err := json.NewDecoder(io.LimitReader(response.Body, maxAnswer)).Decode(&body); err != nil || body.Error.Code == "" {
		code := protocol.CodeInternal
		if response.StatusCode >= http.StatusInternalServerError {
			code = protocol.CodeUnavailable
		}
		refused.Detail = protocol.ErrorDetail{Code: code, Message: response.Status}
	} else {
		refused.Detail = body.Error
	}
	if seconds, err := strconv.ParseInt(response.Header.Get("Retry-After"), 10, 64); err == nil && seconds > 0 {
		refused.RetryAfter = time.Duration(seconds) * time.Second
	} else if refused.Detail.RetryAfterMs > 0 {
		refused.RetryAfter = time.Duration(refused.Detail.RetryAfterMs) * time.Millisecond
	}
	return refused
}

func (c *Client) machinePath(rest ...string) string {
	return protocol.MachinePath(c.machineID, rest...)
}

// Register exchanges a join token for a machine credential. It carries no bearer.
func (c *Client) Register(ctx context.Context, req protocol.RegisterRequest) (protocol.RegisterResponse, error) {
	var out protocol.RegisterResponse
	err := c.do(ctx, call{method: http.MethodPost, path: protocol.PathRegister, in: req, out: &out})
	return out, err
}

// OpenSession opens a new epoch.
func (c *Client) OpenSession(ctx context.Context, req protocol.SessionRequest) (protocol.SessionResponse, error) {
	var out protocol.SessionResponse
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("sessions"), in: req, out: &out})
	if err == nil {
		if invalid := out.Validate(); invalid != nil {
			return protocol.SessionResponse{}, fmt.Errorf("the console's session answer is unusable: %w", invalid)
		}
	}
	return out, err
}

// Heartbeat sends one heartbeat and checks that the answer carries its nonce.
func (c *Client) Heartbeat(ctx context.Context, req protocol.HeartbeatRequest) (protocol.HeartbeatResponse, error) {
	var out protocol.HeartbeatResponse
	if err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("heartbeat"), in: req, out: &out}); err != nil {
		return protocol.HeartbeatResponse{}, err
	}
	if err := out.Check(req); err != nil {
		return protocol.HeartbeatResponse{}, err
	}
	return out, nil
}

// Desired reads desired state. since is the revision atcd holds, and an unchanged answer says it is current.
// The snapshot comes back as the console sent it: atcd runs DesiredState.Sanitize on it, so that one malformed
// item does not hold back the others.
func (c *Client) Desired(ctx context.Context, epoch, since int64) (protocol.DesiredState, error) {
	var out protocol.DesiredState
	path := c.machinePath("desired") + "?" + protocol.DesiredQuery(since)
	if err := c.do(ctx, call{method: http.MethodGet, path: path, epoch: epoch, out: &out}); err != nil {
		return protocol.DesiredState{}, err
	}
	return out, nil
}

// Upload sends one batch of events.
func (c *Client) Upload(ctx context.Context, req protocol.UploadRequest) (protocol.UploadReply, error) {
	if err := req.Validate(); err != nil {
		return protocol.UploadReply{}, protocol.Invalid("%s", err.Error())
	}
	var out protocol.UploadReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("events"), in: req, out: &out})
	return out, err
}
