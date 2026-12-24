---
status: ready
priority: 1
labels: [trackers]
---
# E1 GitHub tracker

Specs: work.md ("Trackers", "Reading"), proposal 0003 ("GitHub"), coordinators.md ("The brief").

## Scope

The `github` tracker kind: `atcd` reads a repository's issues, or a project's items, read-only, through `gh api graphql` when `gh` is logged in, else with a read-only token file bound to one host. The brief's tracker fragment, the issue and branch patterns, and the state mapping of proposal 0003.

## Steps

- [ ] Spec: the reader, the credential file, the brief fragment
- [ ] Reader with recorded GraphQL fixtures; 500 items, 14 days of closed
- [ ] Settings: kind, repository or project, the Status option mapping
- [ ] Brief fragment and `tracker.find` for GitHub
- [ ] A supervised coordinator cycle on a test repository
