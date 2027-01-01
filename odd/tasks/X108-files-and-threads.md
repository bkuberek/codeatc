# X108 Files name filter, file view stuck on Loading, threads list paging

Branch `fix/x108-files-and-threads`. Specs: files.md ("Listing"), console-api.md ("Messages in the UI"). Code: `web/app/browse.js`, `web/app/messages.js`.

## Scope

Three bugs of the web UI, found by a hunt of the UI:

1. **The Files name filter only searched the last answer.** On a directory with more entries than one listing holds, the filter asks `atcd` with `prefix`. The answer overwrote `entries` and `more`, so the next filter text (and clearing it) was worked out locally on the narrowed answer: "No name starts with …" for a name of the first page, and a cleared filter that showed only the old prefix's entries without the "N more entries" note. The panel now keeps the whole listing (`entries`, `more`) apart from the answer to a prefix (`found`). It filters the whole listing as the owner types and shows the prefix answer when it arrives, dropping an answer that is no longer the filter. Clearing the filter shows the whole listing again.
2. **A file being opened stayed on "Loading".** `openFile` and `list` shared the `seq` counter, so a prefix listing started while a file was read made the file's answer fail its check and be dropped. File reads have a counter of their own (`fileSeq`). A listing of the directory itself (not a prefix) still drops a file read in flight, as before, because it clears the open file.
3. **The threads list kept the old filter's older page and dropped loaded pages on refresh.** `threadList` had no ordering. "Older threads" of the old filter landed after a filter change and was appended to the new list, with the old cursor; a live refresh read one page, shrinking a list of older pages. It now uses `LabSelection.reads` (one read at a time, a change of the filter drops the page reads asked before it) and `refreshLimit` (a refresh reads as many threads as the list has loaded, at most 1000), as the inbox does.

## Decisions

- The prefix answer for the current filter replaces the local filter; until it arrives the whole listing filtered locally is shown.
- The threads view's reads wait for one another, as the inbox's do. After a filter change the new filter's first read starts when the old page read ends.

## Tests

- `web/app/browse-filter.test.js`: the filter finds a first-page entry after a prefix listing, clearing it shows the directory with its "500 more entries" note, and a file read shows while the owner types in the filter (the control without the filter step and the local filter control pass). Three of them failed on `origin/main`.
- `web/app/threads-view.test.js`: an older page of the old filter is dropped after a filter change and the new filter starts at one page; a live refresh asks for every thread loaded (`limit` 60 after 50 and 10); a refresh asked during an older page waits for it. All three failed on `origin/main`.
- The existing browser tests of the Files tab (desk and phone), the terminal page's Files and the message file drawer pass. No visible change, so no screenshots.

## Not done

No browser test of the filter: it needs a directory of over 2,000 entries behind a fake `atcd`, and the node tests load the real `browse.js`.

## Review fix

The review asked for changes (2 SHOULD).

- A prefix read and a directory listing shared one counter, so typing in the filter while a directory opened dropped that listing and left the previous directory's entries as the whole listing. Prefix reads now have their own counter (`prefixSeq`) and never bump `seq`; a directory listing bumps both, so it drops prefix reads asked before it, and a prefix read is also dropped when `seq` changed since it was asked. Tests in `web/app/browse-filter.test.js`: the open-a-directory-then-type race (failed before the fix) and the drop of a stale prefix answer.
- `docs/specs/files.md` said a listing asked while a file reads does not drop it; it now says a listing by prefix (the name filter) does not, and a directory listing does.
