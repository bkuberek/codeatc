# Task records

A task record says what one task changed and why. Records live in `odd/tasks/`, one Markdown file per task, and each task lands as one commit that includes its record. Git is the history: a record has no status to keep up to date. The maintainers plan and track work outside this repository; a record takes the ID of the task it records, so the two match.

A small fix needs no record. A task that implements part of a spec, changes behavior, or makes a decision the spec does not settle gets one.

## Writing for a public reader

Records are published with the code. Write each one for a contributor who knows nothing about your setup:

- Name machines by role ("the console machine", "a worker machine") or with placeholders (`alpha`, `beta`), never by their real host names.
- No home paths, private network names, private repositories, people's names or email addresses. Use `/home/user/`, `console.example.ts.net` and `example/repo`.
- No secrets, tokens, session IDs or prompts copied from a real session.
- Quote a request in your own words, not from a private conversation.

`make hygiene` checks records like every other tracked file ([CONTRIBUTING.md, "Hygiene check"](../CONTRIBUTING.md#hygiene-check)). `git add` the record before you run it.

## Format

Name the file `<ID>-<slug>.md`, for example `odd/tasks/E1-github-tracker.md`, where the ID is the plan's phase and a number, or the release the task belongs to. Then:

```markdown
# E1 GitHub tracker

Branch `feat/github-tracker`. Specs: work.md ("Trackers", "Reading"), coordinators.md ("The brief").

## Scope

What the task changes, and what it leaves to other tasks.

## Decisions

Each decision the spec did not settle, with its reason. Each is also written into the spec.

## Tests

The commands that ran and what they showed.

## Not done

What is left, and why.
```

A project whose tracker is `files` with the glob `odd/tasks/*.md` shows these records in CodeATC's Work view: the file's stem is the item's ID and the first heading its title ([work.md, "Task files"](../docs/specs/work.md#task-files)).
