package protocol

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// JiraProjectPattern and JiraIssuePattern are the public project and issue shapes.
var JiraProjectPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,31}$`)
var JiraIssuePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]+-[1-9][0-9]*$`)

func init() { RegisterTrackerValidator(TrackerJira, validateJiraTracker) }
func validateJiraTracker(_ string, ref string, raw json.RawMessage) error {
	if ref != "" && !JiraProjectPattern.MatchString(ref) {
		return errors.New("tracker_ref of jira is an uppercase project key")
	}
	if len(raw) == 0 {
		return nil
	}
	var c TrackerConfig
	if json.Unmarshal(raw, &c) != nil {
		return errors.New("invalid jira tracker_config")
	}
	return c.validateJira()
}
func (c TrackerConfig) validateJira() error {
	u, err := url.Parse(c.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.Opaque != "" || u.RawPath != "" || strings.HasSuffix(c.URL, "/") || strings.Contains(u.Path, "..") {
		return errors.New("tracker_config.url of jira is an HTTPS API base without credentials, query or fragment")
	}
	if c.TokenFile == "" {
		return errors.New("tracker_config.token_file is required for jira")
	}
	if c.Deployment != "cloud" && c.Deployment != "data_center" {
		return errors.New("tracker_config.deployment of jira is cloud or data_center")
	}
	if c.Project != "" || c.Team != "" || c.Board != "" {
		return errors.New("tracker_config contains fields of another API tracker")
	}
	return nil
}
