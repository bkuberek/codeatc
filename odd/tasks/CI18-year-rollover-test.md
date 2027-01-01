# CI18: a schedules test stopped passing when the year turned

`schedules.test.js` "the timing in words" formatted a once-schedule's date (2026-12-21) through `timingLine`, which read the wall clock. On 2027-01-01 the date fell in another year than now, so `formatWhen` correctly added the year and the test's expected text, written without one, failed on main and on every branch.

`timingLine` now takes an optional `now` and passes it to `formatWhen`, as `nextRunText` already does; callers that pass none keep the clock. The test passes a fixed `now`, and a second assertion checks that a date in another year names its year.
