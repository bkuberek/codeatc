package protocol

import (
	"encoding/json"
	"errors"
	"regexp"
)

var (
	LinearTeamPattern    = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}$`)
	LinearIssuePattern   = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}-[1-9][0-9]{0,9}$`)
	linearProjectPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

func init() { RegisterTrackerValidator(TrackerLinear, validateLinearTracker) }

func validateLinearTracker(_ string, ref string, raw json.RawMessage) error {
	if ref != "" && !LinearTeamPattern.MatchString(ref) {
		return errors.New("tracker_ref of linear is a team key such as ENG")
	}
	if raw == nil {
		return nil
	}
	var c TrackerConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return errors.New("invalid linear tracker_config")
	}

	if c.URL != "" && c.URL != "https://api.linear.app/graphql" {
		return errors.New("tracker_config.url of linear is https://api.linear.app/graphql")
	}
	if c.Project != "" && !linearProjectPattern.MatchString(c.Project) {
		return errors.New("tracker_config.project of linear is a project UUID")
	}
	if c.Team != "" || c.Board != "" || c.Deployment != "" {
		return errors.New("linear takes its team from tracker_ref and has no board setting")
	}
	if c.TokenFile == "" {
		return errors.New("tracker_config.token_file of linear names a read-only key file on the tracker machine")
	}
	return nil
}
