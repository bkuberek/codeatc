# X58 Read waiting message bodies during a turn

Branch `fix/x58-mid-turn-bodies`. Spec: messaging.md, "Waiting messages".

## Scope

Include message bodies in the recipient's waiting-message response and CLI inbox, including messages handed off to Codex but not admitted. Tell a busy worker to read them with `atc inbox`.

## Decisions

Reading leaves delivery state unchanged: the provider still delivers at the turn boundary. Keep bodies in delivery memory only, within existing size limits, with no journal or schema change. After a daemon restart, previously handed-off messages retain only their journal metadata. Existing lane and generation checks restrict access to the recipient.

## Tests

The CLI regression failed before the fix because the body was absent. Race tests passed for cmd/atc, internal/localapi, internal/daemon and internal/daemon/delivery. The stress gate passed 20 runs per changed test under CPU load with race detection (60 runs total). Web unit tests passed. No UI or store changes require browser or Postgres coverage.

Lint and hygiene passed.
