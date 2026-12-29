package spec

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"text/template/parse"

	"go.yaml.in/yaml/v3"
)

// TemplateFuncs are the functions templates may call. Rendering replaces them with real ones;
// for checking only the names matter.
var TemplateFuncs = template.FuncMap{"secret": func(string) string { return "" }}

// check runs the semantic checks of CLAUDE.md section 3 on a schema-valid, defaulted workflow.
func check(laightDir string, w *Workflow, root *yaml.Node) []Problem {
	c := &checker{w: w, root: root, laightDir: laightDir}
	c.workflow()
	c.seats()
	c.steps()
	if !HasErrors(c.probs) {
		c.graph()
	}
	return c.probs
}

type checker struct {
	w         *Workflow
	root      *yaml.Node
	laightDir string
	probs     []Problem
	inMatrix  bool // checking a matrix value
	inRun     bool // checking a shell step's `run:`
}

func (c *checker) add(sev Severity, path []string, format string, args ...any) {
	c.probs = append(c.probs, Problem{
		Severity: sev,
		File:     c.w.File,
		Line:     lineOf(c.root, path),
		Path:     path,
		Msg:      fmt.Sprintf(format, args...),
	})
}

// env warns about the unquoted values of an env map in the workflow file that YAML rewrote.
func (c *checker) env(path []string, env StringMap) {
	c.probs = append(c.probs, rewrittenEnv(c.w.File, c.root, path, func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})...)
}

func (c *checker) workflow() {
	if stem := strings.TrimSuffix(filepath.Base(c.w.File), filepath.Ext(c.w.File)); stem != c.w.ID {
		c.add(Error, []string{"id"}, "id %q must match the file name %q (`laight run %s` finds the workflow by its file)", c.w.ID, stem, stem)
	}
	c.template([]string{"summary"}, c.w.Summary, nil, false)
	for _, k := range sortedKeys(c.w.Env) {
		c.template([]string{"env", k}, c.w.Env[k], nil, true)
	}
	c.env([]string{"env"}, c.w.Env)
	c.deny([]string{"permissions", "deny"}, c.w.Permissions.Deny, c.exits(""))
	for _, name := range sortedKeys(c.w.Credentials) {
		cr := c.w.Credentials[name]
		for _, f := range [][2]string{{"check", cr.Check}, {"login", cr.Login}} {
			if field, cmd := f[0], f[1]; strings.Contains(cmd, "{{") {
				// Run before any run exists, as written: there is nothing to render them with.
				c.add(Error, []string{"credentials", name, field}, "%q: credential commands are not templates; write the profile or account itself", cmd)
			}
		}
	}
}

