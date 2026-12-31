# G42 What a machine's CPU load means

Branch `feat/g40-provider-cli-version`, after G40. Specs: worker-protocol.md ("Heartbeat"), metrics.md ("Readings"), console-api.md ("The Machines list", the UI's browser tests).

## Scope

The Machines list showed "load 1.77" under CPU, with a warning colour from the health's load reason, and nothing said whether that was high or what the machine's status warning was about. This task:

- Shows the CPU load under CPU as a load per thread with a level, "1.6× overloaded": ok, busy, full or overloaded, each in its colour. A tooltip (hover, focus or tap, and the same text as the button's description for screen readers) gives the load averages raw and per thread, the threads and CPU model, CPU and IO pressure over 10 seconds, a minute and 5 minutes on Linux, the three busiest process names, thermal throttling when the machine can tell, and one plain sentence about what the load means.
- On macOS the load is per core, with the performance and efficiency cores.
- `atcd` reads the new readings from files and sysctls only: PSI `avg300`, the CPU model once, the core kinds on macOS, the busiest process names from `/proc/<pid>/stat` deltas on Linux, and the thermal throttle counters under `/sys`. Strings are bounded and cleaned (`protocol.CPUModel`, `protocol.ProcessName`).
- The Status popover says what each report warning means in a sentence, and has a Placement section: not taking workers, at the worker cap, over the fair share, below the memory floor, and atcd's capacity reasons, each with its numbers.

No migration: the readings travel in the report's JSON.

## Decisions

- **The level uses the larger of the 1- and 5-minute load per thread.** The 1-minute load answers a burst at once and the 5-minute keeps a long load from looking fine after a short lull; the larger is what a new worker would meet.
- **Levels and colours:** below 0.7 ok (muted), below 1 busy (the text's colour), up to 1.5 full (Beacon), above overloaded (Ground stop). They are the load's own, apart from the health's load reason, which keeps the machine's status.
- **Under CPU only "1.6× overloaded" shows;** the load and thread count ("13.1 / 8 threads") open the tooltip. The full text does not fit the CPU column at 1440 px or a phone's card.
- **Process names, never arguments.** The name is the kernel's short name (`comm`); `atcd` reads no `cmdline`, which can hold prompts. Processes of one name are summed, so twelve `node` processes read as one line.
- **No process list on macOS.** Without `/proc`, it would need a process or cgo each report. macOS also has no PSI and no throttle counter, so its tooltip has the load, the cores with their kinds and the model.
- **Placement never changes the status** word, colour or count (the coordinator confirmed): it says why new workers would go elsewhere, which is not a fault of the machine. The fair share is the console's placement formula, computed in the page from the list; the memory floor is the setting, read with the list.
- **The plain sentence names the disk when IO waits more than the CPU** (10% or more over a minute): Linux counts tasks waiting on the disk in the load, so a high load there does not mean the CPU is short.

## Tests

- `internal/protocol`: the CPU strings keep only short printable text; the readings validate their bounds (pressures, at most three names, name length, core counts).
- `internal/daemon` with a fake `/proc` and `/sys`: a `stat` line whose name holds spaces and parentheses; the busiest names summed per name, a reused pid counted as new, names cleaned, below 1% left out; the model of x86 and Arm `cpuinfo`; the detail of a fake tree read twice and more: the model read once, the busiest names from the second read, throttling when a counter rose, nothing without counters, and nothing of a process's `cmdline`. The PSI parser reads `avg300` and a line without it.
- `node --test web/app/*.test.js`: the levels at their boundaries on the larger of the two loads, the tooltip lines on Linux and macOS, the plain sentence of each level and of a disk-bound machine, the fair share and each placement sentence, the warning sentences, and descriptions with one full stop per line.
- `TestTheMachinesListInABrowser`: "0.2× ok" on alpha and "1.8× overloaded" on beta (a Mac, per core), alpha's Linux readings in its load's description, beta's load tooltip on a press and closed by Escape, gamma's warning sentence and its Placement, one row height and nothing cut off at 1440 by 900, cards at 390 by 844. `TestTheMachineHealthInABrowser` reads the new load.

## Review fixes

- A pid whose start time changed counts as a new process, from its start (all its ticks, bounded by the interval); so does a pid the previous pass did not see, which used to count its whole lifetime. The code, its comment and worker-protocol.md now agree.
- `atcd` drops a name whose sum is above `protocol.MaxProcessCPUPct`; the console drops a bad top-process entry (`CleanTopProcesses`) instead of the whole report.
- The scan reuses its map and read buffer across heartbeats; a duplicate comment is gone.
- The load tooltip says the level reads the larger of the 1 and 5 minute load and the status word reads the 5 minute load.
