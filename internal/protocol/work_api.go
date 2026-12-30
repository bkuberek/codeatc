package protocol

import (
	"encoding/json"
	"errors"
	"path"
	"strings"
	"sync"
	"unicode"
)

// TrackerValidator validates an API kind's reference and raw configuration. A nil
// config validates the reference alone; an empty ref validates configuration alone.
type TrackerValidator func(kind, ref string, config json.RawMessage) error

var apiTrackerValidators = struct {
	sync.RWMutex
	values map[string]TrackerValidator
}{values: make(map[string]TrackerValidator)}

// RegisterTrackerValidator registers one kind's validator during package init.
// Per-kind protocol files own their validators, independent of daemon readers.
func RegisterTrackerValidator(kind string, validate TrackerValidator) {
	apiTrackerValidators.Lock()
	defer apiTrackerValidators.Unlock()
	if validate == nil || apiTrackerValidators.values[kind] != nil {
		panic("duplicate or nil tracker validator")
	}
	apiTrackerValidators.values[kind] = validate
}

func trackerValidator(kind string) TrackerValidator {
	apiTrackerValidators.RLock()
	defer apiTrackerValidators.RUnlock()
	return apiTrackerValidators.values[kind]
}

func (c TrackerConfig) validateAPI(kind string) error {
	api := APITracker(kind)
	if kind != TrackerLinear && (c.Scope != "" || len(c.Projects) > 0 || c.AssignedToMe) {
		return errors.New("scope, projects and assigned_to_me are Linear settings only")
	}
	if !api && (c.TokenFile != "" || c.Project != "" || c.Team != "" || c.Board != "" || c.URL != "" || c.Deployment != "") {
		return errors.New("API tracker settings require an API tracker kind")
	}
	if c.TokenFile != "" && (!path.IsAbs(c.TokenFile) || path.Clean(c.TokenFile) != c.TokenFile || len(c.TokenFile) > 4096 || strings.IndexFunc(c.TokenFile, unicode.IsControl) >= 0) {
		return errors.New("tracker_config.token_file is a clean absolute path on the tracker machine")
	}
	return nil
}
