package link

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Watch streams revision hints. The stream is an ordinary outbound request, and Last-Event-ID resumes it. The
// channel closes when the stream ends, and atcd then reconnects with its backoff. A stream that sends no byte
// for the idle limit (45 seconds by default, three missed keepalives) counts as dead and is closed here.
//
// The channel holds the newest hint: a slow reader loses an older hint, never the latest, which is all a
// hint says (a revision greater than the one the reader holds).
func (c *Client) Watch(ctx context.Context, epoch, after int64) (<-chan int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+c.machinePath("watch"), nil)
	if err != nil {
		cancel()
		return nil, err
	}
	request.Header.Set("Accept", "text/event-stream")
	request.Header.Set("Last-Event-ID", strconv.FormatInt(after, 10))
	c.authorize(request.Header, epoch)
	//nolint:bodyclose // the stream's goroutine closes the body when the stream ends, and an error answer closes it below
	response, err := c.http.Do(request)
	if err != nil {
		cancel()
		return nil, c.transportError(ctx, err)
	}
	if response.StatusCode >= http.StatusBadRequest {
		defer cancel()
		defer response.Body.Close()
		return nil, readError(response)
	}
	hints := make(chan int64, 1)
	go func() {
		defer close(hints)
		defer cancel()
		defer response.Body.Close()
		idle := time.AfterFunc(c.watchIdle, cancel)
		defer idle.Stop()
		lines := bufio.NewScanner(response.Body)
		for lines.Scan() {
			idle.Reset(c.watchIdle)
			rev, ok, err := hintOf(lines.Text())
			if err != nil {
				return
			}
			if ok {
				offer(hints, rev)
			}
		}
	}()
	return hints, nil
}

// hintOf reads one line of the stream. Only a data line carries a hint; id, event and comment lines say nothing more.
func hintOf(line string) (rev int64, ok bool, err error) {
	data, found := strings.CutPrefix(line, "data:")
	if !found {
		return 0, false, nil
	}
	var event protocol.WatchEvent
	if err := json.Unmarshal([]byte(strings.TrimSpace(data)), &event); err != nil {
		return 0, false, fmt.Errorf("a hint of the watch stream is malformed: %w", err)
	}
	return event.Rev, true, nil
}

// offer puts a hint in a channel of one, replacing the older hint when the reader has not taken it. Only
// the goroutine that calls offer sends, so this ends after at most one replacement.
func offer(hints chan int64, rev int64) {
	for {
		select {
		case hints <- rev:
			return
		default:
		}
		select {
		case <-hints:
		default:
		}
	}
}