func (c *checker) seats() {
	used := map[string]bool{}
	for _, st := range c.w.Steps {
		used[st.Seat] = true
	}
	for _, name := range sortedKeys(c.w.Seats) {
		s := c.w.Seats[name]
		at := func(field string) []string { return []string{"seats", name, field} }
		if name == "engine" {
			c.add(Error, []string{"seats", name}, "seat name %q is reserved: window 0 of every rig is the engine", name)
		}
		if s.Runtime == "shell" && s.Command == "" {
			c.add(Error, at("runtime"), "runtime shell needs a `command`")
		}
		if s.Runtime != "shell" && s.Command != "" {
			c.add(Error, at("command"), "`command` is only for runtime shell")
		}
		if s.Guidance != "" && !filepath.IsLocal(filepath.FromSlash(s.Guidance)) {
			c.add(Error, at("guidance"), "guidance %s must be a path inside .laight/, so it's versioned with the repo", s.Guidance)
		} else if s.Guidance != "" {
			if _, err := os.Stat(filepath.Join(c.laightDir, filepath.FromSlash(s.Guidance))); err != nil {
				c.add(Error, at("guidance"), "guidance file %s not found (paths are relative to .laight/)", s.Guidance)
			}
		}
		c.deny([]string{"seats", name, "permissions", "deny"}, s.Permissions.Deny, c.exits(name))
		// #106: what a runtime can't enforce is rejected, never silently ignored. Relaxing this
		// later is compatible; starting to enforce a list that used to be ignored isn't.
		switch {
		case s.Runtime == "claude-code" && s.Permissions.Mode == PermissionsNone:
			c.add(Error, at("permissions"), "permissions none is for a runtime that enforces no permissions; a claude-code seat takes manual, auto or yolo")
		case s.Runtime == "claude-code":
		case len(s.Permissions.Deny) > 0:
			c.add(Error, at("permissions"), "runtime %s can't enforce a deny list: only claude-code seats can; remove it", s.Runtime)
		case s.Permissions.Mode != "" && s.Permissions.Mode != PermissionsNone:
			c.add(Error, at("permissions"), "runtime %s can't enforce permissions %s: only claude-code seats have modes; remove it, or write `permissions: none`", s.Runtime, s.Permissions.Mode)
		case len(c.w.Permissions.Deny) > 0 && s.Permissions.Mode != PermissionsNone:
			c.add(Error, []string{"seats", name}, "the workflow's deny list can't be enforced on this seat (runtime %s): `permissions: none` on it says that nothing limits what it runs", s.Runtime)
		}
		if s.Permissions.Mode == "manual" && s.Runtime == "claude-code" {
			c.add(Warning, at("permissions"), "permissions manual: every call not allowed in advance would ask, and is denied; auto, the default, judges them")
		}
		if s.Permissions.Mode == "yolo" && s.Runtime == "claude-code" {
			c.add(Warning, at("permissions"), "yolo: this agent runs every command unasked, with your credentials")
		}
		if s.Cwd == "repo" {
			c.add(Warning, at("cwd"), "cwd repo: two live runs of this workflow would share the main checkout")
		}
		if s.Setup != "" && s.Cwd != "worktree" {
			c.add(Warning, at("setup"), "setup only runs in a new worktree (cwd: worktree)")
		}
		for _, k := range sortedKeys(s.Env) {
			c.template([]string{"seats", name, "env", k}, s.Env[k], nil, true)
		}
		c.env(at("env"), s.Env)
		if !used[name] {
			c.add(Warning, []string{"seats", name}, "no step uses seat %q", name)
		}
	}
}

