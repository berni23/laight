package spec

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// issueCycle is the acceptance workflow of CLAUDE.md section 3.
const issueCycle = `version: 1
id: issue-cycle
summary: One issue, implemented and independently reviewed, merged into {{ .base }}.
base: dev
inputs:
  issue: { required: false, description: Issue number }
seats:
  impl:
    label: Implementer
    runtime: claude-code
    cwd: worktree
    session: resume
    permissions: auto
    guidance: guidance/implementer.md
    model: opus
    env: { GH_TOKEN: "{{ secret \"gh\" }}" }
  reviewer:
    uses: seats/reviewer.yaml
    session: fresh
steps:
  - id: implement
    seat: impl
    objective: |
      Implement issue {{ .inputs.issue }} from {{ .base }}. laight done handoff pr=<URL> issue=<N>
    allowed_exits: [handoff]
    next_hop: { on: { handoff: review } }
  - id: review
    seat: reviewer
    objective: Review {{ .steps.implement.out.pr }}.
    next_hop: { on: { handoff: fix } }
  - id: fix
    seat: impl
    objective: Address every finding on {{ .steps.implement.out.pr }}.
    next_hop: { on: { handoff: verify } }
  - id: verify
    seat: reviewer
    objective: Verify every finding.
    allowed_exits: [pass, fail]
    next_hop: { on: { pass: approve, fail: fix } }
  - id: approve
    type: gate
    ask: Merge {{ .steps.implement.out.pr }} into {{ .base }}?
    allowed_exits: [yes, no]
    next_hop: { on: { yes: merge, no: end } }
  - id: merge
    type: shell
    env: { PR: "{{ .steps.implement.out.pr }}" }
    run: gh pr merge "$PR" --squash
loop_guards: { max_hops: 11 }
timeouts: { step: 90m }
on_finish: { success: destroy, failure: keep }
`

const reviewerSeat = `label: Reviewer
runtime: claude-code
session: resume
permissions: auto
guidance: guidance/reviewer.md
`

// project writes a .laight folder with the given workflow and the shared files it uses.
func project(t *testing.T, workflow string) (dir, file string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), DirName)
	files := map[string]string{
		"workflows/issue-cycle.yaml": workflow,
		"seats/reviewer.yaml":        reviewerSeat,
		"guidance/implementer.md":    "# implementer\n",
		"guidance/reviewer.md":       "# reviewer\n",
	}
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, filepath.Join(dir, "workflows/issue-cycle.yaml")
}

func TestLoadIssueCycle(t *testing.T) {
	dir, file := project(t, issueCycle)
	w, probs := Load(dir, file)
	for _, p := range probs {
		t.Errorf("unexpected problem: %s", p)
	}
	if w == nil {
		t.Fatal("no workflow")
	}
	r := w.Seats["reviewer"]
	if r.Session != "fresh" || r.Label != "Reviewer" || r.Cwd != "worktree" {
		t.Errorf("reviewer seat = %+v, want uses: merged, inline session fresh, default cwd worktree", r)
	}
	if got := w.Step("review").AllowedExits; len(got) != 1 || got[0] != "handoff" {
		t.Errorf("review default exits = %v, want [handoff]", got)
	}
	if got := w.Step("merge").AllowedExits; len(got) != 1 || got[0] != "ok" {
		t.Errorf("merge default exits = %v, want [ok]", got)
	}
	if w.Step("approve").Type != TypeGate || w.Step("merge").Type != TypeShell || w.Step("fix").Type != TypeAgent {
		t.Error("step types not inferred")
	}
	if got := w.Step("fix").Quiet(); got != 90*time.Minute {
		t.Errorf("fix timeout = %v, want the workflow's 90m", got)
	}
	if got := w.Step("approve").Quiet(); got != 0 {
		t.Errorf("gate timeout = %v, want none: a gate is never timed", got)
	}
	if w.Seats["impl"].Env["GH_TOKEN"] == "" {
		t.Error("env lost")
	}
}

