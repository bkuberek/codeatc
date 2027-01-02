# Folders

A project's **folders** are directories beside its repositories that hold its notes, knowledge, data and context: a personal notes folder kept apart from the workspace, a knowledge base, a data directory. Each has a name, a purpose, a description and a path per machine. A folder may be a Git checkout, but CodeATC never clones it and never pulls it: it points at a directory the owner already has. This spec is release A6 of [proposal 0004](../proposals/0004-project-folders-and-roles.md#phasing); roles are release A7 ([roles.md](./roles.md)), which sets a folder's manager role (`manager_role_id`, below).

| Part | What it gives |
|---|---|
| [Data](#data) | `folders` and `folder_paths`, migration 0019 |
| [Paths](#paths) | The rules a folder path must pass, in the console and again in `atcd` |
| [Who writes](#who-writes) | `access`, the manager role, and how far each provider is held to it |
| [Launches](#launches) | `folder` and `folders` on a launch, `attach: always`, and what `atcd` passes to each CLI |
| [The brief](#the-brief) | The coordinator brief's Folders section, and the note a worker's opening prompt gets |
| [Project resolution](#project-resolution) | A session inside a folder belongs to the folder's project |
| [The `files` tracker](#the-files-tracker) | A folder as the root of task files |
| [Check](#check) | What `atcd` finds at a folder's paths, on demand |
| [Routes](#routes), [UI](#ui), [Events](#events), [Database cost](#database-cost) | The owner's side |

## Data

```sql
CREATE TABLE folders (
  id              TEXT    PRIMARY KEY,
  project_id      TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  slug            TEXT    NOT NULL,                -- ^[a-z0-9][a-z0-9-]{0,62}$, checked in Go; never changes
  name            TEXT    NOT NULL,
  purpose         TEXT    NOT NULL DEFAULT '',     -- a short label: notes, knowledge, data, context, tasks, or the owner's own
  description     TEXT    NOT NULL DEFAULT '',     -- at most 2,000 bytes; goes into the brief
  access          TEXT    NOT NULL DEFAULT 'read' CHECK (access IN ('read', 'write')),
  manager_role_id TEXT,                            -- the folder's manager role; release A7 adds REFERENCES project_roles (id) ON DELETE SET NULL; NULL: none
  attach          TEXT    NOT NULL DEFAULT 'on_request' CHECK (attach IN ('always', 'on_request')),
  git_push        BOOLEAN NOT NULL DEFAULT false,  -- a writer of a Git folder pushes after it commits
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  UNIQUE (project_id, slug)
);

CREATE TABLE folder_paths (
  folder_id  TEXT NOT NULL REFERENCES folders (id) ON DELETE CASCADE,
  machine_id TEXT NOT NULL REFERENCES machines (id) ON DELETE CASCADE,
  path       TEXT NOT NULL,                        -- absolute; the rules of Paths
  PRIMARY KEY (folder_id, machine_id)
);

CREATE INDEX folder_paths_machine ON folder_paths (machine_id, path);
```

- **Paths per machine,** as `repository_checkouts`. A folder has **no default path**: unlike a repository it has no URL to derive one from, and it usually lives on one machine. A folder with no path on a machine does not exist there.
- **Slug.** `^[a-z0-9][a-z0-9-]{0,62}$`, checked in Go, and unique across the project's repositories and folders together, so a slug names one **root** of the project (a repository or a folder): the store checks both tables in the transaction that adds a repository or a folder, with the project row locked (`400 invalid` naming the one that has it). A slug never changes.
- **Name** is 1 to 200 bytes; **purpose** a label of at most 64 bytes, not an enum: the dialog suggests `notes`, `knowledge`, `data`, `context` and `tasks`, and the brief prints what the owner wrote; **description** at most 2,000 bytes. None holds a control character but the description's newlines and tabs. Each is stored trimmed.
- **Whether a folder is a Git checkout** is not stored. `atcd` finds out when the owner asks ([Check](#check)), and the brief gives the rule for both cases.
- **`manager_role_id`** is the hook of [roles](../proposals/0004-project-folders-and-roles.md#roles) (decision R2): the role whose sessions alone write the folder. Release A7 creates `project_roles` and adds the foreign key (`REFERENCES project_roles (id) ON DELETE SET NULL`), and `PATCH` sets it with `manager_role` ([roles.md](./roles.md#folders-and-their-manager)).
- `folder_paths_machine` serves the write check below and nothing else.

## Paths

A folder path is checked when the owner saves it, and again by `atcd` every time it uses it, after resolving symbolic links (`protocol.RefusedFolderPath`, one function for both):

1. **Shape** (`400 invalid`): absolute, at most 1,024 bytes, no control character, no `.` or `..` element and no trailing slash: a directory launch's `directory` rules ([terminal.md](./terminal.md#worktrees)).
2. **Refused places** (`403 forbidden`, naming the rule): any place a launch's `add_dirs` may not name ([terminal.md](./terminal.md#launch-options), "Where the paths may point"): `/`, the home directory itself, `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.kube`, `~/.docker`, `~/.claude`, `~/.codex`, `~/.config`, `~/.local/state/atcd`, `~/.local/share/atc-tower`, `~/.local/share/keyrings`, `~/Library/Keychains`, or a path inside one, ignoring case on macOS with Unicode full case folding (`~/.ßh` is `~/.ssh`). `atcd` also compares the real directory and each directory above it by device and inode with the home and the refused directories that exist, so another name for one, such as macOS's `/System/Volumes/Data` firmlink, is refused too.
3. **The worktree root** (`403 forbidden`): not the machine's worktree root ([terminal.md](./terminal.md#worktrees)) nor inside it, which belongs to launches. `atcd` checks the root its desired state names and that root's real path, and the default `~/development/.worktrees` while desired state names none.

A path may be inside a repository's checkout (a `notes/` directory in a workspace) or hold one, as checkouts nest. The console checks rules 2 and 3 against the home of the machine's last report; a machine that has not reported yet is held to rules 1 and 2's root only, and `atcd` checks the rest. A folder path that holds the machine's worktree root is saved, and that root then stops applying on the machine until the owner sets another ([terminal.md](./terminal.md#worktrees)); while the machine has no root, the console's rule 3 checks nothing.

`atcd` fails a launch on a folder path whose real path breaks rule 2 or 3 with `add_dir_refused`, and one that does not exist or is not a directory with `add_dir_missing`, both before the tmux session exists, as for `add_dirs`.

**One project writes a directory.** A path may be a folder of several projects, because a knowledge folder serves more than one, but on one machine at most one of them writes it or anything below it: setting a `write` folder's path, or changing a folder's `access` to `write`, when another project's `write` folder on the same machine has the same path, lies inside it, or holds it, is `409 folder_write_taken`, naming that project and its path. Paths compare cleaned and on path boundaries (`/srv/kb2` is not inside `/srv/kb`). An advisory lock per machine serializes two projects that ask at once. Folders of the same project may nest.

## Who writes

| `access` | Manager role set | Who writes |
|---|---|---|
| `read` | either | Nobody. Every session reads |
| `write` | no | Any session of the project, one change at a time, by the brief's rule |
| `write` | yes | Only the manager role's sessions (release A7); the others read, and send changes to `<manager>:<project>` |

A session **may write** a folder when the folder's `access` is `write` and it has no manager role, or the session's role is its manager ([roles.md](./roles.md#folders-and-their-manager)). A writer of a Git folder commits its own changes on the folder's current branch with a Conventional Commit, with no worktree and no pull request, because notes are not code under review. It pulls with `--rebase` before it writes, pushes after it commits only when `git_push` is on, and never force-pushes.

**How far this is enforced.**

- **Codex** in its `workspace-write` sandbox (`default`, `full_auto`, `approve_for_me` and the `workspace-write:<approval>` modes) writes its working directory, its `--add-dir` directories, and the writable roots its own config adds: `[sandbox_workspace_write] writable_roots`, and `/tmp` and `$TMPDIR` unless `exclude_slash_tmp` and `exclude_tmpdir_env_var` say not. So a folder a session may not write is never passed to Codex as `--add-dir`, and `atcd` narrows the roots for that one process: it reads `writable_roots` and the two flags from the config Codex reads (`$CODEX_HOME/config.toml`, else `~/.codex/config.toml`), and when a read folder lies below one of them it passes `-c sandbox_workspace_write.writable_roots=[<the others>]`, and `-c sandbox_workspace_write.exclude_slash_tmp=true` or `-c sandbox_workspace_write.exclude_tmpdir_env_var=true` for a read folder below `/tmp` or the session's `$TMPDIR`. A config it cannot read drops every root (`writable_roots=[]`). Nothing is written to `~/.codex`. A read folder inside the working directory or a directory the session may write cannot be kept so: `session.launch_started` carries the warning `read_folder_writable`, and the rule is the opening prompt's. A Codex session launched *in* such a folder (`folder`, below) gets `--sandbox read-only` in place of its sandbox and keeps its approval policy (`full_auto` becomes `--sandbox read-only --ask-for-approval never`, `workspace-write:<approval>` becomes `--sandbox read-only --ask-for-approval <approval>`, `default` gains `--sandbox read-only`), which writes nothing whatever the roots. Under `bypass` and the `danger-full-access:<approval>` modes Codex has no sandbox, and `approve_for_me` cannot take `--sandbox read-only` (Codex refuses it beside `--approve-for-me`): in a folder they run as they are, and the rule is the brief's only. A coordinator cannot use them to widen a project's mode there ([terminal.md](./terminal.md#permission-order)).

  Verified on Linux with Codex 0.172.0 (`codex exec --ephemeral`, disposable directories): with `~/development` among the owner's `writable_roots`, a `workspace-write` session in its own workspace read a read folder below `~/development` and also wrote it, with no `--add-dir`; with the narrowed roots it read it and its write failed with "read-only file system", while it still wrote its workspace. A folder below `/tmp` was writable the same way until `exclude_slash_tmp=true`. A session launched in a read folder with `--sandbox read-only` read it and could not write it.
- **Claude Code**'s `--add-dir` grants reading and editing alike, and Claude Code has no read-only directory flag, so for Claude Code a `read` folder is the brief's rule and the opening prompt's note only.

The Folder dialog says so: "Codex cannot write a read folder; Claude Code is told not to."

## Launches

Every entry point of a launch (`POST /v1/launches` and the owner's launch form, `atc_launch` and `atc launch`, a schedule's `launch` action) takes two more fields:

| Field | Shape | What it does |
|---|---|---|
| `folder` | A folder's slug | A directory launch in the folder's path on the target machine, as `directory` is today: no worktree, no branch. It implies `mode: directory`; naming `directory`, `branch` or another mode with it is `400 invalid` |
| `folders` | A list of slugs, at most 8, no two alike | Adds each folder's path on the target machine to the launch |

- A folder the project lacks is `404 not_found`; a folder with no path on the target machine is `400 invalid` ("the folder notes has no path on beta; it is on alpha only").
- **`attach: always`.** A folder with `attach: always` is added to every launch of the project on a machine where it has a path, coordinators' and the owner's alike, Resume here included, without being named. A launch carries at most 8 folders, the named and the attached together, else `400 invalid`. The working folder of a `folder` launch is not added again.
- **The launch item** carries `folder` (`{"slug", "path", "write"}`, for a `folder` launch, whose `directory` is that path) and `folders` (`[{"slug", "path", "write"}]`), where `write` says the session may write the folder ([Who writes](#who-writes)). Both are absent when empty. They are stored with the session's launch item, so a relaunch and a coordinator's restart repeat them as they were; `session.launch_requested` records `folder` and `folders` as slugs.
- **What `atcd` does.** In the preflight (step 3 of [terminal.md](./terminal.md#launch-flow)), each folder's path, and the working folder's, is resolved and checked by [Paths](#paths) (`add_dir_missing`, `add_dir_refused`), and the CLI gets the real paths. Claude Code gets every folder as `--add-dir`, after the launch's `add_dirs`. Codex gets `--add-dir` for each folder whose `write` is true, after the launch's `add_dirs`, and none for the others; a Codex launch whose `folder` has `write` false gets the read-only sandbox above.
- **Mixed versions.** `atcd` names the feature `folders` in its manifest. A launch with a `folder` or any `folders` (attached ones included) to a machine whose current `atcd` does not is `409 folders_unsupported`, naming the machine, because an older `atcd` ignores the fields and would start the CLI without them. A launch with none is sent to any `atcd`.
- **A coordinator's `add_dirs` scope** ([terminal.md](./terminal.md#launch-options)) widens to the project's folder paths on the target machine.
- **A project with no repository** still takes no launch, a `folder` launch included (`400 invalid`): the launch item names a repository.
- A launch into a folder on a machine that is offline waits in desired state as every launch does, and expires as `launch_expired`.

## The brief

**The coordinator brief** gains a Folders block in "The project", after the repositories, only when the project has folders, so a project without one renders as before:

```text
- Folders (beside the repositories; read them, and write only those marked writable):
  - notes (Personal notes, notes): at /home/user/notes; read only: read it, never write it.
    The owner's notes and knowledge for this project.
  - data (Data, data): on beta only; ask the owner for what is in it.
```

For each folder, by slug: its slug, name and purpose, its path on the coordinator's machine or "on <machines> only" (with "; ask `<manager>:<project>`" when it has a manager role, else "; ask the owner for what is in it"), and its access: "read only: read it, never write it", or "writable: one change at a time; in a Git checkout, pull with --rebase first, commit on its current branch with a Conventional Commit, (push after you commit | do not push), never force-push". The description follows on its own line, indented, when there is one. The tools sentence then says that `atc_launch` takes `folder` (run a worker in a folder) and `folders` (give a worker folders), and the rules add "Write a folder only when it is writable."

The brief's data gains `.Folders`, each with `.Slug`, `.Name`, `.Purpose`, `.Description`, `.Path` (empty when the folder has no path on the coordinator's machine), `.Elsewhere` (the names of the machines where it has a path), `.Access`, `.Writable`, `.GitPush` and `.Manager` (the manager's address, `<manager>:<project>`, empty when it has none). The golden tests gain a case with a read and a write folder, one of them on another machine.

**A worker's opening prompt** gets a folders note when its launch carries folders, after the project's worker prompt and before the launch's prompt, so Claude Code is told what its command line cannot say:

```text
Folders on this machine (read them; write only those marked writable):
- notes: /home/user/notes, read only: read it, never write it.
- journal: /home/user/journal, writable: one change at a time; in a Git checkout, pull with --rebase first, commit on its current branch with a Conventional Commit, do not push, never force-push.
```

A coordinator's launch gets no note (its brief lists the folders), and nor does Resume here, whose prompt is the owner's.

## Project resolution

Folders join rule 2 of [project resolution](./metrics.md#project-resolution): the longest path prefix across every repository's checkout path and every folder's path in the registry. A session started by hand inside a folder belongs to the folder's project. When one path is a folder of several projects, the project with `write` access to it wins, else the oldest of them (the registry lists projects oldest first). Rule 1 (the origin remote) still comes first, so a folder inside a project's checkout with no `.git` of its own resolves with that checkout.

The registry of desired state ([worker-protocol.md](./worker-protocol.md#desired-state)) lists, for each project, its folders with a path on the machine: `"folders": [{"id", "slug", "path", "access"}]`. A project with folders and no repository is in the registry with only its folders.

## The `files` tracker

[work.md](./work.md#trackers)'s task files are relative to a **root**: `tracker_config.root` names one of the project's repositories or folders by slug, and an absent `root` is the home repository. A notes folder that keeps task records is a tracker source like any checkout.

- `root` is a `files` tracker's key only; a slug the project has neither as a repository nor as a folder is `400 invalid`.
- The relay's `checkout_path` is the root's path on the tracker machine: a repository's checkout, or a folder's path. A folder with no path there makes the read fail with `checkout_missing` ("the folder notes has no path on alpha"). The default tracker machine is the first by name with a path stored for the root.
- `atcd` accepts a `checkout_path` that is a checkout of one of the project's repositories or a path of one of its folders in its registry; the file reader keeps to that directory as before.
- The brief's `tracker.project` line names the root: "in the home repository", or "in the folder notes", or "in the repository <slug>".

## Check

**Check** asks `atcd`, on each machine where the folder has a path, what is there. It uses a one-read relay, as Test connection does ([work.md](./work.md#the-work-relay)):

```json
{"relay_id": "01JF8...", "kind": "folder", "project_id": "01JE0...", "read_only": true, "expires_at": 1765690020000,
 "folder": {"path": "/home/user/notes"}}
```

`atcd` refuses (`not_found`) a path that is not a folder path of that project in its registry, then answers one `folder_check` frame and exits with `detached`:

```json
{"type": "folder_check", "path": "/home/user/notes", "exists": true, "dir": true, "real_path": "/home/user/notes",
 "refused": "", "git": {"branch": "main", "remote": "git@github.com:example/notes.git"}}
```

`refused` is the rule of [Paths](#paths) the real path breaks, empty when none. `git` is present when the folder holds `.git` itself (a checkout's top level): the branch from `HEAD` (empty when detached) and the `origin` remote with any user information removed (`https://token@host/x` is `https://host/x`). `atcd` reads both as files and runs no `git`. The console asks every machine at once, waits 10 seconds for each relay to open, and answers per machine: `ok`, `missing`, `not_dir`, `refused` (with the rule), `unreachable` (the machine is offline or opened nothing) or `unsupported` (its `atcd` does not name `folders`). Nothing is stored.

## Routes

The owner's, in the browser, as repositories' are ([console-api.md](./console-api.md#projects-approvals-and-switches)). `{folder}` is a folder's ID or its slug within the project; a machine is its ID or name.

| Route | What it does |
|---|---|
| `GET /v1/projects/{project}/folders` | `{"folders": [...]}` by slug |
| `POST /v1/projects/{project}/folders` | Adds a folder: `slug` and `name` are required; `purpose`, `description`, `access` (`read` by default), `attach` (`on_request` by default), `git_push` and `paths` (`{"<machine>": "/abs/path"}`) are optional. `201 {"folder": ...}` |
| `GET /v1/projects/{project}/folders/{folder}` | `{"folder": ...}` |
| `PATCH /v1/projects/{project}/folders/{folder}` | Changes `name`, `purpose`, `description`, `access`, `attach`, `git_push` or, from release A7, `manager_role` (a role of the project by slug or ID; empty or `null` clears it). `slug` and `manager_role_id` are `400 invalid`. A field equal to the stored value is no change, and a request that changes nothing writes nothing. `200 {"folder": ...}` |
| `DELETE /v1/projects/{project}/folders/{folder}` | Removes it with its paths. Sessions working in it go on. `200 {"id"}` |
| `PUT /v1/projects/{project}/folders/{folder}/paths/{machine}` | `{"path": "/abs/path"}` sets its path on a machine; the same path writes nothing. `200 {"folder": ...}` |
| `DELETE /v1/projects/{project}/folders/{folder}/paths/{machine}` | Removes it; a path that is not there writes nothing. `200 {"folder": ...}` |
| `POST /v1/projects/{project}/folders/{folder}/check` | [Check](#check). `200 {"checks": [{"machine_id", "machine", "path", "status", "real_path", "rule", "git", "message"}]}` |

A folder is its row with its column names, plus `paths` (`[{"machine_id", "machine", "path"}]`, by machine name; the page shows each machine's state from `GET /v1/machines`). A project's JSON (`GET /v1/projects` and `GET /v1/projects/{project}`) gains `folders`, read for all the projects of the list in one query. `atc_project` lists the folders with their paths, and `atc launch` takes `--folder <slug>` and `--folders <slug>` (repeatable).

## UI

The project Settings page has a **Folders** panel after Repositories, linked by `?section=folders`; the project page's Setup tab lists each folder with its access, a button per machine that opens it in the Files tab, and a link to edit the folders in Settings. Each folder is a card: its name, slug and purpose, its access (`read` or `write`) and `attach` (`always` shows as "attached to every launch"), `git_push` for a `write` folder, its manager (its address, or "none"), its description, and its paths per machine, each with the machine's state (a dot and "online" or "offline"). Its actions: **Edit**, **Check**, **Remove** (asks to confirm), and per path **Browse** (the path in the project's Files view, [files.md](./files.md)) and **Remove path**; **Add folder** opens the same dialog empty. The dialog has the name, the slug (when adding; it never changes), the purpose with its suggestions, the description, access, attach, push after commit (for `write`), a path per live machine (empty: none), and the line about Codex and Claude Code. Check shows each machine's answer under the card: the real path when it differs, whether it is a Git checkout with its branch and remote, or why it failed. A project with no folder shows "No folders. A folder is a directory beside the repositories: notes, knowledge, data or context." and Add folder.

On a phone the cards stack, the actions wrap under them, and the dialog is a bottom sheet, as everywhere. The launch form, opened on a project with folders, gains **Folder** (None, or a folder of the project: the launch runs there) and **Folders** (a check box per folder of the project; the attached ones checked and disabled, with "always"). The console refuses a folder with no path on the chosen machine, naming where it is.

## Events

| Event | Actor | Subject | Data |
|---|---|---|---|
| `folder.created` | owner | project | `folder_id`, `slug`, `name`, `purpose`, `access`, `attach`, `git_push`, `description_bytes`, `paths` (`{"<machine id>": "<path>"}`) |
| `folder.updated` | owner | project | `folder_id`, `slug`, `fields` (the changed field names) and the changed values but `description`, of which only `description_bytes`; a path is `path` (`{"machine_id", "path"}`, `path` null when removed) |
| `folder.deleted` | owner | project | `folder_id`, `slug` |

## Database cost

| Operation | Database cost |
|---|---|
| Add, edit or remove a folder or a path | One transaction with one event, written only on a change. The desired revision moves only for the machines whose registry changes: those where the folder has a path, when a path, `access` or the folder itself changes; never for a name, purpose, description, `attach` or `git_push` |
| The brief, a launch, `atc_project`, the project page | The project's folders and paths in one more read by `project_id`, beside its repositories |
| Project resolution | Nothing per discovery: the folder paths travel in the registry of desired state |
| Check | Nothing stored |
| Heartbeats, reports | Nothing new |

## Tests

- Store: migration 0019 on a database at 0018; slugs unique across repositories and folders; `folder_write_taken`; every write only on a change, counted with the events and revisions it writes.
- Paths: each refused directory, through a symbolic link, inside the worktree root, nested in a checkout, in the console and in `atcd` with real directories.
- Launches: a launch into a folder on a machine with no path, `attach: always`, the 8-folder limit, `folders_unsupported`, and the `--add-dir` and sandbox rules per provider and access, with the fake CLI that records its arguments under real tmux.
- Resolution: a session inside a folder, inside a shared one, and inside a folder nested in a checkout.
- The brief's golden files; the worker's note.
- Check against real directories and a real Git checkout; a remote with credentials loses them.
- The browser test of the Folders panel at 1440x1000 and 390x844.

**Acceptance (release A6):** a notes folder on one machine appears in the brief of the project's coordinator, a worker launched with it reads it, a Codex worker cannot write a `read` folder, and a session started by hand inside it lands in the project.
