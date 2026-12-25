# G8 Console action icons

Branch `feat/settings-icons`. Spec: console-api.md (Action buttons).

## Scope

Replace recognizable secondary actions throughout the console with icon buttons and links. Reuse the brand's radio, folder, terminal, holding, play, copy, and panel shapes, and add action shapes in the same 24-unit, rounded 1.75-unit stroke style. Settings uses a cog, editing uses a pencil, removal uses a trash can, and stopping uses a square. The website icon source is read-only; the console owns its compact paths in `ui.js`.

## Decisions

Explicit `LabUI.action` call sites share icon selection, accessible labels, titles, and target styling. Dynamic terminal control updates its drawing and name together. Targets are at least 38 pixels and 44 pixels for coarse pointers. Confirmation forms keep their readable primary actions and existing behavior. Copy feedback is announced through the toast region. Navigation keeps labels to identify destinations.

## Button inventory

The inventory covers `web/app/`, including dynamically generated controls and button-styled links. Repeated instances with the same purpose are grouped. A dash in the icon column means text is retained for the reason given.

| Button | Page or component | Icon | Kept as text and why |
|---|---|---|---|
| Settings | Project heading | Cog | No |
| Edit; Edit repositories; Edit folders; Edit project settings | Project summaries, project Settings, folders, roles, schedules, notification destinations | Pencil | No; contextual accessible names distinguish the summary links |
| Rename; Rename handle | Sessions list and detail | Pencil | No |
| Delete; Remove; Remove worktree | Roles, schedules, notifications, repository and folder Settings, tracker mappings, launch directories, ended sessions | Trash | No; existing confirmation dialogs remain |
| Stop; Stop workers | Sessions, coordinator, roles, project heading, switches | Stop square | No; existing confirmations remain |
| Refresh; Refresh work | Work, Projects, Files | Circular arrow | No; explanatory titles remain |
| Message; Message this session | Coordinator, roles, session detail and messages | Brand radio | No |
| Terminal | Session list and detail, Pane | Brand terminal | No |
| Pane; Pane view | Session list and detail, terminal toolbar | Panel | No |
| Files; Browse; Open in Files | Session detail, repository and folder paths, project summaries, file drawer | Brand folder | No |
| Close | Work sheets, file drawer, terminal history, machine terminal rows, shared message dialog | Cross | No; destructive terminal Close still asks to confirm |
| Add repository; Add folder; Add role; Add a state; Add a directory; Add destination | Project Settings, roles, tracker mappings, launch options, notifications | Plus | No |
| Add photo; Add file | Message attachments, terminal key bar | Camera; paperclip | No; distinguish the two input types |
| Remove attachment (×) | Message attachment chip | Cross | No; accessible name includes the filename |
| Pause; Resume | Projects, switches, schedules | Brand holding; brand play | No |
| Run now | Schedule detail | Brand play | No |
| Copy; Copy all | Machine join command, shared copy buttons, terminal key bar and history | Brand copy | No |
| Paste | Terminal key bar | Clipboard | No |
| Reply | Inbox and message threads | Reply arrow | No |
| Download | File previews and attachments | Download arrow | No |
| Back; ← Files | File drawer, Files preview, terminal toolbar | Back chevron | No |
| Reconnect | Terminal toolbar | Circular arrow | No |
| Read-only; Take control | Terminal toolbar | Brand lock; open padlock | No; drawing and accessible name follow the action |
| New terminal after a shell exits | Terminal toolbar | — | Yes; recovery creates a different shell |
| Launch; Launch here; Launch a worker; Relaunch; Resume here | Sessions, Projects, machine detail, Work, role cards | — | Yes; primary launch actions and distinct recovery choices |
| Start; Restart; Start a new coordinator; Restart the coordinator | Roles and coordinator panel | — | Yes; primary start actions |
| New project; New schedule; New message; Add a machine; New terminal | Projects, Schedules, Inbox and threads, Machines, machine detail | — | Yes; primary page creation actions |
| Save; Save destination; Save notification choices | Runtime Settings, worker caps, project Settings, notifications | — | Yes; primary save actions |
| Approve; Deny; Answer; Answer together; request option labels | Approvals, Work sheets and item links, Inbox | — | Yes; primary decisions must state exactly what they do |
| Mark answered; Dismiss; Mark all read; Clear selection | Inbox and message selection bar | — | Yes; distinguish message state changes from deleting messages |
| Revoke; Revoke device | Machine credentials, join tokens, notification devices | — | Yes; distinguish credential revocation from deletion |
| Hands off; Resume coordinators; Stop taking workers; Take workers | Switches and machine detail | — | Yes; safety controls need their precise scope |
| Make coordinator; Adopt; Release | Coordinator and role panels | — | Yes; role assignment and release differ from launching and stopping |
| Checkout path; Make home | Repository Settings | — | Yes; distinct repository operations have ambiguous standalone symbols |
| Check; Test connection; Test | Folder checks, Tracker, notification destinations | — | Yes; distinguish inspecting filesystem paths, reading trackers, and sending a real alert |
| Start from the console's brief; Load the console's template; Map | Coordinator prompt, brief template, Tracker discovered states | — | Yes; context-specific replacement or mapping operations |
| Discard; Cancel; Cancel queued launch | Settings save bar, forms, notification editor, launch queue | — | Yes; distinguish reverting a draft, dismissing a form, and canceling queued work |
| Enable on this device; Stop on this device; Use global defaults | Notification Settings | — | Yes; describe device subscription and inheritance changes |
| Send; Send with Enter | Pane input, terminal compose line | — | Yes; primary submit actions |
| History; Scrollback | Terminal and Pane | — | Yes; distinguish selecting terminal history from viewing pane scrollback |
| Esc; Tab; Ctrl-C; Ctrl-D; arrows; Enter and other key labels | Terminal and Pane key bars | — | Yes; literal keyboard keys |
| Open; Open in a tab; attachment filenames | Radar cards, machine terminal rows, Files, attachment previews | — | Yes; retain destination or filename context |
| Rendered; Source; file preview modes | Files preview | — | Yes; mode names distinguish representations |
| Show more; Show less; Show all with count; Show more with remaining count | Request detail, Stats rows, Work columns | — | Yes; explain expansion and quantity |
| Older messages; Older threads; Older runs | Inbox, threads, schedules | — | Yes; pagination direction and content remain explicit |
| Try again | Stats error | — | Yes; error recovery has a readable instruction |
| List; Radar; Board; Ready; Work; state chips; counts; display filters | Sessions, Work, radar toolbar | — | Yes; view and filter labels identify state |
| Time ranges; sortable column headings; ascending and descending direction | Stats, session tables, shared tables | — | Yes; state and field names must remain readable |
| Sessions; Work; Stats; Messages; Files and other tab labels | Project, session, schedule forms and main navigation | Existing destination icons where present | Yes; navigation labels identify destinations |
| Item IDs and titles; radar attention and item rows; file and directory entries; breadcrumbs | Work, radar panel, Files | Existing item or file symbols where present | Yes; data identifies what opens |
| Colour swatches; None | Project Settings | Colour preview | Yes where present; the swatch and name identify the choice |
| More; Back; Sign out | App frame and More sheet | Existing more, back, and sign-out shapes | Navigation and Sign out retain readable labels; Back already has an accessible name |
| Form submissions, extra submit choices, OK, confirmation action labels | Shared form builder | — | Yes; primary actions retain the exact operation and confirmation wording |

