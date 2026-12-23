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
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(v); err != nil {
		return Invalid("the body is not valid JSON for this route")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Invalid("the body holds more than one JSON value")
	}
	return nil
}
