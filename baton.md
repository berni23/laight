# Baton

**What the last session finished, and what to pick up next. Nothing else.**

Read `CLAUDE.md` first: it is the spec. This file holds only the handoff, and is deliberately short.
Items are GitHub issues (`#N`) or milestone items from `CLAUDE.md` §10 (`M2: <item>`); the detail is
there, not here. Written by `/baton` before each commit, read by `/pickup` at session start.

⚠️ **This file does not track merge or push state.** `git log --oneline -5` and `gh pr list` answer
that.

---

## Last session — 2026-12-29 (5)

- **#81 done**: the review prompts (`.claude/agents/code-reviewer.md`, `/check-cr`) judge a
  change against the unattended rule (nobody blocked on a human who wasn't asked; a run ends
  green or red and a red one says why; no secret in a failure report), not the inbox rule.
  `/pickup` and CONTRIBUTING.md name requirement 4 as it is now. Prompts only: no code.
- **#76 done** (session before): the README says a deny list is a backstop and to protect the
  base branch. Dependabot's `x/sys` 0.51.0 and `x/term` 0.49.0 are on `main` (#128).

---

## Do this next

#115 §3 is done: **nothing buildable is left until the maintainer decides §1** (below). With a
decision in hand, work #115 top to bottom: #110, then #64's build, #106, #105, then §4 (ship).
A `contract` change says in its PR how v1 files stay compatible.

---

## Waiting on the user

- #111 picked 2.1.319 as the minimum Claude Code (the newest version a behaviour was checked
  on). Say so if you'd rather a lower floor: nothing older was ever tested.
- **v0.1 design calls** (#115 §1), the critical path to the tag: the v1 naming/defaults pass
  (#110); `human.mode`'s default or a required `human:` (#64); deny-rule syntax vs non-Claude
  runtimes (#106); then STABILITY.md (#105), written once #110 settles the vocabulary.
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