func TestLoadProblems(t *testing.T) {
	tests := []struct {
		name    string
		edit    func(string) string
		want    string // substring of one problem
		line    int    // 0: don't check
		warning bool
	}{
		{"bad yaml", func(s string) string { return s + "\n  - : :\n\t" }, "not valid YAML", 0, false},
		{"schema: unknown field", func(s string) string { return strings.Replace(s, "base: dev", "base: dev\nrig: gorg", 1) }, "rig", 5, false},
		{"schema: bad permissions", func(s string) string { return strings.Replace(s, "permissions: auto", "permissions: maybe", 1) }, "permissions", 13, false},
		// #110: `default` was renamed manual, and codex isn't built yet (#107).
		{"schema: the old default mode", func(s string) string { return strings.Replace(s, "permissions: auto", "permissions: default", 1) }, "permissions", 13, false},
		{"schema: codex runtime", func(s string) string { return strings.Replace(s, "runtime: claude-code", "runtime: codex", 1) }, "runtime", 0, false},
		{"schema: bad duration", func(s string) string { return strings.Replace(s, "step: 90m", "step: soon", 1) }, "timeouts", 0, false},
		{"unknown seat", func(s string) string {
			return strings.Replace(s, "seat: impl\n    objective: |", "seat: imp\n    objective: |", 1)
		}, `unknown seat "imp"`, 22, false},
		{"unknown route target", func(s string) string { return strings.Replace(s, "pass: approve", "pass: aprove", 1) }, `unknown step "aprove"`, 0, false},
		{"route exit not allowed", func(s string) string { return strings.Replace(s, "on: { handoff: fix }", "on: { done: fix }", 1) }, `exit "done" is not in allowed_exits`, 0, false},
		{"unreachable step", func(s string) string { return strings.Replace(s, "yes: merge", "yes: end", 1) }, "", 0, false}, // merge becomes an entry step: no error
		{"duplicate id", func(s string) string { return strings.Replace(s, "id: fix", "id: review", 1) }, "already used", 0, false},
		{"missing guidance", func(s string) string { return strings.Replace(s, "guidance/implementer.md", "guidance/nope.md", 1) }, "guidance file guidance/nope.md not found", 0, false},
		{"missing uses file", func(s string) string { return strings.Replace(s, "seats/reviewer.yaml", "seats/nope.yaml", 1) }, "can't read seats/nope.yaml", 0, false},
		{"unknown template field", func(s string) string {
			return strings.Replace(s, ".steps.implement.out.pr }}.\n", ".steps.implemnt.out.pr }}.\n", 1)
		}, `unknown step "implemnt"`, 0, false},
		{"undeclared input", func(s string) string { return strings.Replace(s, ".inputs.issue", ".inputs.number", 1) }, `no input "number"`, 0, false},
		{"bad template", func(s string) string { return strings.Replace(s, "Review {{ .steps", "Review {{ .steps }", 1) }, "bad template", 0, false},
		{"foreign template root", func(s string) string { return strings.Replace(s, "into {{ .base }}?", "into {{ .rig.base }}?", 1) }, "templates see only", 0, false},
		{"route into needs step", func(s string) string {
			return strings.Replace(s, "  - id: merge\n", "  - id: merge\n    needs: [approve]\n", 1)
		}, `step "merge" has ` + "`needs`", 0, false},
		{"field of another type", func(s string) string { return strings.Replace(s, "type: gate\n", "type: gate\n    seat: impl\n", 1) }, "`seat` doesn't belong in a gate step", 0, false},
		{"gate timeout warns", func(s string) string { return strings.Replace(s, "type: gate\n", "type: gate\n    timeout: 1h\n", 1) }, "a gate is never timed", 0, true},
		{"yolo warns", func(s string) string { return strings.Replace(s, "permissions: auto", "permissions: yolo", 1) }, "yolo", 13, true},
		{"deny rules are fine", func(s string) string {
			return strings.Replace(strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(git push --force:*)\", \"Bash(aws * delete-*)\", \"Edit(//etc/**)\", \"WebFetch(domain:x.com)\", mcp__github, mcp__github__merge_pr, mcp__claude-in-chrome__navigate, mcp__context7__resolve-library-id, mcp__github__*, Agent(Explore)] }", 1),
				"permissions: auto", "permissions: { mode: auto, deny: [\"Read(~/.ssh/**)\"] }", 1)
		}, "", 0, false},
		{"schema: seat deny is a list", func(s string) string {
			return strings.Replace(s, "permissions: auto", "permissions: { mode: auto, deny: \"Bash(rm:*)\" }", 1)
		}, "permissions", 13, false},
		{"schema: workflow permissions take no mode", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { mode: auto }", 1)
		}, "permissions", 0, false},
		{"malformed deny rule", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"git push --force\"] }", 1)
		}, "is not a permission rule", 0, false},
		{"deny rule that never matches", func(s string) string {
			return strings.Replace(s, "permissions: auto", "permissions: { mode: auto, deny: [\"Write(secrets/**)\"] }", 1)
		}, "write Edit(secrets/**)", 0, false},
		{"mcp deny rule with a specifier", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"mcp__github(merge)\"] }", 1)
		}, "an MCP rule takes no", 0, false},
		{"template in a deny rule", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(git push * {{ .base }})\"] }", 1)
		}, "deny rules are not templates", 0, false},
		{"deny every Bash call", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [Bash] }", 1)
		}, `"Bash" forbids`, 0, false},
		{"deny laight done by wildcard", func(s string) string {
			return strings.Replace(s, "permissions: auto", "permissions: { mode: auto, deny: [\"Bash(laight *)\"] }", 1)
		}, `"Bash(laight *)" forbids`, 0, false},
		{"deny laight done by prefix", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(laight done:*)\"] }", 1)
		}, `"Bash(laight done:*)" forbids`, 0, false},
		{"manual mode warns", func(s string) string {
			return strings.Replace(s, "    uses: seats/reviewer.yaml\n", "    uses: seats/reviewer.yaml\n    permissions: { mode: manual, deny: [\"Bash(rm *)\"] }\n", 1)
		}, "permissions manual", 0, true},
		{"bash :* in the middle", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(git:* push)\"] }", 1)
		}, ":* only works at the end", 0, false},
		{"cwd repo warns", func(s string) string { return strings.Replace(s, "cwd: worktree", "cwd: repo", 1) }, "share the main checkout", 0, true},
		{"unrouted exit warns", func(s string) string { return strings.Replace(s, "yes: merge, no: end", "yes: merge", 1) }, `exit "no" has no route`, 0, true},
		{"needs a gate warns", func(s string) string {
			return strings.Replace(s, "\nloop_guards:", "\n  - id: notify\n    needs: [approve]\n    type: shell\n    run: echo merged\nloop_guards:", 1)
		}, `step "notify" needs gate "approve"`, 0, true},
		{"id must match file name", func(s string) string { return strings.Replace(s, "id: issue-cycle", "id: cycle", 1) }, "must match the file name", 0, false},
		{"range body sees the element", func(s string) string {
			return strings.Replace(s, "Review {{ .steps", "Review {{ range .steps.implement.out.prs }}{{ .url }}{{ $.base }}{{ end }}{{ .steps", 1)
		}, "", 0, false},
		{"range body checks $ fields", func(s string) string {
			return strings.Replace(s, "Review {{ .steps", "Review {{ with .steps.implement.out.pr }}{{ $.nope }}{{ end }}{{ .steps", 1)
		}, ".nope: templates see only", 0, false},
		{"workflow env template", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\nenv: { X: \"{{ .nope }}\" }", 1)
		}, ".nope: templates see only", 0, false},
		{"absolute guidance", func(s string) string { return strings.Replace(s, "guidance/implementer.md", "/etc/hosts", 1) }, "must be a path inside .laight/", 0, false},
		{"seat named engine", func(s string) string {
			return strings.Replace(strings.ReplaceAll(s, "seat: impl\n", "seat: engine\n"), "  impl:\n", "  engine:\n", 1)
		}, `seat name "engine" is reserved`, 0, false},
		{"secret in an objective", func(s string) string {
			return strings.Replace(s, "Review {{ .steps", `Review {{ secret "gh" }} {{ .steps`, 1)
		}, "`secret` is only allowed in `env`", 0, false},
		{"guidance outside .laight", func(s string) string { return strings.Replace(s, "guidance/implementer.md", "../README.md", 1) }, "must be a path inside .laight/", 0, false},
		{"env on an agent step", func(s string) string {
			return strings.Replace(s, "objective: Verify every finding.\n", "objective: Verify every finding.\n    env: { X: y }\n", 1)
		}, "`env` is only for shell steps", 0, false},
		{"env on a gate", func(s string) string { return strings.Replace(s, "type: gate\n", "type: gate\n    env: { X: y }\n", 1) }, "`env` is only for shell steps", 0, false},
		{"secret in shell env", func(s string) string {
			return strings.Replace(s, `env: { PR: "{{ .steps.implement.out.pr }}" }`, `env: { PR: "{{ .steps.implement.out.pr }}", GH_TOKEN: '{{ secret "gh" }}' }`, 1)
		}, "", 0, false},
		// A secret's name is a literal, so the preflight can read it before the rig starts (#48).
		{"secret named by an expression", func(s string) string {
			return strings.Replace(s, `{{ secret \"gh\" }}`, `{{ secret (print \"g\" \"h\") }}`, 1)
		}, "`secret` takes its name as a literal", 0, false},
		{"secret named by an input", func(s string) string {
			return strings.Replace(s, `{{ secret \"gh\" }}`, `{{ secret .inputs.issue }}`, 1)
		}, "`secret` takes its name as a literal", 0, false},
		{"secret name piped in", func(s string) string {
			return strings.Replace(s, `{{ secret \"gh\" }}`, `{{ \"gh\" | secret }}`, 1)
		}, "`secret` takes its name as a literal", 0, false},
		{"secret in a branch", func(s string) string {
			return strings.Replace(s, `{{ secret \"gh\" }}`, `{{ if .inputs.issue }}{{ secret (print \"gh\") }}{{ end }}`, 1)
		}, "`secret` takes its name as a literal", 0, false},
		{"literal secret, piped on", func(s string) string {
			return strings.Replace(s, `{{ secret \"gh\" }}`, "{{ if .inputs.issue }}{{ secret `gh` | printf \\\"%s\\\" }}{{ end }}", 1)
		}, "", 0, false},
		// An agent's output runs as code in sh -c: it goes through env (#41).
		{"agent output in run", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, "gh pr merge {{ .steps.implement.out.pr }}", 1)
		}, "a step's output is an agent's text, which `run:` would execute", 0, false},
		{"agent output in run through index", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, `gh pr merge {{ index .steps "implement" }}`, 1)
		}, "a step's output is an agent's text, which `run:` would execute: name one output (.steps.<id>.out.<key>)", 0, false},
		{"whole step in run", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, "gh pr merge {{ .steps.implement }}", 1)
		}, ".steps.implement: a step's output is an agent's text, which `run:` would execute: name one output", 0, false},
		{"all steps in run", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, "gh pr merge {{ .steps }}", 1)
		}, ".steps: a step's output is an agent's text, which `run:` would execute: name one output", 0, false},
		{"unknown step in run", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, "gh pr merge {{ .steps.nope.out.x }}", 1)
		}, `.steps.nope.out.x: unknown step "nope"`, 0, false},
		{"whole data in run through a variable", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, "gh pr merge {{ with $x := . }}{{ $x.steps }}{{ end }}", 1)
		}, "`run:` can't use the whole template data", 0, false},
		{"whole data in run through template", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, `gh pr merge {{ define "t" }}{{ .steps.implement.out.pr }}{{ end }}{{ template "t" . }}`, 1)
		}, "`run:` can't use the whole template data", 0, false},
		{"output code in run", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, `gh pr merge "$PR" {{ .steps.merge.out.code }}`, 1)
		}, ".steps.merge.out.code: a step's output is an agent's text", 0, false},
		{"agent output in run through $", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, "gh pr merge {{ with .base }}{{ $.steps.implement.out.pr }}{{ end }}", 1)
		}, "a step's output is an agent's text", 0, false},
		{"whole data in run", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, `gh pr merge {{ index . "steps" }}`, 1)
		}, "`run:` can't use the whole template data", 0, false},
		{"whole data in run through $", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, "gh pr merge {{ printf `%v` $ }}", 1)
		}, "`run:` can't use the whole template data", 0, false},
		{"exits, base and run in run are fine", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, `gh pr merge "$PR" {{ .steps.verify.exit }} {{ .base }} {{ .run.id }}`, 1)
		}, "", 0, false},
		// Inputs come from outside the workflow: they go through env too.
		{"input in run", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, `gh pr merge "$PR" {{ .inputs.issue }}`, 1)
		}, ".inputs.issue: an input is text from outside the workflow, which `run:` would execute: pass it through `env`", 0, false},
		{"all inputs in run", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, `gh pr merge "$PR" {{ index .inputs "issue" }}`, 1)
		}, ".inputs: an input is text from outside the workflow, which `run:` would execute: name one input", 0, false},
		{"undeclared input in run", func(s string) string {
			return strings.Replace(s, `gh pr merge "$PR"`, `gh pr merge "$PR" {{ .inputs.nope }}`, 1)
		}, `.inputs.nope: no input "nope" is declared`, 0, false},
		{"secret in run", func(s string) string { return strings.Replace(s, "--squash", `--squash {{ secret "gh" }}`, 1) }, "`secret` is only allowed in `env`", 0, false},
		{"shell exit not allowed", func(s string) string {
			return strings.Replace(s, "--squash\n", "--squash\n    exits: { \"3\": retry }\n    allowed_exits: [ok]\n", 1)
		}, `exit "retry" is not in allowed_exits`, 0, false},
		{"shell exit code with a leading zero", func(s string) string {
			return strings.Replace(s, "--squash\n", "--squash\n    exits: { \"03\": retry }\n    next_hop: { on: { retry: merge, ok: end } }\n", 1)
		}, `'03' does not match pattern`, 0, false},
		{"shell exit code out of range", func(s string) string {
			return strings.Replace(s, "--squash\n", "--squash\n    exits: { \"256\": retry }\n    next_hop: { on: { retry: merge, ok: end } }\n", 1)
		}, `'256' does not match pattern`, 0, false},
		{"shell exits default allowed", func(s string) string {
			return strings.Replace(s, "--squash\n", "--squash\n    exits: { \"3\": retry }\n    next_hop: { on: { retry: merge, ok: end } }\n", 1)
		}, "", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, file := project(t, tt.edit(issueCycle))
			_, probs := Load(dir, file)
			if tt.want == "" {
				if HasErrors(probs) {
					t.Errorf("unexpected errors: %v", probs)
				}
				return
			}
			for _, p := range probs {
				if strings.Contains(p.String(), tt.want) {
					if (p.Severity == Warning) != tt.warning {
						t.Errorf("%s: severity %s", p, p.Severity)
					}
					if tt.line != 0 && p.Line != tt.line {
						t.Errorf("%s: line %d, want %d", p, p.Line, tt.line)
					}
					return
				}
			}
			t.Errorf("no problem containing %q; got %v", tt.want, probs)
		})
	}
}

