---
status: queued
priority: 2
labels: [release]
---
# H1 Retire the pre-rename names before v1.0.0

Specs: deployment.md ("Renamed from Lab Console").

## Scope

Before v1.0.0, confirm no session, variable or tool caller still uses the old names, then remove the compatibility layer and archive the old repository.

## Steps

- [ ] Check every machine: no `lab-*` session, `LAB_*` variable or `lab_*` tool call remains
- [ ] Remove the compatibility layer, with upgrade notes
- [ ] Archive the old repository read-only
