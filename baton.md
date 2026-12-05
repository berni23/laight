# Baton

**What the last session finished, and what to pick up next. Nothing else.**

Read `CLAUDE.md` first: it is the spec. This file holds only the handoff, and is deliberately short.
Items are GitHub issues (`#N`) or milestone items from `CLAUDE.md` §10 (`M2: <item>`); the detail is
there, not here. Written by `/baton` before each commit, read by `/pickup` at session start.

⚠️ **This file does not track merge or push state.** `git log --oneline -5` and `gh pr list` answer
that.

---

## Last session — 2026-12-05

- **#107 done** (bar what only #64 can finish): `schema/config.schema.json` is gone (nothing
  read it); `validate`, `run` and `--from-failed` warn when `.laight/laight.yaml` or
  `<home>/config.yaml` exists. README no longer shows `human:` modes, `wait`/`supervisor`,
  `doctor`, `watch`, `show` or tool/usage events as working. Spec §11 gained the rule: schemas,
  README and `--help` describe only what the binary does. The inbox pointers (engine window,
  scaffold guidance "ask … and wait") and the `human.mode` enum moved to #64's acceptance.
- **#123 reviewed** (`/cr`, 6 low findings), all fixed: the not-read warning is pinned for
  `run`, `--from-failed` and an empty home (`TestUnread`); the undocumented `.yml` names are
  dropped; a broken symlink warns (`Lstat`, anything but not-exist); the message says to delete
  the file; CHANGELOG and the README's "Use" heading corrected.

## Session before — 2026-11-29 (2)

- **#109 done** and its review (#121) answered; #122 filed for the first format bump.

---

## Do this next

Work **#115** top to bottom: it is the order. All of §1 and #64 wait on the maintainer (below),
so the next buildable items are #115 §3, the cheap "should" items: **#25 first** (redact
agent-written text in events/run.json), then #94, #95, #48, #102, #111, #76, #81. A `contract`
change says in its PR how v1 files stay compatible.

---

## Waiting on the user

- **v0.1 design calls** (#115 §1): the v1 naming/defaults pass (#110); `human.mode`'s default or
  a required `human:` (#64); deny-rule syntax vs non-Claude runtimes (#106); then STABILITY.md
  (#105), written once #110 settles the vocabulary it describes.
- Merge #121 (CI green), then #123 (#107). #123's review left four questions in
  `scratch.review` (absolute paths in the warning, per-command `--help`, a "#64" note on §3's
  `human:` example, the "Coming next" usage line).
- #122: should the workflow snapshot in `run.json` count toward the run format?
- Close #43? Obsolete since #63 (comment there).
- Render `.base` in deny rules (`Bash(git push * {{ .base }})`), so a changed `base:` keeps its
  push protection? Still undecided (2026-11-14); `validate` rejects templates in rules for now.
- Protect `dev` and `main` on GitHub (#76): they aren't today.
- #17 (shell step `cwd`) waits for a workflow that needs it.
- #88: on the next supervised `background-hang` run, check `pgrep -fl "ping -c 900"` once it's red.
