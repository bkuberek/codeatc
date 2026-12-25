package protocol

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// YouTrackIssuePattern bounds identifiers used for launches and detail requests.
var YouTrackIssuePattern = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}-[1-9][0-9]{0,9}$`)
var youTrackProjectPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}$`)

func init() { RegisterTrackerValidator(TrackerYouTrack, validateYouTrackTracker) }

func validateYouTrackTracker(_ string, ref string, raw json.RawMessage) error {
	if ref != "" && !youTrackProjectPattern.MatchString(ref) {
		return errors.New("tracker_ref of youtrack is an uppercase project short name of at most 10 characters")
	}
	if raw == nil {
		return nil
	}
	var c TrackerConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return errors.New("invalid youtrack tracker_config")
	}

	u, err := url.Parse(c.URL)
	if err != nil || len(c.URL) > 2048 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.ForceQuery || strings.ContainsAny(c.URL, "\\\r\n\t") {
		return errors.New("tracker_config.url of youtrack is an HTTPS instance URL without credentials, query, or fragment")
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == ".." || part == "." {
			return errors.New("tracker_config.url of youtrack has no traversal")
		}
	}
	if c.TokenFile == "" {
		return errors.New("tracker_config.token_file is required for youtrack")
	}
	if c.Deployment != "" || c.Project != "" || c.Team != "" || c.Board != "" {
		return errors.New("youtrack uses tracker_ref for its project and accepts no deployment, project, team, or board settings")
	}
	return nil
}
