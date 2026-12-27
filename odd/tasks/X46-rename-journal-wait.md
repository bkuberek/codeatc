# X46: the flip-flop rename test waits for each journal entry

## What

`TestAHandleFlippedBackAndForthEndsWithTheNewestName` waits for each request's journal entry instead of reading the journal once after the last rename is visible.

## Why

atcd renames the tmux session first, then persists the launch ledger and journals the outcome (`rename.go`; X40 made the ledger write come first). The test waited for the session's new name, then read all four journal entries at once, so the last entry could still be on its way: main's push run failed once with "request 4 is not journaled". The product order is intended: a rename whose ledger write fails stays retryable.
