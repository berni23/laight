# Baton

**What the last session finished, and what to pick up next. Nothing else.**

Read `CLAUDE.md` first: it is the spec. This file holds only the handoff, and is deliberately short.
Items are GitHub issues (`#N`) or milestone items from `CLAUDE.md` §10 (`M2: <item>`); the detail is
there, not here. Written by `/baton` before each commit, read by `/pickup` at session start.

⚠️ **This file does not track merge or push state.** `git log --oneline -5` and `gh pr list` answer
that.

---

## Last session — 2026-12-06

- **#94 done** (PR open): the preflight hands each secret it read (literal names) to the engine
  as `LAIGHT_SECRET_*` in `engine.env`, so the engine never asks the keychain, where a locked
  keychain's prompt would wait unseen; a keychain lookup that times out says so, not "not
  found". Tests: `TestEngineGetsPreflightSecrets` (a stand-in keychain that answers once, real
  tmux), `TestSecretKeychain`, `TestEngineEnvSecrets`. Not tried against the real macOS keychain.
- **#48 narrowed** by #94 (comment there): only secrets named by an expression still hit the
  keychain from the engine.
- **#124's review answer was stranded**: #124 merged without its last commit (the review
  answer below, never pushed). Cherry-picked onto `main` as its own PR; #25 ticked on #115.

## Session before — 2026-12-05 (2)

- **#25 done**: `step.done`'s `out` and `step.started`'s matrix values are scrubbed
  before `events.jsonl` (every seat's secret values, token patterns, control characters),
  outside the run lock; if a seat's secrets can't be read, those fields are left out. The out
  files and `run.json`'s step results stay as written (templates need them); failure reasons
  were already redacted since #63. Test: `TestEngineEventsScrubbed`.
- **#124's review answered** (`/cross:fix-cr`): secrets come only from started seats (a
  matrix-only seat's env may not render yet), secrets are scrubbed before control characters
  (in `Engine.redact` too), digit-only secrets in JSON numbers are scrubbed, and the drop path
  and map keys are tested (`internal/engine/scrub_test.go`). Keychain caching left to #48.
- Reconciled: #107 closed by hand (#123 merged into #121's branch, so its keyword didn't
  fire); #107 and #109 ticked on #115.

---

## Do this next

Work **#115** top to bottom: it is the order. All of §1 and #64 wait on the maintainer (below),
so the next buildable items are #115 §3, the cheap "should" items: **#95 next**, then #48 (now
small: decide whether expression-named secrets deserve a cache, or close it), #102, #111, #76, #81. A `contract` change says in its PR how v1 files stay compatible.

---

## Waiting on the user

- **v0.1 design calls** (#115 §1): the v1 naming/defaults pass (#110); `human.mode`'s default or
  a required `human:` (#64); deny-rule syntax vs non-Claude runtimes (#106); then STABILITY.md
  (#105), written once #110 settles the vocabulary it describes.
- Review and merge #125 (the stranded #124 review answer), then the #94 PR, which is stacked
  on it.
- #123's review left four questions in `scratch.review` (absolute paths in the warning,
  per-command `--help`, a "#64" note on §3's `human:` example, the "Coming next" usage line).
- #122: should the workflow snapshot in `run.json` count toward the run format?
- Close #43? Obsolete since #63 (comment there).
- Render `.base` in deny rules (`Bash(git push * {{ .base }})`), so a changed `base:` keeps its
  push protection? Still undecided (2026-11-14); `validate` rejects templates in rules for now.
- Protect `dev` and `main` on GitHub (#76): they aren't today.
- #17 (shell step `cwd`) waits for a workflow that needs it.
- #88: on the next supervised `background-hang` run, check `pgrep -fl "ping -c 900"` once it's red.
