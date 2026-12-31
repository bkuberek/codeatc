# Proposal 0011: economy mode

- **Status:** accepted on 2026-12-28, with the decisions below; slice E0 built on 2026-12-30: [metrics.md, "Spend per task"](../specs/metrics.md#spend-per-task), the Usage page's Per task tab, `sessions.tier` (migration 0054), and price entries for the `gpt-6` family (the measured Codex runs' `gpt-6.1-sol` lists at $2 input, $0.10 cached and $10 output per million, below the `gpt-5.6-sol` stand-in used above); slice E4, the budget guard, built on 2026-12-31: [coordinators.md, "Budget guard"](../specs/coordinators.md#budget-guard), with a hold for pace alone ending when even use catches up rather than at the reset
- **Date:** 2026-12-28
- **Builds on:** coordinators and their brief ([coordinators.md](../specs/coordinators.md)), roles and `coordinator_chooses` ([roles.md](../specs/roles.md)), message delivery ([messaging.md](../specs/messaging.md)), usage rollups and subscription windows ([metrics.md](../specs/metrics.md)), launch effort ([terminal.md](../specs/terminal.md#launch-effort)), the work item ([work.md](../specs/work.md#the-work-item)), the radar and Settings ([console-api.md](../specs/console-api.md))
- **Affects:** coordinators.md ("Tools", "Limits", "Launch queue", "The brief", "Rules in the coordinator brief"), roles.md ("Launch effort", "Role launches", "`atc_launch {role}`"), messaging.md ("Lifecycle", "Delivery by provider"), metrics.md ("Subscription windows", a new "Spend per task"), work.md ("The work item"), console-api.md ("Settings", "Project settings page", "The radar"), data-model.md (`projects`, `sessions`, `messages`)

**Recommendation in one paragraph.** Optimise the cost of a task done right, not the cost of a launch. Today the most expensive thing CodeATC runs is probably not a worker but the coordinator: it sits on a context of 200,000 to 530,000 tokens, every message starts a turn on all of it, and it runs the CLI's top model. So, in this order: measure spend per task first (E0); make the coordinator quiet, so only what needs a decision wakes it and the rest arrives as one digest (E2); keep its context short by compacting it between tasks (E5); run it on a mid tier by default, set per project, with an escalation path to a deep, on-demand planner (E1); give every launch a **tier** (light, standard, deep: provider, model and effort per project) that the coordinator picks from the task's risk, with a rubric that sends design, ambiguous specs and cross-cutting work to the deep tier at once, and work bugs before features; turn a failed attempt into an escalation to a higher tier, which the coordinator or the owner chooses, with its findings, never a retry at the same tier, and size reviews to risk (E3); and offer an optional budget guard, off unless the owner turns it on, that paces launches against the subscription windows instead of refusing at one ceiling (E4). Every automatic behaviour is a project setting with a stated default. An **Economy** preset fills the settings in one step, every field editable, without naming a model version in code (E6). The ledger of E0 then tells the owner, with numbers, whether each tier's bet pays.

## Why

The owner runs a second CodeATC install, in local mode, on a work computer with Claude and Codex Team plans, a limited budget and limits that are easy to hit. What the owner asked for, in short: that install must not waste credits; the coordinator must run a cheaper model and launch roles and workers with the model and effort their task needs; and economy must be designed well, because credits spent on work that is redone are the worst waste of all.

That last point sets the goal. A light run that fails and is redone at the standard tier costs more than the standard run alone, and it costs the owner's time too. Economy mode is therefore not "use the cheapest model": it is the lowest expected total of a task, rework included, which this proposal makes explicit, measurable and tunable.

## What we can measure

| Source | What it gives | Where |
|---|---|---|
| `usage.session` | Per generation: input, output, cache read and cache creation tokens, `cost_usd` (an API-equivalent estimate), context used and window | [metrics.md, "Live usage"](../specs/metrics.md#live-usage-in-the-console) |
| `usage.minute` | Per session, model and minute: the same tokens, requests, errors, active time | [metrics.md, "Rollups"](../specs/metrics.md#rollups) |
| `usage.window` | Per subscription: `five_hour`, `weekly` or `m<N>` with `used_pct`, `resets_at`, freshness | [metrics.md, "Subscription windows"](../specs/metrics.md#subscription-windows) |
| The session row | `issue_ref`, role, `coordinator_lane_id`, `for_lane` (a reviewer's author), `launch_spec` (model, effort) | [data-model.md](../specs/data-model.md) |
| Messages | Every message with kind, sender, thread and `admitted_at`: each admission to a coordinator is one wake | [messaging.md, "Lifecycle"](../specs/messaging.md#lifecycle) |

What we cannot measure: how a plan weighs tokens against its windows (cache reads probably count less than output, but neither provider publishes it), what claude.ai, ChatGPT and other machines spend from the same windows (a reading is a lower bound), and the cost of a model missing from the price table (`gpt-6.1-sol`, the Codex model of every Codex run measured below, has no entry, so the console shows no estimate for it). So this proposal uses two units side by side: the **API-equivalent estimate** in dollars, which is comparable across sessions and models, and **window points**, the subscription's own `used_pct`, which is the budget that actually runs out.

## Where credits go today

### Measured

On 2026-12-28 the agents' transcripts on one worker machine (the Claude Code workers of this repository's recent tasks, and the Codex sessions of the same work) were read for token counts only, no content; the method and the tables are kept with the review material outside this repository. Costs are the price table's list prices (Opus 5.5 for Claude; the `gpt-5.6-sol` entry as a stand-in for `gpt-6.1-sol`).

| | Claude Code workers (10 runs, Opus 5.5, CLI default) | Codex sessions (17 runs, `gpt-6.1-sol`, medium) |
|---|---|---|
| Context of the first request, before any work | 50,700 to 70,700 tokens (mean 59,300) | 15,800 to 20,000 (mean 17,100) |
| Requests per run | 10 to 187 (median 32) | 23 to 158 (median 50) |
| Peak context | 109,000 to 530,000 | 59,000 to 235,000 |
| API-equivalent cost per run | $0.87 to $19.28 (median $2.07) | $1.08 to $14.25 (median $4.23, stand-in price) |
| Share of cost in output tokens | 11% to 36% | |

The live sessions at the same time: three coordinators at 20%, 50% and 53% of a 1M-token window, so **200,000 to 530,000 tokens re-read on every request of every coordinator turn**; 14 workers at 10% to 25%, 8 of them idle.

Launch prompts on the same machine were 8 to 17 KB (about 2,000 to 4,500 tokens), roughly half of each a block of rules repeated in every launch. The coordinator brief's templates are 15 to 17 KB rendered.

### The model of a session's cost

Each request re-reads the whole context, so a session costs about **requests × average context × read price**, plus what it writes and outputs. Cost grows with the square of a session's length: the 187-request run averaged 365,000 tokens of context per request and cost 22 times the 10-request run. Three levers follow: fewer requests on long contexts, shorter contexts, and a lower price for the session's kind of work.

### A coordinator wake, estimated

Not measured yet (the coordinators run on another machine; E0 measures them). A wake is a turn of about 3 to 8 requests: read the message, `atc_sessions`, perhaps `atc_screen` or `gh`, then `atc_send` or `atc_launch`.

| Coordinator | Per request, warm cache | A 5-request wake, warm | The same wake, cold cache |
|---|---|---|---|
| Opus 5.5 at 500k context (today) | $0.10 | about $0.55 | about $2.90 (the context written again at $5 to $8 per million) |
| Sonnet-class at 500k | $0.05 | about $0.28 | about $1.45 |
| Sonnet-class at 150k, compacted | $0.015 | about $0.08 | about $0.44 |

Claude Code used a one-hour cache for the sessions measured here (its own notice says so), so a coordinator idle for more than an hour pays the cold price on its next message. A task wakes its coordinator about 5 to 8 times (the launch, the worker's questions, its report, the review's verdict, perhaps an idle warning, a queue notice, a fix round): **about $3 to $4.50 per task warm, more cold, against a median worker run of about $2.** If E0 confirms it, the coordinator is the largest single cost of a task.

### Ranked

| # | Where | Why it costs | Size |
|---|---|---|---|
| 1 | **Coordinator turns** | Every message is a turn on 200k to 530k tokens, on the top model | Estimated $3 to $4.50 per task warm; the largest share if E0 confirms |
| 2 | **Model and effort defaults** | A worker launched without `model` runs the CLI's default (Opus 5.5 in every Claude run measured, `gpt-6.1-sol` in every Codex one), whatever the task; roles bind one model for all their work | Sonnet 5.5 is half Opus 5.5's price on every token type, Haiku 5.5 a fortieth; `gpt-5.6-terra` is 40% of `gpt-5.6-sol`, `luna` 4% |
| 3 | **Rework** | A rerun, a fix round or a second review repeats the run, its review and the coordinator's wakes; nothing counts them today | Unmeasured; one standard rerun is $2 to $4 plus its wakes |
| 4 | **Long sessions** | Quadratic growth; a worker reused for its next task carries the last one's context | The longest run: 22× the shortest, average context 365k |
| 5 | **Reviews** | Every review is a full session at the reviewer role's model, sized to nothing | A run each: $1 to $6 |
| 6 | **The session's baseline** | Claude Code starts at about 59,000 tokens (system prompt, tools, the machine's skills, plugins, MCP servers and instruction files), Codex at about 17,000, re-read every request | About 1.9M tokens on a median Claude run: $0.38, 18% of it |
| 7 | **Launch prompts and briefs** | 2,000 to 4,500 tokens per launch, re-read per request | About 100,000 tokens a run, $0.02: small |

Idle sessions cost nothing while idle (no requests), but a stray message wakes them at the price of their whole context.

## Principles

1. **Price the task, not the launch.** The cost of a task is every attempt, review and coordinator turn it took. Defaults are judged by that.
2. **The tier follows the risk.** Size matters, but uncertainty matters more: a small change to a migration is not light work.
3. **Escalate, never repeat.** A failed attempt goes to a higher tier, which the coordinator or the owner chooses, with what it found.
4. **A wake costs the context.** Only what needs a decision starts a coordinator's turn.
5. **Short contexts.** A fresh session for new work; a compacted coordinator between tasks.
6. **Measure, then tune.** Every launch records its tier; every task has a ledger; the owner moves defaults with the numbers.
7. **No model versions in code.** Tiers map to the CLIs' own aliases or to models the installed CLI lists, through data the console already updates with releases.
8. **The owner decides how CodeATC works.** Every automatic behaviour (tier choice, escalation, the budget guard, compaction and reuse thresholds, the digest and its classes, the idle stop, review sizing, task order) is a project setting with a stated default, listed under [Settings and UI](#settings-and-ui). A preset fills settings; it never hides one.

## Matching model and effort to the task

### Tiers

A project has a small set of **tiers**, each one entry per provider:

| Tier | For | Economy preset, Claude | Economy preset, Codex |
|---|---|---|---|
| `light` | Specified, local, checkable work: a rename, a config value, a doc fix, a failing test with a known cause, a change the task states file by file with checks that decide it | `sonnet`, `medium` | a mid-priced listed model, `low` |
| `standard` | The default: a specified feature or fix in one or two packages; a light attempt's escalation; ordinary review | `sonnet`, `high` | the CLI's default model, `medium` |
| `deep` | Design and proposals, ambiguous or missing specs, cross-cutting changes (three or more packages, a protocol or schema change), concurrency, security, migrations, the root cause of a flaky test, a standard attempt's escalation, review of any of these | `opus`, `high` | the CLI's default model, `high` |
| `coordinator` | The coordinator itself (below) | `sonnet`, `medium` | the CLI's default model, `low` |

A tier entry is `{provider, model, effort}`; an empty model is the CLI's default, an empty effort the CLI's. The owner edits every cell. By default `light`, `standard` and `deep` are empty (the CLI's default model and effort, as today) and `coordinator` is the mid tier of the table. `sonnet` and `opus` are Claude Code's aliases for the latest model of each family (`claude --help`: "Use an alias for the latest model (e.g. 'fable', 'opus', or 'sonnet')"), so the preset names no version and follows the CLI's upgrades. Codex has no aliases: `atcd` reports the installed CLI's model list (its model cache, which terminal.md's Codex effort values were taken from) in its manifest, and the preset ranks it with the price table; a model without a price is never chosen by rank, so where the list cannot be ranked the preset leaves the model on the CLI's default and sets effort only, and says so beside the cell.

Haiku is not in the preset. At a fortieth of Opus's price it is the strongest bet on paper, but its 200,000-token window loses 59,000 to Claude Code's baseline before the task starts, and the break-even below needs a high first-pass rate it has not shown on this repository. The owner can put it in `light` and E0's ledger will say whether it pays.

### Who chooses the tier

The coordinator, at each launch: `atc_launch {tier: "light" | "standard" | "deep"}` (and `atc launch --tier`), from the task. The brief gives it a rubric, from the signals it already reads:

- **The task's text.** Does it name the spec sections, the files and the acceptance checks? If the coordinator cannot write the checks, the task is not light. If the spec is missing or contradicts the code, it is deep, or it goes to the planner first.
- **Tracker labels and type.** Labels the project marks as risk (`risk_labels`, by default `security`, `migration`, `design`, `ui`, `breaking`, `flaky`) set a floor: never light, and deep for `security`, `migration` and `design`. The owner edits the list.
- **Estimates.** The work item gains an optional `estimate` (the tracker's own number: Linear's estimate, a Jira story point, a GitHub Projects number field, a task file's `estimate:`), shown to the coordinator; work.md defines the readers. The rubric uses it only to keep large work off light.
- **Priority.** Priority 0 is never light: urgent rework is the most expensive kind.
- **What a run touches.** Three or more packages, the store, the protocol, or the brief templates: deep.

The console does not enforce the rubric: it cannot read the code the task will touch, and a refusal on labels alone would be wrong often enough to be resented. It records each launch's tier and the coordinator's one-line `tier_reason`, and the ledger (below) shows which bets failed. A launch without a tier takes the project's `default_tier` (default `standard`), so nothing that forgets it runs on the top model by accident. With `tier_choice` `fixed`, the brief carries no rubric and every launch without `escalates` runs at `default_tier`; the default, `coordinator`, is the rubric above.

### The order of work

When the coordinator picks the next ready item, the brief's rubric orders them:

1. **Bugs before features.** An item is a bug when its tracker `type` is a bug or it carries one of the project's `bug_labels` (default `bug`, `regression`).
2. **Then priority**, highest first; an item without one comes after those with one.
3. **Then the oldest** by `created_at`.

A bug left open is rework waiting to happen to every feature built on top of it. `bugs_first` (default on) controls the first rule; with it off, the order is priority, then age.

### Resolution, roles and overrides

For a worker: an explicit `model` or `effort` on the launch wins, field by field; then the tier's entry for the launch's provider; then the CLI's default. Naming both a tier and a model is allowed and recorded as an override, so the owner sees it.

For a role, roles.md already binds provider, model and effort unless `coordinator_chooses`:

- **A bound role keeps its own** provider, model and effort. A launch that names a tier whose entry differs from the binding is refused `400 invalid`, naming the role's binding; a tier that matches it is accepted, so a coordinator that always passes a tier is not refused for it. The owner can bind a role to a tier instead of a model ("reviewer: tier `standard`"), so the preset's changes reach it.
- **A `coordinator_chooses` role** resolves explicit `model`/`effort` first, then the launch's tier, then the role's own fallback, as for a worker. The brief's sentence "a cheaper model for a small task" becomes "the tier the task's risk calls for".
- Relaunch and restart keep the last generation's tier, model and effort, as they keep model and effort today.

### The coordinator on a cheaper tier

By default the coordinator runs at the `coordinator` tier, a mid tier (Claude `sonnet`, `medium`; Codex the CLI's default model, `low`), in every project. The owner sets the tier per project, in the tiers table or by the Coordinator panel's override; a project's `coordinator_model` or `coordinator_effort`, when set, is that override and wins field by field, and an empty one takes the tier. A running coordinator keeps its model until its next start or restart.

Most of a coordinator's turns route: read a report, check a state, send the next instruction. That is mid-tier work, and it is where its spend is. The judgment it does need, a plan for a task larger than one worker's, a conflict between a review and the spec, the diagnosis of an attempt that failed twice, it gets by **escalation**, not by running on the top model all day:

- The project's `planner` role (or an `advisor`) is on demand at the `deep` tier. The brief tells the coordinator to ask it, with a question and the files, whenever a decision needs more than routing, and to stop it when it has answered. A fresh deep session reads only the question's context: one deep run instead of a deep model on a 500k context for every wake.
- The coordinator can also ask the owner (`atc_ask`), as today, for what is the owner's.
- What the coordinator still writes itself, the task card of each launch, is the riskiest output of a cheaper coordinator: a vague card makes a worker guess. So the brief gives the card a fixed shape (below), the planner writes the card of every deep task, and E0 compares rework before and after the switch.

## Avoiding rework

### When the cheap bet is wrong

The break-even of a light attempt, with S the cost of a standard run, L of a light run, C the coordinator's turns and review per attempt, and a failed light attempt escalated to a standard run that its findings shorten to 0.8 S:

`light pays when p_fail < (S − L) / (0.8 S + C)`

| Light tier | Coordinator per attempt | Break-even failure rate |
|---|---|---|
| Half the price (Sonnet against Opus) | 0.2 S (quiet, compacted) | 50% |
| Half the price | 1.0 S (today's coordinator) | 28% |
| A fortieth (Haiku against Opus) | 0.2 S | 97% on price alone, before its smaller window |

Two things follow. A cheap coordinator makes cheap bets pay, so E2 and E5 come before tiers. And light is wrong whenever failure is likely, whatever the size: design, ambiguous specs, cross-cutting changes, flaky tests, anything a worker must decide rather than do. The rubric sends those to deep at once; a deep run that is right the first time is the cheapest way to do them.

### Task cards a worker does not have to guess from

The brief gives the coordinator's opening prompt to a worker a fixed shape, at most about 3 KB:

1. **Task:** one paragraph, and the item.
2. **Specs:** the sections that decide it, by link.
3. **Decisions already made:** with who made them.
4. **Acceptance:** the commands that must pass, and what they show.
5. **Out of scope.**
6. **Checkpoints:** the decisions to ask about before making (below).
7. **Report:** to whom, with what.

The standing rules every launch repeats today move once into the project's `worker_prompt` (which the console already puts before every worker's prompt), so the card is only the task. A light launch whose card has no Acceptance section is not light: the brief says so, and the coordinator raises the tier.

### Checkpoints

A worker asks with `atc_ask` before a product decision, an interface change the card does not settle, or a choice between designs, instead of guessing and being redone. A checkpoint costs one coordinator wake (about $0.08 on a quiet, compacted mid-tier coordinator); a redo costs a run and its review. The role and worker briefs already say "ask before guessing on a product decision"; the card's Checkpoints line makes it specific to the task.

### Escalation, not retries

- **An attempt fails** when its worker reports it cannot finish (`atc_progress --state blocked` with the reason), when its acceptance checks fail after it says done, or after `escalate_after_review_rounds` review rounds (default 2) that ask for changes on the same point.
- **A failed attempt goes to a higher tier.** Who chooses which is the project's `escalation` setting: `coordinator` (the default) lets the coordinator pick any tier above the failed one, standard or deep at once when the findings show the task was misjudged; `owner` has the coordinator ask the owner with `atc_ask`, offering each higher tier, and launch the one chosen; `off` leaves the rule out of the brief, and the coordinator handles a failure as it does today. The owner can also launch the escalation directly (`atc launch --escalates`). A failed deep attempt goes to the owner (`atc_ask`), since no tier is above it. The new launch is a fresh session on the same branch, so the code stays and the failed context does not, with the failed run's **findings** in its card: what it tried, what failed, the last review's points.
- **The console enforces the explicit path.** `atc_launch {escalates: <lane>, findings}` must name a tier above that lane's (`400 invalid`, "an escalation raises the tier; <lane> ran at standard"), and records the link. A second launch for the same item at the same tier, without `escalates`, is allowed (the console cannot tell a failure from a split task) but the ledger marks it a **same-tier retry**, which the owner sees.
- **Infrastructure is not failure.** A crash, a CLI error, a limit or an expired login is relaunched at the same tier (`atc_relaunch`, resuming), as today.

### Reviews sized to risk

- The reviewer's tier follows the task's: a light task's review is light, on the diff; a deep task's review is deep, from the other provider when the project has both. The review policy (`reviewer_role`, `coordinator_chooses`, `other_provider`) still decides who; the tier decides at what price, under the role rules above.
- **CI first.** The coordinator launches a review only once CI is green: a red build is cheaper to fix by its author.
- **A fix round reviews the fix.** After `[review changes]`, the next review covers the fix's range (`old_head..new_head`) unless the fix touched files the first review did not see.
- **Two rounds, then escalate** (above, `escalate_after_review_rounds`), instead of a third round at the same tier.

`review_sizing` (default off, Economy on) turns on the first three rules; with it off, reviews run as today, at the reviewer role's own model and effort.

### Measuring rework

E0 adds a **ledger per task**: for each item, every session whose `issue_ref` names it and every reviewer whose `for_lane` is one of them, with tier, model, effort, tokens, the estimate in dollars and window points, attempts, escalations, same-tier retries, review rounds, and the outcome (merged, closed, abandoned). The coordinator's spend is reported per project and as **coordinator spend per task done**, rather than split by guesswork among the items its turns touched.

From the ledger, per tier and per risk label: tasks, first-pass rate (done without escalation and in at most one review round), mean spend per task done, escalation rate, and the break-even above with the measured S, L and C. When a tier's first-pass rate on a label falls below its break-even, the Usage page says so ("light loses on `ui`: 3 of 7 escalated"), and the owner moves the floor or the default. The console suggests; it does not retune itself.

## The quiet coordinator

Today every message admitted to a coordinator starts a turn: instructions, answers, a worker's requests, and every notice of the console. With a digest hold set, the console sorts them by class, which the console decides, not the sender:

| Class | Messages | Delivered |
|---|---|---|
| **Wake** | The owner's messages and answers; a worker's request (`[request …]`) and its answers; a worker's report (kind `answer`); a reviewer's verdict; an unrequested worker end; an idle-worker warning (it has a five-minute grace); a permanent launch failure; a queued launch that expired; a queued command dropped; any message with a deadline within the hold | At once, as today |
| **Digest** | Peer notices (kind `notice` from a session); a queued launch started; an approval granted; a cancellation; the console's confirmations; any other notice of the console | Held, then delivered together as one digest |

- **The digest rides along.** When a waking message is delivered and digest items are held, they go in the same delivery, after it, so they cost no turn of their own. On Codex, where each queued message is a turn, this is the only way two messages share one.
- **Otherwise it flushes** after `digest_hold` (default 0, which turns the digest off; Economy 30 minutes), or at `digest_max_items` (default 10), as one message from the console listing each held message's sender, kind and body (at most 12 KiB, the rest by ID). Each held message records the digest that carried it, and its admission is the digest's.
- **The classes are the owner's.** `digest_classes` lists the Digest rows the console holds, all of them by default; the owner moves any of them to Wake. The owner's messages and anything with a deadline within the hold always wake.
- **No polling.** The brief tells the coordinator not to loop on `atc_sessions`, `sleep` or a self-scheduled wakeup: the console wakes it. A coordinator that polls every 20 minutes on a 500k context spends about $1.60 to $8.70 an hour doing nothing.

**The risk of missing something urgent.** An urgent message classed as digest waits at most the hold, and less whenever anything else wakes the coordinator. The classes put everything with a deadline, a blocked worker or the owner in Wake; the owner's messages are never held; the coordinator's card shows "3 held" with **Deliver now**; and `digest_hold` 0 restores today's behaviour for a project that cannot wait. A peer that marks an FYI as an instruction wakes the coordinator, as it would today; the ledger counts wakes by sender, so a noisy sender shows.

## The budget guard

The guard is optional and off unless the owner turns it on for a project (`budget_guard`, default off, and off in both presets, which fill its values for when it is on). With it off, launches are checked against `subscription_ceiling_pct` as today; with it on, its thresholds take the ceiling's place.

Today a coordinator's launch is refused when the provider's five-hour or weekly window on the target machine is above the project's `subscription_ceiling_pct` (80%), and a reading that is unknown or past its reset refuses nothing. Three gaps: the check ignores what the launch itself will spend (a deep run can take several points of a window, so a launch at 79% can end the window), it cannot tell an early-week 60% (trouble) from a late-week 60% (fine), and it only refuses or queues.

- **Pace.** For each window with a fresh reading: `elapsed = 1 − (resets_at − now) / window`. The window is **ahead of pace** when `used_pct > elapsed × 100 + pace_margin_pct` (default 10). `pace` (default on while the guard is) can be turned off, leaving the thresholds alone. On the owner's machines the Claude readings show only the weekly window today; the guard works with whichever windows exist.
- **Two thresholds** per project (`soft_pct` default 70%, `hard_pct` default 90%). Soft, or ahead of pace: deep launches and launches of items above priority 1 queue; light and standard proceed. Hard: every coordinator launch queues. The owner's own launches are warned, never held, as today.
- **The launch's own cost.** Once E0 has the data, each subscription gets its **window points per API-equivalent dollar** (the change in `used_pct` against the attributed spend over the same minutes), and each tier its median spend per run; a launch proceeds only when `used + expected ≤ hard`. Until then the thresholds alone apply.
- **Queue, not refuse.** A held launch queues with a TTL up to the window's reset when that is within the queue's 24-hour limit, with the reason `subscription_pace` and `resets_at`; beyond that it is refused with the same facts, so the coordinator can tell the owner rather than retry.
- **Which provider.** With `provider_by_headroom` (default on while the guard is), when a tier has entries for both providers and the project allows both, the console picks the provider whose window is furthest behind pace, as role machine choice already ranks by headroom; the coordinator can pin a provider, and the review policy's "other provider" still binds reviews.
- **An optional spend cap.** `daily_spend_cap_usd` per project, on the API-equivalent estimate, empty (off) by default: past it, coordinator launches queue until midnight in the console's time zone. It is an estimate, so it is a guard rail, not a budget.
- **Unknown stays unknown.** A missing or expired reading refuses nothing, as today, and the owner sees "no reading" beside the window, because pacing cannot apply to it.

**What the owner sees** with the guard on: each window's bar on Usage and in a machine's Subscriptions panel gains a pace mark (where use would be on an even week); Needs attention on the radar lists a window ahead of pace or past soft; queued launches show their reason and when they will run; and one operational notification when a window crosses soft and when it crosses hard.

## Short contexts

- **A fresh session for new work.** The brief's rule "give it its next task at once or stop it" becomes: the next task goes to a finished worker only when it is in the same area and the worker's context is under `reuse_below_tokens` (default 0, which keeps today's rule; Economy 100,000); otherwise stop it and launch fresh. A token count, not a percentage, because windows differ (200,000 and 1,000,000).
- **The coordinator compacts between tasks.** With `coordinator_compact_above_tokens` set (default 0, off; Economy 150,000), when the coordinator is idle, has no waiting message and has just closed or handed off a task, the console queues `/compact` at its prompt, through the own-lane queued command `atc_command` already has, with instructions to keep the lanes in flight, the items and their states, pending decisions and the owner's answers. The brief tells it to write those to the tracker or memory first. Unverified: Codex's `/compact` with instructions; until checked, a Codex coordinator gets a plain `/compact`.
- **Stopping finished sessions.** `stop_idle_workers_after_minutes` stays at its default of 30; Economy sets it to 10. On-demand roles over standing ones: a standing planner at the deep tier wakes at its whole context for every question; an on-demand one starts fresh.
- **The baseline.** About 59,000 tokens of every Claude Code session come from the machine's own setup (plugins, skills, MCP servers, instruction files). A spike (S-E1) measures a lean launch profile, the agents' environment with only the `atc` MCP server and the project's instructions, as a typed launch option per tier. If it brings the baseline near Codex's 17,000, a median run saves about 1.3M tokens. It changes what an agent can do, so it is the owner's choice per tier (`lean_profile`), off by default and in both presets.
- **Briefs.** The task card's 3 KB and the rules moved into `worker_prompt` (above) remove the duplicated half of today's launch prompts. Small, but it also removes rules that drift apart.

## Settings and UI

Every automatic behaviour of this proposal is a project setting. The defaults keep today's behaviour except where the owner's decisions set another: the coordinator's mid tier, escalation chosen by the coordinator, and bugs first.

| Setting | What it controls | Default | Economy |
|---|---|---|---|
| `tiers` | Provider, model and effort of `light`, `standard`, `deep` and `coordinator` | `light`, `standard`, `deep` empty (the CLI's defaults); `coordinator` the mid tier | The [tiers table](#tiers) |
| `tier_choice` | `coordinator` picks each launch's tier by the rubric; `fixed` launches every one without `escalates` at `default_tier` | `coordinator` | `coordinator` |
| `default_tier` | The tier of a launch that names none | `standard` | `standard` |
| `risk_labels` | Labels that set a tier floor, and their floors | `security`, `migration`, `design` (deep); `ui`, `breaking`, `flaky` (not light) | The same |
| `bugs_first` | Bugs before features in the order of work | On | On |
| `bug_labels` | Labels that make an item a bug | `bug`, `regression` | The same |
| `escalation` | Who chooses the higher tier of a failed attempt: `coordinator`, `owner` or `off` | `coordinator` | `coordinator` |
| `escalate_after_review_rounds` | Review rounds on the same point before an attempt has failed | 2 | 2 |
| `review_sizing` | The review's tier follows the task's, CI first, fix-range reviews | Off | On |
| `digest_hold` | How long digest messages wait; 0 is no digest | 0 | 30 minutes |
| `digest_max_items` | Held messages that flush the digest | 10 | 10 |
| `digest_classes` | The Digest rows the console holds; the rest wake | Every Digest row | Every Digest row |
| `coordinator_compact_above_tokens` | Compact an idle coordinator between tasks above this context; 0 is off | 0 | 150,000 |
| `reuse_below_tokens` | Give a finished worker its next task only below this context; 0 keeps today's rule | 0 | 100,000 |
| `stop_idle_workers_after_minutes` | Stop an idle worker after its warning; 0 is off | 30 | 10 |
| `lean_profile` | The lean launch profile, per tier, if S-E1 earns it | Off | Off |
| `budget_guard` | The [budget guard](#the-budget-guard) | Off | Off |
| `pace` | Ahead of pace counts as soft | On | On |
| `pace_margin_pct` | Points above even use that count as ahead of pace | 10 | 10 |
| `soft_pct`, `hard_pct` | The guard's thresholds | 70, 90 | 70, 90 |
| `provider_by_headroom` | Pick the provider furthest behind pace | On | On |
| `daily_spend_cap_usd` | Queue coordinator launches past this estimate for the day | Empty (off) | Empty (off) |

The last five apply only while `budget_guard` is on.

- **Project Settings, a new "Models and tiers" panel** after Coordinator: the tiers as a table (rows `light`, `standard`, `deep`, `coordinator`; columns Claude and Codex, each a model field with the CLI's aliases and listed models offered, and an effort select of terminal.md's values), and every other setting above, each with its default shown beside it, the budget guard in its own group behind its switch. The Coordinator panel's provider, model and effort become "Tier: coordinator", with an override.
- **Presets.** Two buttons, **Defaults** and **Economy**, each a one-time fill of every field from its column above, which the owner then edits; the panel shows "Economy, edited" once it differs. Neither turns the budget guard on. The presets' values live in an embedded, dated data file beside the price table (`internal/console/economy/presets.json`), so a release updates them without code. Console Settings gain the same panel as **Defaults for new projects**, which matters for a local install with one project.
- **Storage:** `projects.tiers` (JSON: tier to provider to `{model, effort}`), `projects.economy` (JSON of the knobs), `project_roles.tier` (a role bound to a tier), `sessions.tier`, `sessions.tier_reason`, `sessions.escalated_from_lane_id`, and the message's `digest_id`; one additive migration per slice that needs one, each taking the next free number when the slice is built.
- **The radar:** no new mark on the blip (proposal 0010: one encoding per question). The card gains a line "light · sonnet · medium, ≈ $1.20" and, for an escalation, "escalated from <handle>"; the Work radar's item card gains "2 attempts (light → standard) · 1 review · ≈ $3.40"; the coordinator's card shows "3 held" with Deliver now; Needs attention lists a window ahead of pace.
- **`atc`:** `atc sessions` and `atc_sessions` show each session's tier and estimate; `atc hosts` shows each window's pace; `atc project` shows the tiers; `atc launch --tier` and `--escalates`.
- **Usage page, a "Per task" tab:** the ledger, and the per-tier summary with its break-even. Every dollar figure is labelled an API-equivalent estimate, as metrics.md's cost semantics require.

## Migration in slices

Each slice is one pull request with its spec change, its tests and a task record. Each adds its settings at the defaults of [Settings and UI](#settings-and-ui), so a project behaves as today until the owner changes them, except for the defaults the owner decided: from E1 the coordinator runs at its mid tier and works bugs first, and from E3 a failed attempt escalates, the coordinator choosing the tier. E0 changes no behaviour.

| Slice | Changes | Specs | Measure after |
|---|---|---|---|
| **E0. Measure** | `sessions.tier` (empty), the per-task ledger and coordinator spend per task from existing rows, wakes per coordinator by class and sender, window points per dollar, price entries for the Codex models in use | metrics.md (new "Spend per task"), console-api.md (Usage), data-model.md | The baseline: spend per task done, the coordinator's share, wakes per task, review rounds, same-tier retries |
| **E2. The quiet coordinator** | Message classes, the digest hold and ride-along, Deliver now, the brief's no-polling rule | messaging.md ("Lifecycle", "Delivery by provider", a new "Digest"), coordinators.md (rules), data-model.md | Wakes per task (target: half), coordinator spend per task, time from a waking message to its admission (unchanged) |
| **E5. Short contexts** | Coordinator compaction between tasks, the reuse threshold, the idle stop, spike S-E1 | coordinators.md ("Tools", "Rules", a new "Compaction"), terminal.md for a lean profile if S-E1 earns it | The coordinator's mean context per request (target: under 150k), its spend per wake |
| **E1. Tiers** | `projects.tiers`, `tier_choice`, `default_tier`, `atc_launch {tier, tier_reason}`, role resolution, the coordinator's mid tier by default and the planner escalation in the brief, the order of work (bugs first), the card's tier line, `atc` | coordinators.md, roles.md, terminal.md, work.md (`estimate`), console-api.md | The tier mix, first-pass rate per tier and label, spend per task done against E0 |
| **E3. Escalation and reviews** | `escalates` and `findings`, the `escalation` setting, same-tier retries in the ledger, the task card's shape, review sizing (review tier, CI first, fix-range reviews), two rounds then escalate | coordinators.md ("Work cycle", "The brief"), roles.md (reviewer) | Rework rate, review spend per task, escalations that succeed |
| **E4. The budget guard** | `budget_guard`, off by default: pace, soft and hard, the launch's expected cost, queue to reset, provider choice by headroom, the optional spend cap, notifications | coordinators.md ("Limits", "Launch queue"), metrics.md, notifications.md | Windows reaching 100% (target: none), time launches spend queued |
| **E6. Economy preset** | The panel, the Defaults and Economy presets and their data file, console defaults for new projects, the Usage "Per task" tab's break-even | console-api.md ("Settings", "Project settings page") | A week on the work install against E0's baseline |

E0 comes first because every later target is a comparison with it. E2 and E5 come before tiers because the coordinator is the largest estimated cost and because a cheap coordinator is what makes cheap bets pay. E6 can ship any time after E1 and grows as slices land.

## Decisions for the owner

1. **The coordinator on a mid tier.** Under Economy the coordinator runs at the `coordinator` tier (Sonnet-class, medium effort), escalates decisions to an on-demand deep planner, and compacts between tasks, instead of running on the top model. *Recommended:* yes. Its turns are mostly routing, and they are the largest estimated cost; the risk, weaker task cards, is covered by the card's fixed shape, the planner writing deep tasks' cards, and E0's before-and-after.
2. **Escalation enforced by the console.** `escalates` must raise the tier (`400 invalid` otherwise), and same-tier relaunches of the same item are counted as retries in the ledger, not refused. *Recommended:* yes. Enforcing the explicit path keeps the rule honest; refusing every same-tier launch would block a task split in two, which the console cannot tell from a retry.
3. **The budget guard is pace on the subscription windows** (soft 70%, hard 90%, ahead of pace counts as soft), queueing deferrable work until the reset, with the dollar cap optional and off. *Recommended:* yes. The windows are the budget that actually runs out; the dollar figure is an estimate whose relation to the windows each plan keeps to itself.

## Decision

Accepted by the owner on 2026-12-28, with these changes to the recommendations:

1. **The coordinator runs on a mid tier by default**, as recommended. The owner sets the coordinator's tier per project.
2. **Escalation to a higher tier**, chosen by the coordinator or the owner, not always one step up. The console still enforces that an escalation raises the tier.
3. **The budget guard is optional and off** unless the owner turns it on: pacing on the subscription windows, the soft and hard thresholds, queueing to the reset and the optional dollar cap are built as configurable settings. Slice E4 stays in the plan.

Two further decisions:

4. **Bugs before features** in the coordinator's order of work.
5. **The owner always controls how CodeATC works.** Every automatic behaviour (tier choice, escalation, pacing, compaction thresholds, the digest and its classes, the idle stop) is a setting with a stated default.

The slices ship as [Migration in slices](#migration-in-slices) orders them, each as its own pull request with its spec change.
