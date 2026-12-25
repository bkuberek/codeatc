package protocol

import (
	"encoding/json"
	"errors"
	"regexp"
)

const GitHubAPIBase = "https://api.github.com"

var githubRepository = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100}$`)
var githubProject = regexp.MustCompile(`^(users|orgs)/[A-Za-z0-9-]{1,39}/projects/[1-9][0-9]{0,8}$`)

func init() { RegisterTrackerValidator(TrackerGitHub, validateGitHubTracker) }

func validateGitHubTracker(_ string, ref string, raw json.RawMessage) error {
	if ref != "" && !githubRepository.MatchString(ref) && !githubProject.MatchString(ref) {
		return errors.New("tracker_ref of github is owner/repo or users/<login>/projects/<number> or orgs/<org>/projects/<number>")
	}
	var c TrackerConfig
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &c); err != nil {
			return errors.New("invalid github tracker_config")
		}
	}
	if c.URL != "" && c.URL != GitHubAPIBase {
		return errors.New("tracker_config.url of github is https://api.github.com")
	}
	if c.Project != "" && !githubProject.MatchString(c.Project) {
		return errors.New("tracker_config.project is users/<login>/projects/<number> or orgs/<org>/projects/<number>")
	}
	if githubProject.MatchString(ref) && c.Project != "" && c.Project != ref {
		return errors.New("tracker_ref and tracker_config.project name different projects")
	}
	if c.Team != "" || c.Board != "" || c.Deployment != "" {
		return errors.New("tracker_config.team, board and deployment are not github settings")
	}
	return nil
}