// TestPermissionChecks pins checks that must fire for some seats and stay quiet for others.
func TestPermissionChecks(t *testing.T) {
	shellSeat := "  sh:\n    runtime: shell\n    command: bash\n"
	tests := []struct {
		name    string
		edit    func(string) string
		want    string // substring of one problem; "" = none expected
		notWant string // substring no problem may contain
	}{
		// #78 review 1: every exit a seat can take, not only handoff.
		{"workflow rule forbids another exit", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(laight done pass*)\"] }", 1)
		}, "forbids `laight done pass`", ""},
		{"workflow rule forbids failed", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(laight done failed:*)\"] }", 1)
		}, "forbids `laight done failed`", ""},
		{"rule forbids an exit with outputs", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(laight done handoff *)\"] }", 1)
		}, "forbids `laight done handoff`", ""},
		{"seat rule on an exit only another seat takes", func(s string) string {
			return strings.Replace(s, "permissions: auto", "permissions: { mode: auto, deny: [\"Bash(laight done pass*)\"] }", 1)
		}, "", "forbids"},
		{"seat rule on an exit its own step takes", func(s string) string {
			return strings.Replace(s, "    uses: seats/reviewer.yaml\n", "    uses: seats/reviewer.yaml\n    permissions: { mode: auto, deny: [\"Bash(laight done pass*)\"] }\n", 1)
		}, "forbids `laight done pass`", ""},
		// #79 review 1: a rule on a real output key, not only on every output.
		{"rule on an output key", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(laight done handoff pr=*)\"] }", 1)
		}, "forbids `laight done handoff`", ""},
		{"rule on one exact call", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(laight done handoff pr=x)\"] }", 1)
		}, "forbids `laight done handoff`", ""},
		{"rule starting with a wildcard stays quiet", func(s string) string {
			return strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(* --force)\", \"Bash(laight done passed*)\"] }", 1)
		}, "", "forbids"},
		// #79 review 2: a seat that runs no claude-code agent step has no exit to guard.
		{"shell seat denying failed", func(s string) string {
			return strings.Replace(s, "seats:\n", "seats:\n"+shellSeat+"    permissions: { mode: auto, deny: [\"Bash(laight done failed)\"] }\n", 1)
		}, "can't enforce a deny list", "forbids"},
		// #74: a map without a mode, or no permissions at all, is auto mode: nothing to warn about.
		{"empty permissions map stays quiet", func(s string) string {
			return strings.Replace(s, "permissions: auto", "permissions: {}", 1)
		}, "", "permissions manual"},
		{"empty deny list without a mode stays quiet", func(s string) string {
			return strings.Replace(s, "permissions: auto", "permissions: { deny: [] }", 1)
		}, "", "permissions manual"},
		{"omitted permissions stay quiet", func(s string) string {
			return strings.Replace(s, "    permissions: auto\n", "", 1)
		}, "", "permissions manual"},
		{"plain manual warns", func(s string) string {
			return strings.Replace(s, "permissions: auto", "permissions: manual", 1)
		}, "permissions manual", ""},
		// #78 review 3: claude-code advice stays off other runtimes.
		{"shell seat in manual mode", func(s string) string {
			return strings.Replace(s, "seats:\n", "seats:\n"+shellSeat+"    permissions: { mode: manual, deny: [\"Bash(rm *)\"] }\n", 1)
		}, "can't enforce a deny list", "permissions manual"},
		{"shell seat with yolo", func(s string) string {
			return strings.Replace(s, "seats:\n", "seats:\n"+shellSeat+"    permissions: yolo\n", 1)
		}, "can't enforce permissions yolo", "runs every command unasked"},
		// #106: what a runtime can't enforce is rejected, not ignored; `none` says so.
		{"shell seat alone", func(s string) string {
			return strings.Replace(s, "seats:\n", "seats:\n"+shellSeat, 1)
		}, "", "enforce"},
		{"shell seat with none", func(s string) string {
			return strings.Replace(s, "seats:\n", "seats:\n"+shellSeat+"    permissions: none\n", 1)
		}, "", "enforce"},
		{"workflow deny list reaches a shell seat", func(s string) string {
			s = strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(rm *)\"] }", 1)
			return strings.Replace(s, "seats:\n", "seats:\n"+shellSeat, 1)
		}, "seats.sh: the workflow's deny list can't be enforced on this seat (runtime shell)", ""},
		{"workflow deny list, shell seat says none", func(s string) string {
			s = strings.Replace(s, "base: dev", "base: dev\npermissions: { deny: [\"Bash(rm *)\"] }", 1)
			return strings.Replace(s, "seats:\n", "seats:\n"+shellSeat+"    permissions: none\n", 1)
		}, "", "enforce"},
		{"claude-code seat with none", func(s string) string {
			return strings.Replace(s, "permissions: auto", "permissions: none", 1)
		}, "permissions none is for a runtime that enforces no permissions", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			edited := tt.edit(issueCycle)
			if edited == issueCycle {
				t.Fatal("the edit changed nothing")
			}
			dir, file := project(t, edited)
			_, probs := Load(dir, file)
			found := tt.want == ""
			for _, p := range probs {
				if tt.want != "" && strings.Contains(p.String(), tt.want) {
					found = true
				}
				if tt.notWant != "" && strings.Contains(p.String(), tt.notWant) {
					t.Errorf("unexpected problem: %s", p)
				}
			}
			if !found {
				t.Errorf("no problem containing %q; got %v", tt.want, probs)
			}
		})
	}
}

