package localapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// requestTimeout bounds one call to atcd. The daemon answers most calls from memory; a send waits for the
// console, which atcd gives up on after 15 seconds, so a call that takes longer than this means atcd is stuck.
const requestTimeout = 25 * time.Second

// transferTimeout bounds a send with attachments, which atcd uploads to the console before it forwards the send.
const transferTimeout = 6 * time.Minute

// maxAnswer bounds what the client reads of an answer.
const maxAnswer = 8 << 20

// Client calls atcd over its socket. It is safe for concurrent use.
type Client struct {
	socket string
	http   *http.Client
	// long is the client of the calls that move files.
	long *http.Client
}

// NewClient returns a client of the daemon that listens on a socket path.
func NewClient(socket string) *Client {
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}
	return &Client{
		socket: socket,
		http:   &http.Client{Transport: transport, Timeout: requestTimeout},
		long:   &http.Client{Transport: transport, Timeout: transferTimeout},
	}
}

// NewDefaultClient returns a client of the daemon of this machine and user.
func NewDefaultClient() (*Client, error) {
	path, err := SocketPath()
	if err != nil {
		return nil, err
	}
	return NewClient(path), nil
}

// Socket returns the socket path the client calls.
func (c *Client) Socket() string { return c.socket }

// Call runs one request and decodes a JSON answer into out, when out is not nil. A refusal comes back as the
// daemon's *protocol.Error, and a daemon that is not there as ErrNotRunning.
func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	return c.call(ctx, c.http, method, path, in, out)
}

func (c *Client) call(ctx context.Context, client *http.Client, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://labd"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		request.Header.Set("Content-Type", protocol.MediaJSON)
	}
	response, err := client.Do(request)
	if err != nil {
		return c.dialError(err)
	}
	defer response.Body.Close()
	if response.StatusCode >= http.StatusBadRequest {
		return readError(response)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxAnswer)).Decode(out); err != nil {
		return fmt.Errorf("atcd's answer is not what this route answers: %w", err)
	}
	return nil
}

// dialError says ErrNotRunning when nothing listens on the socket, and the cause otherwise.
func (c *Client) dialError(err error) error {
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("%w: nothing listens on %s", ErrNotRunning, c.socket)
	}
	return fmt.Errorf("call atcd on %s: %w", c.socket, err)
}

// readError decodes the error envelope of an answer.
func readError(response *http.Response) error {
	refused := &protocol.Error{Status: response.StatusCode}
	var body protocol.ErrorBody
	if err := json.NewDecoder(io.LimitReader(response.Body, maxAnswer)).Decode(&body); err != nil || body.Error.Code == "" {
		refused.Detail = protocol.ErrorDetail{Code: protocol.CodeInternal, Message: response.Status}
	} else {
		refused.Detail = body.Error
	}
	if seconds, err := strconv.ParseInt(response.Header.Get("Retry-After"), 10, 64); err == nil && seconds > 0 {
		refused.RetryAfter = time.Duration(seconds) * time.Second
	}
	return refused
}

// Status reads the daemon's status.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var status Status
	err := c.Call(ctx, http.MethodGet, PathStatus, nil, &status)
	return status, err
}

// Whoami asks who atcd takes this process to be.
func (c *Client) Whoami(ctx context.Context) (Caller, error) {
	var caller Caller
	err := c.Call(ctx, http.MethodGet, PathWhoami, nil, &caller)
	return caller, err
}

// Send sends a message as whoever atcd takes this process to be: a session, or the owner at an interactive shell.
// A refusal comes back as *protocol.Error with the console's code: not_found for an address that names nothing,
// ambiguous for a name that names two sessions, undeliverable or lane_ended for a recipient that cannot take it,
// limit_reached (with the time to wait) for a guard, and forbidden when atcd finds no sender.
func (c *Client) Send(ctx context.Context, req SendRequest) (protocol.SendReply, error) {
	var reply protocol.SendReply
	client := c.http
	if len(req.Attach) > 0 {
		client = c.long
	}
	err := c.call(ctx, client, http.MethodPost, PathSend, req, &reply)
	return reply, err
}

// Sessions reads the addresses of the live sessions. The session that asks is marked self.
func (c *Client) Sessions(ctx context.Context) (protocol.Directory, error) {
	var directory protocol.Directory
	err := c.Call(ctx, http.MethodGet, PathSessions, nil, &directory)
	return directory, err
}

// Waiting reads the messages that atcd holds for the calling session and that no turn of it has taken yet. With
// notice, it reads only those no earlier notice named, and atcd remembers that they were named.
func (c *Client) Waiting(ctx context.Context, notice bool) (Waiting, error) {
	method := http.MethodGet
	if notice {
		method = http.MethodPost
	}
	var waiting Waiting
	err := c.Call(ctx, method, PathWaiting, nil, &waiting)
	return waiting, err
}
