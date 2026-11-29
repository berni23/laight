# Baton

**What the last session finished, and what to pick up next. Nothing else.**

Read `CLAUDE.md` first: it is the spec. This file holds only the handoff, and is deliberately short.
Items are GitHub issues (`#N`) or milestone items from `CLAUDE.md` §10 (`M2: <item>`); the detail is
there, not here. Written by `/baton` before each commit, read by `/pickup` at session start.

⚠️ **This file does not track merge or push state.** `git log --oneline -5` and `gh pr list` answer
that.

---

## Last session — 2026-11-29 (2)

- **#109 done**: `run.json` carries `format: 1` (`state.Format`), and `run.started` carries it
  too. `state.Load` refuses a format it doesn't read with a `*FormatError` (so `Update`,
  `abort`, `--from-failed` and the engine neither read nor rewrite it); a run with no field
  (written before) reads as format 1; `Find` names a run in an unknown format instead of "no
  run". Rule for bumping it in spec §4. Both checks verified red when mutated away.
- **#121 review answered** (`/cross:fix-cr`): `Find` counts runs it can't read as matches
  when a prefix names them (ambiguous prefix lists them with their format; two unreadable ones
  no longer give "no run"); `format: 0` pinned as a format. Filed #122: what the first format
  bump must handle (upgrade on write, laight upgraded under a live run, whether the workflow
  snapshot counts toward the format — a maintainer question).
- Baton repair: #118 was already merged; #115 had #41+#52 and #108 unticked (now ticked).

## Session before — 2026-11-29

- **#108 done**: `laight init` writes the schema URL at the release's tag, `laight version`
  reads a `go install …@vX.Y.Z` build's version. A tag's URL only resolves once the tag exists:
  check it in #113's release candidate.

---

## Do this next

Work **#115** top to bottom: it is the order. Pick the first unchecked item that isn't waiting
on the maintainer (all of #115 §1 is, see below); a `contract` change says in its PR how v1 files
stay compatible. #64 waits on the maintainer's call on the default, so:

### 1. #107, don't ship unbuilt or parked surface

The parked `config.yaml` / `laight.yaml` schema, and anything still pointing users at the inbox.

### 2. #115 §3, the cheap "should" items

#25 first (redact agent-written text in events/run.json), then #94, #95, #48, #102, #111, #76, #81.

---

## Waiting on the user

- **v0.1 design calls** (#115 §1): the v1 naming/defaults pass (#110); `human.mode`'s default or
  a required `human:` (#64); deny-rule syntax vs non-Claude runtimes (#106); then STABILITY.md
  (#105), written once #110 settles the vocabulary it describes.
- Push `109-run-format` (review fixes are committed, not pushed), then merge #121 once CI is green.
- #122: should the workflow snapshot in `run.json` count toward the run format?
- Close #43? Obsolete since #63 (comment there).
- Render `.base` in deny rules (`Bash(git push * {{ .base }})`), so a changed `base:` keeps its
  push protection? Still undecided (2026-11-14); `validate` rejects templates in rules for now.
- Protect `dev` and `main` on GitHub (#76): they aren't today.
- #17 (shell step `cwd`) waits for a workflow that needs it.
- #88: on the next supervised `background-hang` run, check `pgrep -fl "ping -c 900"` once it's red.