func (c *checker) steps() {
	ids := map[string]int{}
	for i, st := range c.w.Steps {
		at := func(field ...string) []string { return append([]string{"steps", strconv.Itoa(i)}, field...) }
		if j, dup := ids[st.ID]; dup {
			c.add(Error, at("id"), "step id %q is already used by steps[%d]", st.ID, j)
		}
		ids[st.ID] = i
		if st.ID == End {
			c.add(Error, at("id"), "%q is reserved: route to it to end a branch", End)
		}
		if st.Type == "" {
			c.add(Error, at(), "say what the step does: `seat` (an agent), `run` (a shell command) or `type: gate`")
			continue
		}
		fields := map[string]bool{"seat": st.Seat != "", "objective": st.Objective != "", "run": st.Run != "", "exits": len(st.Exits) > 0, "ask": st.Ask != "", "compact": st.Compact}
		own := map[string][]string{TypeAgent: {"seat", "objective", "compact"}, TypeShell: {"run", "exits"}, TypeGate: {"ask"}}[st.Type]
		for _, f := range sortedKeys(fields) {
			if fields[f] && !contains(own, f) {
				c.add(Error, at(f), "`%s` doesn't belong in a %s step", f, st.Type)
			}
		}
		switch st.Type {
		case TypeAgent:
			if st.Seat == "" {
				c.add(Error, at(), "an agent step needs a `seat`")
			} else if c.w.Seats[st.Seat] == nil {
				c.add(Error, at("seat"), "unknown seat %q (seats: %s)", st.Seat, strings.Join(sortedKeys(c.w.Seats), ", "))
			} else if s := c.w.Seats[st.Seat]; len(st.Matrix) > 0 && s.Cwd != "worktree" {
				// Copies run at once: in one folder they'd edit, commit and check out over each other.
				c.add(Error, at("matrix"), "each matrix copy needs its own worktree: seat %s has cwd %s (use cwd: worktree)", st.Seat, s.Cwd)
			}
			if s := c.w.Seats[st.Seat]; st.Compact && s != nil {
				if s.Runtime != "claude-code" {
					c.add(Error, at("compact"), "`compact` needs a claude-code seat: seat %s runs %s", st.Seat, s.Runtime)
				} else if s.Session != "resume" {
					// A fresh seat starts every step with an empty conversation: nothing to compact.
					c.add(Error, at("compact"), "`compact` needs a seat with session: resume: seat %s is %s", st.Seat, s.Session)
				}
			}
			if st.Objective == "" {
				c.add(Error, at(), "an agent step needs an `objective`")
			}
			c.template(at("objective"), st.Objective, st, false)
		case TypeShell:
			if st.Run == "" {
				c.add(Error, at(), "a shell step needs `run`")
			}
			c.inRun = true // agent output can't reach sh -c: see field
			c.template(at("run"), st.Run, st, false)
			c.inRun = false
			for _, code := range sortedKeys(st.Exits) {
				if !st.Allows(st.Exits[code]) {
					c.add(Error, at("exits", code), "exit %q is not in allowed_exits %v", st.Exits[code], st.AllowedExits)
				}
			}
		case TypeGate:
			if st.Ask == "" {
				c.add(Error, at(), "a gate step needs `ask`")
			}
			c.template(at("ask"), st.Ask, st, false)
			if st.Timeout != nil {
				c.add(Warning, at("timeout"), "a gate is never timed: it already waits on a human")
			}
		}
		if contains(st.AllowedExits, ExitFailed) {
			c.add(Warning, at("allowed_exits"), "`failed` is always allowed; no need to list it")
		}
		for _, exit := range sortedKeys(st.NextHop.On) {
			if !st.Allows(exit) {
				c.add(Error, at("next_hop", "on", exit), "exit %q is not in allowed_exits %v", exit, st.AllowedExits)
			}
		}
		if st.NextHop.Mode == End && len(st.NextHop.On) > 0 {
			c.add(Error, at("next_hop"), "`mode: end` and `on` contradict each other")
		}
		if len(st.NextHop.On) > 0 {
			for _, e := range st.AllowedExits {
				if _, ok := st.NextHop.On[e]; !ok {
					c.add(Warning, at("next_hop", "on"), "exit %q has no route, so it ends the branch (route it to `end` to say so)", e)
				}
			}
		}
		if st.MaxParallel > 0 && len(st.Matrix) == 0 {
			c.add(Error, at("max_parallel"), "max_parallel only applies to a matrix step")
		}
		if len(st.Matrix) > 0 && st.Type == TypeGate {
			c.add(Error, at("matrix"), "a gate can't have a matrix: only agent and shell steps do")
		}
		literal := true
		for _, k := range sortedKeys(st.Matrix) {
			if s, ok := st.Matrix[k].(string); ok {
				literal = false
				c.inMatrix = true // the matrix makes .matrix: its own values can't read it
				c.template(at("matrix", k), s, st, false)
				c.inMatrix = false
			}
		}
		if len(st.Matrix) > 0 && literal {
			// Every value is a list, so its copies are known now rather than when the step is reached.
			if _, err := Copies(st, nil); err != nil {
				c.add(Error, at("matrix"), "%v", err)
			}
		}
		if len(st.Env) > 0 && st.Type != TypeShell {
			c.add(Error, at("env"), "`env` is only for shell steps: an agent's env is its seat's (seats.<name>.env), fixed when it starts")
		}
		for _, k := range sortedKeys(st.Env) {
			c.template(at("env", k), st.Env[k], st, true)
		}
		c.env(at("env"), st.Env)
	}
}

