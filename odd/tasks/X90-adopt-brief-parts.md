# X90 an adoption brief goes in at most 8 parts

Branch `fix/x90-adopt-brief-parts`. Specs: coordinators.md ("Coordinator sessions", Adopt), console-api.md (`PUT /v1/projects/{project}/coordinator`), roles.md (Adopt).

## Scope

The specs say an adoption brief goes as numbered parts of at most 8 KiB, at most 8 parts. The code bounded the bytes (`8 * briefPartBytes`), but `splitBrief` cuts at the last section heading or line end, so every part but the last is shorter than the limit and a brief near the byte bound needed a ninth part. Both adoption routes (coordinator and standing role) now call one helper, `checkAdoptBrief`, which refuses with `400 invalid` a brief whose split has more than 8 parts, naming its bytes and its parts. The byte bound stays as a cheap first check.

## Decisions

- Refuse on the split result, not tighten the split: a section-aware split that always fits is worth keeping, and a brief of 9 sections of 5 KB is the owner's to shorten.
- The UI's Make coordinator dialog already shows any `400` message, so it needed no change.

## Tests

- `TestCheckAdoptBriefCountsParts` (`internal/console/coordinators`): a brief of 8 parts is taken, one of 9 (well under the byte bound) is refused with its parts and bytes.
- `TestAdoptRoutesRefuseNineParts`: both routes answer `400` for 9 parts, and the coordinator route sends 8 messages for 8 parts. Both routes accepted 9 parts before the fix.
- `TestSplitBrief` and the existing adopt tests are unchanged.
