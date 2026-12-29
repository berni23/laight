# Baton

**What the last session finished, and what to pick up next. Nothing else.**

Read `CLAUDE.md` first: it is the spec. This file holds only the handoff, and is deliberately short.
Items are GitHub issues (`#N`) or milestone items from `CLAUDE.md` §10 (`M2: <item>`); the detail is
there, not here. Written by `/baton` before each commit, read by `/pickup` at session start.

⚠️ **This file does not track merge or push state.** `git log --oneline -5` and `gh pr list` answer
that.

---

## Last session — 2026-12-29 (7)

- **#105 drafted**: `STABILITY.md` (the promise, what is stable, what is experimental),
  linked from the README and CONTRIBUTING, whose release note no longer says minor versions
  may break specs. Its branch is stacked on #110's (PR #137). It describes the binary as it
  is, so two parts follow the open calls: no `human:` yet (#64), and deny rules as Claude
  Code's own (#106).
- **#110 done** (same day): `manual` mode, `timeouts.step` 90m by default, no `codex` yet.

---

## Do this next

Work #115 top to bottom. §1 now waits only on the maintainer: **#64** (`human.mode`'s default)
then its build, and **#106**; each amends `STABILITY.md` when it lands. Then §4 (ship): #112.
A `contract` change says in its PR how v1 files stay compatible.

---

## Waiting on the user

- #111 picked 2.1.319 as the minimum Claude Code (the newest version a behaviour was checked
  on). Say so if you'd rather a lower floor: nothing older was ever tested.
- **v0.1 design calls** (#115 §1), the critical path to the tag: `human.mode`'s default or a
  required `human:` (#64); deny-rule syntax vs non-Claude runtimes (#106; #110 settled its
  mode-name half: `manual | auto | yolo` are laight's names).
- #48 tightened the contract (a computed `secret` name no longer validates): say so if you
  want per-matrix secret names back; adding them later is additive.
- Triage #120 (the engine window prints a gate's `ask` unscrubbed) and #119: neither has a
  `v0.1` label, and #120 is a security bug.
- `CLAUDE.md` §9 says "~2,000 lines before M4"; the tree is ~8,300 non-test lines. Restate or
  drop the target?
- #123's review left four questions in `scratch.review` (absolute paths in the warning,
  per-command `--help`, a "#64" note on §3's `human:` example, the "Coming next" usage line).
- #122: should the workflow snapshot in `run.json` count toward the run format?
- Close #43? Obsolete since #63 (comment there).
- Render `.base` in deny rules (`Bash(git push * {{ .base }})`), so a changed `base:` keeps its
  push protection? Still undecided (2026-11-14); `validate` rejects templates in rules for now.
- #76 stays open: should laight go further than docs (a shell-aware `PreToolUse` check for
  force push and push to base, or a hint when the base branch is unprotected)? If not for
  v0.1, relabel it. And protect `dev` and `main` on GitHub: they aren't today.
- #17 (shell step `cwd`) waits for a workflow that needs it.
- #88: on the next supervised `background-hang` run, check `pgrep -fl "ping -c 900"` once it's red.
