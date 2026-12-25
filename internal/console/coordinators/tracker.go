package coordinators

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// resolveTracker resolves a change of the tracker against the project (work.md, "Trackers"): the kind, its
// reference and its config change together and are validated together. A nil field is left as it is; a new kind
// clears the config unless the body names one; none clears both; an empty reference is .beads for beads and refused
// for files. It sets in.TrackerRef and in.TrackerConfig to what the store should write (nil: unchanged).
func (in *projectInput) resolveTracker(p store.Project) error {
	if in.TrackerKind == nil && in.TrackerRef == nil && in.TrackerConfig == nil {
		return nil
	}
	kind := p.TrackerKind
	changed := in.TrackerKind != nil && *in.TrackerKind != p.TrackerKind
	if in.TrackerKind != nil {
		kind = *in.TrackerKind
	}
	ref := deref(p.TrackerRef)
	if in.TrackerRef != nil {
		ref = strings.TrimSpace(*in.TrackerRef)
	} else if changed {
		ref = ""
	}
	config := p.TrackerConfig
	if in.TrackerConfig != nil {
		config = *in.TrackerConfig
	} else if changed {
		config = nil
	}
	switch kind {
	case protocol.TrackerNone:
		if in.TrackerKind == nil && in.TrackerRef != nil && ref != "" {
			return protocol.Invalid("tracker_ref needs a tracker_kind other than none")
		}
		if in.TrackerConfig != nil {
			if _, err := protocol.ParseTrackerConfig(protocol.TrackerNone, *in.TrackerConfig); err != nil {
				return protocol.Invalid("%s", err)
			}
		}
		ref, config = "", nil
	case protocol.TrackerBeads:
		if ref == "" {
			ref = protocol.BeadsOwnDatabase
		}
	case protocol.TrackerGitHub, protocol.TrackerLinear, protocol.TrackerYouTrack, protocol.TrackerGitLab:
	case protocol.TrackerJira:
		if ref == "" {
			return protocol.Invalid("tracker_ref: jira needs a project key")
		}
	case protocol.TrackerFiles:
		if ref == "" {
			return protocol.Invalid("tracker_ref: files needs a glob of task files, such as odd/tasks/*.md, or a table file")
		}
	default:
		return protocol.Invalid("tracker_kind is one of %s", strings.Join(protocol.TrackerKinds, ", "))
	}
	if _, err := protocol.ValidateTracker(kind, ref, config); err != nil {
		return protocol.Invalid("%s", err)
	}
	if len(bytes.TrimSpace(config)) == 0 || string(bytes.TrimSpace(config)) == "null" {
		config = json.RawMessage(`{}`)
	}
	in.TrackerRef, in.TrackerConfig = &ref, &config
	return nil
}

// trackerMachineID resolves tracker_machine (or tracker_machine_id), by name or ID, to the ID the store writes: ""
// for the default. A machine that is unknown or revoked is 400 invalid.
func (m *Module) trackerMachineID(ctx context.Context, in projectInput) (*string, error) {
	if in.TrackerMachine == nil {
		return nil, nil
	}
	id := ""
	if name := strings.TrimSpace(*in.TrackerMachine); name != "" {
		machine, err := m.machine(ctx, name)
		if protocol.IsCode(err, protocol.CodeNotFound) {
			return nil, protocol.Invalid("tracker_machine names no machine that is not revoked: %s", name)
		}
		if err != nil {
			return nil, err
		}
		id = machine.ID
	}
	return &id, nil
}

// checkTrackerRoot refuses a files tracker whose root names none of the project's roots, given by slug (folders.md,
// "The files tracker"). It reads the config resolveTracker settled.
func checkTrackerRoot(in projectInput, roots []string) error {
	if in.TrackerConfig == nil {
		return nil
	}
	kind := protocol.TrackerFiles
	if in.TrackerKind != nil {
		kind = *in.TrackerKind
	}
	c, err := protocol.ParseTrackerConfig(kind, *in.TrackerConfig)
	if err != nil || c.Root == "" || slices.Contains(roots, c.Root) {
		return nil
	}
	return protocol.Invalid("tracker_config.root: the project has no repository or folder %s", c.Root)
}

// rootSlugs are the slugs of the project's repositories and folders: its roots.
func (m *Module) rootSlugs(ctx context.Context, p store.Project) ([]string, error) {
	repos, err := m.st.ListRepositories(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	folders, err := m.st.ListFolders(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range repos {
		out = append(out, r.Slug)
	}
	for _, f := range folders {
		out = append(out, f.Slug)
	}
	return out, nil
}

// orObject is a stored JSON object, {} when it is empty.
func orObject(raw json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(raw)) == 0 {
		return json.RawMessage(`{}`)
	}
	return raw
}
