# X54: stress planning uses a load factor per kind of test

## What

The planner turns a test's measured CI duration into its estimate with a load factor: 2.5 for browser tests and 1.0 for Go tests, instead of 1.5 for both.

## Why

The radar command center's stress run (52125925630) planned six chunks near the 1,100-second target. Postgres chunks finished close to plan (894 to 1,069 seconds). The SQLite chunks holding browser tests ran past the 1,320-second runtime budget: browser tests on SQLite under CPU load and the race detector take about twice their unloaded time. The chunks holding Go tests finished at 15 to 75 percent of their estimates, because Go durations come from CI jobs where packages already compete for the CPU. A higher browser factor keeps those chunks within budget; a lower Go factor keeps large selections within eight chunks.