const parallel = `version: 1
id: issue-cycle
seats:
  lead: { runtime: shell, command: bash }
  dev: { runtime: shell, command: bash }
steps:
  - id: plan
    seat: lead
    objective: plan
  - id: build
    needs: [plan]
    matrix: { task: "{{ .steps.plan.out.tasks }}" }
    seat: dev
    objective: Implement {{ .matrix.task }}
  - id: integrate
    needs: [build]
    seat: lead
    objective: integrate
`

func TestParallel(t *testing.T) {
	dir, file := project(t, parallel)
	w, probs := Load(dir, file)
	if HasErrors(probs) {
		t.Fatalf("problems: %v", probs)
	}
	if got := w.Step("build").MaxParallel; got != DefaultMaxParallel {
		t.Errorf("max_parallel = %d, want default %d", got, DefaultMaxParallel)
	}

	bad := map[string]string{
		"needs cycle":         strings.Replace(parallel, "needs: [plan]", "needs: [plan, integrate]", 1),
		"matrix step routes":  strings.Replace(parallel, "objective: Implement {{ .matrix.task }}", "objective: x\n    next_hop: { on: { handoff: integrate } }", 1),
		"matrix outside":      strings.Replace(parallel, "objective: integrate", "objective: '{{ .matrix.task }}'", 1),
		"unknown needs":       strings.Replace(parallel, "needs: [build]", "needs: [biuld]", 1),
		"max_parallel alone":  strings.Replace(parallel, "objective: integrate", "objective: integrate\n    max_parallel: 2", 1),
		"shell without cmd":   strings.Replace(parallel, "lead: { runtime: shell, command: bash }", "lead: { runtime: shell }", 1),
		"no entry (all need)": strings.Replace(parallel, "objective: plan", "objective: plan\n    needs: [integrate]", 1),
	}
	for name, src := range bad {
		t.Run(name, func(t *testing.T) {
			dir, file := project(t, src)
			if _, probs := Load(dir, file); !HasErrors(probs) {
				t.Errorf("no error; problems: %v", probs)
			}
		})
	}
}

