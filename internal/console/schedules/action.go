package schedules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Limits of an action (schedules.md, "Actions").
const (
	maxPromptBytes     = 256 << 10
	maxSendBody        = protocol.MaxMessageBody
	minSendExpiry      = time.Minute
	maxSendExpiry      = 7 * 24 * time.Hour
	defaultSendExpiry  = 24 * time.Hour
	maxLaunchExpiry    = 24 * time.Hour
	maxPromptParts     = 8
	ifRunningSkip      = "skip"
	ifRunningSend      = "send"
	defaultIfRunning   = ifRunningSkip
	messageInstruction = protocol.MessageInstruction
	messageNotice      = protocol.MessageNotice
)

// The fields each kind of action takes, as the owner writes it. The console adds the derived fields (to_handle and
// project of a send, lane_id and handle of a resume) and stores machines and projects by ID.
var actionFields = map[string][]string{
	protocol.ScheduleSend:        {"kind", "to", "body", "message_kind", "expires_in_ms"},
	protocol.ScheduleLaunch:      {"kind", "machine", "project", "provider", "repository", "name", "mode", "directory", "branch", "issue_ref", "prompt", "model", "effort", "permission_mode", "add_dirs", "codex_config", "folder", "folders", "expires_in_ms"},
	protocol.ScheduleCoordinator: {"kind", "project", "prompt", "if_running", "add_dirs", "codex_config"},
	protocol.ScheduleResume:      {"kind", "lane", "prompt", "if_running"},
}

// derivedFields are what the console stores beside the owner's fields, by kind; a change of the owner's field they
// come from works them out again.
var derivedFields = map[string][]string{
	protocol.ScheduleSend:   {"to_handle", "project"},
	protocol.ScheduleResume: {"lane_id", "handle"},
}

// fields is an action as a map of its raw JSON fields.
type fields map[string]json.RawMessage

