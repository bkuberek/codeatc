package messaging

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// book is the live sessions with what an address needs to know about them: their machines and projects, and how
// many live sessions answer to each name. It is read once per request, inside the request's transaction when
// there is one, so a send resolves and checks against one view.
type book struct {
	sessions []store.Session
	// roles are the roles of the live projects, for <role>:<project> (roles.md, "Addresses").
	roles []store.Role
	// streams are the streams of the live projects, read for the directory, and otherwise only the streams that a
	// live stream's coordinator coordinates, for its address.
	streams  []store.Stream
	machines map[string]store.Machine
	projects map[string]store.Project
	// byName counts the live sessions of each name, and byNameOnMachine those of each name on each machine.
	byName          map[string]int
	byNameOnMachine map[[2]string]int
	// handles says whether every machine that is not revoked has a current atcd that names the feature handles: until
	// then a wrapper line names its sender by name: or lane:, which a recipient whose atc predates handles can answer.
	handles bool
}

// maxLiveSessions bounds the sessions the book holds. The release runs a few dozen at most.
const maxLiveSessions = 1000

func loadBook(ctx context.Context, q *store.Queries) (*book, error) {
	sessions, err := q.ListSessions(ctx, store.SessionFilter{Live: true, Limit: maxLiveSessions})
	if err != nil {
		return nil, err
	}
	machines, err := q.ListMachines(ctx, true)
	if err != nil {
		return nil, err
	}
	projects, err := q.ListProjects(ctx, true)
	if err != nil {
		return nil, err
	}
	roles, err := q.ListLiveRoles(ctx)
	if err != nil {
		return nil, err
	}
	b := &book{
		sessions: sessions, roles: roles, machines: make(map[string]store.Machine, len(machines)),
		projects: make(map[string]store.Project, len(projects)),
		byName:   map[string]int{}, byNameOnMachine: map[[2]string]int{},
	}
	b.handles = true
	for _, m := range machines {
		b.machines[m.ID] = m
		if !m.Revoked() && !protocol.HasFeature(protocol.ManifestFeatures(m.Manifest), protocol.FeatureHandles) {
			b.handles = false
		}
	}
	for _, p := range projects {
		b.projects[p.ID] = p
	}
	var coordinated []string
	for _, s := range sessions {
		if name := title(s); name != "" {
			b.byName[name]++
			b.byNameOnMachine[[2]string{name, s.MachineID}]++
		}
		if s.ProjectID != nil {
			if id := s.CoordinatedStream(b.projects[*s.ProjectID]); id != "" {
				coordinated = append(coordinated, id)
			}
		}
	}
	// A stream's coordinator is reached at its stream's address, which names the stream's slug: a project without one
	// reads no stream here.
	if len(coordinated) > 0 {
		byID, err := q.StreamsByID(ctx, coordinated)
		if err != nil {
			return nil, err
		}
		for _, s := range byID {
			b.streams = append(b.streams, s)
		}
	}
	return b, nil
}

// title is the name the provider gave the session: Claude's name or Codex's thread name.
func title(s store.Session) string {
	if s.Title == nil {
		return ""
	}
	return strings.TrimSpace(*s.Title)
}

func (b *book) machineName(s store.Session) string { return b.machines[s.MachineID].Name }

func (b *book) projectSlug(s store.Session) string {
	if s.ProjectID == nil {
		return ""
	}
	return b.projects[*s.ProjectID].Slug
}

// addresses lists the addresses that reach the session and no other, best first: coordinator:<project> for the
// project's coordinator, or coordinator:<project>/<stream> for a stream's (coordinators.md, "Streams"), then
// handle:<handle>, which always works, then name:<name> when no other live session has the name and it does not read
// as name:<prefix>@<machine>, then name:<name>@<machine> when no other session of the machine has it, and lane:<id>,
// which always works.
func (b *book) addresses(s store.Session) []string {
	return b.addressesOf(s, true)
}

// addressesOf is addresses, with handle:<handle> left out when withHandle is false.
func (b *book) addressesOf(s store.Session, withHandle bool) []string {
	var out []string
	if s.Role == store.RoleCoordinator {
		if address := b.coordinatorAddress(s); address != "" {
			out = append(out, address)
		}
	} else if !protocol.BuiltinRole(s.Role) {
		// The only live session of a project role is reached at <role>:<project>.
		if slug := b.projectSlug(s); slug != "" && b.ofRole(s) == 1 {
			out = append(out, protocol.RoleAddress(s.Role, slug))
		}
	}
	if withHandle && s.Handle != "" {
		out = append(out, protocol.AddressHandle+s.Handle)
	}
	if name := title(s); name != "" {
		// A name that ends in @<a machine's name> reads as that machine's session of the shorter name, so only
		// name:<name>@<machine> reaches it.
		if whole, _ := b.splitName(name); whole == name && b.byName[name] == 1 {
			out = append(out, protocol.AddressName+name)
		}
		if machine := b.machineName(s); machine != "" && b.byNameOnMachine[[2]string{name, s.MachineID}] == 1 {
			out = append(out, protocol.AddressName+name+"@"+machine)
		}
	}
	return append(out, protocol.AddressLane+s.LaneID)
}

