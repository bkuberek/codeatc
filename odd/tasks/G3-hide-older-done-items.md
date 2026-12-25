# G3 Hide older done items

Branch `feat/board-links`. Spec: work.md ("The Work page").

## Scope

Apply one default age rule to List, Columns, and Radar: hide done items older than seven days. A remembered Show older filter reveals the current snapshot's older items.

## Decisions

Use the close time first and last-change time when no close time exists. Keep the exact seven-day boundary and items with unknown age visible. Remove the 30-item truncation so all three views show the same eligible done items; columns retain their 50-card paging. Show older works alongside the existing filters and does not alter tracker retention.

## Tests

The Node suite covers the age boundary, close-time precedence, last-change fallback, missing timestamps, all three views, combined filters, and preference persistence. The browser test uses a real task-file reader and an old file timestamp, checks hiding and revealing in every view and after reload, and captures desktop and phone screenshots in both themes.