func (f fields) str(key string) string {
	var s string
	if raw, ok := f[key]; ok {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

// optStr reads a string field that may be absent (nil) or empty.
func (f fields) optStr(key string) (*string, error) {
	raw, ok := f[key]
	if !ok || string(raw) == "null" {
		return nil, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, protocol.Invalid("action.%s is a string", key)
	}
	return &s, nil
}

func (f fields) int(key string) (int64, bool, error) {
	raw, ok := f[key]
	if !ok || string(raw) == "null" {
		return 0, false, nil
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, false, protocol.Invalid("action.%s is a whole number", key)
	}
	return n, true, nil
}

func (f fields) set(key string, v any) {
	raw, _ := json.Marshal(v)
	f[key] = raw
}

func (f fields) raw() json.RawMessage {
	out, _ := json.Marshal(map[string]json.RawMessage(f))
	return out
}

// decodeFields reads an action object; anything but an object is invalid.
func decodeFields(raw json.RawMessage) (fields, error) {
	var f fields
	if err := json.Unmarshal(raw, &f); err != nil || f == nil {
		return nil, protocol.Invalid("action is an object with a kind")
	}
	return f, nil
}

// checkKeys refuses a field the kind does not take, so a typo is not stored and silently ignored.
func checkKeys(kind string, f fields) error {
	allowed, ok := actionFields[kind]
	if !ok {
		return protocol.Invalid("action.kind is send, launch, coordinator or resume")
	}
	for k := range f {
		if !slices.Contains(allowed, k) && !slices.Contains(derivedFields[kind], k) {
			return protocol.Invalid("a %s action has no field %s", kind, k)
		}
	}
	return nil
}

// mergeAction is a PATCH's action over the stored one: the stored fields, with the owner's replacing them. A field
// set to null is removed. A changed field that a derived field comes from drops the derived one, so it is worked
// out again.
func mergeAction(stored json.RawMessage, patch fields) (fields, error) {
	cur, err := decodeFields(stored)
	if err != nil {
		return nil, err
	}
	kind := cur.str("kind")
	if k, ok := patch["kind"]; ok && string(k) != string(cur["kind"]) {
		return nil, protocol.Invalid("an action's kind cannot change: delete the schedule and create another")
	}
	for k, v := range patch {
		if string(v) == "null" {
			delete(cur, k)
			continue
		}
		cur[k] = v
	}
	switch kind {
	case protocol.ScheduleSend:
		if _, ok := patch["to"]; ok {
			delete(cur, "to_handle")
			delete(cur, "project")
		}
	case protocol.ScheduleResume:
		if _, ok := patch["lane"]; ok {
			delete(cur, "lane_id")
			delete(cur, "handle")
		} else if id := cur.str("lane_id"); id != "" {
			// The lane stays the one stored: check it again by its ID.
			cur.set("lane", protocol.AddressLane+id)
			delete(cur, "lane_id")
			delete(cur, "handle")
		}
	}
	return cur, nil
}

// normalize checks an action as the owner wrote it (or as a PATCH left it) and answers what the schedule stores:
// machines and projects by ID, a handle as its lane. q reads the rows the checks need.
func (m *Module) normalize(ctx context.Context, q *store.Queries, f fields) (fields, error) {
	kind := f.str("kind")
	if err := checkKeys(kind, f); err != nil {
		return nil, err
	}
	switch kind {
	case protocol.ScheduleSend:
		return m.normalizeSend(ctx, q, f)
	case protocol.ScheduleLaunch:
		return m.normalizeLaunch(ctx, f)
	case protocol.ScheduleCoordinator:
		return m.normalizeCoordinator(ctx, q, f)
	}
	return m.normalizeResume(ctx, q, f)
}

func (m *Module) normalizeSend(ctx context.Context, q *store.Queries, f fields) (fields, error) {
	body, err := f.optStr("body")
	switch {
	case err != nil:
		return nil, err
	case body == nil || *body == "":
		return nil, protocol.Invalid("a send has a body")
	case len(*body) > maxSendBody:
		return nil, protocol.NewError(protocol.CodeTooLarge, "a send's body is at most %d bytes, and this one is %d", maxSendBody, len(*body))
	}
	switch messageKind := f.str("message_kind"); messageKind {
	case "":
		f.set("message_kind", messageInstruction)
	case messageInstruction, messageNotice:
	default:
		return nil, protocol.Invalid("action.message_kind is instruction or notice")
	}
	expiry, ok, err := f.int("expires_in_ms")
	if err != nil {
		return nil, err
	}
	if !ok {
		f.set("expires_in_ms", defaultSendExpiry.Milliseconds())
	} else if expiry < minSendExpiry.Milliseconds() || expiry > maxSendExpiry.Milliseconds() {
		return nil, protocol.Invalid("action.expires_in_ms is from 1 minute to 7 days")
	}

	if _, derived := f["to_handle"]; derived && f.str("to") != "" {
		// Stored and unchanged: the address was resolved when it was stored.
		return f, nil
	}
	if _, derived := f["project"]; derived && strings.HasPrefix(f.str("to"), protocol.AddressCoordinator) {
		return f, nil
	}
	to := strings.TrimSpace(f.str("to"))
	if to == "" || !protocol.ValidAddressForm(to) {
		return nil, protocol.Invalid("action.to is an address: a handle, lane:<id>, name:<name>, or coordinator:<project>")
	}
	if to == protocol.AddressOwner || strings.HasPrefix(to, protocol.AddressProject) {
		return nil, protocol.Invalid("a schedule sends to one session, not to the owner or a whole project")
	}
	address := protocol.NormalizeAddress(to)
	switch {
	case strings.HasPrefix(address, protocol.AddressHandle):
		handle := strings.TrimPrefix(address, protocol.AddressHandle)
		s, err := q.GetSessionByHandle(ctx, handle)
		if errors.Is(err, store.ErrNotFound) {
			return nil, protocol.NewError(protocol.CodeNotFound, "handle:%s is no session", handle)
		}
		if err != nil {
			return nil, err
		}
		if s.State == store.StateEnded {
			return nil, protocol.NewError(protocol.CodeLaneEnded, "handle:%s has ended", handle)
		}
		f.set("to", protocol.AddressLane+s.LaneID)
		f.set("to_handle", s.Handle)
	case strings.HasPrefix(address, protocol.AddressLane):
		id := strings.TrimPrefix(address, protocol.AddressLane)
		s, err := q.GetSession(ctx, id)
		if errors.Is(err, store.ErrNotFound) || !protocol.ValidULID(id) {
			return nil, protocol.NewError(protocol.CodeNotFound, "lane:%s is no session", id)
		}
		if err != nil {
			return nil, err
		}
		if s.State == store.StateEnded {
			return nil, protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", id)
		}
		f.set("to", address)
	case strings.HasPrefix(address, protocol.AddressCoordinator):
		p, err := m.project(ctx, q, strings.TrimPrefix(address, protocol.AddressCoordinator))
		if err != nil {
			return nil, err
		}
		f.set("to", protocol.AddressCoordinator+p.Slug)
		f.set("project", p.ID)
	default:
		f.set("to", address)
	}
	return f, nil
}

func (m *Module) normalizeLaunch(ctx context.Context, f fields) (fields, error) {
	if err := checkPrompt(f, false); err != nil {
		return nil, err
	}
	if n, ok, err := f.int("expires_in_ms"); err != nil {
		return nil, err
	} else if ok && (n <= 0 || n > maxLaunchExpiry.Milliseconds()) {
		return nil, protocol.Invalid("action.expires_in_ms is at most 24 hours")
	}
	machineID, projectID, err := m.term.CheckScheduledLaunch(ctx, f.raw())
	if err != nil {
		return nil, err
	}
	f.set("machine", machineID)
	f.set("project", projectID)
	return f, nil
}

func (m *Module) normalizeCoordinator(ctx context.Context, q *store.Queries, f fields) (fields, error) {
	if err := checkIfRunning(f); err != nil {
		return nil, err
	}
	if err := checkPrompt(f, f.str("if_running") == ifRunningSend); err != nil {
		return nil, err
	}
	if err := m.coord.CheckScheduledStart(f.raw()); err != nil {
		return nil, err
	}
	p, err := m.project(ctx, q, f.str("project"))
	if err != nil {
		return nil, err
	}
	f.set("project", p.ID)
	return f, nil
}

func (m *Module) normalizeResume(ctx context.Context, q *store.Queries, f fields) (fields, error) {
	if err := checkIfRunning(f); err != nil {
		return nil, err
	}
	send := f.str("if_running") == ifRunningSend
	if send {
		if p, _ := f.optStr("prompt"); p == nil || *p == "" {
			return nil, protocol.Invalid("a resume that sends its prompt to a running session needs a prompt")
		}
	}
	if err := checkPrompt(f, send); err != nil {
		return nil, err
	}
	ref := strings.TrimSpace(f.str("lane"))
	if ref == "" {
		return nil, protocol.Invalid("a resume names a session: a handle, lane:<id> or a lane ID")
	}
	s, err := lookupLane(ctx, q, ref)
	if err != nil {
		return nil, err
	}
	if s.Kind != store.KindManaged {
		return nil, protocol.Invalid("%s is an observed session: a schedule resumes the sessions the console launched", s.Handle)
	}
	if s.Role == store.RoleCoordinator {
		p, err := q.GetProject(ctx, deref(s.ProjectID))
		if err != nil || deref(p.CoordinatorLaneID) != s.LaneID || p.CoordinatorAdopted {
			return nil, protocol.Invalid("%s is not its project's coordinator as the console launched it", s.Handle)
		}
	}
	delete(f, "lane")
	f.set("lane_id", s.LaneID)
	f.set("handle", s.Handle)
	return f, nil
}

// lookupLane finds a session by handle, lane:<id> or lane ID; 404 when there is none.
func lookupLane(ctx context.Context, q *store.Queries, ref string) (store.Session, error) {
	var s store.Session
	var err error
	switch {
	case strings.HasPrefix(ref, protocol.AddressLane):
		s, err = q.GetSession(ctx, strings.TrimPrefix(ref, protocol.AddressLane))
	case protocol.ValidULID(ref):
		s, err = q.GetSession(ctx, ref)
	default:
		s, err = q.GetSessionByHandle(ctx, strings.TrimPrefix(ref, protocol.AddressHandle))
	}
	if errors.Is(err, store.ErrNotFound) {
		return s, protocol.NewError(protocol.CodeNotFound, "%s is no session", ref)
	}
	return s, err
}

// project finds a live project by ID or slug; 404 when there is none.
func (m *Module) project(ctx context.Context, q *store.Queries, ref string) (store.Project, error) {
	if ref == "" {
		return store.Project{}, protocol.Invalid("the action names a project")
	}
	p, err := q.GetProject(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		p, err = q.GetProjectBySlug(ctx, ref)
	}
	if errors.Is(err, store.ErrNotFound) || (err == nil && p.ArchivedAt != nil) {
		return store.Project{}, protocol.NewError(protocol.CodeNotFound, "no project %s", ref)
	}
	return p, err
}

func checkIfRunning(f fields) error {
	switch f.str("if_running") {
	case "":
		f.set("if_running", defaultIfRunning)
	case ifRunningSkip, ifRunningSend:
	default:
		return protocol.Invalid("action.if_running is skip or send")
	}
	return nil
}

// checkPrompt bounds the prompt: 256 KiB, or, when it may go to a running session as messages, what fits in 8 parts.
func checkPrompt(f fields, asMessages bool) error {
	p, err := f.optStr("prompt")
	if err != nil || p == nil {
		return err
	}
	if len(*p) > maxPromptBytes {
		return protocol.NewError(protocol.CodeTooLarge, "the prompt is at most 256 KiB, and this one is %d bytes", len(*p))
	}
	if !utf8.ValidString(*p) {
		return protocol.Invalid("the prompt is UTF-8 text")
	}
	if asMessages && len(promptParts(*p)) > maxPromptParts {
		return protocol.NewError(protocol.CodeTooLarge,
			"a prompt sent to a running session goes as at most %d messages of 8 KiB, so it is at most about 64 KiB, and this one is %d bytes", maxPromptParts, len(*p))
	}
	return nil
}

// promptParts splits a prompt into messages of at most 8 KiB: one, as it is, when it fits; else numbered parts,
// each starting with "(part i of n)" on its own line, cut at a line or a character boundary.
func promptParts(prompt string) []string {
	if len(prompt) <= protocol.MaxMessageBody {
		return []string{prompt}
	}
	for n := 2; ; n++ {
		header := len(fmt.Sprintf("(part %d of %d)\n", n, n))
		chunks := splitText(prompt, protocol.MaxMessageBody-header)
		if len(chunks) <= n {
			out := make([]string, len(chunks))
			for i, c := range chunks {
				out[i] = fmt.Sprintf("(part %d of %d)\n%s", i+1, len(chunks), c)
			}
			return out
		}
	}
}

// splitText cuts s into pieces of at most size bytes, after a newline when one is in the second half of a piece,
// and never inside a character.
func splitText(s string, size int) []string {
	var out []string
	for len(s) > size {
		cut := size
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		if nl := strings.LastIndexByte(s[:cut], '\n'); nl >= size/2 {
			cut = nl + 1
		}
		out = append(out, s[:cut])
		s = s[cut:]
	}
	return append(out, s)
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
