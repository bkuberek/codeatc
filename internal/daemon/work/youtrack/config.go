// Package youtrack reads YouTrack issues using a permanent token belonging to a
// read-only account. It never writes to the tracker.
package youtrack

import (
	"encoding/json"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// IssuePattern bounds issue identifiers used for detail requests.
var IssuePattern = protocol.YouTrackIssuePattern

// Config contains the nonsecret owner settings; the token stays on the daemon.
type Config struct {
	URL       string            `json:"url"`
	TokenFile string            `json:"token_file"`
	StateMap  map[string]string `json:"state_map,omitempty"`
}

// Validate checks settings without opening the local credential file.
func (c Config) Validate(project string) error {
	if err := protocol.ValidateTrackerRef(protocol.TrackerYouTrack, project); err != nil {
		return err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = protocol.ValidateTracker(protocol.TrackerYouTrack, project, raw)
	return err
}
