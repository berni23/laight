# Stability

What you can build on, what may still change, and what we promise about it.

## The promise

**A workflow file that validates under `version: 1` keeps validating, and keeps meaning the
same thing, in every later 1.x release.**

- A change that would break that becomes `version: 2`, and `laight validate` says exactly what
  to rewrite.
- Until 1.0 we also aim not to break v1 files. If we have to, [CHANGELOG.md](CHANGELOG.md) says
  so under a **Breaking** heading, with how to migrate.
- Additions are not breaking: a new optional field, a new command or flag, a new value for an
  existing field, a new template name, a new event type. A workflow that doesn't use them is
  not affected.
- A changed default is breaking: it changes what an existing file does without anyone editing
  it. Defaults are part of the contract.
- A bug fix can change behaviour: when laight did something other than what this file, the
  schema or the README says, the fix follows them, and the CHANGELOG says what changed.
  `validate` may also come to reject a file that never worked (a rule Claude silently
  skipped, a template that could not render).

## Stable: the v1 contract

**Workflow files** (`.laight/workflows/<id>.yaml`, `version: 1`), as
[`schema/workflow.schema.json`](schema/workflow.schema.json) describes them: every field, its
meaning and its default. That includes:

- the names: `seats`, `steps`, `objective`, `allowed_exits`, `next_hop.on`, `needs`, `matrix`,
  `loop_guards.max_hops`, `timeouts.step`, `on_finish`, `permissions`, `credentials`, and the
  rest of the schema;
- the values: runtimes `claude-code` and `shell`; permission modes `manual`, `auto` and `yolo` (claude-code seats), and `none` for a seat
  whose runtime enforces no permissions;
  `session: resume | fresh`; `cwd: worktree | repo | <path>`; step types `agent`, `shell` and
  `gate`;
- the defaults: `base: main`, `runtime: claude-code`, `cwd: worktree`, `session: resume`,
  `permissions: auto`, `allowed_exits` (`[handoff]` for an agent step, `[yes, no]` for a gate,
  `[ok]` for a shell step), `max_hops: 50`, `max_parallel: 4`, `timeouts.step: 90m`,
  `on_finish: { success: destroy, failure: keep }`;
- the exits laight itself gives: `handoff`, `ok`, `yes`, `no`, the implicit `failed`, and the
  route target `end`;
- how steps are scheduled: entry steps, `needs`, routes, matrix copies and what makes a run
  green or red.

**Shared seat files** (`.laight/seats/<name>.yaml`, used with `uses:`): the same seat fields;
a field in the workflow replaces the shared one, `env` whole.

**Templates**: `{{ }}` with `.inputs`, `.steps.<id>.out` and `.exit` (a list for a matrix
step), `.matrix`, `.base`, `.run.id`, `.run.project`, `.run.workflow`, and `secret "<name>"`
in `env` only.

**What an agent learns**: `laight done <exit> [key=value…]`, a value being a string or JSON,
and `laight done failed reason="…"`.

**The commands and their arguments**: `init`, `validate [workflow…]`,
`run <workflow> [key=value…]`, `run --from-failed <run>`, `attach [run] [seat]`,
`abort [run] [--yes]`, `done`, `version`. A run argument is a run id or its start. A
`laight run` that follows its run in your terminal exits non-zero when the run ends red.

**Secrets**: `secret "<name>"` reads the environment variable `LAIGHT_SECRET_<NAME>` (the name
in upper case, `-` and `.` as `_`), then the OS keychain, service `laight`.

**The project layout**: `.laight/workflows/`, `.laight/seats/`, `.laight/guidance/`.

## Experimental: may change in any release

- **The run folder**, `~/.laight/runs/<run-id>/`: `run.json`, `events.jsonl`, `out/`, the seat
  logs and marker files, and where worktrees live. `run.json` carries a `format` number, and a
  laight that doesn't read a run's format refuses it instead of misreading it; but nothing
  promises that a newer laight reads an older run. Don't build tools on these files yet.
- **Anything `laight --help` doesn't list**: hidden commands (`laight inbox`, `laight engine`,
  `laight hook`), and the environment laight sets for its own seats and hooks
  (`LAIGHT_RUN`, `LAIGHT_SEAT`, `LAIGHT_HOME`…).
- **`laight run` without a terminal** (a script, CI): today it starts the run and returns at
  once, with status 0, without waiting for the run to end.
- **What laight prints**: the wording of messages, warnings and errors, and the layout of the
  engine window. Exit status is stable; text is not.
- **How a seat is driven**: the flags laight passes to Claude Code, the settings and hooks it
  generates, the tmux session and window names.
- **`validate`'s warnings**: a new warning is not a breaking change; a new error on a file that
  worked is.

## Outside the contract

laight drives other programs, and their behaviour is theirs. A workflow's deny rules are Claude
Code permission rules, enforced on claude-code seats only (`validate` rejects a list that
would reach a seat of another runtime, unless that seat says `permissions: none`), and a
seat's `model` is passed on as written: what they match or accept follows the Claude Code you
have installed. laight states the oldest Claude Code it supports
and refuses to start a run on an older one; that minimum can go up in any release.

## Changing the contract

A pull request that touches anything under *Stable* says how existing v1 files stay
compatible, or why it can't and what `version: 2` would look like. Issues that touch it carry
the `contract` label.
