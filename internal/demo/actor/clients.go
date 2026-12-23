package actor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// directorClient calls the director's socket.
type directorClient struct {
	client *http.Client
}

func newDirectorClient(socket string) *directorClient {
	return &directorClient{client: &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		}},
	}}
}

func (d *directorClient) post(ctx context.Context, path string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://director"+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("director: %s", resp.Status)
	}
	if out != nil && len(body) > 0 {
		return json.Unmarshal(body, out)
	}
	return nil
}

// atcdClient calls the machine's atcd as the session the actor is. atcd knows the caller by its process, so the
// calls are made from this process, as `atc` would make them from a session's shell.
type atcdClient struct {
	c *localapi.Client
}

func newAtcdClient(socket string) *atcdClient { return &atcdClient{c: localapi.NewClient(socket)} }

// call makes the call of a step and returns its result for the director.
func (a *agent) call(ctx context.Context, s Step) Result {
	result := Result{Lane: a.lane, ID: s.ID}
	raw, err := json.Marshal(s.Body)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	var answer any
	switch s.Call {
	case CallSend:
		var body localapi.SendRequest
		if err = json.Unmarshal(raw, &body); err == nil {
			answer, err = a.atcd.c.Send(ctx, body)
		}
	case CallAsk:
		var body localapi.AskRequest
		if err = json.Unmarshal(raw, &body); err == nil {
			answer, err = a.atcd.c.Ask(ctx, body)
		}
	case CallProgress:
		var body protocol.ProgressBody
		if err = json.Unmarshal(raw, &body); err == nil {
			answer, err = a.atcd.c.Progress(ctx, body)
		}
	case CallLaunch:
		var body protocol.LabLaunch
		if err = json.Unmarshal(raw, &body); err == nil {
			answer, err = a.atcd.c.Launch(ctx, body)
		}
	case CallEscalate:
		var body Escalate
		if err = json.Unmarshal(raw, &body); err == nil {
			answer, err = a.atcd.c.EscalateRequest(ctx, body.Request, protocol.RequestEscalateBody{Note: body.Note})
		}
	default:
		err = errors.New("no such call")
	}
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Answer, _ = json.Marshal(answer)
	return result
}