// ofRole counts the live sessions of the session's project that hold its role.
func (b *book) ofRole(s store.Session) int {
	n := 0
	for _, o := range b.sessions {
		if o.Role == s.Role && o.ProjectID != nil && s.ProjectID != nil && *o.ProjectID == *s.ProjectID {
			n++
		}
	}
	return n
}

// coordinatorAddress is the coordinator: address of a live coordinator when it is the only live coordinator of what
// it coordinates: coordinator:<project> for its project, coordinator:<project>/<stream> for a stream. It is "" otherwise.
func (b *book) coordinatorAddress(s store.Session) string {
	if s.ProjectID == nil {
		return ""
	}
	p, ok := b.projects[*s.ProjectID]
	if !ok || p.Slug == "" {
		return ""
	}
	stream := s.CoordinatedStream(p)
	if len(b.liveCoordinators(p, stream, "")) != 1 {
		return ""
	}
	if stream == "" {
		return protocol.AddressCoordinator + p.Slug
	}
	if slug := b.streamSlug(stream); slug != "" {
		return protocol.StreamCoordinatorAddress(p.Slug, slug)
	}
	return ""
}

// liveCoordinators lists the live coordinators of the project p (stream "") or of its stream (an ID), oldest first,
// but the session except: a stream's coordinator is never the project's (coordinators.md, "Streams").
func (b *book) liveCoordinators(p store.Project, stream, except string) []store.Session {
	var out []store.Session
	for _, s := range b.sessions {
		if s.Role == store.RoleCoordinator && s.ProjectID != nil && *s.ProjectID == p.ID && s.LaneID != except && s.CoordinatedStream(p) == stream {
			out = append(out, s)
		}
	}
	return out
}

// namedCoordinator is the one of the live coordinators found that named names, else the only one; false when none is.
func namedCoordinator(found []store.Session, named *string) (store.Session, bool) {
	if len(found) == 1 {
		return found[0], true
	}
	for _, s := range found {
		if named != nil && s.LaneID == *named {
			return s, true
		}
	}
	return store.Session{}, false
}

// bestAddress is the session's best address, as the console's own views show it.
func (b *book) bestAddress(s store.Session) string { return b.addresses(s)[0] }

// senderAddress is the address a message from this session carries in its wrapper line: the one the recipient can
// answer. It is a handle: address only while every machine's atcd names the feature handles (worker-protocol.md,
// "Desired state"), and else the next best.
func (b *book) senderAddress(s store.Session) string { return b.addressesOf(s, b.handles)[0] }

// messagingOf reads the row's messaging column.
func messagingOf(s store.Session) protocol.Messaging {
	var m protocol.Messaging
	if len(s.Messaging) > 0 {
		_ = json.Unmarshal(s.Messaging, &m)
	}
	return m
}

// receiving is what the console can tell of how atcd can put a message into a session (messaging.md, "Delivery
// by provider"). It judges from what discovery reported, so it can be wrong in both directions for a moment:
// a session whose first look is not in yet, or one whose pane has just gone. The routes are tried again by atcd
// at delivery time, and a message that no route takes is refused there.
type receiving struct {
	// OK says a message may be sent. A session that is not up yet (pending or starting) is OK: the message waits.
	OK bool
	// Route is the route that atcd would try first, "" when it is not known yet.
	Route string
	// Why says what is missing when OK is false.
	Why string
}

// CanReceive says whether a message can be sent to the session, as a send to its lane judges it, and what is
// missing when it cannot. The coordinators feature asks it before it makes a session a project's coordinator,
// which takes its brief and its workers' answers as messages.
func CanReceive(s store.Session) (bool, string) {
	r := receivingOf(s)
	return r.OK, r.Why
}

