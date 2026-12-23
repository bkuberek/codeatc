// Copied from RopeShift internal/adapters/otel/receiver.go at a830cb4.

package otel

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"
)

// DefaultAddr is where each atcd listens for the CLIs on its machine. The receiver never listens on another
// interface.
const DefaultAddr = "127.0.0.1:7319"

// MaxBodyBytes is the largest request body, and the largest it may decode to when gzip-encoded. A larger one
// is refused with 413.
const MaxBodyBytes = 4 << 20

// Batch is one accepted request, after parsing and redaction.
type Batch struct {
	Signal     Signal
	ReceivedAt time.Time
	// Request is the redacted request, which is what a forwarder sends on.
	Request Request
	// Header is the headers of the request as it arrived. A forwarder passes some of them on; nothing else may
	// read a value from it, because it can hold a token.
	Header http.Header
	// Records are the flattened data points or log records of Request.
	Records []Record
}

// Sink is where the receiver puts what it takes. Accept must not wait on the network: the receiver answers the
// CLI once Accept returns, and the answer never waits for an upload. An error is a request the sink cannot take
// now, which the receiver answers with 503 so the CLI tries again; a sink that is full says so this way.
type Sink interface {
	Accept(Batch) error
}

// SinkFunc is a Sink in a function.
type SinkFunc func(Batch) error

// Accept calls the function.
func (f SinkFunc) Accept(b Batch) error { return f(b) }

// Receiver is atcd's embedded OTLP/HTTP receiver (metrics.md, "Local OTLP receiver"). It takes JSON on
// POST /v1/metrics and POST /v1/logs, redacts the request, and hands it to its Sink. It answers a request it
// cannot take with the status OTLP names, so a sender neither retries what can never succeed nor drops what
// could:
//
//   - 200 `{}` once the request is parsed, redacted and queued.
//   - 400 for malformed JSON, 413 for a body over 4 MiB, 415 for anything but JSON (a protobuf body).
//   - 404 for every other route, traces among them, and 405 for a method other than POST.
//   - 403 for a request that names another host than loopback or carries an Origin header, which is what a
//     rebinding page sends. The receiver has no credential, because every process that can reach loopback
//     already runs as the owner (security.md, "Local telemetry receiver").
//   - 503 when the sink cannot take the request now.
type Receiver struct {
	sink   Sink
	now    func() time.Time
	report func(error)
}

// Option adjusts a Receiver.
type Option func(*Receiver)

// WithClock sets the clock that stamps ReceivedAt, for tests.
func WithClock(now func() time.Time) Option { return func(r *Receiver) { r.now = now } }

// WithReporter sets where the receiver reports an error of its sink.
func WithReporter(report func(error)) Option { return func(r *Receiver) { r.report = report } }

// NewReceiver returns a receiver that hands every accepted request to the sink.
func NewReceiver(sink Sink, options ...Option) *Receiver {
	r := &Receiver{sink: sink, now: time.Now, report: func(error) {}}
	for _, option := range options {
		option(r)
	}
	return r
}

func signalOf(path string) (Signal, bool) {
	for _, signal := range Signals() {
		if path == signal.Path() {
			return signal, true
		}
	}
	return "", false
}

// ServeHTTP takes one export request.
func (r *Receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	signal, ok := signalOf(req.URL.Path)
	if !ok {
		http.NotFound(w, req)
		return
	}
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !loopbackHost(req.Host) || req.Header.Get("Origin") != "" {
		http.Error(w, "this receiver takes telemetry from the CLIs of this machine", http.StatusForbidden)
		return
	}
	if media, _, err := mime.ParseMediaType(req.Header.Get("Content-Type")); err != nil || media != "application/json" {
		http.Error(w, "this receiver takes OTLP over HTTP with JSON", http.StatusUnsupportedMediaType)
		return
	}
	raw, status, err := readBody(w, req)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	request, err := Decode(signal, raw)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	redacted := request.Redact()
	batch := Batch{Signal: signal, ReceivedAt: r.now(), Request: redacted, Header: req.Header.Clone(), Records: Flatten(redacted)}
	if err := r.sink.Accept(batch); err != nil {
		r.report(fmt.Errorf("telemetry sink: %w", err))
		w.Header().Set("Retry-After", "1")
		http.Error(w, "the receiver cannot take this now", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, "{}")
}

// errTooLarge is a body over MaxBodyBytes, before or after decoding.
var errTooLarge = errors.New("the request is over the receiver's limit of 4 MiB")

// readBody reads the request's body within the limit, undoing a gzip encoding within the same limit. It
// returns the status of the refusal when it fails.
func readBody(w http.ResponseWriter, req *http.Request) ([]byte, int, error) {
	if req.ContentLength > MaxBodyBytes {
		return nil, http.StatusRequestEntityTooLarge, errTooLarge
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, req.Body, MaxBodyBytes))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		return nil, http.StatusRequestEntityTooLarge, errTooLarge
	case err != nil:
		return nil, http.StatusBadRequest, errors.New("the request body could not be read")
	}
	switch strings.ToLower(req.Header.Get("Content-Encoding")) {
	case "", "identity":
		return raw, 0, nil
	case "gzip":
		reader, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, http.StatusBadRequest, errors.New("the request body is not gzip")
		}
		defer reader.Close()
		decoded, err := io.ReadAll(io.LimitReader(reader, MaxBodyBytes+1))
		switch {
		case err != nil:
			return nil, http.StatusBadRequest, errors.New("the request body is not gzip")
		case len(decoded) > MaxBodyBytes:
			return nil, http.StatusRequestEntityTooLarge, errTooLarge
		}
		return decoded, 0, nil
	}
	return nil, http.StatusUnsupportedMediaType, errors.New("this receiver takes an identity or gzip content encoding")
}

// loopbackHost refuses a request that names another host, which is what a rebinding page sends.
func loopbackHost(host string) bool {
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		name = host
	}
	if name == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(name, "[]"))
	return ip != nil && ip.IsLoopback()
}
