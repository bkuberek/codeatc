## What and why

<!-- What this change does, and the problem it solves. Link the issue, if there is one. -->

## Specs

<!-- The specs in docs/specs/ this change implements or updates. A change in behavior updates its spec in the same pull request. -->

## Checks

- [ ] `make test` (and on Postgres, when the store changed)
- [ ] `make lint`
- [ ] `make hygiene`, with new files added to Git first
- [ ] `node --test web/app/*.test.js`, when the web UI changed
- [ ] A task record in `odd/tasks/`, when the change is more than a small fix ([odd/README.md](../odd/README.md))
