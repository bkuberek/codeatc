package daemon

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
)

// linkState is what `atc status` says of the connection to the console. It is safe for concurrent use.
type linkState struct {
	url        string
	credential string
	now        func() time.Time

	mu            sync.Mutex
	state         string
	since         time.Time
	lastError     string
	epoch         int64
	protocol      int
	lastHeartbeat time.Time
	failing       bool

	desiredRev atomic.Int64
	confirmed  atomic.Int64
}

func newLinkState(url, credential string, now func() time.Time) *linkState {
	return &linkState{url: url, credential: credential, now: now, state: localapi.LinkConnecting, since: now()}
}

// set moves to a state, and keeps the time the state began.
func (s *linkState) set(state string) {
	if s.state != state {
		s.state, s.since = state, s.now()
	}
}

// opened records an open session. The link is not connected until a heartbeat is answered.
func (s *linkState) opened(epoch int64, protocol int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.epoch, s.protocol = epoch, protocol
}

// heartbeatOK records an answered heartbeat.
func (s *linkState) heartbeatOK() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.set(localapi.LinkConnected)
	s.lastError, s.failing = "", false
	s.lastHeartbeat = s.now()
}

// failed records a failed call, and says whether it is the first since the link last worked. The text keeps
// any credential out of what `atc status` shows.
func (s *linkState) failed(err error) (first bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != localapi.LinkCredentialRefused {
		s.set(localapi.LinkUnreachable)
	}
	text := err.Error()
	if s.credential != "" {
		text = strings.ReplaceAll(text, s.credential, "[credential]")
	}
	s.lastError = text
	first, s.failing = !s.failing, true
	return first
}

// refused records that the console refused the machine's credential.
func (s *linkState) refused() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.set(localapi.LinkCredentialRefused)
	s.lastError = "the console refused the machine's credential: join again with `atcd join <join-string>`"
}

// console returns the console part of the status.
func (s *linkState) console() localapi.ConsoleStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := localapi.ConsoleStatus{
		URL: s.url, State: s.state, Since: s.since.UnixMilli(), Error: s.lastError,
		Epoch: s.epoch, Protocol: s.protocol, DesiredRev: s.desiredRev.Load(),
	}
	if !s.lastHeartbeat.IsZero() {
		status.LastHeartbeatAt = s.lastHeartbeat.UnixMilli()
	}
	return status
}
