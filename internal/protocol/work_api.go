package protocol

import (
	"errors"
	"path"
	"strings"
	"unicode"
)

// validateAPI is the validation seam for per-kind API settings. Each new reader adds
// its own case, reference validation, and permitted fields alongside its implementation.
func (c TrackerConfig) validateAPI(kind string) error {
	api := kind == TrackerGitHub || kind == TrackerLinear || kind == TrackerYouTrack || kind == TrackerJira
	if !api && (c.Host != "" || c.TokenFile != "" || c.Project != "" || c.Team != "" || c.Board != "" || c.URL != "" || c.Deployment != "") {
		return errors.New("API tracker settings require an API tracker kind")
	}
	if c.TokenFile != "" && (!path.IsAbs(c.TokenFile) || path.Clean(c.TokenFile) != c.TokenFile || len(c.TokenFile) > 4096 || strings.IndexFunc(c.TokenFile, unicode.IsControl) >= 0) {
		return errors.New("tracker_config.token_file is a clean absolute path on the tracker machine")
	}
	switch kind {
	case TrackerGitHub:
		if c.URL != "" || c.Deployment != "" {
			return errors.New("tracker_config.url and deployment are not github settings")
		}
		if c.Host != "" && c.Host != "https://api.github.com/graphql" {
			return errors.New("tracker_config.host of github is https://api.github.com/graphql")
		}
		if c.Project != "" && !githubProject.MatchString(c.Project) {
			return errors.New("tracker_config.project is users/<login>/projects/<number> or orgs/<org>/projects/<number>")
		}
		if c.Team != "" || c.Board != "" {
			return errors.New("tracker_config.team and board are not github settings")
		}
	}
	return nil
}
