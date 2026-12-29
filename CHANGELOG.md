# Changelog

All notable changes to laight are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- **[STABILITY.md](STABILITY.md)** (#105): what is stable (`version: 1` workflow files with
  their fields, values and defaults, shared seat files, templates, `laight done`, the commands,
  secret names) and what is experimental (the run folder, hidden commands, message wording),
  and the promise: a file that validates under `version: 1` keeps validating and meaning the
  same in every later 1.x release.
- **A minimum Claude Code version, checked before the rig starts** (#111): 2.1.319. A run with
  a claude-code seat runs `claude --version` in its preflight and doesn't start on an older
  Claude Code, or when there is no `claude` on `PATH`, saying which version it found and to
  update it; before, that showed up mid-run as a hook that never fired or a seat that never
  read as ready. A version laight can't read is reported and the run goes on.
- **Versioned run format** (#109): `run.json` and the `run.started` event carry the run format
  (`format: 1`). A laight that meets a run in a format it doesn't read (one a newer laight
  wrote) refuses it with a message naming both, instead of misreading it or rewriting it: `laight
  abort`, `laight run --from-failed` and the rest. Runs from earlier builds read as format 1.
- **Rerun from failed** (#66): `laight run --from-failed <run>` goes on from where a failed or
  aborted run stopped, with the workflow as it is now (fix the cause first). It keeps the
  outputs of the steps that finished, the hop count, and each seat's worktree and Claude
  conversation, and starts again only the failed step, the steps waiting to start and the
  matrix copies that failed or never ran. A red run's report says how.
- **Credentials preflight** (#62): a workflow's `credentials: { <name>: { check, login? } }` is
  checked by `laight run` before the rig starts, along with every secret the env reads. A check
  that fails runs its `login` in your terminal, then checks again; one still failing (or with no
  login, or no terminal) keeps the run from starting. A step that fails the run while a check
  fails ends it with failure kind `credential`, and so does a secret that can't be found (was
  `crash`). `validate` rejects templates in credential commands. The engine now runs with the
  environment of the `laight run` that started it, not the tmux server's.

### Changed

- **Permissions a runtime can't enforce are rejected** (#106), where `validate` only warned
  and the run ignored them. A seat that isn't claude-code (`runtime: shell`) can't have a
  permission mode or a deny list; and when the workflow has a `permissions.deny` list, such a
  seat must say `permissions: none`, so the file never reads as if the list limited it. Deny
  rules stay Claude Code's own rule syntax.
- **The v1 vocabulary pass** (#110), before `version: 1` is frozen:
  - The permission mode `default` is now **`manual`** (`permissions: manual`): it was never
    the default, `auto` is. `permissions: default` no longer validates.
  - **`timeouts.step` defaults to `90m`**: a step with no timeout of its own that goes quiet
    that long fails with kind `timeout`, so a hung step ends the run instead of holding it
    for ever. `timeouts: { step: 0s }` (or a step's `timeout: 0s`) means never timed, as
    having no timeout did before. Gates are still never timed.
  - `runtime: codex` no longer validates: it passed `validate` and failed at `laight run`.
    It comes back when the Codex runtime is built.
- **A secret's name is a literal** (#48): `validate` rejects `secret` called with anything but
  a quoted name (`{{ secret (print "gh-" .matrix.repo) }}`, `{{ "x" | secret }}`). Such a
  secret was never read before the rig started, so a locked keychain's prompt waited where
  nobody saw it, and the engine asked the keychain again each time it redacted a log. Write
  the name out: `{{ secret "gh-this-repo" }}`.
- **A seat's `setup:` runs like a shell step** (#95): in its own session with no terminal, so a
  setup that prompts fails instead of waiting in the engine window, and whatever it leaves running
  (a dev server, a watcher) is stopped once it exits, or when the run is interrupted, instead
  of outliving the run. A setup that started a background process for the seat's steps no
  longer works: have the agent start it.
- **Keychain secrets are read once, in your terminal** (#94): the preflight of `laight run`
  hands each secret it read to the run, so the engine no longer asks the OS keychain again at
  rig start, where a locked keychain's password prompt would wait with nobody to see it. A
  keychain lookup that doesn't answer within 10 s now says so, instead of "secret not found".
- **Agent outputs are redacted in events** (#25): what an agent passes to `laight done` (in
  `step.done`) and a matrix copy's values (in `step.started`) reach `events.jsonl` with the
  started seats' secret values, anything that looks like a token, and control characters
  stripped, in keys and numbers too; when a seat's secrets can't be read, they are left out of
  the event. The out files and templates keep the values as written.
- **Nothing unbuilt is shipped** (#107): the schema for the parked inbox's `config.yaml` /
  `.laight/laight.yaml` is gone, and `init`, `validate`, `run` and `run --from-failed` warn
  when either file exists, since laight reads neither, and say to delete it. The README no
  longer shows `human:` modes, `doctor`, `watch` or `show` as working: they are marked as
  coming.
- **`laight init` points the editor at its own version's schema** (#108): the workflow it writes
  references the schema at the release's tag, not on `main`, so the editor and `laight
  validate` agree after `main` moves on. `laight version` and the engine window show the module
  version for a `go install …@vX.Y.Z` build instead of `dev`; a local build shows its git version
  (a pseudo-version, `+dirty` when the tree has changes), and writes the tag's URL only when
  built from a clean checkout of a release tag.
- **Breaking: agent output can't reach a shell step's `run:`** (#41, #52): `validate` rejects a
  `run:` that reads a step's output (`.steps.<id>.out`, `.out.code` included, or `.steps`, `.` or
  `$` whole), an input (`.inputs`) or a matrix value rendered from a template (`.matrix` whole
  counts as every value), since whatever an agent wrote with `laight done`, or whatever filled an
  input, would run as code. Only `.exit`, `.base`, `.run` and literal matrix lists stay. A
  workflow that spliced an output or an input into `run:`, as the old scaffold did, no longer
  validates: pass it through the step's
  `env` and quote it, `env: { PR: "{{ .steps.implement.out.pr }}" }`, `run: gh pr merge "$PR"`.
  The workflow `laight init` writes, the README and the spec now do so. The engine also fails a
  hop whose exit the step doesn't allow, so `.exit` stays safe in `run:` even when an agent
  writes its out file itself. An agent step on a `runtime: shell` seat still gets its objective
  as shell input: that runtime is for tests and trusted commands (#119).
- **The inbox is parked** (#67): `laight inbox` is gone from `laight --help` but still works,
  and `laight run` no longer opens the inbox pane under the engine. Until the `human:` policy
  (#64), a gate or a question an agent asks is answered with `laight inbox`, which the engine
  window names.
- **A seat's `permissions` defaults to `auto`** (#74), also when a `permissions` map leaves the
  mode out. A request that would ask a human is denied at once (#61), so `default` mode refused
  every call not allowed in advance. `validate` now warns about a claude-code seat in `default`
  mode instead of about a map with no mode.
- **A failed run ends red, with a report** (#63). An unrouted `failed` (or a step `max_hops`
  refuses) no longer holds the run on a `failed` inbox item: nothing new starts, the steps
  already running finish and are recorded, and the run ends. `run.json` holds `failure: {step,
  hop, seat, kind, reason, detail, at}`, the same goes into a `run.failed` event, and `laight run`
  / `laight attach` print it when the terminal comes back (the step, why, the end of its pane or
  log, and every request a seat was denied, on green runs too) and exit non-zero. Kinds: `exit`
  (`laight done failed reason="…"`), `permission` (the same after a denied request), `shell`,
  `timeout`, `stuck`, `crash` (a dead engine too), `config` (a template that didn't render, a shell step's `env` included; a missing secret
  is `credential`, #62),
  `max_hops`, `aborted`. The reason and detail
  are redacted and stripped of control characters. An open gate doesn't keep a failed run alive.
- **A stuck step no longer asks anyone** (#63). An agent that stops twice without `laight done`
  is reminded once by the engine, and fails `stuck` if it stops again; a seat or shell step
  quiet past its timeout fails `timeout`. A seat whose step is done but whose turn never ends is
  stopped, and its next step relaunches it.
- **The design is now unattended by design** (#60, #68): what a run needs from a human
  (permissions, credentials, answers, decisions) is settled before it starts. Permissions become
  deny lists on auto mode, credentials a preflight, questions a `human:` policy (`assume` by
  default), and a failed run ends red with a report naming the step and why, to be rerun from the
  failed step instead of held for retry. The inbox is parked: `laight inbox` will be hidden but
  keeps working. The spec and README describe the new model; the code follows in #61–#67.
- **A permission prompt is denied at once** (#61), never an inbox item: the agent is told no human
  is available and decides what to do (carry on, or `laight done failed reason=…`). Every denial,
  and every call auto mode refuses on its own, is recorded as a `permission.denied` event on the
  step (tool and input, redacted) and printed in the engine window. Questions still go to the
  inbox until the `human:` policy (#64).

### Added

- **Deny lists** (#61): `permissions: { deny: [...] }` on the workflow, and per seat as
  `permissions: { mode: auto, deny: [...] }` (a plain `permissions: auto` still works). Claude
  blocks a matching call itself, in every permission mode, yolo included. `laight validate` checks
  the rules and rejects the ones Claude would silently skip or never match (`Write(…)`,
  `Glob(…)`…), templates, and rules that would forbid `laight done` with any exit a seat's
  claude-code agent steps take (`failed` included, with any outputs); it warns about a
  claude-code seat's `permissions` map with no `mode` (it means `default`, where every prompt is
  denied). The yolo and no-mode warnings apply to claude-code seats only: other runtimes ignore
  `permissions`.
  `laight init` scaffolds a starter list: force pushes (`--force`, `-f`, `+refspec`), pushes to
  the base branch, `gh pr merge`, destructive infra commands.
- A question item shows what the agent said in its turn before asking: its messages and the
  tools it ran, so you can answer without attaching to its window. (#55)
- `laight run` opens the run's inbox in a pane under the engine: each question, gate or failed
  step shows up there in full, and you answer it by typing at the prompt (`2`, your own
  words, `a` for allow…). `laight inbox --follow [run]` does the same anywhere. (#55)
- Questions an agent asks (`AskUserQuestion`) are `question` items: `laight inbox` shows the
  question and its numbered options, `laight inbox <item>` shows the whole item, and
  `laight inbox <item> 2` (or your own words, one answer per question, `1,3` for several options)
  answers it; the agent gets the answer as if you had typed it. Answering in the pane withdraws
  the item. The run's engine window now announces every question item with how to
  answer it, and the Stop hook's reminder tells agents to ask with `AskUserQuestion`. A typed
  answer is redacted in the run's events, and a question laight can't read is denied with the
  reason instead of becoming an allow/deny item. (#55)
- `compact: true` on an agent step compacts its seat's conversation (`/compact`) before the
  objective is pasted; Claude runs the objective once compaction is done. Only for claude-code
  seats with `session: resume` (`validate` checks).
- `.laight/workflows/issue-cycle.yaml`: laight's own development as a workflow. It takes the next
  `baton.md` item to a PR (`/baton:pickup`), has a second session review it (`/cross:cr`),
  compacts the first one and answers the review (`/cross:fix-cr`), asks the reviewer whether every
  finding is addressed, holds for a human's yes in the inbox, and merges the PR into `dev`,
  closing its issue.

- Stuck detection: a step quiet past its `timeout` (no pane output, no file written in its
  worktree), an agent that stops twice without `laight done`, and a seat whose turn never ended
  after `done` each raise a `stuck` inbox item instead of stalling the run. A stopped agent can be
  `nudge`d (the reminder is pasted) or failed; a quiet one can be waited on (the clock restarts)
  or failed, never pasted into. A shell step quiet past its timeout can `wait` or `fail` (which
  stops its command). Not while a question item for the seat is pending. Gates are never timed
  (`validate` warns about a gate's `timeout`), and `timeout: 0s` opts a step out of
  `timeouts.step`.

- `needs`: a step starts once every step it needs has finished (not `failed`, and out of any loop
  that could run it again), so steps on different seats run in parallel and a later step joins
  them. A needed step held on a `failed` item makes its dependents wait for the retry. A step
  whose needs can never be met is skipped when the run ends (`step.skipped` event). Steps released
  in the same tick don't depend on their order in the file. `validate` warns when a step needs a
  gate, since it runs whatever the answer.
- `matrix`: one copy of a step per combination of its values (a list, or a template such as
  `{{ .steps.plan.out.tasks }}`), at most 32, `max_parallel` at once. Each agent copy runs on its
  own seat instance (`dev#1`, `dev#2`…, with its own window, worktree and session), closed once
  the copy is done. A failed copy is held alone, keeps its window until its item is answered, and
  is retried alone. Later steps see `.out` and
  `.exit` as lists, one entry per copy. `validate` rejects a matrix on a gate, a matrix agent
  step whose seat isn't `cwd: worktree`, a literal matrix over 32 copies, `.matrix` inside the
  matrix's own values, and `.steps.<matrix step>.out.<key>`.
- A seat finds `laight` on its `PATH` (a link to the binary that runs its rig comes first), so
  `laight done` works even when laight isn't installed or has another name, e.g. a build in `bin/`.
- The design specification (CLAUDE.md), project scaffolding, CI and the release pipeline.
- `laight version`.
- `laight init`: scaffolds `.laight/` with an issue-cycle workflow and guidance.
- `laight validate [workflow…]`: JSON Schema plus semantic checks (unknown seats and steps, routes,
  `needs` cycles, unreachable steps, templates), each reported with file and line.
- A JSON Schema for workflows under `schema/`.
- `laight run <workflow> [key=value…]`: spins up the run's rig on laight's own tmux server
  (`tmux -L laight`): an engine window, then one window per seat, each in its own git worktree
  (detached at `origin/<base>`, `setup` run once) or in the repo. Claude Code seats start with a
  session id, their guidance and generated settings; their ready signal is the SessionStart hook,
  and the folder-trust dialog of a new worktree is answered for you.
  Seat env (secrets included) reaches the seat through a private file it deletes on start, never
  through a command line. A seat that crashed is relaunched, resuming its Claude conversation,
  and a failed `setup` is retried. Ctrl-C in the engine window stops the whole rig. `engine` is a
  reserved seat name. No longer needs tmux 3.2 (`new-session -e`).
- `laight attach [run] [seat]`: jump into a run's tmux session or one seat's window.
- `laight abort [run] [--yes]`: stops a live run (worktrees follow `on_finish.failure`); on a
  finished run, deletes the worktrees it kept. Lists what it will do and asks first. Safe to run
  from inside the rig's own panes.
- The engine loop: agent steps run on their seats, in series, routed on their exits
  (`next_hop.on`, `end`, loops), bounded by `loop_guards.max_hops`. A step's objective is rendered
  (`.inputs`, `.steps.<id>.out`, `.base`, `.run`) and pasted into its seat; a seat gets its next
  step once it has finished the last one and its turn has ended; `session: fresh` restarts the
  seat before each of its steps. A seat that crashes fails its step; one whose agent exits
  between steps is relaunched for its next one. `needs`/`matrix` aren't supported yet:
  `laight run` refuses a workflow that uses them.
  `timeouts` are accepted but not acted on yet.
- Shell steps (`run:`): the engine runs the command in the repo, with the workflow's and the
  step's `env` (the only way a secret reaches it), and routes on its exit code (0 → `ok`, else
  `failed`, or what `exits:` maps). Output goes to `out/<step>-<hop>.log` in the run folder, with
  the secrets its env read replaced by `***`; the code is `.steps.<id>.out.code`. The command
  runs without a terminal and doesn't inherit the engine's `LAIGHT_SECRET_*`. Whatever it leaves
  running is stopped when it exits, and the run ending (any branch failing, an abort, or an abort
  after the engine died) stops the command and whatever it started.
- The inbox, minimal: `laight inbox` lists what waits for a human in every run of every project,
  oldest first, and `laight inbox <item> <answer>` answers one (the first answer wins; a later one
  is told it was late; an item whose run ended or lost its engine is listed as such and refused;
  an item file that can't be read is reported, never taken for an empty inbox). Items are files under
  `~/.laight/inbox/`, their title and detail redacted (a long run only when it mixes upper case, lower case and
  digits, so commit SHAs and branch names survive) and stripped of control characters.
- A Claude Code seat's `PermissionRequest` hook answers its permission prompts, so none sits in
  a pane nobody watches: since #61 it denies them at once and records them (see *Changed*). A
  request the hook can't read (over 64 MiB, or malformed) is denied at once.
- Gates (`type: gate`): the rendered `ask` goes to the inbox with the step's exits as choices, and
  the run routes on the answer.
- A step that fails with no route, or that `max_hops` refuses, no longer ends the run: it raises a
  `failed` item and the run waits, everything else carrying on. `retry` starts the step again
  and grants one more hop past `max_hops`; `abort` fails the run, its reason ending in
  `aborted from the inbox`. An aborted run withdraws its items.
  An answer file that can't be read raises the item again (a gate's fails the gate) instead of
  holding the run silently.
- A live run whose engine died (killed, or the tmux server gone after a reboot) is reported as
  such by `attach` and `abort` instead of looking live for ever; `laight abort` cleans it up.
  Such a run is not resumed: `laight run --resume` is deferred (#8). Its abort lists the shell
  commands it will stop (or leave running, when the boot time can't be read), and never signals a process group recorded before the last reboot
  (that pid may be one of yours now). A tmux socket laight can't open is no longer taken for a
  dead engine or a crashed seat.
- `validate` rejects `env` on agent steps and gates (an agent's env is its seat's), an
  `exits:` name that isn't in the step's `allowed_exits`, and an `exits:` code that can never
  match (`"03"`, `"256"`).
- Templates see `.run.id`, `.run.project`, `.run.workflow` and `.steps.<id>.exit`.
  `{{ secret }}` is allowed only in `env`: `validate` rejects it in objectives and other text that
  can reach a pane (and so its log).
- `laight done <exit> [key=value…]`: how an agent finishes its step, with outputs (JSON values
  allowed) for later steps' templates. Claude seats get a Stop hook that reminds the agent, once,
  if it stops without it.
- Run state under `~/.laight/runs/<id>/`: `run.json`, `events.jsonl`, and each seat's pane log.

### Fixed

- **laight's own git commands work on your repo inside a git hook** (#102). Run from a git
  hook or `git rebase -x`, the shell names its repo in `GIT_DIR` and `GIT_WORK_TREE`, which
  `git -C` doesn't override: `laight init` could scaffold `.laight/` in that repo with its
  branch as `base:`, and `laight abort` could run its worktree removal against it. They now
  drop git's repo-local variables, as the engine and the seats already did (#100).
- **Seats get the run's environment, and never a secret they don't use** (#93). A seat window
  starts from the environment of `laight run`, like the engine, not from laight's tmux server's
  (another shell's, when the server was up for an earlier run): a variable exported for this run
  reaches its agents, and one only that other shell had doesn't. A `LAIGHT_SECRET_*` you export
  reaches a seat only through a `{{ secret }}` in its `env`, and its `setup:` never. A tmux server
  laight starts never holds one, and one held by a server an older laight started is removed.
  Nor does what belongs to the session `laight run` was started from reach the engine, a seat, a
  `setup:` or a shell step: Claude Code's session variables (an agent running laight; your
  `CLAUDE_CODE_*` settings still pass) and git's repo-local ones (`GIT_DIR`… inside a git hook).
- **A run's end reason is redacted** (#96) in `run.json`'s `error` and the `run.failed` /
  `run.aborted` event, as it already was in the failure report.
- **A hung turn times out even while Claude's spinner runs** (#72). A step's quiet clock reads the
  agent's transcripts (the session's, and its background agents' beside it), which Claude writes
  with every message and tool call, not the pane log, which the spinner keeps growing. A seat
  waiting on a background agent that never comes back now fails `timeout` instead of waiting for
  ever. Anything long that writes nothing to them now counts as quiet: one tool call (a quiet
  test suite), one long thinking block or reply. A write restarts the clock only in a
  `cwd: worktree` seat's own worktree, so give a step a `timeout` above its longest quiet command.
- **A turn that ends while a dynamic workflow runs, or with a background agent not yet started,
  is no longer taken for a stop** (#73): the Stop hook counts what Claude's own "Waiting for…"
  line counts, Agent-tool and Workflow-tool runs, `running` or `pending`. Under #63 a false stop
  could fail the run.
- A step whose agent waits on background agents (`/cross:cr`, `/cross:fix-cr`…) is no longer taken
  for a stopped agent: no reminder and no `stuck` item while they run, and the seat gets its next
  step only once they are back. Background shells (a dev server) don't count. A withdrawn stuck
  item now logs an `inbox.answered` event (`answer: withdrawn`). (#57)
- An unquoted integer in `env` (workflow, seat or shell step) reaches the command exactly, even
  above 2^53 (`9007199254740993` was passed on as `9007199254740992`). `validate` warns about an
  unquoted env value YAML rewrites before laight sees it (`0x1F` → `31`, `1.10` → `1.1`, `1e3`)
  and says to quote it (#44).
