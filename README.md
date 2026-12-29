# laight

[![CI](https://github.com/berni23/laight/actions/workflows/ci.yml/badge.svg)](https://github.com/berni23/laight/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

**Run teams of coding agents in tmux from one YAML file, unattended: settle what they need from
you before the run, and get a green or red result, CircleCI-style.**

> **Status: early.** `init`, `validate`, `run`, `attach`, `abort` and `done` work: a run spins up
> its rig of agents in tmux, hands each agent its steps, in series or in parallel (`needs`, and
> `matrix` for one agent per item), runs shell steps and gates, routes on their exits (loops
> included), and tears the rig down. **The design just changed to unattended by design**
> ([#68](https://github.com/berni23/laight/issues/68)): deny lists are in (a permission prompt is
> denied at once and recorded), a failed run ends red with a report naming the step and why, and
> credentials are checked (and logged into) before any agent starts, and a red run is rerun from
> the step that failed (`laight run --from-failed`); the `human:` policy is next (M3, see the
> [milestones](CLAUDE.md#10-milestones)); until it lands, questions still go to a (now parked) inbox.
> The specification is in [CLAUDE.md](CLAUDE.md).
> Feedback on the design is very welcome: open an [issue](https://github.com/berni23/laight/issues) or a
> [discussion](https://github.com/berni23/laight/discussions).

## Why

Running an implementer agent and a reviewer agent through
*implement → review → fix → verify → merge* works: issues go from pickup to a merged, independently
reviewed PR without anyone typing. Tools like [OpenRig](https://github.com/mvschwarz/openrig) proved
it. But today that means a daemon to babysit, a CLI with hundreds of commands, agents that must call
it correctly to hand work over, and questions that sit unseen in one of many terminal panes until
someone looks. Watching every agent doesn't scale.

laight keeps the idea and drops the machinery:

- **Lightweight**: one Go binary. No daemon, no always-on server, no database. State is files.
- **tmux**: every agent is a real, interactive session you can attach to and type into.
- **Config is everything**: one YAML file per workflow declares its agents and its steps, in series
  or in parallel. Starting it spins up a rig of those agents; finishing it tears the rig down.
- **Isolated rigs**: each rig gets its own tmux session, git worktrees and state. Many rigs run side
  by side in one project.
- **Unattended by design**: what a run needs from you is settled before it starts. Permissions are
  deny lists (what agents must never do; Claude's auto mode judges the rest), credentials are
  checked (and logged into) before any agent starts, and when an agent has a question anyway it
  makes a reasonable assumption and records it for review on the PR, or the workflow says to fail
  instead (coming next, #64). A run is green or red, and a red one says which step failed and
  why; rerun it from that step once you've fixed the cause.
- **See it** (coming, M4): `laight show`, a simple CircleCI-style web view of your workflows and
  runs, and `laight watch`, the same pipeline in the terminal.
- **Plain YAML**: OpenRig-style vocabulary (seats, steps, `allowed_exits`, `next_hop`, `max_hops`),
  so OpenRig users read it instantly, and a published JSON Schema for editor completion and validation.
- **Agent-agnostic**: Claude Code first, Codex next, any CLI through the `shell` runtime.

## One file is the whole system

Like a CircleCI or Kubernetes config, a workflow file declares everything: the agents (seats), the
steps, in series or in parallel, and what happens on each outcome. `laight run` spins up a **rig**
of exactly those agents for that run, and the rig dies when the run finishes. Several rigs can run
side by side in the same project.

`.laight/workflows/issue-cycle.yaml`:

```yaml
version: 1
id: issue-cycle
base: dev
seats:
  impl:     { runtime: claude-code, cwd: worktree, session: resume, permissions: auto, guidance: guidance/implementer.md }
  reviewer: { runtime: claude-code, cwd: worktree, session: fresh,  permissions: auto, guidance: guidance/reviewer.md }
steps:
  - { id: implement, seat: impl,     objective: "Implement the issue, open a PR. laight done handoff pr=<url>", next_hop: { on: { handoff: review } } }
  - { id: review,    seat: reviewer, objective: "Review {{ .steps.implement.out.pr }}",                      next_hop: { on: { handoff: fix } } }
  - { id: fix,       seat: impl,     objective: "Address the review on {{ .steps.implement.out.pr }}",       next_hop: { on: { handoff: verify } } }
  - { id: verify,    seat: reviewer, objective: "Verify each finding.", allowed_exits: [pass, fail],        next_hop: { on: { pass: approve, fail: fix } } }
  - { id: approve,   type: gate,     ask: "Merge {{ .steps.implement.out.pr }}?",                            next_hop: { on: { yes: merge, no: end } } }
  - { id: merge,     type: shell,    env: { PR: "{{ .steps.implement.out.pr }}" }, run: 'gh pr merge "$PR" --squash' }
loop_guards: { max_hops: 11 }
```

Parallel work uses `needs` and `matrix`, CircleCI-style:

```yaml
  - { id: build, needs: [plan], matrix: { task: "{{ .steps.plan.out.tasks }}" }, seat: dev, objective: "Implement {{ .matrix.task }}" }
  - { id: audit, needs: [plan], seat: auditor, objective: "Threat-model the plan" }
  - { id: integrate, needs: [build, audit], seat: lead, objective: "Merge the PRs and run the full suite" }
```

Agents finish a step with one command, `laight done <exit> [key=value…]`. If they forget, a hook
reminds them; if that fails too, the step fails with the reason.

## Install (planned)

```bash
brew install berni23/tap/laight     # also installs tmux
# or: go install github.com/berni23/laight/cmd/laight@latest
```

Claude Code seats need Claude Code 2.1.319 or newer: `laight run` checks before it starts.

## Use

```bash
laight init                 # scaffolds .laight/ with an issue-cycle workflow
laight validate
laight run issue-cycle      # spins up the workflow's rig and follows it live
laight attach <run> impl    # jump into an agent's terminal
laight abort <run>          # asks first, then tears down only that rig
laight run --from-failed <run>   # a red run, rerun from the step that failed
```

## When an agent needs you anyway

```yaml
permissions:
  deny: ["Bash(git push --force:*)", "Bash(terraform apply:*)"]
credentials:
  aws-dev: { check: "aws sts get-caller-identity --profile agents", login: "aws sso login --profile agents" }
```

- **Questions** (coming next, #64: `human: { mode: assume }` or `fail`): by default the agent
  will pick the most reasonable answer, record the assumption and carry on; the assumptions are
  listed in the run's report and the PR. Or the step fails, the question as its reason.
- **Permissions** are never asked mid-run: a deny rule blocks, auto mode judges the rest, and a
  request that would need a human is denied and recorded.
  A deny list is a backstop, not a fence: a rule matches a command as it is written, and a
  command has many spellings (`git -C . push --force`, `git push -fu`), so no list catches
  them all. What must never happen needs a guard outside the run too: **protect the base
  branch on your forge** (no force pushes, changes through pull requests only), and give the
  agents credentials that can't do more than the run needs.
- **Logins** happen in your terminal before the agents start, not halfway through: `laight run`
  runs every `check`, and the `login` of any that fails. A step that fails mid-run while a check
  fails says so: the run's report blames the credential, not the agent.
- **Gates** you declare still ask you; with no one around they will take their `default:` (#64).

With AWS, give the agents a profile of their own (ideally a dedicated IAM Identity Center user
with a narrow permission set), never your own SSO role: an agent with a shell can read
`~/.aws/sso/cache`, and that token reaches every role your user has. Use an `sso-session`
profile, so the CLI renews role credentials silently until the portal session ends (8 h by
default, up to 90 days, set by your admin). For no browser at all, IAM Roles Anywhere through
`credential_process`, an instance role or OIDC in CI are just a `check` with no `login`. If your
default browser isn't the one signed in to your SSO portal, use `aws sso login --no-browser`: it
prints a link and a code to open in the right one.

## Seeing what happens (coming, M4)

```bash
laight show            # opens http://127.0.0.1:<port>: runs, and each run as a CI-style pipeline
laight watch           # the same pipeline, live in the terminal
```

`laight show` will be a small read-only page served from your machine only while the command runs:
runs per project, each run's steps as a pipeline (done, running, failed, loops ×N, durations),
each step's events and agent log, and a red run's failure report: the step, the reason, the
denied requests and the assumptions made. Already today, every run writes an append-only
`events.jsonl` (steps, exits, hooks, denied requests) and a full log of every pane.

## Stability

Workflow files say `version: 1`, and one that validates keeps validating and meaning the same
in later releases. [STABILITY.md](STABILITY.md) lists what is stable (the workflow fields and
their defaults, templates, the commands) and what is still experimental (the run folder under
`~/.laight/`).

## Contributing

laight is open source under the [Apache 2.0 licence](LICENSE) and contributions are welcome:
design feedback, issues, docs and code. Start with [CONTRIBUTING.md](CONTRIBUTING.md); please
follow the [Code of Conduct](CODE_OF_CONDUCT.md). Security issues: see [SECURITY.md](SECURITY.md).

A VS Code extension, laight-vscode-ui (not public yet), will give laight a sidebar: the pipeline and the agents' terminals.
