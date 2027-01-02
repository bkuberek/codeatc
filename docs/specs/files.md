# Files

The owner's read-only view of a project's files (release F2, [proposal 0006](../proposals/0006-file-browser.md)): its repositories' checkouts, their worktrees and its folders, on each machine, read by `atcd` on demand. Nothing is stored: no table, no column, no event.

The code is in three places. `internal/daemon/browse` is `atcd`'s side: a `daemon.DesiredHandler` that serves the `files` relays. It reads through `internal/daemon/work/files`, the read-only reader of release A5, and `internal/daemon/attachpath`, the check of attachment paths. `internal/console/files` is the console's side: a `console.Module` that claims the relays and serves the owner's routes. `web/app/browse.js` is the Files tab.

## Roots

A **root** is a directory the view may show, and everything below it. A project's roots on a machine:

| Root | Where it comes from | Named by |
|---|---|---|
| A repository's checkout | `ProjectRef.Repositories[].CheckoutPath` in `atcd`'s registry of desired state (the stored checkout path, or the default below the machine's home) | `root=<repository slug>` |
| A worktree of that checkout | The checkout's Git metadata, read as files: each directory `<checkout>/.git/worktrees/<name>/` whose `gitdir` file names the worktree's `.git` file (a relative name is read against that directory), when that `.git` file in turn says `gitdir: <checkout>/.git/worktrees/<name>`, compared by real path | `root=<repository slug>&worktree=<name>` |
| A folder's path | `ProjectRef.Folders[].Path` in the registry ([folders.md](./folders.md)) | `root=<folder slug>` |

Slugs are unique across a project's repositories and folders, so `root` names one. A worktree's name is Git's own (`[A-Za-z0-9._-]`, at most 128 bytes). A checkout whose `.git` is a file (itself a worktree) lists no worktrees. A worktree's branch is read from `<checkout>/.git/worktrees/<name>/HEAD`, a root's from its `.git`, as Check reads a folder's ([folders.md](./folders.md#check)); `atcd` runs no `git`.

The machines of a project's view are those where the project has a repository checkout or a folder path; the view opens on the coordinator's machine when it has roots there, else the first by name.

## The `files` relay

The console asks `atcd` for reads with a relay of kind `files` ([worker-protocol.md](./worker-protocol.md#on-demand-relay-websocket)):

1. An owner route of a project and a machine finds the relay of that project and machine open, or adds one to the machine's desired state and waits up to 10 seconds for `atcd` to open it (`409 machine_unreachable`).
2. `atcd` opens the socket and waits. It reads only when asked: no timer, no watcher.
3. Each route sends one request frame with a `req_id` and waits for its answer, at most 30 seconds (`409 machine_unreachable`).
4. The console closes a relay 30 seconds after its last request finished.

The relay item names the project and no path:

```json
{"relay_id": "01JF8...", "kind": "files", "project_id": "01JE0...", "read_only": true, "expires_at": 1765690020000}
```

Frames, besides the relay's common `error` and `exit`:

| Direction | `type` | Fields |
|---|---|---|
| Console to `atcd` | `roots` | `req_id` |
| `atcd` to console | `roots_result` | `req_id`, `roots`: `[{"slug", "kind" (repository or folder), "path", "exists", "branch", "worktrees": [{"name", "path", "exists", "branch"}]}]`, by kind then slug |
| Console to `atcd` | `list` | `req_id`, `root`, `worktree`, `path`, `prefix` |
| `atcd` to console | `list_result` | `req_id`, `path`, `entries`: `[{"name", "kind", "size", "mtime_ms", "link", "refused"}]`, `more` |
| Console to `atcd` | `read` | `req_id`, `root`, `worktree`, `path`, `limit` |
| `atcd` to console | `file_head` | `req_id`, `name`, `size`, `mtime_ms`, `media`, `sha256` |
| `atcd` to console | `file_chunk` | `req_id`, `seq` (from 0), `data` (base64 of at most 512 KiB), `last` |

`kind` of an entry is `dir`, `file` or `other` (a FIFO, a socket, a device). A symbolic link has `link: true` and the kind of its target when the target lies inside the root, and kind `other` with `refused` when it leads out. `prefix` keeps the entries whose name starts with it, ignoring case. `limit` is at most 10 MiB. A `read` is answered by `file_head` and its chunks in order, or by one `error` with the `req_id`. `atcd` reads the whole file and hashes it before it sends the head, so `sha256` is the bytes that follow.

Error codes, with the status the console answers with:

| Code | When | Status |
|---|---|---|
| `root_missing` | The root or worktree is not one of the project's in `atcd`'s registry on this machine, or its directory is gone | `404 not_found` |
| `not_found` | Nothing is at the path | `404 not_found` |
| `invalid` | The path's shape ([Confinement](#confinement)), or a directory where a file was asked for, or the reverse | `400 invalid` |
| `outside_root` | The real path leaves the root | `403 forbidden` |
| `refused` | The attachment path check refuses the path or its real path; the message names the rule | `403 forbidden` |
| `not_regular` | A FIFO, a socket or a device | `400 invalid` |
| `too_large` | Larger than `limit` | `413 too_large` |
| `changed` | The file changed between its check and its open | `400 invalid` |
| `busy` | 2 reads already in flight on the relay | `409 busy` |

**Limits.** At most 2,000 entries a listing (past that, `more` counts the rest, and a `prefix` narrows it); 10 MiB a file; 2 requests in flight per relay, a request being in flight until its last frame (its result, its error or its last chunk) starts to be written: a last frame waiting behind another write still counts, so a socket that does not drain holds at most 2 answers, and a console that waits for each answer before it asks again is never refused `busy`; 4 `files` relays per machine besides the terminal's and the `work` and `folder` relays (`409 too_many_relays`). An `atcd` that does not name `files` in its manifest's `features` gets no relay: the routes answer `409 files_unsupported`.

## Confinement

The browser sends a root, an optional worktree and a relative path; the console checks their shapes and passes them on; `atcd` decides. For every `list` and `read`, in this order:

1. **The root from the registry** (`root_missing`). `root` is the slug of a repository or folder of the relay's project in `atcd`'s registry with a path on this machine, and `worktree` one that checkout lists. The console never sends a directory, so it cannot name one outside the roots.
2. **The path's shape** (`invalid`): relative, at most 1,024 bytes, no control character, no `.` or `..` element, no empty element, no leading or trailing slash, and no `.git` element in any case (`.GIT` is `.git` on macOS), ignoring the code points HFS+ ignores in a name (U+200C to U+200F, U+202A to U+202E, U+206A to U+206F and U+FEFF, so `.g\u200cit` is `.git` on an HFS+ volume). The console checks this shape too, without knowing the machine's file system, so it refuses every case.
3. **Confinement** (`outside_root`): the path joined to the root is resolved (`filepath.EvalSymlinks`), and its real path must be the root's real path or lie inside it, compared on path boundaries.
4. **The shared check** (`refused`): `attachpath.Rules.Check` on the joined and the real path: the places a launch's `add_dirs` may never name (`/`, the home directory, `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.kube`, `~/.docker`, `~/.claude`, `~/.codex`, `~/.config`, `atcd`'s state, the console's data, the keyrings) and the secret-looking names (`.env` and `.env.*`, `*.key`, `*.pem`, `auth.json`, `.credentials.json`, `id_*`), ignoring case on macOS ([messaging.md](./messaging.md#attachment-paths)).
5. **The open** (`read`): `attachpath.ReadRegular` on the real path: `lstat` it (a regular file within `limit`, else `not_regular` or `too_large`), open it read-only one directory at a time from the root, each with `O_NOFOLLOW` relative to the one before, so a directory swapped for a link after steps 3 and 4 is `changed` rather than followed, `fstat` the open file and require the device and inode of the `lstat` (`changed`), and read at most `limit` bytes.

A listing applies steps 1 to 4 to the directory, reads it with one `ReadDir`, and `lstat`s each entry; it opens no file. `.git` is never listed, in any case. An entry whose name the shared check refuses is listed with `refused` set to the rule and no size or time, and can never be opened. The secrets the owner named are each refused twice: `~/.codex/auth.json` by its place and its name, and `~/.claude/sessions/*.key` by its place and its suffix.

## Owner routes

The files module (`internal/console/files`) adds these routes, the owner's only, in the browser. `{project}` is an ID or a slug, `machine` an ID or a name. Every answer is `Cache-Control: no-store`.

| Route | Does |
|---|---|
| `GET /v1/projects/{project}/files/machines` | `{"machines": [{"id", "name", "status", "files", "default"}]}`: the machines where the project has a checkout (stored, or the default below the machine's home) or a folder path, from the stored rows, with `files` when the machine's `atcd` names the feature and `default` on the one the view opens on. No relay |
| `GET /v1/projects/{project}/files/roots?machine=` | `{"machine": {"id", "name", "status"}, "roots": [...]}` as `roots_result` |
| `GET /v1/projects/{project}/files/list?machine=&root=&worktree=&path=&prefix=` | `{"root", "worktree", "path", "entries", "more"}` |
| `GET /v1/projects/{project}/files/raw?machine=&root=&worktree=&path=&download=` | The file's bytes, streamed as they arrive, with its sniffed type. An image is `inline`, everything else, and everything with `download=1`, `attachment`, under the policy of every attachment download ([security.md](./security.md#attachments)) |
| `GET /v1/projects/{project}/files/artifact?machine=&root=&worktree=&path=` | A `text/html` file to run, under the artifact sandbox ([HTML artifacts](#html-artifacts)); any other type is `404 not_found` |
| `GET /v1/files/resolve?machine=&path=&project=`, or `?lane=&path=[&attachment=<id>]` | `{"project", "machine", "root", "worktree", "path"}` for a path ([Links](#links)), or `404 not_found` |

The type of a file is sniffed by `atcd` and again by the console (`protocol.MediaTypeOf` on its first 512 bytes and its name), never taken from the browser. Text that is no allowed type but valid UTF-8 without NUL bytes is `text/plain`; anything else is `application/octet-stream`.

## HTML artifacts

An HTML file runs as an attached artifact runs ([messaging.md](./messaging.md#html-artifacts)): the artifact route sets the headers of `GET /v1/attachments/{id}/artifact` through one function, `console.ArtifactHeaders`, that both routes call: `Content-Security-Policy: sandbox allow-scripts; default-src 'none'; ...`, `nosniff`, `Cross-Origin-Resource-Policy: same-origin`, `Referrer-Policy: no-referrer` and the closed `Permissions-Policy`, with `Content-Disposition: inline`. Only `Cache-Control` differs: `no-store`, because the file is live. The UI frames it as `<iframe sandbox="allow-scripts" referrerpolicy="no-referrer">` with Open in a tab.

The sandbox loads nothing, the console included (decision O14), so a page that refers to scripts, stylesheets or images beside it renders without them. The viewer says so above the frame when the page names a relative `src` or `href` of a script, stylesheet or image: "This page loads files beside it, which a sandboxed preview cannot. Ask for a self-contained file."

## Links

Full-view links open Files at a place: `#/projects/<project>?tab=files&machine=<machine>&root=<slug>[&worktree=<name>]&path=<path>`.

**The resolver** answers the root that holds a path on a machine. With `lane`, the machine is the session's and a relative path is read against its working directory (`cwd`); with `machine`, the path is absolute. Among the project's (with `project`) or every live project's directories on that machine, the longest that is the path or holds it, on path boundaries, wins: the stored or default checkout paths and the folder paths; each worktree below the machine's worktree root ([terminal.md](./terminal.md#worktrees)), `<worktree root>/<project slug>/<repository slug>/<name>`, and `<project slug>/<name>` for the home repository (the form of v0.1.0, and of worktrees made there by hand), none while the machine has no root; and each persisted worktree of the project's lanes on that machine, live or ended and not removed ([terminal.md](./terminal.md#worktrees)), as the repository's whose slug names the directory above it, else as the home repository's. A worktree is `worktree=<name>`, the last element of its directory; `atcd` takes it as Git's name for the worktree, else as the directory name of exactly one of the checkout's worktrees. A path inside no root is `404 not_found` ("not inside a project's files on <machine>"). `atcd` checks the answer again when the view opens it. With owner-only `attachment=<id>`, the resolver reads a relative path against `dirname(source_path)` when the attachment records it; otherwise it uses the sending session's cwd through `lane`. An attachment source directory never grants access outside registered roots.

| From | The link |
|---|---|
| An owner request's detail (the Approvals page) | A code span that holds a path (`` `docs/design.html` ``): a relative path is read against the asker's working directory (`cwd`), an absolute one as it is, on the asker's machine, resolved when clicked (`lane=<asker>`) |
| A message's body | The same, against the sending session (`lane=<sender>`); the body stays plain text otherwise, apart from its URLs, which are links that open in a new tab ([console-api.md](./console-api.md), "Links in messages") |
| A task-file Work item | `path`, relative to the tracker's root, on the item; the item's detail links to it (File) on the tracker machine ([work.md](./work.md#the-work-item)) |
| A folder's path row, a repository's checkout row | **Browse**, on the project page |
| A session's page | **Files**, when its working directory lies inside a root of its project |

A code span is a link candidate when it holds a `/` or ends in a name with an extension, has no space and no control character, and is at most 1,024 bytes; it becomes a link element built from text (never `innerHTML`), and stays a code span when the resolver finds nothing. The tool descriptions of `atc_ask` and `atc_send` say: "Name a file the owner should open as a code span holding its path."

Markdown links naming paths (relative or absolute, optionally followed by `#anchor`, with no scheme) are file-link candidates in messages, request details, and markdown attachments. Unsafe schemes remain text. Candidates are built with text nodes and resolve only on click; an unresolved or unavailable file becomes text with a not-found title. An authentication failure keeps the link retryable and prompts sign-in rather than permanently labeling it missing. Message links use the sending lane. Attachment links use the recorded source directory, falling back to the sender's cwd when absent.

A markdown file link opens `UI.sheet` over the message: a side drawer on a desk and a bottom sheet on a phone, with the filename, project path, rendered markdown (or the file browser's preview for other types), **Open in Files**, and **Close** (also Escape). Headings have GitHub-style slugs: lowercase, punctuation removed, spaces replaced by hyphens, and duplicate suffixes. DOM IDs prefix these slugs with `user-content-`; ordinary unprefixed fragments still resolve in the drawer. A fragment scrolls the drawer to that heading. Links inside the preview resolve from the current file's directory and replace its content, with **Back** restoring the previous file and scroll. Opening, navigating, and closing preserve the message's scroll and page location.

## UI

The project page's **Files** tab ([console-api.md, "The project page"](./console-api.md#web-ui)), kept as the project's last tab as the others are. `web/app/browse.js` (`LabBrowse.panel(project)`, with `show()`, `hide()` and `stop()`) asks nothing while hidden.

- **Header:** the machine picker (each machine with its state), the root picker (repositories with their worktrees beneath them, then folders; a worktree shows its branch; a missing root is greyed), the breadcrumb, **Refresh** and **Copy path** (the absolute path on the machine).
- **Listing:** directories first, then files, by name, each with size and modification time; a refused entry greyed with its rule; a link with a mark; a name filter, which asks `atcd` with `prefix` when the listing had `more`. The panel keeps the whole listing and `more` apart from the answer to a prefix: it filters the whole listing as the owner types, shows the answer for the filter as it arrives (dropping one that is no longer the filter), and shows the whole listing again, with its note of `more`, when the filter is cleared. A file's read has a counter of its own, so a listing by prefix (the name filter) asked while it reads does not drop it; a directory listing does. A prefix read has a counter of its own too: it never drops a directory listing in flight, and a directory listing drops the prefix reads before it.
- **The file:** name, size, time and type, **Download**, and the view by type:

| Type | Shown as | Limit |
|---|---|---|
| `text/markdown` | Rendered by `markdown.js`, with Source; a relative link that stays inside the root opens in the view | 1 MiB; past it, the first 1 MiB as text |
| `text/plain` | Monospace with line numbers, no highlighting | 1 MiB; past it, the first 1 MiB and Download |
| `text/html` | Preview in the sandboxed frame, with Source and Open in a tab | 10 MiB |
| `image/png`, `image/jpeg`, `image/webp`, `image/gif` | A picture that opens in full | 10 MiB |
| `image/heic`, `application/pdf`, anything else | A row with Open or Download | 10 MiB |

An SVG sniffs as text and shows as its source. The text viewers fetch `raw`; nothing from a file becomes markup.

- **Desk:** the listing on the left, the file on the right. **Phone** (up to 720 px): one pane at a time; a file opens over the listing with a back arrow; the breadcrumb scrolls sideways; the pickers are selects.
- **Freshness:** a listing or a file is read when shown, on Refresh, and when the page becomes visible after more than 30 seconds hidden. Nothing polls.
- The location hash holds the machine, root, worktree and path (`#/projects/<project>?tab=files&machine=&root=&worktree=&path=`), kept current without a new history entry, as the inbox's filters are, so a link opens at its file and a reload stays there; the breadcrumb and `..` walk the path. A path that names a file opens its directory and the file.

## Security

| Concern | Rule |
|---|---|
| Who | The owner, in the browser. No `atc` command, MCP tool, machine route or local socket route reads a file: an agent reads its own machine with its own tools, and a tool would give it another machine's files (decision B7) |
| Where | Inside a project's roots, decided by `atcd` from its registry ([Confinement](#confinement)) |
| Secrets | The shared check, on the given and the real path; `.git`, in any case, never listed or read |
| Writes | None. `atcd`'s files handler opens files `O_RDONLY` and has no write path; the view has no edit, upload, rename or delete (decision B6) |
| Untrusted content | File content renders as text or through `markdown.js`; HTML only in the artifact sandbox; file names as text |
| Logs and events | None per read. The request log records the route pattern only, never the query (`logRequests`), and `atcd` logs codes, never a path |

## Database cost

| Operation | Database cost |
|---|---|
| Opening the tab, the machines | One read of the project's checkouts and folder paths by `project_id` |
| Roots, a listing, a file | One read of the project and the machine by key, and of the project's checkouts and folder paths for the machines; nothing else |
| The resolver | The checkouts and folder paths on one machine, and the live sessions on it, when a link is clicked |
| Writes | None per listing or file: no table, no column, no event. Opening a relay raises the machine's desired revision (one `UPDATE` of `machines`), as every relay kind does; one relay serves every request of a project on a machine until it has been idle 30 seconds |
| Nobody looking | Nothing, and no relay |

## Tests

- The reader against real disposable directories: every refused shape; a link inside the root followed and one out of it refused; each secret name and credential directory under a disposable home, `~/.codex/auth.json` and `~/.claude/sessions/<id>.key` included, refused when read and greyed when listed; a FIFO never opened; a swapped inode (`changed`); the size and entry limits; worktree roots from a real Git checkout with a worktree, a removed one and one whose `gitdir` points elsewhere.
- The relay: a root not in the registry is `root_missing`; chunks in order whose hash matches the head; `busy` past 2 reads; the console closes the relay 30 seconds after its last request; an `atcd` without `files` gives `files_unsupported`.
- The console: the artifact headers equal the attachment artifact's; `404` for other types; the dispositions of `raw`; the resolver's longest prefix and worktrees; every route refused without the owner's cookie and with a machine credential; no store write.
- The browser test of [console-api.md](./console-api.md#tests-of-the-ui) runs the hostile artifact from a checkout through the Files view's frame and in a tab of its own.
- `node --test web/app` for the code-span links, the relative markdown links and the viewers' choice; the Files tab at 1440 × 1000 and 390 × 844 in a real browser.

HTML isolation probes retain their results until the browser test reads them, then navigate their own frame only on an explicit test action. Tests wait for the recorded navigation request instead of a delay.

## Configurable worktree roots

After a worktree-root change, the current root is used for new path candidates. Old worktrees remain reachable only through individual persisted lane paths on that project and machine, including ended lanes with retained worktrees; a lane's path belongs to the project its launch item names ([terminal.md](./terminal.md#worktrees)), never to another project that discovery reports the session in. An old project root or an unrecorded sibling grants no access. Existing Git metadata and real-path checks still apply; a symlink cannot enlarge an allowed root.

The daemon also filters Git-metadata worktree listings and direct `root`/`worktree` reads to the current project's directory below the machine's worktree root or an exact persisted lane path. Git records each worktree by its real path, so the daemon compares real paths on both sides: the worktree's, the project's directory's and each persisted lane's, after resolving symbolic links. A root or lane below a link (a linked home or development directory, macOS `/tmp`) still lists its worktrees, and a link inside the root that leads out of it lists nothing. A worktree whose directory is gone is listed, never read, when the path Git recorded is one of those places as written. While desired state names no worktree root, only the persisted lanes are listed. A caller cannot bypass the path resolver by naming an old, unrecorded worktree directly.