// graph checks the scheduling rules: references, the needs/route separation (rule 6), needs
// cycles and reachability.
func (c *checker) graph() {
	index := map[string]int{}
	for i, st := range c.w.Steps {
		index[st.ID] = i
	}
	routedTo := map[string]bool{}
	for i, st := range c.w.Steps {
		at := func(field ...string) []string { return append([]string{"steps", strconv.Itoa(i)}, field...) }
		for _, exit := range sortedKeys(st.NextHop.On) {
			target := st.NextHop.On[exit]
			if target == End {
				continue
			}
			j, ok := index[target]
			switch {
			case !ok:
				c.add(Error, at("next_hop", "on", exit), "unknown step %q", target)
			case len(c.w.Steps[j].Needs) > 0:
				c.add(Error, at("next_hop", "on", exit), "step %q has `needs`, so it can't also be a route target", target)
			default:
				routedTo[target] = true
			}
		}
		if len(st.Matrix) > 0 && (len(st.NextHop.On) > 0 || st.NextHop.Mode != "") {
			c.add(Error, at("next_hop"), "a matrix step can't route; later steps join it with `needs`")
		}
		for k, n := range st.Needs {
			if n == st.ID {
				c.add(Error, at("needs", strconv.Itoa(k)), "a step can't need itself")
			} else if j, ok := index[n]; !ok {
				c.add(Error, at("needs", strconv.Itoa(k)), "unknown step %q", n)
			} else if c.w.Steps[j].Type == TypeGate {
				c.add(Warning, at("needs", strconv.Itoa(k)), "step %q needs gate %q, so it runs whatever the answer; route on %s's exit instead", st.ID, n, n)
			}
		}
	}
	if HasErrors(c.probs) {
		return
	}
	if cycle := needsCycle(c.w.Steps); cycle != nil {
		c.add(Error, []string{"steps", strconv.Itoa(index[cycle[0]]), "needs"}, "needs cycle: %s", strings.Join(cycle, " → "))
		return
	}

	// Rule 1: the first step, and every other step with no needs and no incoming route, starts
	// the run. The first step may still be a route target (a loop back to the start).
	reached := map[string]bool{}
	for i, st := range c.w.Steps {
		if len(st.Needs) == 0 && (i == 0 || !routedTo[st.ID]) {
			reached[st.ID] = true
		}
	}
	if len(reached) == 0 {
		c.add(Error, []string{"steps", "0", "needs"}, "no entry step: the first step has `needs`, and every other step needs something or is a route target")
		return
	}
	for changed := true; changed; {
		changed = false
		for _, st := range c.w.Steps {
			if reached[st.ID] {
				for _, t := range st.NextHop.On {
					if t != End && !reached[t] {
						reached[t], changed = true, true
					}
				}
				continue
			}
			if len(st.Needs) > 0 && all(st.Needs, func(n string) bool { return reached[n] }) {
				reached[st.ID], changed = true, true
			}
		}
	}
	for i, st := range c.w.Steps {
		if !reached[st.ID] {
			c.add(Error, []string{"steps", strconv.Itoa(i)}, "step %q can never start: nothing routes to it from an entry step", st.ID)
		}
	}
}

