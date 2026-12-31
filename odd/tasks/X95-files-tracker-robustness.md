# X95 Files tracker robustness

Branch `fix/x95-files-tracker`. Specs: work.md ("The work relay", "The file reader").

## Scope

Two faults of the files tracker that a bug hunt proved with failing tests.

**One odd file name silenced the whole Work relay.** The files reader takes an item's ID from the task file's stem and its `path` from the file's path relative to the checkout. A file such as `odd/tasks/T2<ESC>.md`, or a name that is not UTF-8, gave an item the wire refuses. `atcd` could not encode the whole `work_snapshot`, logged a warning and sent nothing: no snapshot, no error. It tried again every 5 seconds forever, and the console reported `machine_unreachable` after 45 seconds, hiding every item of the project behind one stray file and pointing at the machine instead of the file.

The fix has two layers:

- The file reader refuses a match whose relative path fails `protocol.ValidBrowsePath` (a control character, or not UTF-8), like any other refused match: skipped, and named in a `file_refused` error only when nothing else was read. The error quotes such a name with escapes.
- The relay leaves out any item that does not validate, counts it in `dropped` and logs the first one when the changed frame is sent. A snapshot that still does not validate (a reader's bad state list) is a `parse_failed` error frame, and an item request whose item does not validate is a `parse_failed` error for its `req_id`. The relay never stays silent because of one bad item, whatever the tracker.

**The 8 MiB budget gave the wrong code and was bypassed by the cache.** The reader charged only files it actually read against the 8 MiB budget, and reported going past it as `parse_failed`. Since every file parsed before the failure was cached, the next read served those from the cache uncharged and succeeded: the limit held only on a cold cache, and the owner saw a transient parse error. `files.Reader.Glob` now sums the `lstat` sizes of every match it lets through and returns `ErrTooManyBytes` before anything is read; the tracker reports it, and `Read`'s own budget check, as `too_many_files`.

## Decisions

- The name check sits in the file reader's match check rather than in the relay alone, so the bad file is named (`file_refused`) when it is the only match, as for the attachment-path refusals.
- The byte limit counts the sizes `lstat` gave, not the bytes read, so a cached file costs the same as a parsed one. `Read` keeps its running budget as a second guard for the table layout's single file.

## Tests

`internal/daemon/work/robust_test.go`, all failing on `origin/main`: a file with a control character (and, on Linux, a Latin-1 name) is skipped; such a file alone is `file_refused`; a relay over such a checkout sends a snapshot of the good item; a relay drops invalid items with `dropped` counted and answers an invalid item request with `parse_failed`; a snapshot whose states do not validate is a `parse_failed` frame; 33 files of 256 KiB are `too_many_files` on the first read and the second. A 32-file read of exactly 8 MiB succeeds twice. `TestTheReadersLimits` now expects `ErrTooManyBytes` from the glob and from `Read`.

`go test -race` of `internal/daemon/work/...`, `internal/demo`, `internal/console/work`, `internal/daemon/browse` and `cmd/atcd` pass. `make stress` (20 runs each under CPU load with `-race`) passed for every new and changed test. No store change, so no Postgres run applies.

## Not done

Nothing.