func receivingOf(s store.Session) receiving {
	if s.State == store.StateEnded {
		return receiving{Why: "the session has ended"}
	}
	messaging := messagingOf(s)
	switch s.Provider {
	case "codex":
		switch {
		case s.ProviderSessionID != nil && *s.ProviderSessionID != "":
			return receiving{OK: true, Route: protocol.ViaCodexQueue}
		case s.State == store.StatePending || s.State == store.StateStarting:
			return receiving{OK: true}
		}
		return receiving{Why: "the Codex session has no thread ID that codex queue can address"}
	default:
		socket := messaging.SocketPath != "" && messaging.Inbound != "hold" && messaging.Inbound != "refuse"
		pane := s.TmuxTarget != nil && *s.TmuxTarget != "" && s.TmuxSocket != nil && *s.TmuxSocket != ""
		switch {
		case socket:
			return receiving{OK: true, Route: protocol.ViaClaudeSocket}
		case pane:
			return receiving{OK: true, Route: protocol.ViaTmuxKeys}
		case s.State == store.StatePending || s.State == store.StateStarting:
			return receiving{OK: true}
		}
		return receiving{Why: "the Claude session has no messaging socket and is not in a tmux pane"}
	}
}

// directory builds what a sender sees of the live sessions: every address it can use.
func (b *book) directory() protocol.Directory {
	out := protocol.Directory{Sessions: make([]protocol.DirectorySession, 0, len(b.sessions)), Owner: protocol.AddressOwner}
	live := map[string]int{}
	for _, s := range b.sessions {
		r := receivingOf(s)
		out.Sessions = append(out.Sessions, protocol.DirectorySession{
			LaneID: s.LaneID, Handle: s.Handle, Name: title(s), Provider: s.Provider, Machine: b.machineName(s), Project: b.projectSlug(s),
			Role: s.Role, Kind: s.Kind, State: s.State, StateReason: stringOf(s.StateReason), CanReceive: r.OK, Route: r.Route, Addresses: b.addresses(s), Tier: s.Tier,
			EscalatedFrom: stringOf(s.EscalatedFromLaneID), Lead: s.Lead,
		})
		if s.StreamID != nil {
			out.Sessions[len(out.Sessions)-1].Stream = b.streamSlug(*s.StreamID)
		}
		if s.ProjectID != nil && s.State != store.StatePending {
			live[*s.ProjectID]++
		}
	}
	projects := make([]store.Project, 0, len(b.projects))
	for _, p := range b.projects {
		if p.ArchivedAt == nil {
			projects = append(projects, p)
		}
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i].Slug < projects[j].Slug })
	for _, p := range projects {
		entry := protocol.DirectoryProject{
			Slug: p.Slug, Broadcast: protocol.AddressProject + p.Slug, Live: live[p.ID], Paused: p.Paused,
		}
		if len(b.liveCoordinators(p, "", "")) > 0 {
			entry.Coordinator = protocol.AddressCoordinator + p.Slug
		}
		for _, r := range b.roles {
			if r.ProjectID != p.ID {
				continue
			}
			role := protocol.DirectoryRole{
				Slug: r.Slug, Name: r.Name, Address: protocol.RoleAddress(r.Slug, p.Slug), Description: r.Description, Lifecycle: r.Lifecycle,
			}
			for _, s := range b.sessions {
				if s.Role == r.Slug && s.ProjectID != nil && *s.ProjectID == p.ID {
					role.Live++
				}
			}
			entry.Roles = append(entry.Roles, role)
		}
		for _, st := range b.streams {
			if st.ProjectID != p.ID {
				continue
			}
			stream := protocol.DirectoryStream{
				Slug: st.Slug, Name: st.Name, Broadcast: protocol.StreamProjectAddress(p.Slug, st.Slug),
			}
			if entry.Coordinator != "" || st.CoordinatorLaneID != nil || len(b.liveCoordinators(p, st.ID, "")) > 0 {
				stream.Coordinator = protocol.StreamCoordinatorAddress(p.Slug, st.Slug)
			}
			for _, s := range b.sessions {
				if s.StreamID != nil && *s.StreamID == st.ID && s.State != store.StatePending {
					stream.Live++
				}
			}
			entry.Streams = append(entry.Streams, stream)
		}
		out.Projects = append(out.Projects, entry)
	}
	if out.Projects == nil {
		out.Projects = []protocol.DirectoryProject{}
	}
	return out
}

// stringOf is the text a nullable column holds, empty for null.
func stringOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// streamSlug is the slug of a stream the book read, "" when it read none.
func (b *book) streamSlug(id string) string {
	for _, s := range b.streams {
		if s.ID == id {
			return s.Slug
		}
	}
	return ""
}

// liveProjectIDs are the IDs of the projects the book holds that are not archived.
func liveProjectIDs(b *book) []string {
	ids := make([]string, 0, len(b.projects))
	for id, p := range b.projects {
		if p.ArchivedAt == nil {
			ids = append(ids, id)
		}
	}
	return ids
}
