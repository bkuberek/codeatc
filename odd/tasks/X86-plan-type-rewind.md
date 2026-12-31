# X86 Late usage events rewind a subscription's plan

Branch `fix/x86-plan-type-rewind`. Specs: data-model.md ("Subscriptions"), metrics.md ("Subscription detection and assignment").

## Scope

`ResolveSubscription` ran for every `usage.minute`, `usage.session` and `usage.window` event and wrote `subscriptions.plan_type` whenever the event carried a plan. The plan belongs to the account, so the last uploaded event won instead of the newest observation. A worker machine that was offline while the account changed plan (`pro` to `max`) uploaded a backlog with the old plan and set it back, until some later event carried the new one. Only the display was wrong: nothing decides on the plan.

The fix stores when the plan was observed and replaces it only with a report that is not older.

## Decisions

- **`subscriptions.plan_observed_at`** (epoch ms, nullable; migration 0060 on both engines) holds the `occurred_at` of the event whose plan the row has. The plan update is a single conditional statement: `WHERE plan_observed_at IS NULL OR plan_observed_at <= $observed`. A NULL means the plan predates the column, so any report may replace it. A tie goes to the later upload, so two reports with the same time cannot lock a stale plan in.
- **New store methods** `DetectSubscriptionAt` and `ResolveSubscriptionAt` take the observation time. The console passes the event's `occurred_at`. The old names stay and observe at the store's clock, for callers that have no event.
- An event without a plan never changes the plan, as before.
- The migration number is 0060: 0053 to 0059 belong to tasks in flight (G28, E0, W1, E2, W2, E1, E4). The number may need renumbering when those merge.

## Tests

- `TestLateUsageEventDoesNotRewindThePlan` (`internal/store/subscription_plan_test.go`) failed on `origin/main` (SQLite): the backlog event set `max` back to `pro`. It also covers a late detection, a newer downgrade and a plan-less report.
- Both engines and the packages that call the changed functions: see the task report.

## Not done

Nothing else in the Q3 findings. A merge of two subscriptions still keeps the target's plan; the spec does not say otherwise.
