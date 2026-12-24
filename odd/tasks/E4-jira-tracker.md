---
status: queued
priority: 3
labels: [trackers]
depends_on: [E1]
---
# E4 Jira tracker

Specs: proposal 0003 ("Jira"), work.md.

## Scope

The `jira` tracker kind over Jira Cloud's `/rest/api/3/search/jql` (cursor paging, guarded against repeated tokens) with an API token of read scopes, and Data Center's `/rest/api/2/search` with a personal access token.

## Steps

- [ ] Recheck the API facts in proposal 0003 against Atlassian's docs
- [ ] Spec: status categories mapping, issue links as blockers, the token file
- [ ] Reader with recorded fixtures, Cloud and Data Center
- [ ] Brief fragment and issue/branch patterns
- [ ] A supervised coordinator cycle on a test project
