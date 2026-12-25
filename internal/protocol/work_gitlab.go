package protocol

import (
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"
)

const GitLabAPIBase = "https://gitlab.com/api/v4"

const gitlabProjectPath = `[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)+`

var gitlabProject = regexp.MustCompile(`^` + gitlabProjectPath + `$`)
var gitlabBoard = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)

// GitLabIssuePattern accepts project-local IIDs and qualified subgroup paths.
var GitLabIssuePattern = regexp.MustCompile(`^(` + gitlabProjectPath + `)?#[1-9][0-9]{0,9}$`)

func init() { RegisterTrackerValidator(TrackerGitLab, validateGitLabTracker) }

func validateGitLabTracker(_ string, ref string, raw json.RawMessage) error {
	if ref != "" && (len(ref) > MaxTrackerRef || !gitlabProject.MatchString(ref)) {
		return errors.New("tracker_ref of gitlab is a project path such as example/repo or example/group/repo")
	}
	var c TrackerConfig
	if len(raw) > 0 && json.Unmarshal(raw, &c) != nil {
		return errors.New("invalid gitlab tracker_config")
	}
	if c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || !strings.HasSuffix(u.Path, "/api/v4") || path.Clean(u.Path) != u.Path || strings.Contains(u.Path, "//") || strings.IndexFunc(c.URL, unicode.IsControl) >= 0 {
			return errors.New("tracker_config.url of gitlab is a clean HTTPS API base ending in /api/v4")
		}
	}
	if c.Board != "" && !gitlabBoard.MatchString(c.Board) {
		return errors.New("tracker_config.board of gitlab is a positive numeric board ID")
	}
	if c.Project != "" || c.Team != "" || c.Deployment != "" {
		return errors.New("tracker_config.project, team and deployment are not gitlab settings")
	}
	return nil
}