// The matrix errors say what to do instead.
func TestMatrixErrors(t *testing.T) {
	bad := map[string]struct{ src, msg string }{
		"gate with a matrix": {strings.Replace(parallel, "objective: integrate", "objective: integrate\n  - { id: ok, type: gate, ask: Go, needs: [plan], matrix: { k: [1, 2] } }", 1),
			"a gate can't have a matrix"},
		"matrix reads .matrix": {strings.Replace(parallel, `task: "{{ .steps.plan.out.tasks }}"`, `task: "{{ .matrix.task }}"`, 1),
			"a matrix value can't use .matrix"},
		"out key of a matrix step": {strings.Replace(parallel, "objective: integrate", "objective: '{{ .steps.build.out.pr }}'", 1),
			"a matrix step's .out is a list, one per copy: use {{ range .steps.build.out }}{{ .pr }}{{ end }}"},
		"matrix seat in the main checkout": {strings.Replace(parallel, "dev: { runtime: shell, command: bash }", "dev: { runtime: shell, command: bash, cwd: repo }", 1),
			"each matrix copy needs its own worktree: seat dev has cwd repo"},
		"matrix seat in a folder": {strings.Replace(parallel, "dev: { runtime: shell, command: bash }", "dev: { runtime: shell, command: bash, cwd: . }", 1),
			"each matrix copy needs its own worktree: seat dev has cwd ."},
		"literal matrix over the cap": {strings.Replace(parallel, `task: "{{ .steps.plan.out.tasks }}"`, `task: [1, 2, 3, 4, 5, 6], b: [1, 2, 3, 4, 5, 6]`, 1),
			"matrix makes more than 32 copies"},
		"rendered matrix value in run": {strings.Replace(parallel, "objective: integrate\n", "objective: integrate\n  - { id: ship, needs: [plan], matrix: { task: \"{{ .steps.plan.out.tasks }}\", n: [1] }, run: 'echo {{ .matrix.n }} {{ .matrix.task }}' }\n", 1),
			".matrix.task: this matrix value is rendered from a template"},
		"whole matrix in run": {strings.Replace(parallel, "objective: integrate\n", "objective: integrate\n  - { id: ship, needs: [plan], matrix: { task: \"{{ .steps.plan.out.tasks }}\" }, run: 'echo {{ .matrix }}' }\n", 1),
			".matrix: a matrix value is rendered from a template"},
		"matrix out key in run": {strings.Replace(parallel, "objective: integrate\n", "objective: integrate\n  - { id: ship, needs: [build], run: 'echo {{ .steps.build.out.pr }}' }\n", 1),
			"a matrix step's .out is a list, one per copy"},
	}
	for name, c := range bad {
		t.Run(name, func(t *testing.T) {
			dir, file := project(t, c.src)
			_, probs := Load(dir, file)
			if !strings.Contains(fmt.Sprint(probs), c.msg) {
				t.Errorf("want %q; problems: %v", c.msg, probs)
			}
		})
	}
	// Ranging over the list is the way, and is fine.
	dir, file := project(t, strings.Replace(parallel, "objective: integrate", "objective: '{{ range .steps.build.out }}{{ .pr }}{{ end }}'", 1))
	if _, probs := Load(dir, file); HasErrors(probs) {
		t.Errorf("range: %v", probs)
	}
	// In run:, a literal matrix value is the workflow's own, and a rendered one goes through env.
	dir, file = project(t, strings.Replace(parallel, "objective: integrate\n", "objective: integrate\n  - { id: ship, needs: [plan], matrix: { task: \"{{ .steps.plan.out.tasks }}\", n: [1] }, env: { T: \"{{ .matrix.task }}\" }, run: 'echo {{ .matrix.n }} \"$T\"' }\n", 1))
	if _, probs := Load(dir, file); HasErrors(probs) {
		t.Errorf("matrix in run: %v", probs)
	}
	// .matrix whole counts as every value: all literal, it is fine; so are a matrix step's exits.
	dir, file = project(t, strings.Replace(parallel, "objective: integrate\n", "objective: integrate\n  - { id: ship, needs: [build], matrix: { n: [1, 2] }, run: 'echo {{ .matrix }} {{ index .matrix \"n\" }} {{ .steps.build.exit }}' }\n", 1))
	if _, probs := Load(dir, file); HasErrors(probs) {
		t.Errorf("literal matrix in run: %v", probs)
	}
}

func TestCopies(t *testing.T) {
	data := map[string]any{
		"inputs": map[string]any{"list": `["x", 2]`, "word": "nope", "trail": `["a","b"] oops`, "two": `["a"] ["c"]`, "bracket": `["a"] ]`},
		"steps":  map[string]any{"plan": map[string]any{"out": map[string]any{"tasks": []any{"a", "b"}, "n": json.Number("3"), "deep": []any{[]any{"a"}}}}},
	}
	good := []struct {
		matrix map[string]any
		want   string
	}{
		{map[string]any{"os": []any{"linux", "mac"}, "go": []any{json.Number("1"), json.Number("2")}},
			"[map[go:1 os:linux] map[go:1 os:mac] map[go:2 os:linux] map[go:2 os:mac]]"},
		{map[string]any{"task": "{{ .steps.plan.out.tasks }}"}, "[map[task:a] map[task:b]]"},
		{map[string]any{"task": " {{ .inputs.list }}\n"}, "[map[task:x] map[task:2]]"},
		{map[string]any{"task": `["{{ .inputs.word }}", "b"]`}, "[map[task:nope] map[task:b]]"},
	}
	for _, c := range good {
		got, err := Copies(&Step{ID: "s", Matrix: c.matrix}, data)
		if err != nil || fmt.Sprint(got) != c.want {
			t.Errorf("Copies(%v) = %v, %v; want %s", c.matrix, got, err, c.want)
		}
	}
	bad := map[string]any{
		"empty":       []any{},
		"not a list":  "{{ .steps.plan.out.n }}",
		"not JSON":    "{{ .inputs.word }}",
		"non-scalar":  "{{ .steps.plan.out.deep }}",
		"missing key": "{{ .steps.plan.out.nope }}",
		"trailing":    "{{ .inputs.trail }}",
		"two values":  "{{ .inputs.two }}",
		"stray ]":     "{{ .inputs.bracket }}",
	}
	for name, v := range bad {
		if got, err := Copies(&Step{ID: "s", Matrix: map[string]any{"k": v}}, data); err == nil {
			t.Errorf("%s: no error, got %v", name, got)
		}
	}
	big := make([]any, 6)
	for i := range big {
		big[i] = i
	}
	if _, err := Copies(&Step{ID: "s", Matrix: map[string]any{"a": big, "b": big}}, data); err == nil || !strings.Contains(err.Error(), "more than 32 copies") {
		t.Errorf("36 copies: %v", err)
	}
}

