package terminal

import (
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