// needsCycle returns one cycle in the needs graph, or nil.
func needsCycle(steps []*Step) []string {
	needs := map[string][]string{}
	for _, st := range steps {
		needs[st.ID] = st.Needs
	}
	const (
		unseen = iota
		active
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(id string) []string
	visit = func(id string) []string {
		state[id] = active
		stack = append(stack, id)
		for _, n := range needs[id] {
			switch state[n] {
			case active:
				for i, s := range stack {
					if s == n {
						return append(append([]string{}, stack[i:]...), n)
					}
				}
			case unseen:
				if c := visit(n); c != nil {
					return c
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = done
		return nil
	}
	for _, st := range steps {
		if state[st.ID] == unseen {
			if c := visit(st.ID); c != nil {
				return c
			}
		}
	}
	return nil
}

// template parses text as a Go template and checks every field it reads against the context
// templates get (CLAUDE.md section 3): .inputs, .steps, .matrix, .base, .run. step is nil for
// workflow-level templates. secrets says whether `secret` may be called: only in env, since
// everything else can be pasted into a pane, and panes are logged.
func (c *checker) template(path []string, text string, step *Step, secrets bool) {
	if !strings.Contains(text, "{{") {
		return
	}
	t, err := template.New("").Funcs(TemplateFuncs).Option("missingkey=error").Parse(text)
	if err != nil {
		msg := err.Error()
		if i := strings.LastIndex(msg, ": "); i >= 0 {
			msg = msg[i+2:]
		}
		c.add(Error, path, "bad template: %s", msg)
		return
	}
	if !secrets {
		if _, err := template.New("").Funcs(template.FuncMap{}).Parse(text); err != nil && strings.Contains(err.Error(), `function "secret" not defined`) {
			c.add(Error, path, "`secret` is only allowed in `env`: this text can reach an agent's pane, and panes are logged")
			return
		}
	}
	if secrets && !literalSecrets(t.Root) {
		c.add(Error, path, "`secret` takes its name as a literal (`secret \"x\"`): laight reads every secret before the rig starts, so a name can't be computed or piped in")
	}
	walkTemplate(t.Root, func(f []string) { c.field(path, f, step) }, true)
}

// literalSecrets reports whether every `secret` in the template is called as `secret "name"`:
// the form SecretNames finds, so the preflight reads it in the user's terminal and the engine
// never asks the keychain for it mid-run, with nobody to see its prompt (#48, #94).
func literalSecrets(n parse.Node) bool {
	ok := true
	var walk func(parse.Node)
	walk = func(n parse.Node) {
		switch n := n.(type) {
		case *parse.ListNode:
			if n != nil {
				for _, c := range n.Nodes {
					walk(c)
				}
			}
		case *parse.ActionNode:
			walk(n.Pipe)
		case *parse.PipeNode:
			if n == nil {
				return
			}
			for _, cmd := range n.Cmds {
				for i, a := range cmd.Args {
					id, isID := a.(*parse.IdentifierNode)
					if !isID || id.Ident != "secret" {
						walk(a)
						continue
					}
					if _, lit := cmd.Args[len(cmd.Args)-1].(*parse.StringNode); i != 0 || len(cmd.Args) != 2 || !lit {
						ok = false
					}
				}
			}
		case *parse.IfNode:
			walk(n.Pipe)
			walk(n.List)
			walk(n.ElseList)
		case *parse.RangeNode:
			walk(n.Pipe)
			walk(n.List)
			walk(n.ElseList)
		case *parse.WithNode:
			walk(n.Pipe)
			walk(n.List)
			walk(n.ElseList)
		case *parse.TemplateNode:
			walk(n.Pipe)
		}
	}
	walk(n)
	return ok
}

func (c *checker) field(path []string, f []string, step *Step) {
	ref := "." + strings.Join(f, ".")
	if len(f) == 0 { // the whole data: .steps included
		if c.inRun {
			c.add(Error, path, "`run:` can't use the whole template data (. or $), which holds the agents' output: name the fields, and pass outputs through `env`")
		}
		return
	}
	switch f[0] {
	case "base":
	case "run":
		if len(f) > 1 && !contains([]string{"id", "project", "workflow"}, f[1]) {
			c.add(Error, path, "%s: .run has id, project and workflow", ref)
		}
	case "inputs":
		if len(f) > 1 {
			if _, ok := c.w.Inputs[f[1]]; !ok {
				c.add(Error, path, "%s: no input %q is declared under `inputs`", ref, f[1])
				return
			}
		}
		if c.inRun {
			// Inputs come from outside the workflow (a command line today, maybe a ticket later):
			// in sh -c they would run as code, and split on spaces even when nobody means harm.
			if len(f) > 1 {
				c.add(Error, path, "%s: an input is text from outside the workflow, which `run:` would execute: pass it through `env` and quote it (env: { V: \"{{ %s }}\" }, run: … \"$V\")", ref, ref)
			} else {
				c.add(Error, path, "%s: an input is text from outside the workflow, which `run:` would execute: name one input (.inputs.<name>), pass it through `env` and quote it", ref)
			}
		}
	case "matrix":
		if c.inMatrix {
			c.add(Error, path, "%s: a matrix value can't use .matrix, which it defines", ref)
		} else if step == nil || len(step.Matrix) == 0 {
			c.add(Error, path, "%s: only a matrix step can use .matrix", ref)
		} else if len(f) > 1 {
			if _, ok := step.Matrix[f[1]]; !ok {
				c.add(Error, path, "%s: the step's matrix has no %q", ref, f[1])
			} else if _, tmpl := step.Matrix[f[1]].(string); tmpl && c.inRun {
				c.add(Error, path, "%s: this matrix value is rendered from a template, maybe an agent's output, which `run:` would execute: pass it through `env` and quote it (env: { V: \"{{ %s }}\" }, run: … \"$V\")", ref, ref)
			}
		} else if c.inRun && !all(sortedKeys(step.Matrix), func(k string) bool { _, tmpl := step.Matrix[k].(string); return !tmpl }) {
			c.add(Error, path, "%s: a matrix value is rendered from a template, maybe an agent's output, which `run:` would execute: pass each value through `env`", ref)
		}
	case "steps":
		if len(f) > 1 && c.w.Step(f[1]) == nil {
			c.add(Error, path, "%s: unknown step %q", ref, f[1])
		} else if len(f) > 2 && f[2] != "out" && f[2] != "exit" {
			c.add(Error, path, "%s: a step has .out.<key> and .exit", ref)
		} else if len(f) > 3 && f[2] == "out" && len(c.w.Step(f[1]).Matrix) > 0 {
			c.add(Error, path, "%s: a matrix step's .out is a list, one per copy: use {{ range .steps.%s.out }}{{ .%s }}{{ end }}", ref, f[1], f[3])
		} else if c.inRun && (len(f) < 3 || f[2] != "exit") {
			// What `laight done` wrote is the agent's to choose: in sh -c it would run as code (#41).
			if len(f) >= 4 { // one output: it can go into env as it is
				c.add(Error, path, "%s: a step's output is an agent's text, which `run:` would execute: pass it through `env` and quote it (env: { V: \"{{ %s }}\" }, run: … \"$V\")", ref, ref)
			} else {
				c.add(Error, path, "%s: a step's output is an agent's text, which `run:` would execute: name one output (.steps.<id>.out.<key>), pass it through `env` and quote it", ref)
			}
		}
	default:
		c.add(Error, path, "%s: templates see only .inputs, .steps, .matrix, .base and .run", ref)
	}
}

// walkTemplate calls fn with the identifiers of every field chain rooted at the top-level dot:
// ".a.b" while dot is still the root (rootDot), and "$.a.b" anywhere; a bare root dot or $ gives
// no identifiers. Inside range and with, dot is the current element, so its fields aren't checked
// there.
func walkTemplate(n parse.Node, fn func([]string), rootDot bool) {
	switch n := n.(type) {
	case *parse.ListNode:
		if n != nil {
			for _, c := range n.Nodes {
				walkTemplate(c, fn, rootDot)
			}
		}
	case *parse.ActionNode:
		walkTemplate(n.Pipe, fn, rootDot)
	case *parse.PipeNode:
		if n != nil {
			for _, cmd := range n.Cmds {
				for _, a := range cmd.Args {
					walkTemplate(a, fn, rootDot)
				}
			}
		}
	case *parse.FieldNode:
		if rootDot {
			fn(n.Ident)
		}
	case *parse.DotNode:
		if rootDot {
			fn(nil)
		}
	case *parse.VariableNode:
		if n.Ident[0] == "$" {
			fn(n.Ident[1:])
		}
	case *parse.ChainNode:
		if _, ok := n.Node.(*parse.DotNode); ok {
			if rootDot {
				fn(n.Field)
			}
		} else {
			walkTemplate(n.Node, fn, rootDot)
		}
	case *parse.IfNode:
		walkBranch(&n.BranchNode, fn, rootDot, rootDot)
	case *parse.RangeNode:
		walkBranch(&n.BranchNode, fn, rootDot, false)
	case *parse.WithNode:
		walkBranch(&n.BranchNode, fn, rootDot, false)
	case *parse.TemplateNode:
		walkTemplate(n.Pipe, fn, rootDot)
	}
}

// walkBranch walks an if/range/with: the pipe and the else list see the outer dot, the body sees
// bodyDot.
func walkBranch(b *parse.BranchNode, fn func([]string), rootDot, bodyDot bool) {
	walkTemplate(b.Pipe, fn, rootDot)
	walkTemplate(b.List, fn, bodyDot)
	if b.ElseList != nil {
		walkTemplate(b.ElseList, fn, rootDot)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func all(list []string, ok func(string) bool) bool {
	for _, x := range list {
		if !ok(x) {
			return false
		}
	}
	return true
}

// denyRule is a Claude Code permission rule: Tool or Tool(specifier). An MCP tool's server and
// tool names may hold hyphens, and a deny rule may end them in a wildcard (mcp__github__*).
var denyRule = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]*|mcp__[A-Za-z0-9_*-]+)(?:\((.+)\))?$`)

// noMatch are tools whose rules Claude accepts but never matches (checked against the Claude Code
// permission docs, 2026-11): a deny rule on them would deny nothing.
var noMatch = map[string]string{"Write": "Edit", "NotebookEdit": "Edit", "Glob": "Read"}

// exits lists every exit an agent can finish a step with on seat (every claude-code seat when seat
// is ""), failed included: the `laight done` calls a deny list must leave alone. A seat that runs
// no claude-code agent step has none: its deny list reaches no agent.
func (c *checker) exits(seat string) []string {
	var out []string
	for _, st := range c.w.Steps {
		s := c.w.Seats[st.Seat]
		if st.Type != TypeAgent || s == nil || s.Runtime != "claude-code" || (seat != "" && st.Seat != seat) {
			continue
		}
		if len(out) == 0 {
			out = append(out, ExitFailed)
		}
		for _, e := range st.AllowedExits {
			if !slices.Contains(out, e) {
				out = append(out, e)
			}
		}
	}
	return out
}

// deny checks a deny list, given the exits its seats finish steps with. Claude skips a malformed
// rule with a warning in a pane nobody reads, so a typo here would quietly allow what the workflow
// meant to forbid.
func (c *checker) deny(path []string, rules []string, exits []string) {
	for i, r := range rules {
		at := append(slices.Clone(path), strconv.Itoa(i))
		m := denyRule.FindStringSubmatch(r)
		switch {
		case strings.Contains(r, "{{"):
			// Deny rules are passed to Claude as written: a template would be literal text.
			c.add(Error, at, "%q: deny rules are not templates; write the branch or value itself (for a literal {{, use *)", r)
		case m == nil:
			c.add(Error, at, "%q is not a permission rule: write Tool or Tool(specifier), e.g. Bash(git push --force:*)", r)
		case strings.HasPrefix(m[1], "mcp__") && m[2] != "":
			c.add(Error, at, "%q: an MCP rule takes no (…): write mcp__server or mcp__server__tool", r)
		case noMatch[m[1]] != "" && m[2] != "":
			c.add(Error, at, "%q never matches: Claude checks paths only on Edit and Read rules; write %s(%s)", r, noMatch[m[1]], m[2])
		case m[1] == "Bash" && strings.Contains(strings.TrimSuffix(m[2], ":*"), ":*"):
			c.add(Error, at, "%q: :* only works at the end; use * for a wildcard elsewhere", r)
		default:
			// Deny beats laight's own allow rule: a seat could never finish a step with that
			// exit, and the run would blame the agent (stuck) for the workflow's rule.
			for _, e := range exits {
				if denies(m, "laight done "+e) || denies(m, "laight done "+e+" k=v") || aimsAt(m, "laight done "+e+" ") {
					c.add(Error, at, "%q forbids `laight done %s`: a seat could never finish its step with it", r, e)
					break
				}
			}
		}
	}
}

// aimsAt reports whether a parsed Bash deny rule is written for commands starting with prefix: its
// text before the first * starts with it (`Bash(laight done handoff pr=*)` aims at
// "laight done handoff "). Sample commands can't cover every output an agent may pass.
func aimsAt(m []string, prefix string) bool {
	if m[1] != "Bash" || m[2] == "" {
		return false
	}
	pat := m[2]
	if strings.HasSuffix(pat, ":*") {
		pat = strings.TrimSuffix(pat, ":*") + " *"
	}
	lit, _, _ := strings.Cut(pat, "*")
	return strings.HasPrefix(lit, prefix)
}

// denies reports whether a parsed Bash deny rule matches cmd, roughly as Claude matches it (*
// matches anything, a trailing :* is " *"). Only for catching a workflow author's mistake:
// Claude decides permissions, never this.
func denies(m []string, cmd string) bool {
	if m[1] != "Bash" {
		return false
	}
	if m[2] == "" {
		return true // every Bash call
	}
	pat := m[2]
	if strings.HasSuffix(pat, ":*") {
		pat = strings.TrimSuffix(pat, ":*") + " *"
	}
	re := "^" + strings.ReplaceAll(regexp.QuoteMeta(pat), `\*`, ".*") + "$"
	ok, _ := regexp.MatchString(re, cmd)
	return ok
}