func TestFindProject(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(filepath.Join(root, DirName, "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, DirName, "workflows", "x.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := FindProject(deep)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := filepath.EvalSymlinks(root); p.Root != root && p.Root != want {
		t.Errorf("root = %s, want %s", p.Root, root)
	}
	if f, err := p.WorkflowFile("x"); err != nil || filepath.Base(f) != "x.yaml" {
		t.Errorf("WorkflowFile(x) = %q, %v", f, err)
	}
	if _, err := p.WorkflowFile("y"); err == nil || !strings.Contains(err.Error(), "workflows: x") {
		t.Errorf("WorkflowFile(y) error = %v, want it to list x", err)
	}
	if _, err := FindProject(t.TempDir()); err != ErrNoProject {
		t.Errorf("FindProject(empty) = %v, want ErrNoProject", err)
	}
}

func TestShellExitsRemapZero(t *testing.T) {
	dir, file := project(t, strings.Replace(issueCycle, "    run: gh pr merge", "    exits: { 0: merged, 1: conflict }\n    run: gh pr merge", 1))
	w, probs := Load(dir, file)
	if HasErrors(probs) {
		t.Fatal(probs)
	}
	if got := w.Step("merge").AllowedExits; strings.Join(got, ",") != "merged,conflict" {
		t.Errorf("merge exits = %v, want [merged conflict]: code 0 never gives ok", got)
	}
}

// Problems on one line (a flow-style next_hop) come out in the same order every time.
func TestProblemOrderStable(t *testing.T) {
	dir, file := project(t, strings.Replace(issueCycle, "on: { handoff: fix }", "on: { zz: fix, mm: fix, aa: fix }", 1))
	var first string
	for i := 0; i < 20; i++ {
		_, probs := Load(dir, file)
		got := fmt.Sprint(probs)
		if i == 0 {
			first = got
		} else if got != first {
			t.Fatalf("order changed:\n%s\n%s", first, got)
		}
	}
	if a, z := strings.Index(first, `"aa"`), strings.Index(first, `"zz"`); a < 0 || a > z {
		t.Errorf("want aa before zz: %s", first)
	}
}

// An unquoted integer in env reaches the command exactly, even above 2^53 (#44).
func TestEnvNumbersExact(t *testing.T) {
	src := strings.Replace(issueCycle, "on_finish:", "env: { RECORD_ID: 9007199254740993, PORT: 8080, DEBUG: true, SMALL: 0.0000001, HUGE: 1000000000000000000000, HALF: 0.5 }\non_finish:", 1)
	src = strings.Replace(src, `env: { GH_TOKEN: "{{ secret \"gh\" }}" }`, `env: { GH_TOKEN: "{{ secret \"gh\" }}", BIG: 123456789012345678 }`, 1)
	src = strings.Replace(src, `env: { PR: "{{ .steps.implement.out.pr }}" }`, `env: { PR: "{{ .steps.implement.out.pr }}", RECORD_ID: 9007199254740993 }`, 1)
	dir, file := project(t, src)
	w, probs := Load(dir, file)
	for _, p := range probs {
		t.Errorf("unexpected problem: %s", p)
	}
	if w == nil {
		t.Fatal("no workflow")
	}
	for _, c := range []struct{ where, got, want string }{
		{"workflow RECORD_ID", w.Env["RECORD_ID"], "9007199254740993"},
		{"workflow PORT", w.Env["PORT"], "8080"},
		{"workflow DEBUG", w.Env["DEBUG"], "true"},
		{"workflow SMALL", w.Env["SMALL"], "0.0000001"},
		{"workflow HUGE", w.Env["HUGE"], "1000000000000000000000"},
		{"workflow HALF", w.Env["HALF"], "0.5"},
		{"seat BIG", w.Seats["impl"].Env["BIG"], "123456789012345678"},
		{"step RECORD_ID", w.Step("merge").Env["RECORD_ID"], "9007199254740993"},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.where, c.got, c.want)
		}
	}
}

// An unquoted env value YAML rewrites before laight sees it (0x1F is 31) gets a warning that
// says to quote it, in the workflow and in a shared seat file; one passed on as written doesn't (#44).
func TestEnvRewrittenWarns(t *testing.T) {
	cases := []struct {
		yaml string // the env value
		warn string // the value it is passed on as, quoted in the warning; "" = no warning
	}{
		{"0x1F", `"31"`},
		{"0o17", `"15"`},
		{"1_000", `"1000"`},
		{"1.10", `"1.1"`},
		{"1e3", `"1000"`},
		{"+5", `"5"`},
		{"True", `"true"`},
		{"2024-01-01", `"2024-01-01T00:00:00Z"`},
		{"99999999999999999999", `"100000000000000000000"`},
		{"*mask", `"31"`}, // an alias of a value outside env
		{"9007199254740993", ""},
		{"-5", ""},
		{"0.0000001", ""},
		{"1000000000000000000000", ""},
		{"true", ""},
		{"yes", ""},
		{`"0x1F"`, ""},
		{"!!str 0x1F", ""},
	}
	src := strings.Replace(issueCycle, "max_hops: 11", "max_hops: &mask 0x1F", 1)
	env := "env:\n"
	for i, c := range cases {
		env += fmt.Sprintf("  V%d: %s\n", i, c.yaml)
	}
	src = strings.Replace(src, "on_finish:", env+"on_finish:", 1)
	dir, file := project(t, src)
	w, probs := Load(dir, file)
	if w == nil {
		t.Fatalf("no workflow: %v", probs)
	}
	got := map[string]Problem{}
	for _, p := range probs {
		got[strings.Join(p.Path, ".")] = p
	}
	for i, c := range cases {
		p, warned := got[fmt.Sprintf("env.V%d", i)]
		delete(got, fmt.Sprintf("env.V%d", i))
		switch {
		case c.warn == "" && warned:
			t.Errorf("%s: unexpected %s", c.yaml, p)
		case c.warn != "" && !warned:
			t.Errorf("%s: no warning (passed on as %q)", c.yaml, w.Env[fmt.Sprintf("V%d", i)])
		case warned && (p.Severity != Warning || p.Line == 0 || !strings.Contains(p.Msg, c.warn) || !strings.Contains(p.Msg, "quote it")):
			t.Errorf("%s: want a warning with a line, %s and \"quote it\": %s", c.yaml, c.warn, p)
		}
	}
	for _, p := range got {
		t.Errorf("unexpected problem: %s", p)
	}
}

// A shared seat file's env warns in that file, passes integers through `uses:` exactly, and
// doesn't warn for a seat whose own env replaces it (#44).
func TestSharedSeatEnv(t *testing.T) {
	shared := reviewerSeat + "env: { RATE: +5, BIG: 9007199254740993 }\n"
	for _, c := range []struct {
		name, seatEnv string
		warn          bool
	}{
		{"shared env", "", true},
		{"own env", "    env: { RATE: \"5\" }\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := strings.Replace(issueCycle, "    uses: seats/reviewer.yaml\n", "    uses: seats/reviewer.yaml\n"+c.seatEnv, 1)
			dir, file := project(t, src)
			path := filepath.Join(dir, "seats/reviewer.yaml")
			if err := os.WriteFile(path, []byte(shared), 0o644); err != nil {
				t.Fatal(err)
			}
			w, probs := Load(dir, file)
			if w == nil {
				t.Fatalf("no workflow: %v", probs)
			}
			warned := false
			for _, p := range probs {
				if p.File == path && strings.Join(p.Path, ".") == "env.RATE" && p.Line > 0 && strings.Contains(p.Msg, "quote it") {
					warned = true
				} else {
					t.Errorf("unexpected problem: %s", p)
				}
			}
			if warned != c.warn {
				t.Errorf("warned about RATE = %v, want %v", warned, c.warn)
			}
			if !c.warn {
				return
			}
			if got := w.Seats["reviewer"].Env["BIG"]; got != "9007199254740993" {
				t.Errorf("BIG = %q, want 9007199254740993", got)
			}
		})
	}
}