## Tests

- `node --test web/app/*.test.js`: all 263 tests passed.
- `go test -race ./...`, with a disposable HOME, on SQLite and on Postgres 16 in tmpfs: all packages except `scripts` passed, with no race reports. Both runs hit the known local `TestInstallScriptShellcheck` failure because the mise shim does not trust its configuration under a disposable HOME.
- `go test ./scripts -skip '^TestInstallScriptShellcheck$'`: passed, including the usage scripts' Node tests.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.
- `go test -tags browser ./internal/integration/browser/`: full suite passed with required Chromium. Browser coverage checks accessible names, titles, nonempty drawings, desktop and coarse-pointer target sizes, horizontal overflow, keyboard activation, repository Edit, and the Stop workers confirmation. Terminal coverage checks the dynamic Take control name, title, and unlocked drawing. Existing browser helpers now find icon actions by accessible name.

Screenshots use `ATC_BROWSER_SHOTS` and cover desktop and phone layouts of Sessions, a session, the project overview, Repositories, Folders, Work, a machine, Inbox, runtime Settings, notification destinations, Files, roles, and terminal actions. The post-commit hygiene check is required before pushing.

## Project screenshot follow-up

The initial project screenshot fixture registered no notification module, so `GET /v1/notifications` returned 404 and its notification section displayed "no such route". Register the real notification module in the fixture. The icon browser test now rejects project errors and requires both read-only resource summaries before capture. Project screenshots capture the full page so the summaries below the session and activity panels are visible. A regression run first reproduced the missing notification route on both sizes; the corrected fixture and screenshots are verified on both sizes.

## Not done

No migrations or API changes are needed. Actions whose meaning depends on their text remain readable as listed above.
