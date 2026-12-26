package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestPaneRefusalsKeepQueueBackpressureSeparate(t *testing.T) {
	for _, tc := range []struct {
		frame, code string
		status      int
		wait        time.Duration
	}{
		{"command_input", protocol.CodeBusy, http.StatusConflict, 0},
		{"command_submit", protocol.CodeBusy, http.StatusConflict, 0},
		{"busy", protocol.CodeUnavailable, http.StatusServiceUnavailable, time.Second},
		{"failed", protocol.CodeUnavailable, http.StatusServiceUnavailable, time.Second},
	} {
		var got *protocol.Error
		if !errors.As(paneError(protocol.ErrorFrame{Code: tc.frame, Message: "refused"}), &got) || got.Status != tc.status || got.Code() != tc.code || got.RetryAfter != tc.wait || got.Detail.RetryAfterMs != tc.wait.Milliseconds() {
			t.Fatalf("%s: %+v", tc.frame, got)
		}
		response := httptest.NewRecorder()
		protocol.WriteError(response, got)
		wantRetry := ""
		if tc.wait > 0 {
			wantRetry = "1"
		}
		if response.Code != tc.status || response.Header().Get("Retry-After") != wantRetry {
			t.Fatalf("%s: HTTP %d Retry-After=%q", tc.frame, response.Code, response.Header().Get("Retry-After"))
		}

	}
}

func TestPartialClearErrorKeepsRemovedInput(t *testing.T) {
	err := paneError(protocol.ErrorFrame{Code: "command_input", Message: "clear stalled", Cleared: "removed draft"})
	var refused *protocol.Error
	if !errors.As(err, &refused) || refused.Detail.Cleared != "removed draft" || !strings.Contains(refused.Detail.Message, "removed draft") {
		t.Fatalf("partial result lost: %v", err)
	}
	response := httptest.NewRecorder()
	protocol.WriteError(response, err)
	if !strings.Contains(response.Body.String(), `"cleared":"removed draft"`) {
		t.Fatalf("reply=%s", response.Body.String())
	}
}

func TestCommandDispatchErrorsSerializeAmbiguityWithoutRetryHints(t *testing.T) {
	for _, cause := range []error{
		protocol.NewError(protocol.CodeMachineUnreachable, "the machine did not take the request"),
		protocol.NewError(protocol.CodeMachineUnreachable, "the pane relay closed"),
		protocol.NewError(protocol.CodeMachineUnreachable, "the machine did not answer"),
		protocol.NewError(protocol.CodeUnavailable, "the machine could not do it").WaitFor(time.Second),
		context.DeadlineExceeded,
		context.Canceled,
	} {
		t.Run(cause.Error(), func(t *testing.T) {
			err := commandDispatchError(cause)
			if !errors.Is(err, ErrCommandDispatched) || !errors.Is(err, cause) {
				t.Fatalf("lost error marker/cause: %v", err)
			}
			var refused *protocol.Error
			if !errors.As(err, &refused) {
				t.Fatal("no caller-visible protocol error")
			}
			response := httptest.NewRecorder()
			protocol.WriteError(response, refused)
			var body protocol.ErrorBody
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusConflict || body.Error.Code != protocol.CodeCommandUnconfirmed || response.Header().Get("Retry-After") != "" || body.Error.RetryAfterMs != 0 {
				t.Fatalf("response: %d %s", response.Code, response.Body.String())
			}
			for _, text := range []string{"may already have been submitted", "atc screen", "atc answer -key Enter", "only if the command text is still there"} {
				if !strings.Contains(body.Error.Message, text) {
					t.Fatalf("missing %q: %s", text, response.Body.String())
				}
			}
		})
	}
}