// A shared seat file used by two seats reports each of its problems once (#44 review).
func TestSharedSeatProblemsOnce(t *testing.T) {
	src := strings.Replace(issueCycle, "\nsteps:", "\n  second:\n    uses: seats/reviewer.yaml\nsteps:", 1)
	for name, shared := range map[string]string{
		"env warning":  reviewerSeat + "env: { RATE: +5 }\n",
		"schema error": reviewerSeat + "bogus: 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir, file := project(t, src)
			if err := os.WriteFile(filepath.Join(dir, "seats/reviewer.yaml"), []byte(shared), 0o644); err != nil {
				t.Fatal(err)
			}
			_, probs := Load(dir, file)
			n := 0
			for _, p := range probs {
				if strings.HasSuffix(p.File, "reviewer.yaml") {
					n++
				}
			}
			if n != 1 {
				t.Errorf("want 1 problem in the shared file, got %d: %v", n, probs)
			}
		})
	}
}

// With no timeout anywhere a step gets the default, so a hung step ends the run (#110);
// `timeouts.step: 0s` means never timed, a step's own timeout still wins, a gate is never timed.
func TestStepTimeoutDefault(t *testing.T) {
	load := func(timeouts string) *Workflow {
		t.Helper()
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "workflows"), 0o755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "workflows", "t.yaml")
		body := "version: 1\nid: t\n" + timeouts + `steps:
  - id: a
    run: "true"
    next_hop: { on: { ok: b } }
  - id: b
    run: "true"
    timeout: 2m
    next_hop: { on: { ok: g } }
  - id: g
    type: gate
    ask: Go on?
`
		if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		w, probs := Load(dir, file)
		if len(probs) > 0 {
			t.Fatalf("problems: %v", probs)
		}
		return w
	}
	for _, tt := range []struct {
		timeouts string
		a        time.Duration
	}{
		{"", 90 * time.Minute},
		{"timeouts: {}\n", 90 * time.Minute},
		{"timeouts: { step: 0s }\n", 0},
		{"timeouts: { step: 5m }\n", 5 * time.Minute},
	} {
		w := load(tt.timeouts)
		if a, b, g := w.Step("a").Quiet(), w.Step("b").Quiet(), w.Step("g").Quiet(); a != tt.a || b != 2*time.Minute || g != 0 {
			t.Errorf("%q: a %v (want %v), b %v, gate %v", tt.timeouts, a, tt.a, b, g)
		}
	}
}

// An explicit `timeout: 0s` opts a step out of timeouts.step; leaving it out inherits it, and
// the snapshot in run.json reads back the same.
func TestStepTimeoutOptOut(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "workflows", "t.yaml")
	if err := os.WriteFile(file, []byte(`version: 1
id: t
timeouts: { step: 5m }
steps:
  - id: a
    run: "true"
    next_hop: { on: { ok: b } }
  - id: b
    run: "true"
    timeout: 0s
`), 0o644); err != nil {
		t.Fatal(err)
	}
	w, probs := Load(dir, file)
	if len(probs) > 0 {
		t.Fatalf("problems: %v", probs)
	}
	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	var back Workflow
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	for _, x := range []*Workflow{w, &back} {
		if a, b := x.Step("a").Quiet(), x.Step("b").Quiet(); a != 5*time.Minute || b != 0 || x.Step("b").Timeout == nil {
			t.Errorf("a %v, b %v (%v)", a, b, x.Step("b").Timeout)
		}
	}
}

// compact belongs to agent steps whose seat keeps a Claude conversation to compact.
func TestCompact(t *testing.T) {
	fix := "objective: Address every finding on {{ .steps.implement.out.pr }}.\n    compact: true"
	ok := strings.Replace(issueCycle, "objective: Address every finding on {{ .steps.implement.out.pr }}.", fix, 1)
	dir, file := project(t, ok)
	if w, probs := Load(dir, file); HasErrors(probs) || !w.Step("fix").Compact {
		t.Fatalf("problems: %v", probs)
	}
	bad := map[string]struct{ src, msg string }{
		"fresh seat": {strings.Replace(issueCycle, "objective: Verify every finding.", "objective: Verify every finding.\n    compact: true", 1),
			"`compact` needs a seat with session: resume: seat reviewer is fresh"},
		"shell seat": {strings.Replace(strings.Replace(ok, "runtime: claude-code\n    cwd: worktree", "runtime: shell\n    command: bash\n    cwd: worktree", 1), "    guidance: guidance/implementer.md\n", "", 1),
			"`compact` needs a claude-code seat: seat impl runs shell"},
		"shell step": {strings.Replace(issueCycle, "--squash", "--squash\n    compact: true", 1),
			"`compact` doesn't belong in a shell step"},
	}
	for name, c := range bad {
		t.Run(name, func(t *testing.T) {
			dir, file := project(t, c.src)
			if _, probs := Load(dir, file); !strings.Contains(fmt.Sprint(probs), c.msg) {
				t.Errorf("want %q; problems: %v", c.msg, probs)
			}
		})
	}
}

// The repo's own workflow (.laight/workflows/issue-cycle.yaml) validates, and its merge step
// renders whether or not the implementer reported an issue: a key it left out must not hold a
// run a human already approved.
func TestOwnIssueCycle(t *testing.T) {
	dir := filepath.Join("..", "..", DirName)
	w, probs := Load(dir, filepath.Join(dir, "workflows", "issue-cycle.yaml"))
	if HasErrors(probs) {
		t.Fatalf("problems: %v", probs)
	}
	merge := w.Step("merge")
	for _, c := range []struct {
		out   map[string]any
		issue string
	}{
		{map[string]any{"pr": "https://x/pull/1"}, ""},
		{map[string]any{"pr": "https://x/pull/1", "issue": ""}, ""},
		{map[string]any{"pr": "https://x/pull/1", "issue": float64(34)}, "34"},
	} {
		data := map[string]any{"base": w.Base, "steps": map[string]any{"pickup": map[string]any{"exit": "handoff", "out": c.out}}}
		got, err := Render("merge.env.ISSUE", merge.Env["ISSUE"], data)
		if err != nil || got != c.issue {
			t.Errorf("out %v: ISSUE = %q, %v; want %q", c.out, got, err, c.issue)
		}
		if got, err := Render("merge.env.PR", merge.Env["PR"], data); err != nil || got != "https://x/pull/1" {
			t.Errorf("out %v: PR = %q, %v", c.out, got, err)
		}
	}
}

