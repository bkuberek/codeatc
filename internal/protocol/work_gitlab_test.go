package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGitLabTrackerValidation(t *testing.T) {
	for _, tc := range []struct {
		ref, config string
		valid       bool
	}{
		{"example/repo", `{}`, true}, {"example/group/repo", `{"url":"https://gitlab.example.com/prefix/api/v4","board":"12","token_file":"/home/user/.config/atcd/trackers/gitlab.toml"}`, true},
		{"example", `{}`, false}, {"example/../repo", `{}`, false}, {"example/repo?private=1", `{}`, false},
		{"example/repo", `{"url":"http://gitlab.example.com/api/v4"}`, false}, {"example/repo", `{"url":"https://user:pass@gitlab.example.com/api/v4"}`, false},
		{"example/repo", `{"url":"https://gitlab.example.com/../api/v4"}`, false}, {"example/repo", `{"url":"https://gitlab.example.com/%61pi/v4"}`, false},
		{"example/repo", `{"url":"https://gitlab.example.com/api/v4?token=x"}`, false}, {"example/repo", `{"board":"-1"}`, false},
		{"example/repo", `{"team":"example"}`, false}, {"example/repo", `{"token":"fixture"}`, false},
	} {
		_, err := ValidateTracker(TrackerGitLab, tc.ref, json.RawMessage(tc.config))
		if (err == nil) != tc.valid {
			t.Errorf("%s %s: %v", tc.ref, tc.config, err)
		}
	}
	for _, id := range []string{"#1", "example/repo#12", "example/group/repo#999"} {
		if !ValidTrackerItem(TrackerGitLab, id) {
			t.Error("refused", id)
		}
	}
	for _, id := range []string{"#0", "#01", "example/../repo#1", "E5", strings.Repeat("x", 257) + "#1"} {
		if ValidTrackerItem(TrackerGitLab, id) {
			t.Error("accepted invalid ID")
		}
	}
}
