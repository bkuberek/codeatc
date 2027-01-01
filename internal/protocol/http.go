package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"
)

// WriteJSON answers with a JSON body. A body that cannot be encoded is a programming error and
// answers 500 internal without the body.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	raw, err := json.Marshal(body)
	if err != nil {
		WriteError(w, NewError(CodeInternal, "the answer could not be encoded"))
		return
	}
	w.Header().Set("Content-Type", MediaJSON)
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// WriteError answers with the error envelope. An *Error in err's chain sets the status, the body
// and, for a retry request, the Retry-After header in whole seconds (rounded up). Any other error
// answers 500 internal with a message that says nothing of the cause, because a cause can hold
// text that must not leave the console.
func WriteError(w http.ResponseWriter, err error) {
	var refused *Error
	if !errors.As(err, &refused) {
		refused = NewError(CodeInternal, "the console failed to answer")
	}
	if refused.RetryAfter > 0 {
		seconds := int64((refused.RetryAfter + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
	}
	status := refused.Status
	if status == 0 {
		status = StatusOf(refused.Detail.Code)
	}
	raw, marshalErr := json.Marshal(ErrorBody{Error: refused.Detail})
	if marshalErr != nil {
		status, raw = http.StatusInternalServerError, []byte(`{"error":{"code":"internal","message":"the console failed to answer"}}`)
	}
	w.Header().Set("Content-Type", MediaJSON)
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// DecodeBody reads a JSON request body of at most MaxBodyBytes into v. Unknown fields are accepted,
// so an atcd one version ahead still talks to this console. It returns an *Error: 413 too_large for a
// body over the limit and 400 invalid for anything else, and neither error repeats what the body held.
func DecodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != MediaJSON {
		return Invalid("the body is %s", MediaJSON)
	}
	return decodeJSON(http.MaxBytesReader(w, r.Body, MaxBodyBytes), v)
}

// DecodeJSON reads one JSON value of at most MaxBodyBytes from a reader into v, with the same errors as DecodeBody.
func DecodeJSON(r io.Reader, v any) error {
	return decodeJSON(io.LimitReader(r, MaxBodyBytes+1), v)
}

func decodeJSON(r io.Reader, v any) error {
	raw, err := io.ReadAll(r)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig) || len(raw) > MaxBodyBytes:
		return NewError(CodeTooLarge, "the body is larger than %d bytes", MaxBodyBytes)
	case err != nil:
		return Invalid("the body could not be read")
	}
	if hasNULEscape(raw) {
		return Invalid("the body holds a null character (\\u0000), which no field takes")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(v); err != nil {
		return Invalid("the body is not valid JSON for this route")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Invalid("the body holds more than one JSON value")
	}
	return nil
}

// hasNULEscape says whether a JSON text holds the escape \u0000 inside a string (a key or a value). Postgres
// refuses a null character in text and in jsonb, so a field that reached the store with one answered 500 and
// the sender, told to retry, retried for ever. Refusing it here covers every route that reads a body, whatever
// field the request adds later. A backslash that is itself escaped (\\u0000) is a backslash and four characters,
// not a null. A raw 0x00 byte is not valid JSON and the decoder refuses it already.
func hasNULEscape(raw []byte) bool {
	found := false
	scanNUL(raw, func(int) { found = true })
	return found
}

// ScrubNUL returns a JSON text with every \u0000 escape inside a string replaced by \ufffd (the replacement
// character), the same six bytes. atcd runs what it sends through it (the journal's event data, every request body),
// so a null character in a title, a path or a payload read from the machine never makes a heartbeat or an upload
// batch `400 invalid`: the console refuses a null (DecodeBody), one bad value must not refuse the whole
// request. A text with no null is returned as it is.
func ScrubNUL(raw []byte) []byte {
	var at []int
	scanNUL(raw, func(i int) { at = append(at, i) })
	if len(at) == 0 {
		return raw
	}
	out := bytes.Clone(raw)
	for _, i := range at {
		copy(out[i:i+6], `\ufffd`)
	}
	return out
}

// scanNUL calls found with the offset of each \u0000 escape inside a string.
func scanNUL(raw []byte, found func(int)) {
	inString := false
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case !inString:
			inString = c == '"'
		case c == '"':
			inString = false
		case c == '\\' && i+1 < len(raw):
			if raw[i+1] == 'u' && i+5 < len(raw) && string(raw[i+2:i+6]) == "0000" {
				found(i)
				i += 5
				continue
			}
			i++
		}
	}
}