// A seat's deny rules are the workflow's, then its own, each once. A seat's `permissions`
// replaces a shared seat's whole, deny list included, as env does. The run.json snapshot reads
// back the same, and so does an older one, which wrote the mode as a plain string.
func TestDeny(t *testing.T) {
	src := strings.Replace(issueCycle, "base: dev", `base: dev
permissions: { deny: ["Bash(git push --force:*)", "mcp__github"] }`, 1)
	src = strings.Replace(src, "permissions: auto", `permissions: { mode: auto, deny: ["mcp__github", "Bash(terraform apply:*)"] }`, 1)
	src = strings.Replace(src, "    uses: seats/reviewer.yaml\n", "    uses: seats/reviewer.yaml\n    permissions: yolo\n", 1)
	dir, file := project(t, src)
	if err := os.WriteFile(filepath.Join(dir, "seats/reviewer.yaml"), []byte(strings.Replace(reviewerSeat, "permissions: auto", "permissions: { mode: auto, deny: [Read(~/.ssh/**)] }", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	w, probs := Load(dir, file)
	if w == nil || HasErrors(probs) {
		t.Fatalf("load: %v", probs)
	}
	impl, rev := w.Seats["impl"], w.Seats["reviewer"]
	if got := w.Deny(impl); !slices.Equal(got, []string{"Bash(git push --force:*)", "mcp__github", "Bash(terraform apply:*)"}) {
		t.Errorf("impl deny = %q", got)
	}
	if rev.Permissions.Mode != "yolo" || !slices.Equal(w.Deny(rev), w.Permissions.Deny) {
		t.Errorf("reviewer permissions = %+v, deny %q: the shared seat's deny list should be replaced", rev.Permissions, w.Deny(rev))
	}
	if impl.Permissions.Mode != "auto" {
		t.Errorf("impl mode %q", impl.Permissions.Mode)
	}

	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	var back Workflow
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(back.Deny(back.Seats["impl"]), w.Deny(impl)) || back.Seats["impl"].Permissions.Mode != "auto" {
		t.Errorf("snapshot: %s", b)
	}
	var old Seat
	if err := json.Unmarshal([]byte(`{"permissions":"auto"}`), &old); err != nil || old.Permissions.Mode != "auto" || old.Permissions.Deny != nil {
		t.Errorf("old snapshot: %+v %v", old.Permissions, err)
	}
}

// A claude-code seat that leaves its mode out runs in auto mode (#74): a request that would ask a
// human is denied at once (#61), so `manual` would refuse every call auto mode would allow.
func TestPermissionsDefaultAuto(t *testing.T) {
	src := strings.Replace(issueCycle, "    permissions: auto\n", "", 1)
	src = strings.Replace(src, "    uses: seats/reviewer.yaml\n", "    uses: seats/reviewer.yaml\n    permissions: { deny: [\"Bash(rm *)\"] }\n", 1)
	dir, file := project(t, src)
	w, probs := Load(dir, file)
	if w == nil || HasErrors(probs) {
		t.Fatalf("load: %v", probs)
	}
	for _, name := range []string{"impl", "reviewer"} {
		if got := w.Seats[name].Permissions.Mode; got != "auto" {
			t.Errorf("%s mode = %q, want auto", name, got)
		}
	}
}

// Credentials (#62): check is required, login optional, min_valid not yet (#91), and neither
// command is a template: both run before a run exists, as written.
func TestCredentials(t *testing.T) {
	ok := strings.Replace(issueCycle, "base: dev", `base: dev
credentials:
  aws-dev: { check: aws sts get-caller-identity --profile agents, login: aws sso login --profile agents }
  github: { check: gh auth status }`, 1)
	dir, file := project(t, ok)
	w, probs := Load(dir, file)
	if w == nil || HasErrors(probs) {
		t.Fatalf("load: %v", probs)
	}
	if c := w.Credentials["aws-dev"]; c.Check != "aws sts get-caller-identity --profile agents" || c.Login != "aws sso login --profile agents" || w.Credentials["github"].Login != "" {
		t.Errorf("credentials %+v", w.Credentials)
	}
	for _, c := range []struct{ yaml, want string }{
		{`{ login: gh auth login }`, "check"},
		{`{ check: gh auth status, min_valid: 4h }`, "min_valid"},
		{`{ check: "aws sts get-caller-identity --profile {{ .inputs.issue }}" }`, "not templates"},
		{`{ check: gh auth status, login: "gh auth login -h {{ .base }}" }`, "not templates"},
	} {
		dir, file := project(t, strings.Replace(issueCycle, "base: dev", "base: dev\ncredentials:\n  gh: "+c.yaml, 1))
		_, probs := Load(dir, file)
		if !HasErrors(probs) || !strings.Contains(fmt.Sprint(probs), c.want) {
			t.Errorf("%s: %v", c.yaml, probs)
		}
	}
}

// SecretNames lists every secret the env reads by name, from the workflow, its seats (shared
// ones too) and its shell steps: what the preflight looks up.
func TestSecretNames(t *testing.T) {
	src := strings.Replace(issueCycle, "base: dev", "base: dev\nenv: { A: '{{ secret \"aws-key\" }}{{ secret \"gh\" }}', B: plain }", 1)
	src = strings.Replace(src, `env: { PR: "{{ .steps.implement.out.pr }}" }`, "env: { PR: \"{{ .steps.implement.out.pr }}\", T: '{{ secret `npm.token` }}x{{ secret \"slack\" | printf \"%s\" }}' }", 1)
	dir, file := project(t, src)
	w, probs := Load(dir, file)
	if w == nil || HasErrors(probs) {
		t.Fatalf("load: %v", probs)
	}
	if got := w.SecretNames(); !slices.Equal(got, []string{"aws-key", "gh", "npm.token", "slack"}) {
		t.Errorf("secret names %q", got)
	}
}

// Unread names each config file laight doesn't read (#107), in the project and in laight's
// home, a broken symlink too; an empty home skips the home's.
func TestUnread(t *testing.T) {
	p := &Project{Dir: t.TempDir()}
	home := t.TempDir()
	if probs := p.Unread(home); len(probs) != 0 {
		t.Errorf("warned with no config file: %v", probs)
	}
	files := []string{filepath.Join(p.Dir, "laight.yaml"), filepath.Join(home, "config.yaml")}
	if err := os.WriteFile(files[0], []byte("queue: { type: files }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "gone.yaml"), files[1]); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, pr := range p.Unread(home) {
		if pr.Severity != Warning || !strings.Contains(pr.Msg, "not read by this laight") ||
			!strings.Contains(pr.Msg, "delete it to silence this warning") {
			t.Errorf("not a not-read warning: %v", pr)
		}
		got = append(got, pr.File)
	}
	if !slices.Equal(got, files) {
		t.Errorf("warned about %v, want %v", got, files)
	}
	got = nil
	t.Chdir(home) // a home's file must not be found relative to the working folder either
	for _, pr := range p.Unread("") {
		got = append(got, pr.File)
	}
	if !slices.Equal(got, files[:1]) {
		t.Errorf("with no home, warned about %v, want %v", got, files[:1])
	}
}
