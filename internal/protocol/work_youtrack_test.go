package protocol

import (
	"encoding/json"
	"testing"
)

func TestYouTrackConfiguration(t *testing.T) {
	valid := json.RawMessage(`{"url":"https://tracker.example.com/youtrack","token_file":"/config/youtrack.toml","state_map":{"triage":"backlog"}}`)
	if _, err := ValidateTracker(TrackerYouTrack, "PRJ", valid); err != nil {
		t.Fatal(err)
	}
	if !ReadableTracker(TrackerYouTrack) || !ValidTrackerItem(TrackerYouTrack, "PRJ-12") || ValidTrackerItem(TrackerYouTrack, "prj-12") {
		t.Fatal("YouTrack registration or ID mapping")
	}
	for _, raw := range []string{`{}`, `null`, `{"url":"http://tracker.example.com","token_file":"/config/youtrack.toml"}`, `{"url":"https://tracker.example.com"}`, `{"url":"https://tracker.example.com","token_file":"relative"}`, `{"url":"https://tracker.example.com","token_file":"/config/token","team":"TEAM"}`, `{"url":"https://tracker.example.com","token_file":"/config/token","state_map":{"open":"unknown"}}`} {
		if _, err := ValidateTracker(TrackerYouTrack, "PRJ", json.RawMessage(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, ref := range []string{"prj", "PRJ-12", "PRJ or OTHER", ""} {
		if _, err := ValidateTracker(TrackerYouTrack, ref, valid); err == nil {
			t.Errorf("accepted ref=%q", ref)
		}
	}
}
