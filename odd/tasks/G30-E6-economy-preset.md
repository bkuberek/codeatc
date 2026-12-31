# G30-E6 Models and tiers panel, Defaults and Economy presets

Branch `feat/economy-e6`, on E3a with E5, E3b and E4 merged in. Proposal 0011, slice E6 ("Settings and UI", "Migration in slices"). Specs: console-api.md ("Settings", "Projects, approvals and switches", "Web UI", "Project settings page", a new "Economy presets"), data-model.md ("Settings", `projects.economy`), coordinators.md and messaging.md (the panel's new name), architecture.md (the new package).

## Scope

- **The Models and tiers panel.** The project Settings panel slices E2 to E4 called Economy is now **Models and tiers**, after Coordinator, with its section ID `economy` kept so deep links still work. Its groups come in the proposal's order: Presets, Tiers and Order of work, Quiet coordinator and Short contexts, Escalation, Reviews, Budget guard. Each setting keeps its default beside it. Every group's keys go into one `economy` merge patch.
- **The presets.** The **Defaults** and **Economy** buttons fill every field of the panel, and "Stop idle workers after" under Limits and machines, once. They save nothing: the owner sees the changed fields, edits any of them, and saves or discards them. Neither preset touches the budget guard's switch or the Coordinator panel's model and effort overrides. The status names the preset the fields match, or the preset applied last followed by ", edited", or "Custom". A preset is recorded as the new economy key `preset` (`defaults` or `economy`, no migration), so the status survives a reload. `preset` changes no behaviour.
- **The presets file.** `internal/console/economy/presets.json` is embedded and dated (`as_of`), with `defaults` and `economy`. Each preset holds every economy setting except `budget_guard` and `preset`, plus `project.stop_idle_workers_after_minutes`. `GET /v1/economy/presets` serves it. The same object rides along as `economy_presets` in a single project's answers and in the settings answer, so neither page makes a request of its own for it.
- **The Economy preset's values.** These follow 0011's tables. Tiers: Light sonnet/medium and Codex low; Standard sonnet/high and Codex medium; Deep opus/high and Codex high; Coordinator sonnet/medium and Codex low. Review sizing is on. The digest hold is 30 minutes. `coordinator_compact_above_tokens` is 150000 and `reuse_below_tokens` 100000. The idle stop is 10 minutes. Every other setting stays at its default, and the budget guard stays off.
- **The Coordinator panel.** A "Tier: coordinator" line shows the Tiers table's Coordinator row and follows it live. The model and effort fields are labelled "… override", with help that says an override wins field by field and an empty one takes the tier.
- **Defaults for new projects.** The console's Settings page has a new panel, Defaults for new projects. It is the same panel with its presets, plus "Stop idle workers after", and it has its own Save. It stores two runtime settings, `new_project_economy` (an economy object, patched as a merge patch) and `new_project_stop_idle_workers_after_minutes` (0 to 10080, default 30). `POST /v1/projects` starts a project's economy from `new_project_economy`, with the request's own `economy` patch on top. It takes the idle stop from the new setting when the request names none. Existing projects never change.

## Decisions

- **Codex light model.** The proposal asks for "a mid-priced listed model", ranked from the installed CLI's model list. The console does not rank that list yet, so the preset uses the proposal's fallback: the CLI's default model with the effort set, and the panel says so under the table.
- **The idle stop.** The setting keeps its column and its place under Limits and machines (E5), so a preset fills that field and the Presets help says so. No setting is hidden.
- **Remembering the preset.** The proposal's "Economy, edited" needs the preset the owner started from after a reload. A stored `preset` key is the smallest visible record of it.
- **Presets in the answers, not a request.** The first version fetched `/v1/economy/presets` beside the project. Under the stress gate the settings page then sometimes never rendered: 2 runs in 20, against 0 in 40 on the base commit. Sending the presets in the answers the page already reads removed the extra request.

## Merge

The launch branch was reset to `origin/feat/economy-e3a` and then merged with `origin/feat/economy-e5`, `origin/feat/economy-e3b` and `origin/feat/economy-e4`, and later with `origin/feat/economy-e1` and `origin/feat/economy-e3a` again. The conflicts were additive: the economy keys and struct, the brief data, the Economy panel's spec paragraphs and fields, the node tests, data-model.md's migration paragraphs and the budget guard's sentence. The golden `economy_short_contexts` was updated for E1's reviewer sentence, which the merge brought in.

## Tests

- Go: `TestTheEmbeddedPresetsParse`, `TestTheDefaultsPresetIsTheSettingsDefaults`, `TestTheEconomyPresetFollowsTheProposal` and `TestAPresetOutOfStepWithTheRegistryFails` (economy); `TestTheEconomyPresetKey` and `TestNewProjectDefaultsSettings` (store); `TestTheEconomyPresetsRoute` and `TestANewProjectTakesTheConsoleDefaults` (coordinators). `go test -race` of `cmd/atc-tower`, `internal/console/...`, `internal/store/...` and `internal/integration` on SQLite, and of `internal/store`, `internal/console` and `internal/console/coordinators` on Postgres 16.
- node: preset fill from the real presets file, and the "Economy" / "Economy, edited" / "Defaults" / "Custom" states.
- Browser: `TestModelsAndTiersPresets` on desktop and phone, light and dark, on SQLite and Postgres. It applies Economy, edits one cell, saves and reloads, then applies Defaults and saves; it also covers the console's Defaults for new projects. The existing economy, tiers, escalation, reviews, budget guard and project settings browser tests also pass.
- `make stress` (`-race`, two CPUs beside two busy loops) on `TestModelsAndTiersPresets`, `TestProjectEconomySettings`, `TestANewProjectTakesTheConsoleDefaults` and `TestTheEconomyPresetsRoute`. With the presets in the answers: 20 of 20 for each test before the E1 merge. After it, 19 of 20 for `TestModelsAndTiersPresets` and 20 of 20 for the others, then 30 of 30 for `TestModelsAndTiersPresets` alone. The one failure was the same as the two that moved the presets into the answers: after the reload, the settings view stayed empty for 30 seconds and the live feed never connected. It is still open.

## Not done

- The Usage "Per task" tab's break-even: a later slice, once E0's ledger has a week of data.
- `lean_profile`: not merged yet, so it is in neither the panel nor the presets.
- `TestTheWorkViewInABrowser` fails on this base as it does on E4 and its base. It counts 11 settings panels, though E2 added the twelfth, and its board overflows. This change does not touch either.

## Review fix

A review of the branch asked for two changes and two nits:

- The spec's "Tier: coordinator" example said "Codex the CLI's default, low"; the page and the browser test say "the CLI’s default model". The spec now gives the page's wording and says the Economy preset's coordinator entry for Codex is the CLI's default model at low effort.
- While Defaults for new projects held unsaved changes, `load()` returned early, so the whole Settings page stopped refreshing (a saved machine cap, a Reset or a live event left the effective cap, the marks and the machine list stale). Now only that panel is held across a refresh (`newProjectsHold`), the rest is redrawn, the panel has a Discard button, and leaving the page asks for confirmation as the project Settings page does. Tests: `web/app/settings.test.js` (the hold) and the browser test `TestModelsAndTiersPresets` (a refresh with unsaved defaults, then Discard, on desk and phone).
- `new_project_economy` is now merged with the stored object inside the transaction that writes it (`store.EconomyMergePatch`); the console still tries the merge first for a clear refusal. Test: `TestNewProjectEconomyMergePatchesDoNotLoseKeys` (racing patches lose no key).
- `TestAnInvalidEconomyCreatesNoProject`: `POST /v1/projects` with an invalid `economy` answers 400 and creates no project.
