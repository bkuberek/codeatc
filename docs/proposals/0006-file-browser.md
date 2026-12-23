# Proposal 0006: the file browser

- **Status:** accepted (B1 to B10, as recommended; December 22, 2026), specified in [files.md](../specs/files.md)
- **Date:** 2026-12-22
- **Release:** F2, after A6 (folders), as [proposal 0004](./0004-project-folders-and-roles.md#phasing) orders it
- **Builds on:** [proposal 0002](./0002-schedules-handles-terminals.md) (owner requests, attachments, the shared path check `attachpath`, the sandboxed HTML artifact route, `markdown.js`, follow-up F2), [proposal 0003](./0003-trackers-and-work.md) (release A5: the read-only file reader `internal/daemon/work/files`, the `work` relay), and [proposal 0004](./0004-project-folders-and-roles.md) (release A6: folders, their paths per machine, the `folder` relay)
- **Affects:** [worker-protocol.md](../specs/worker-protocol.md#on-demand-relay-websocket), [console-api.md](../specs/console-api.md), [messaging.md](../specs/messaging.md#html-artifacts), [owner-requests.md](../specs/owner-requests.md), [work.md](../specs/work.md), [folders.md](../specs/folders.md#ui), [security.md](../specs/security.md), and a new spec, `files.md`

The owner asked, on December 22, 2026: "Sometimes they need me to approve a design in an artifact ... If a question is about a local file, how would I open the file to see it? Anyway we can browse files for a project?" They also want the folders of release A6 browsable.

This proposal adds a read-only **Files** view of a project: its repositories' checkouts, their worktrees, and its folders, on each machine, read by `labd` on demand, with nothing new stored in the database. The design in brief:

- **`labd` reads, the console relays, nothing is kept.** A new relay kind, `files`, carries listings and file bytes from `labd` to the console only while the owner has the view open. The console streams them to the browser and keeps no copy.
- **Roots, never paths.** The browser names a root (a repository, a worktree of one, or a folder) and a path relative to it. `labd` resolves the root from its own registry and keeps every read inside it, through `attachpath` and the `O_NOFOLLOW` reader A5 built.
- **Viewing, not editing.** Text and markdown rendered, images, PDFs to open, and HTML artifacts running in the sandbox of proposal 0002. A file can be downloaded; nothing can be written.
- **Links lead to it.** Owner requests, messages, Work items, repository checkouts, folders and sessions link to a file or a root in the view.

## The problem

An agent that wants the owner's view on a file has two ways today, and neither is browsing:

- **Attach it.** `lab_ask --file` and `lab_send --attach` snapshot at most 5 files of at most 10 MiB each, and the Approvals page shows them inline: markdown rendered, images, an HTML artifact in its sandboxed frame ([owner-requests.md](../specs/owner-requests.md#files)). This works when the agent names the right files. It fails when the question is about a file the agent did not attach, about the file as it is now rather than when the question was asked, or about the files around it: the stylesheet next to a design, the plan the design implements, the other screens of a prototype.
- **Mention it.** A request's detail says "see `docs/design/approvals.html`". The owner then needs a terminal on that machine, in the right checkout or worktree, to read it. On a phone that means the machine terminal of proposal 0002 and `less`: possible, slow, and useless for an image or an HTML prototype.

Folders (A6) make it sharper: a notes or knowledge folder exists to be read, often by the owner, and the console shows its path and nothing in it.

## Goals

1. **Open any file of a project** from the console, desk or phone, in the place a question or an item points to.
2. **See it as it is meant to be seen:** markdown rendered, images as pictures, an HTML design running, a PDF opened.
3. **No new trust.** Only the owner, only inside a project's roots, never a credential, never a write.
4. **No load while nobody looks.** No database write, no stored copy, no read without a viewer.

## Non-goals

- **Editing, creating, renaming, moving or deleting files** ([Editing and download](#editing-and-download)).
- **Browsing outside a project's roots:** the home directory, `/etc`, an observed session's directory that is in no root. A machine terminal does that.
- **Search across files, Git history, diffs, blame.** The agents and the terminal have `rg` and `git`.
- **Attaching a browsed file to a message or a reply** ([Open decisions](#open-decisions), B9).
- **A file browser for agents.** Agents read files with their own tools on their own machine ([Owner only](#owner-only)).

## What to browse

### Roots

A **root** is a directory the view may show, and everything below it. A project's roots on a machine are:

| Root | Where it comes from | Addressed as |
|---|---|---|
| A repository's checkout | `repository_checkouts`, or the default path below the machine's home, as launches compute it; in `labd`'s registry of desired state (`ProjectRef.Repositories[].CheckoutPath`) | `root=<repository slug>` |
| A worktree of that checkout | The checkout's own Git metadata: each `<checkout>/.git/worktrees/<name>/gitdir`, read as a file, names a worktree's `.git` file; `labd` keeps the worktree when that `.git` file points back to the same entry. This finds every worktree, launched by the console (`~/development/.worktrees/<project>/<repository>/<lane>`) or made by hand | `root=<repository slug>&worktree=<name>` |
| A folder's path | `folder_paths`; in the registry (`ProjectRef.Folders[].Path`) | `root=<folder slug>` |

Slugs are unique across a project's repositories and folders ([folders.md](../specs/folders.md#data)), so `root` names one of them. A worktree's `<name>` is Git's own name for it (the last element of its path, made unique by Git), so it needs no table either.

**Why the worktrees come from Git, not from `sessions.worktree_path`.** The console knows the worktrees its launches made, but not those an agent or the owner made by hand, and a worktree outlives its session when `labd` keeps it ([terminal.md](../specs/terminal.md#worktrees)). The checkout's `.git/worktrees/` lists all of them, costs a directory read, and needs no `git` process: `labd` reads the files, as Check does for a folder's branch ([folders.md](../specs/folders.md#check)). A worktree whose directory is gone is listed as missing.

### Machines

A project's roots differ per machine. The view shows the machines where the project has a checkout or a folder path, with each machine's state, and the owner picks one; it opens on the project's coordinator machine when it has roots there, else the first by name. An offline machine shows its roots greyed with "offline": nothing is cached to show instead.

### Nothing new stored

The roots come from rows that exist (`repositories`, `repository_checkouts`, `folders`, `folder_paths`) and from `labd`'s reading of the checkout. Listings, file bytes, worktree lists and the owner's position in the tree live in `labd`'s answer, the console's memory for the length of one request, and the browser. No migration, no table, no column, no event.

## Reading

### The `files` relay

The console asks `labd` for reads with a relay, as the Work view does ([work.md](../specs/work.md#the-work-relay)), and nothing runs while no browser asks:

1. The browser opens a project's Files view on a machine. Its first request makes the console add a `files` relay for the project to that machine's desired state, unless one is open, and count the viewer on it.
2. `labd` opens the relay socket and waits. It reads only when asked: there is no timer and no watcher.
3. Each owner request (roots, a listing, a file) becomes one request frame with a `req_id`; `labd` answers it and nothing else.
4. The console closes the relay 30 seconds after the last request of the last viewer, as it closes a `pane` or `work` relay.

The relay item names the project and no path:

```json
{"relay_id": "01JF8...", "kind": "files", "project_id": "01JE0...", "read_only": true, "expires_at": 1765690020000}
```

Frames, besides the relay's common `ack`, `error` and `exit`:

| Direction | `type` | Fields |
|---|---|---|
| Console to `labd` | `roots` | `req_id` |
| `labd` to console | `roots_result` | `req_id`, `roots`: `[{"slug", "kind" (repository or folder), "path", "exists", "dir", "git": {"branch"}, "worktrees": [{"name", "path", "exists", "branch"}]}]` |
| Console to `labd` | `list` | `req_id`, `root`, `worktree` (optional), `path` (relative; empty for the root) |
| `labd` to console | `list_result` | `req_id`, `path`, `entries`: `[{"name", "kind" (file, dir, link or other), "size", "mtime_ms", "refused"}]`, `more` (entries past the limit) |
| Console to `labd` | `read` | `req_id`, `root`, `worktree`, `path`, `limit` (bytes, at most 10 MiB) |
| `labd` to console | `file_head` | `req_id`, `size`, `mtime_ms`, `media` (sniffed), `sha256` |
| `labd` to console | `file_chunk` | `req_id`, `seq`, `data` (base64, at most 512 KiB of bytes), `last` |

A `read` is answered by `file_head`, then the chunks in order, or by one `error` with the `req_id`. The chunks keep each message under the relay's 1 MiB ([worker-protocol.md](../specs/worker-protocol.md#on-demand-relay-websocket)); base64 costs a third more bytes on the link, which is small next to a design's size and saves a second framing for binary data. A file is read whole and hashed before the first chunk goes, so the head's hash is the bytes that follow.

**Error codes:** `root_missing` (the root is not in `labd`'s registry for the project, or its directory is gone), `not_found`, `outside_root`, `refused` (with the rule, as `attachpath` names it), `not_regular`, `too_large`, `changed` (the inode check), `invalid` (a path's shape), `busy` (the relay's reads in flight).

### Paths and confinement

The browser sends a root and a relative path; the console checks the shape and passes them on; `labd` decides. In `labd`, for every `list` and `read`, in this order:

1. **The root from the registry.** `root` must be the slug of a repository or folder of the relay's project in `labd`'s registry, with a path on this machine; `worktree` must be a worktree that checkout lists ([Roots](#roots)). The console never sends a root's directory, so a console that is wrong or compromised cannot name another directory: the check `knownCheckout` and `knownFolder` make for the `work` and `folder` relays today (`internal/daemon/work/handler.go`), extended to worktrees.
2. **The path's shape** (`invalid`): relative, at most 1,024 bytes, no control character, no `.` or `..` element, no leading or trailing slash, no `.git` element.
3. **Confinement** (`outside_root`): the path joined to the root's directory is resolved (`filepath.EvalSymlinks`), and its real path must lie inside the root's real path. A symbolic link inside the root that leads inside it is followed; one that leads out is listed as a `link` and refused when opened.
4. **The shared check** (`refused`): `attachpath.Rules.Check` on the joined and the real path: the credential directories (`~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.kube`, `~/.docker`, `~/.claude`, `~/.codex`, `~/.config`, `labd`'s and the console's state, the keyrings) and the secret-looking names (`.env` and `.env.*`, `*.key`, `*.pem`, `auth.json`, `.credentials.json`, `id_*`), ignoring case on macOS.
5. **The open** (`read` only): `attachpath.ReadRegular` on the real path: `lstat` it (a regular file within `limit`), open it with `O_NOFOLLOW`, `fstat` the open file and require the device and inode of the `lstat`, read at most `limit` bytes. A FIFO, a socket or a device is `not_regular` and is never opened.

A listing applies steps 1 to 4 to the directory, reads it with one `ReadDir`, and `lstat`s each entry: it never opens a file. An entry that step 4 refuses by its name is listed with `refused` set to the rule and no size or time, and cannot be opened ([Secrets](#secrets)). `.git` is never listed.

This is the reader A5 built for task files, `internal/daemon/work/files`, used for a second purpose, as its package comment says it would be. It gains a browse mode: no `.md` rule, the size limit of the call, a listing, and worktree roots. Its checks stay one code path for both uses.

### What the view shows

| The file | Shown as | Limit |
|---|---|---|
| A directory | A list: directories first, then files, by name; each with its size and modification time; refused names greyed with their rule; links with a mark | 2,000 entries a listing; past that, "N more" and a name filter that asks `labd` again with a prefix |
| `text/markdown` (sniffed, or `.md`, `.markdown`) | Rendered by `markdown.js`, with a **Source** toggle | 1 MiB rendered; a larger file shows its first 1 MiB as text with Download |
| `text/plain` and every text file (source code, JSON, YAML, logs) | Monospace, with line numbers, no highlighting | 1 MiB; then the first 1 MiB and Download |
| `text/html` (sniffed, or `.html`, `.htm`) | Running in the sandboxed frame, with **Source** and **Open in a tab** ([HTML artifacts](#html-artifacts)) | 10 MiB |
| `image/png`, `jpeg`, `webp`, `gif` | A picture that opens in full | 10 MiB |
| `image/heic` | A link, as attachments are outside Safari | 10 MiB |
| SVG | Its source as text: an SVG is a document that can hold script, and the image route serves no document | 1 MiB |
| `application/pdf` | A row with Open, as attachments do: Chrome renders no PDF under a sandboxing policy (decision O15) | 10 MiB |
| Anything else | Its name, size, sniffed type, and Download | 10 MiB |

The types are those of attachments ([messaging.md](../specs/messaging.md#attachments)), sniffed from the content by `labd` and again by the console (`protocol.MediaTypeOf`), never taken from the browser; text that is valid UTF-8 and not one of them is `text/plain`. The viewers are the ones of `web/app/files.js`, which today take an attachment; they are generalized to take a URL, a type and a size, so a browsed file and an attached one look the same.

**Relative links in markdown.** A browsed markdown file links to its neighbours (`[the plan](../plan.md)`). `markdown.js` keeps every non-`http` link as text today; in the Files view only, a relative link that resolves inside the same root becomes a link within the view. Every other rule of `markdown.js` stays: no raw HTML, no images, `http` and `https` links open in a new tab with their host shown.

### HTML artifacts

An HTML file runs exactly as an attached artifact does, by header and by frame ([messaging.md](../specs/messaging.md#html-artifacts)):

- **Its own route,** `GET /v1/projects/{project}/files/artifact`, serving `text/html` only (`404` for any other type), inline, with the headers of `GET /v1/attachments/{id}/artifact`: the `sandbox allow-scripts` policy with every fetch directive closed, `nosniff`, `Cross-Origin-Resource-Policy: same-origin`, `Referrer-Policy: no-referrer`, the closed `Permissions-Policy`. Only `Cache-Control` differs: `private, no-store`, because the file is live and a second look should see the agent's latest change.
- **One function for the headers.** `artifactPolicy`, `artifactPermissions` and the header set move from `internal/console/messaging/attachments.go` to one exported function both routes call, so the two sandboxes cannot drift apart.
- **The frame:** `<iframe sandbox="allow-scripts" referrerpolicy="no-referrer">`, as `files.js` builds it today, and "Open in a tab", where the header alone keeps the origin opaque.

**A design of several files.** The sandbox lets a page load nothing, the console included (decision O14), so a page that links `style.css` or `app.js` beside it renders unstyled. The view says so above the frame when the page references a relative script, stylesheet or image ("This page loads files beside it, which a sandboxed preview cannot: ask for a self-contained file"). Lifting it would mean serving the neighbours to an opaque origin without the session cookie, which needs a capability URL, a new kind of credential; it is not worth it for what the owner asked.

### Download

`GET /v1/projects/{project}/files/raw` with `download=1` serves any file of at most 10 MiB with `Content-Disposition: attachment`, `nosniff` and the policy every attachment download carries. Without `download`, it serves an image inline and every other type as a download, as `GET /v1/attachments/{id}` does; text and markdown are fetched from it by the viewer, which inserts them as text.

## Links to a file

Every link opens the view at a place: `#/projects/<project>/files?machine=<machine>&root=<slug>[&worktree=<name>]&path=<path>`. A link to an absolute path goes through the console's resolver first.

**The resolver.** `GET /v1/files/resolve?machine=<id>&path=<absolute path>[&project=<project>]` answers the project, root, worktree and relative path that hold an absolute path on a machine, by the longest prefix among the machine's checkout paths, folder paths, the project worktree directories below the worktree root (`~/development/.worktrees/<project>/<repository>/`) and the `worktree_path` of the machine's live sessions, or `404 not_found` ("not inside a project's files on <machine>"). It is the rule of [project resolution](../specs/metrics.md#project-resolution) applied to a file, and reads the same rows. `labd` still checks the result when the view opens it.

| From | How the link appears |
|---|---|
| **An owner request** (Approvals page) | In the detail, a code span that holds a path (`` `docs/design/approvals.html` ``) becomes a link: a relative path resolves against the asker's working directory (the `cwd` of its session, as `files` on `lab_ask` already does, decision O11), an absolute one as it is, on the asker's machine. Each attached file whose name matches a linked path gets "Open the live file" beside its snapshot. The tool descriptions of `lab_ask` and `lab_send` say: "Name a file the owner should open as a code span holding its path." |
| **A message** (inbox, threads) | The same code-span rule in the body, which stays plain text otherwise, against the sender's machine and working directory |
| **A Work item** (A5) | A task-file item gets `path`, relative to the tracker's root, in the snapshot (`protocol.WorkItem`); its card and detail link to it on the tracker machine, which fills [work.md](../specs/work.md#deferred)'s deferred "links from task-file items". Beads items live in a database, not a file, and get none |
| **A folder** (A6) | Each path row of a folder's card gets **Browse** |
| **A repository** | Each checkout row of the Repositories panel gets **Browse** |
| **A session** | The session's page gets **Files** when its working directory or its worktree lies inside a root of its project, opening at that directory |

A link is built from text as `markdown.js` builds every link, never `innerHTML`. A code span is a link only when it looks like a path (a `/`, or a name with an extension) and the resolver finds a root; otherwise it stays a code span, so a false match costs nothing but a short request when clicked. The browser resolves on click, not on render, so a page of messages makes no request.

## Security

| Concern | Rule |
|---|---|
| Who | The owner, in the browser, with the owner's session cookie. No `lab` command, MCP tool, machine route or local socket route reads a file ([Owner only](#owner-only)) |
| Where | Inside a project's roots on a machine, decided by `labd` from its own registry, after resolving every link ([Paths and confinement](#paths-and-confinement)) |
| Secrets | The shared `attachpath` check on the given and the real path; `.git` never listed or read ([Secrets](#secrets)) |
| How a file is opened | `O_NOFOLLOW` on the real path, device and inode checked against the `lstat`, regular files only, read-only (`O_RDONLY`); `labd`'s files handler has no write path |
| Size | 2,000 entries a listing; 10 MiB a file; 1 MiB rendered as text; at most 2 reads in flight per relay (`busy`), and 4 `files` relays per machine besides the terminal's and the `work` relays (`409 too_many_relays`) |
| What runs | HTML only in the artifact sandbox, proven by the browser test that already proves it for attachments, extended to this route |
| Untrusted text | A file's content renders as text or through `markdown.js`; file names render as text |
| Logs and events | No event. The request log records the route pattern only, never the query, so no path reaches a log (`logRequests` in `internal/console/router.go`); `labd` logs codes, never a path |

### Secrets

The owner named four kinds of secret; each is refused by the existing check, twice over for the credential files:

| Secret | Refused by |
|---|---|
| `.env` files | The name rule `.env` and `.env.*`, anywhere in a root |
| Keys | The name rules `*.key`, `*.pem` and `id_*` |
| `~/.codex/auth.json` | The place `~/.codex` and the name `auth.json` |
| `~/.claude/sessions/*.key` | The place `~/.claude` and the name `*.key` |

A root can never be one of the credential directories either: a folder path inside them is refused when it is saved ([folders.md](../specs/folders.md#paths)), and the check runs on every path read, so a checkout path that leads there is refused at the first read.

**Listed, not opened.** A refused name appears in its directory greyed, with its rule ("a file named .env and .env.* is never shown") and no size or time, so the owner knows why a file they expect is missing. Its existence is no secret; its content is. `labd` never opens it.

**What the check does not catch.** A token pasted into a README or a config file with an innocent name. The trust model of [security.md](../specs/security.md#trust-model) already lets every agent on the machine read that file; the browser shows it only to the owner, who owns the machine. The console does not redact file content, as it does not redact attachments, and never stores it.

### Owner only

The view is the owner's, in the browser, because:

- **An agent already reads its own machine's files** with its own tools; a file tool would give it nothing on its machine.
- **On another machine it would be new reach.** A `lab_files` tool would let a session on one machine read the checkouts of another through the console, which no agent can do today. Decision A13's reasoning applies as well: `labd` takes a caller with a terminal and no session above it for the owner, and an agent can fake that, so the owner's `lab` at a shell gets no file route either.
- **Machine credentials** reach no file route; `labd` answers only relays the console opened for the owner's request.

A compromised console could open a `files` relay and read what the roots hold. It could already launch a session in any checkout and read everything there, so the browser adds no reach to it; `labd`'s registry check keeps it inside the roots, and the secret check keeps credentials out.

## UI

A **Files** tab on the project page, beside Sessions and Work, kept in `lab-ui-project-tab` as they are. It is `web/app/browse.js` (`LabBrowse.panel(project)`, with `show()`, `hide()` and `stop()`, as `LabWork`), and it holds no relay while hidden.

**On a desk:**

- **Header:** the machine picker (each with its state), the root picker (repositories with their worktrees beneath, then folders, each with its kind; a worktree shows its branch; a missing root is greyed), the breadcrumb of the current path, **Refresh**, and **Copy path** (the absolute path on the machine, for a terminal or an agent).
- **Two panes:** the listing on the left, the file on the right. Selecting a directory lists it; selecting a file shows it. The listing keeps its scroll; a filter box narrows it by name.
- **The file:** its name, size, modification time and type, **Download**, and the view of [What the view shows](#what-the-view-shows). HTML has **Preview** (the default) and **Source**; markdown has **Rendered** (the default) and **Source**.
- **Deep links:** the location hash holds the machine, root, worktree and path, so a link from a request opens straight at the file, and Back walks the path.

**On a phone** (up to 720 px): one pane at a time. The listing fills the screen; a file opens over it full height, with a back arrow to the listing; the breadcrumb scrolls sideways; the pickers are bottom sheets. A preview's frame takes the width of the screen and the height left under the header, and "Open in a tab" is the way to try a design full screen.

**Freshness:** a listing or a file is read when it is shown, on **Refresh**, and when the tab becomes visible again after more than 30 seconds hidden. Nothing polls.

## Cost

| What | Cost |
|---|---|
| Database writes | None: no table, no column, no event |
| Database reads | Opening the view: the project's repositories, checkouts, folders and paths, which the project page reads already, and nothing per listing or file. The resolver: one read of the machine's checkout and folder paths, when a link is clicked |
| Relays | One `files` relay per project and machine while a viewer is on the tab, closed 30 seconds after its last request; one round trip per listing, one per file |
| `labd` | One `ReadDir` and an `lstat` per entry for a listing, at most 2,000; one read of at most 10 MiB for a file; a directory read of `.git/worktrees` for the roots. No process, no timer, no watcher |
| The link | The file's bytes once, and a third more for base64; a 10 MiB file is about 13 MiB over the link |
| The console's memory | One file's chunks in flight per request, streamed to the browser as they arrive; nothing kept after the response |
| Heartbeats, reports, desired state | One more relay kind in desired state, in memory, while viewed; nothing per heartbeat |
| Nobody looking | Nothing |

## Editing and download

**Recommendation: download yes, editing no.**

- **Download** of one file, within the 10 MiB a view reads, is the same read with another header. The owner needs it for a PDF (which does not render inline), a binary, and the rest of a text file past 1 MiB. No directory or archive download: it would mean reading a tree without limit, and an agent can make an archive and attach it.
- **Editing** belongs to the agents, and adding it would cost more than the view itself:
  - It needs a write path in `labd`, which today writes only its own state, worktrees and launches. A write route reachable from the console widens what a compromised console can do from "read the roots" to "change code that runs".
  - It breaks the folder rules of A6: a `read` folder is read by everyone, and a `write` folder with a manager is written by the manager only ([folders.md](../specs/folders.md#who-writes)). An owner's edit would be a second writer outside those rules, and in a checkout a change outside the branch's commits that a running worker does not expect.
  - The owner's way to change a file is a message to the session that owns it, or the machine terminal.

## Build

One release, one pull request (`single-pr`), in this order:

1. **`labd`:** the browse mode of `internal/daemon/work/files` (listing, the size limit of the call, worktree roots from `.git/worktrees`); a `files` relay handler, `internal/daemon/browse`, beside `internal/daemon/work`'s, with the registry check extended to worktrees; the `files` feature in the manifest (`protocol.FeatureFiles`).
2. **Protocol:** the `files` relay item and its frames in `internal/protocol`; `WorkItem.Path` for task files.
3. **Console:** a module `internal/console/files` that claims `files` relays (`console.RelayClaimer`) and serves the routes below; the artifact headers moved to one shared function; a machine whose `labd` lacks `files` answers `409 labd_too_old`, as the Work view does.
4. **UI:** `web/app/browse.js`, the Files tab, `files.js`'s viewers generalized, `markdown.js`'s relative links in the view and the code-span path links, the **Browse** and **Files** links of [Links to a file](#links-to-a-file), the tool descriptions of `lab_ask` and `lab_send`.
5. **Specs:** a new `files.md`, and the changes to the specs this proposal lists, in the same pull request.

**Routes** (owner only, `{project}` an ID or a slug, `machine` an ID or a name):

| Route | Answers |
|---|---|
| `GET /v1/projects/{project}/files/roots?machine=` | `{"machine", "roots": [...]}` as `roots_result`, with each root's state |
| `GET /v1/projects/{project}/files/list?machine=&root=&worktree=&path=&prefix=` | `{"path", "entries", "more"}` |
| `GET /v1/projects/{project}/files/raw?machine=&root=&worktree=&path=&download=` | The file's bytes, streamed, with the sniffed type |
| `GET /v1/projects/{project}/files/artifact?machine=&root=&worktree=&path=` | An HTML file under the artifact sandbox |
| `GET /v1/files/resolve?machine=&path=&project=` | `{"project", "root", "worktree", "path"}` |

Each answers `409 machine_unreachable` when the relay does not open within 10 seconds, and `labd`'s code otherwise (`404 not_found`, `403 refused` with the rule, `413 too_large`, `400 invalid`).

**Done when:** on this console, the owner opens a project's Files tab on a phone, browses a folder of A6 and a worker's worktree on another machine, reads a markdown plan rendered, and runs an HTML design that a worker named in an owner request, from the request's link, in its sandbox; a `.env` file in a checkout shows greyed and does not open; with every tab closed, no `files` relay is open and the database saw no write.

## Tests

- **The reader, against real disposable directories:** every shape refused (`..`, absolute, a control character, `.git`); a link inside the root followed and one out of it refused; each secret name and each credential directory under a disposable home, `~/.codex/auth.json` and `~/.claude/sessions/<id>.key` included, refused when opened and greyed when listed; a FIFO and a socket never opened; a file swapped between the check and the open (`changed`); the 10 MiB, 1 MiB and 2,000-entry limits; macOS case folding with a fixed `GOOS`.
- **Worktree roots, with real Git** in a disposable directory: a checkout with two worktrees, one removed by hand, one whose `gitdir` points elsewhere; `labd` runs no `git` (a fake `git` on the `PATH` that fails the test).
- **The relay:** a root not in the registry (`root_missing`), whatever directory the console names; chunks in order whose hash matches the head; 2 reads in flight then `busy`; no frame without a request; closed 30 seconds after the last request, with a fake clock; a `labd` without `files` gives `labd_too_old`.
- **The console:** the artifact route's headers equal the attachment artifact's (one function), `404` for other types, `no-store`; the raw route's dispositions; the resolver's longest prefix across checkouts, worktrees and folders; every route refused without the owner's cookie, with a machine credential, and from `lab` at a shell; no store write, counted with a counting store.
- **The browser test** of [console-api.md](../specs/console-api.md#tests-of-the-ui), extended: the same hostile HTML, served from a checkout through the Files view's frame and in a tab of its own, fails every attempt, and no request but its own `GET` carried the session cookie.
- **The UI:** `node --test web/app` for the code-span path links, the relative markdown links and the viewers' choice by type; the Files tab at 1440 × 1000 and 390 × 844 in a real browser.

## Open decisions

| ID | Question | Recommendation |
|---|---|---|
| B1 | Which roots | A project's repository checkouts, every worktree their `.git/worktrees` lists, and its folders' paths, per machine. Nothing outside them: the machine terminal covers the rest |
| B2 | How an HTML file is previewed | Streamed through its own route with the attachment artifact's headers, from one shared function, and `no-store`. The alternative, copying the file into an attachment to reuse `GET /v1/attachments/{id}/artifact`, writes a row and a file for every look, and shows a copy rather than the live file |
| B3 | Refused names in a listing | Listed greyed with their rule, never opened. Hiding them would leave the owner wondering where `.env` went; its existence is no secret. `.git` is hidden entirely |
| B4 | Widen the shared secret check | Not in F2. The four kinds the owner named are already refused. A wider list (`.netrc`, `.git-credentials`, `.npmrc`, `.pypirc`, `*.p12`, `*.pfx`) would change sends and asks too, and belongs in its own change with an upgrade note, if the owner wants it |
| B5 | Download | One file at a time, at most 10 MiB, as an attachment download. No directory or archive download |
| B6 | Editing | No. Agents write files; the owner asks them, or uses the machine terminal. Editing needs a write path in `labd` and breaks A6's one-writer rules |
| B7 | Who may browse | The owner, in the browser only: no `lab` command, MCP tool or machine route, so no agent gains reach to another machine's files |
| B8 | How text links to a file | A code span that holds a path, in a request's detail and a message's body, resolved on click against the sender's machine and working directory; and `path` on task-file Work items. Bare paths in running text stay text: too many false matches |
| B9 | Attaching a browsed file to a message or a reply | Later, if the owner asks: it is a write of an attachment row, which the look-only view does not need |
| B10 | An event per look | None: a view changes nothing, and a write per click is the load the specs keep off hot paths |
