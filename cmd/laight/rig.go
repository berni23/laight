package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/berni23/laight/internal/engine"
	"github.com/berni23/laight/internal/inbox"
	"github.com/berni23/laight/internal/rig"
	"github.com/berni23/laight/internal/spec"
	"github.com/berni23/laight/internal/state"
	"github.com/berni23/laight/internal/tmux"
	"golang.org/x/term"
)

// cmdRun validates a workflow, creates the run and starts its engine in a new tmux session,
// then follows it when there's a terminal to follow it in.
func cmdRun(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "--from-failed" {
		return cmdRerun(args[1:], stdout, stderr)
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fail(stderr, "usage: laight run <workflow> [key=value…]\n       laight run --from-failed <run>")
	}
	p, err := spec.FindProject(".")
	if err != nil {
		return fail(stderr, "%v", err)
	}
	file, err := p.WorkflowFile(args[0])
	if err != nil {
		return fail(stderr, "%v", err)
	}
	warnUnread(p, stderr)
	w, probs := spec.Load(p.Dir, file)
	for _, pr := range probs {
		fmt.Fprintln(stderr, pr)
	}
	if w == nil || spec.HasErrors(probs) {
		return fail(stderr, "fix the workflow first (`laight validate %s`)", args[0])
	}
	inputs, err := parseInputs(w, args[1:])
	if err != nil {
		return fail(stderr, "%v", err)
	}
	secrets, code := beforeRun(w, p.Root, stdout, stderr)
	if code != 0 {
		return code
	}
	home, laight, err := homeAndBinary()
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if err := state.Register(home, p.Root); err != nil {
		return fail(stderr, "%v", err)
	}

	id := state.NewID(time.Now())
	r := &state.Run{
		ID: id, Workflow: w.ID, Repo: p.Root, Session: state.SessionName(w.ID, id),
		Inputs: inputs, Spec: w, SpecDir: p.Dir, Status: state.Starting,
		Seats: map[string]*state.Seat{}, Created: time.Now().UTC(),
	}
	if err := state.Create(home, r); err != nil {
		return fail(stderr, "%v", err)
	}
	return startRun(home, laight, r, secrets, stdout, stderr)
}

// beforeRun is what every run needs before it is created: tmux, and the credentials preflight.
// It returns the secrets the preflight read, for startRun.
func beforeRun(w *spec.Workflow, root string, stdout, stderr io.Writer) (map[string]string, int) {
	if _, err := tmux.Version(); err != nil {
		return nil, fail(stderr, "%v", err)
	}
	// Ctrl-C reaches the login (it shares the terminal), not a check (its own session): this
	// stops the check, instead of leaving it behind with its timeout.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	secrets, err := preflight(ctx, w, root, interactive(), stdout)
	stop()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return nil, fail(stderr, "the run didn't start: it needs the access above")
	}
	return secrets, 0
}

// startRun starts a created run's engine in a new tmux session, and follows it when there's a
// terminal to follow it in. secrets are the ones the preflight read, by name.
func startRun(home, laight string, r *state.Run, secrets map[string]string, stdout, stderr io.Writer) int {
	id := r.ID
	srv := tmux.Server{Socket: state.Socket(home)}
	// The engine gets the environment the preflight checked with: a window has the tmux server's,
	// which is another shell's once laight's server is up for another run.
	envFile := filepath.Join(state.Dir(home, id), "engine.env")
	env := engineEnv(os.Environ(), home, secrets)
	stale, err := srv.Stale(env)
	if err == nil {
		err = tmux.WriteEnv(envFile, env, stale)
	}
	if err == nil {
		err = srv.NewSession(r.Session, tmux.Window{
			Name: rig.EngineWindow, Dir: r.Repo,
			Cmd: tmux.EnvCmd(envFile, tmux.Join([]string{laight, "engine", id})),
		})
	}
	if err != nil {
		os.Remove(envFile) // the whole environment, secrets included: no window will read it
		state.Update(home, id, func(r *state.Run) error { r.Status, r.Error = state.Failed, err.Error(); return nil })
		return fail(stderr, "%v", err)
	}
	fmt.Fprintf(stdout, "run %s: %s started (tmux session %s)\n", r.Short(), r.Workflow, r.Session)
	if !interactive() {
		fmt.Fprintf(stdout, "follow it: laight attach %s\n", r.Short())
		return 0
	}
	return follow(srv, home, r, "", stdout, stderr)
}

// engineEnv is the environment of `laight run` for its engine (tmux.Environ), secrets included:
// the engine renders the seats' `{{ secret }}` env. Each secret the preflight read is added as
// its LAIGHT_SECRET_* (one already set wins: it is what the preflight read), so the engine finds
// it there and never asks the keychain, where a prompt would wait unseen (#94). A name that
// makes no variable name (`secret "a b"`) is left to the engine's own lookup.
func engineEnv(environ []string, home string, secrets map[string]string) map[string]string {
	env := tmux.Environ(environ)
	for name, v := range secrets {
		k := spec.SecretEnv(name)
		if _, set := env[k]; !set && len(tmux.Environ([]string{k + "="})) == 1 {
			env[k] = v
		}
	}
	env["LAIGHT_HOME"] = home
	return env
}

// parseInputs turns key=value arguments into the run's inputs, with defaults, and checks them.
func parseInputs(w *spec.Workflow, args []string) (map[string]string, error) {
	in := map[string]string{}
	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("inputs are key=value, got %q", a)
		}
		if _, known := w.Inputs[k]; !known {
			return nil, fmt.Errorf("unknown input %q (inputs: %s)", k, strings.Join(sortedKeys(w.Inputs), ", "))
		}
		in[k] = v
	}
	var missing []string
	for _, k := range sortedKeys(w.Inputs) {
		def := w.Inputs[k]
		if _, set := in[k]; set {
			continue
		}
		switch {
		case def.Default != nil:
			in[k] = formatDefault(def.Default)
		case def.Required:
			missing = append(missing, k+"=…")
		default:
			in[k] = ""
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required input: laight run %s %s", w.ID, strings.Join(missing, " "))
	}
	return in, nil
}

// formatDefault writes a YAML default as the string an input holds: 1234567, not 1.234567e+06.
func formatDefault(v any) string {
	if f, ok := v.(float64); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// cmdEngine is window 0 of a rig: it brings the seats up, runs the steps, and tears the rig down
// when the run ends.
func cmdEngine(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		return fail(stderr, "usage: laight engine <run id>")
	}
	home, laight, err := homeAndBinary()
	if err != nil {
		return fail(stderr, "%v", err)
	}
	id := args[0]
	r, err := state.Load(home, id)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if !r.Live() {
		return fail(stderr, "run %s is %s", r.Short(), r.Status)
	}
	g := rig.New(home, laight, stdout)
	fmt.Fprintf(stdout, "laight %s · run %s · %s · %s\n\n", buildVersion(), r.Short(), r.Workflow, r.Repo)

	// SIGHUP is tmux closing the window (`laight abort` or the run ending), so whoever closed it
	// owns the teardown. Ctrl-C or a kill aimed at the engine stops the run: no orphaned rig.
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	interrupted := false
	go func() {
		interrupted = <-sigs != syscall.SIGHUP
		stop()
	}()
	abort := func() int {
		fmt.Fprintf(stdout, "\nengine interrupted: stopping the rig\n")
		if err := g.Down(id, state.Aborted, "engine interrupted"); err != nil {
			fmt.Fprintf(stdout, "teardown: %v\n", err)
		}
		return 1
	}
	if r.Status == state.Starting {
		state.Update(home, id, func(r *state.Run) error { r.Status = state.Running; return nil })
		data := map[string]any{"workflow": r.Workflow, "repo": r.Repo, "format": r.Format}
		if r.RerunOf != "" {
			data["rerun_of"] = r.RerunOf
		}
		state.Append(home, state.Event{Run: id, Type: "run.started", Data: data})
	}
	if err := g.Up(ctx, id); err != nil {
		if ctx.Err() != nil {
			if interrupted {
				return abort()
			}
			return 1 // the window was closed: its closer tears down
		}
		fmt.Fprintf(stdout, "\n✕ %v\n", err)
		reason, _, _ := strings.Cut(err.Error(), "\n") // the screen excerpt stays out of run.json
		// A seat's secret, gone since the preflight (or named by no literal it could look up):
		// access is missing, not the rig. Redacted like any failure, and only if it is the first.
		if errors.Is(err, spec.ErrNoSecret) {
			f := &state.Failure{Kind: state.KindCredential, Reason: inbox.Scrub(inbox.Clean(reason)), At: time.Now().UTC()}
			if se := (*rig.SeatError)(nil); errors.As(err, &se) {
				f.Seat = se.Seat
			}
			state.Update(home, id, func(r *state.Run) error {
				if r.Failure == nil {
					r.Failure = f
				}
				return nil
			})
		}
		if err := g.Down(id, state.Failed, reason); err != nil {
			fmt.Fprintf(stdout, "teardown: %v\n", err)
		}
		return 1
	}

	r, _ = state.Load(home, id)
	fmt.Fprintf(stdout, "\n✓ rig up: %d seats\n", len(r.Seats))
	for _, name := range sortedKeys(r.Seats) {
		fmt.Fprintf(stdout, "  %-12s %s\n", name, r.Seats[name].Dir)
	}
	fmt.Fprintf(stdout, "Switch windows with your tmux prefix + w. Stop the run with: laight abort %s\n\n", r.Short())

	eng := &engine.Engine{Home: home, Rig: g, Log: stdout}
	status, reason, err := eng.Run(ctx, id)
	switch {
	case ctx.Err() != nil:
		if interrupted {
			return abort()
		}
		return 1 // the window was closed: its closer tears down
	case err != nil:
		status, reason = state.Failed, "engine: "+err.Error()
	case status != state.Succeeded && status != state.Failed:
		return 1 // someone else ended the run (an abort)
	}
	fmt.Fprintf(stdout, "\nrun %s %s\n", r.Short(), status)
	if err := g.Down(id, status, reason); err != nil {
		fmt.Fprintf(stdout, "teardown: %v\n", err)
	}
	if status != state.Succeeded {
		return 1
	}
	return 0
}

// cmdHook handles the runtime's hooks. It must never get in the agent's way: any problem is
// reported on stderr and the exit code is 0.
func cmdHook(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	runID, seat := os.Getenv("LAIGHT_RUN"), os.Getenv("LAIGHT_SEAT")
	if len(args) != 1 || runID == "" || seat == "" {
		return 0 // not a laight seat
	}
	home, err := state.Home()
	if err != nil {
		fmt.Fprintf(stderr, "laight hook: %v\n", err)
		return 0
	}
	var in hookInput
	unread := json.NewDecoder(io.LimitReader(stdin, hookInputMax)).Decode(&in)
	switch args[0] {
	case "session-start":
		b, _ := json.Marshal(map[string]any{"session_id": in.SessionID, "source": in.Source, "transcript_path": in.TranscriptPath, "ts": time.Now().UTC()})
		if err := state.WriteFile(filepath.Join(state.Dir(home, runID), "seats", seat+".ready"), b); err != nil {
			fmt.Fprintf(stderr, "laight hook: %v\n", err)
		}
	case "stop":
		if err := stopHook(home, runID, seat, in, stdout); err != nil {
			fmt.Fprintf(stderr, "laight hook: %v\n", err)
		}
	case "permission-request":
		permissionHook(home, runID, seat, in, unread, stdout, stderr)
	case "permission-denied": // auto mode refused a call (it never fires for a deny rule)
		if unread == nil && in.ToolName != "" {
			if err := recordDenial(home, runID, seat, in, "auto mode", in.Reason); err != nil {
				fmt.Fprintf(stderr, "laight hook: %v\n", err)
			}
		}
	case "post-tool-use":
		if unread == nil && in.ToolName != "" { // can't tell which call it was: withdraw nothing
			answeredInPane(home, runID, seat, in)
		}
	}
	if args[0] == "session-start" || args[0] == "stop" { // the tool hooks log what they did, as inbox events
		data := map[string]any{"source": in.Source}
		if n := in.waiting(); n > 0 {
			data["background"] = n
		}
		state.Append(home, state.Event{Run: runID, Seat: seat, Type: "hook." + args[0], Data: data})
	}
	return 0
}

// hookInputMax caps what a hook reads from stdin. A PostToolUse carries the tool's output, and
// a Write its whole file; past this the input is unreadable, and handled as such.
var hookInputMax int64 = 64 << 20

// hookInput is what the runtime's hooks send on stdin, the fields laight reads.
type hookInput struct {
	SessionID      string          `json:"session_id"`
	Source         string          `json:"source"`
	StopHookActive bool            `json:"stop_hook_active"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	TranscriptPath string          `json:"transcript_path"`
	Reason         string          `json:"reason"` // PermissionDenied: why auto mode refused
	// BackgroundTasks (Stop) lists the session's in-flight background work (#73, read in Claude
	// Code 2.1.319's source and seen on a run): status `running` or `pending`, an entry dropped
	// once it completes, fails or is stopped. Types: `subagent`, `workflow`, `shell` (a Monitor
	// too), `monitor`, `MCP task`, `teammate`, `cloud session` and a few internal ones.
	BackgroundTasks []struct {
		Type   string `json:"type"`
		Status string `json:"status"`
	} `json:"background_tasks"`
}

// waiting counts the background work that will start a new turn when it finishes: what Claude's
// own "Waiting for N background agents and M dynamic workflows" counts, Agent-tool and
// Workflow-tool runs, running or not yet started (#73). Shells and Monitors don't count: one may
// never end (a dev server), and Claude's line leaves them out too; nor do the other types.
func (in hookInput) waiting() int {
	n := 0
	for _, t := range in.BackgroundTasks {
		if (t.Type == "subagent" || t.Type == "workflow") && (t.Status == "running" || t.Status == "pending") {
			n++
		}
	}
	return n
}

// askHint steers a question asked in plain text, which nobody reads, to the inbox.
const askHint = "If you need a human's answer first, ask with the AskUserQuestion tool: it reaches the laight inbox, a question in plain text reaches nobody."

// stopHook runs when the agent's turn ends. If the seat's step is finished, the seat is idle and
// may get its next one. If not, the agent is told once how to finish it (Claude sets
// stop_hook_active when it is already continuing because of this hook, so it never loops); the
// second time, it marks the seat stopped: the engine reminds it once, then fails the step. A turn that
// ends while background agents run isn't over: the agent resumes when they finish (#57), so it is
// neither reminded nor counted, and the seat isn't idle even after `laight done`.
func stopHook(home, runID, seat string, in hookInput, stdout io.Writer) error {
	r, err := state.Load(home, runID)
	if err != nil {
		return err
	}
	s := r.Seats[seat]
	if s == nil || s.Step == "" {
		return nil // no step given yet: someone is talking to the agent
	}
	if in.waiting() > 0 {
		// Not over: the agent resumes when its background agents finish. Done or not, the seat
		// stays busy, or their results would land in its next step.
		return nil
	}
	d, err := state.ReadDone(home, runID, s.Step, s.Hop)
	if err != nil {
		return err
	}
	if d != nil {
		mark := filepath.Join(state.Dir(home, runID), "seats", seat+".idle")
		return state.WriteFile(mark, []byte(engine.IdleMark(s.Step, s.Hop)+"\n"))
	}
	if r.ActiveOn(seat) == nil {
		return nil
	}
	if in.StopHookActive { // told once already: the engine takes it from here
		return state.WriteFile(engine.StoppedMark(home, runID, seat), []byte(engine.IdleMark(s.Step, s.Hop)+"\n"))
	}
	laight, err := os.Executable()
	if err != nil {
		laight = "laight"
	}
	return json.NewEncoder(stdout).Encode(map[string]string{
		"decision": "block",
		"reason":   engine.Reminder(r.Spec.Step(s.Step), laight) + " " + askHint,
	})
}

// cmdAttach puts the terminal in a run's tmux session, at the engine or at one seat.
func cmdAttach(args []string, stdout, stderr io.Writer) int {
	if len(args) > 2 {
		return fail(stderr, "usage: laight attach [run] [seat]")
	}
	home, srv, r, err := findRun(args, func(r *state.Run) bool { return r.Live() })
	if err != nil {
		return fail(stderr, "%v", err)
	}
	gone := !srv.HasSession(r.Session)
	if engineDied(srv, r) {
		fmt.Fprintf(stderr, "laight: %s\n", deadEngine(r))
		if gone {
			return 1
		}
	}
	if gone {
		return fail(stderr, "run %s is %s and its tmux session is gone", r.Short(), r.Status)
	}
	window := ""
	if len(args) == 2 {
		window = args[1]
		if !srv.HasWindow(r.Session, window) {
			ws, _ := srv.Windows(r.Session)
			return fail(stderr, "run %s has no seat %q (windows: %s)", r.Short(), window, strings.Join(ws, ", "))
		}
	}
	if !interactive() {
		return fail(stderr, "attach needs a terminal; or: tmux -L %s attach -t %s", srv.Socket, r.Session)
	}
	return follow(srv, home, r, window, stdout, stderr)
}

// follow attaches to the run and, once the terminal is back, says where the run stands.
func follow(srv tmux.Server, home string, r *state.Run, window string, stdout, stderr io.Writer) int {
	if window == "" {
		window = rig.EngineWindow
	}
	srv.SelectWindow(r.Session, window)
	if err := srv.AttachCmd(r.Session, "").Run(); err != nil {
		return fail(stderr, "attach: %v", err)
	}
	r, err := state.Load(home, r.ID)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	switch {
	case engineDied(srv, r):
		fmt.Fprintln(stdout, deadEngine(r))
		return 1
	case r.Live():
		fmt.Fprintf(stdout, "run %s is %s; back with: laight attach %s\n", r.Short(), r.Status, r.Short())
	default:
		report(stdout, home, r)
		if r.Status != state.Succeeded {
			return 1
		}
	}
	return 0
}

// cmdAbort stops a live run, or removes the worktrees a finished run kept.
func cmdAbort(args []string, stdout, stderr io.Writer) int {
	args, yes := flagYes(args)
	if len(args) > 1 {
		return fail(stderr, "usage: laight abort [run] [--yes]")
	}
	home, srv, r, err := findRun(args, func(r *state.Run) bool { return r.Live() })
	if err != nil {
		return fail(stderr, "%v", err)
	}
	laight, err := os.Executable()
	if err != nil {
		return fail(stderr, "%v", err)
	}
	g := rig.New(home, laight, stdout)
	worktrees := g.Worktrees(r)

	if r.Live() {
		plan := []string{}
		if srv.HasSession(r.Session) {
			ws, _ := srv.Windows(r.Session)
			plan = append(plan, fmt.Sprintf("stop tmux session %s (%s)", r.Session, strings.Join(ws, ", ")))
		}
		hops, err := rig.Groups(r)
		for _, h := range hops {
			plan = append(plan, fmt.Sprintf("stop shell step %s (process group %d)", h.Step, h.Pgid))
		}
		if err != nil {
			for _, h := range r.Active {
				if h.Pgid > 0 {
					plan = append(plan, fmt.Sprintf("leave shell step %s running (process group %d): %v", h.Step, h.Pgid, err))
				}
			}
		}
		if r.Spec.OnFinish.Failure == "destroy" {
			for _, wt := range worktrees {
				plan = append(plan, "delete worktree "+wt+", with any uncommitted changes")
			}
		} else if len(worktrees) > 0 {
			plan = append(plan, fmt.Sprintf("keep %d worktree(s) (on_finish.failure: keep); `laight abort %s` again deletes them", len(worktrees), r.Short()))
		}
		status := r.Status
		if engineDied(srv, r) {
			status = "its engine died"
		}
		if !confirm(fmt.Sprintf("Abort run %s (%s, %s):", r.Short(), r.Workflow, status), plan, yes, stdout, stderr) {
			return 1
		}
		reason := ""
		if engineDied(srv, r) {
			reason = rig.EngineDied
		}
		if err := g.Down(r.ID, state.Aborted, reason); err != nil {
			return fail(stderr, "%v", err)
		}
		fmt.Fprintf(stdout, "run %s aborted\n", r.Short())
		return 0
	}

	if len(worktrees) == 0 {
		fmt.Fprintf(stdout, "run %s is %s and has no worktrees left; nothing to do\n", r.Short(), r.Status)
		return 0
	}
	plan := make([]string, len(worktrees))
	for i, wt := range worktrees {
		plan[i] = "delete worktree " + wt + ", with any uncommitted changes"
	}
	if !confirm(fmt.Sprintf("Run %s (%s) is %s.", r.Short(), r.Workflow, r.Status), plan, yes, stdout, stderr) {
		return 1
	}
	removed, errs := g.RemoveWorktrees(r.ID)
	state.Append(home, state.Event{Run: r.ID, Type: "run.cleaned", Data: map[string]any{"removed": len(removed)}})
	if len(errs) > 0 {
		return fail(stderr, "%v", errors.Join(errs...))
	}
	return 0
}

// engineDied reports whether a live run has lost its engine: the window exited or was closed, or
// the tmux session or server is gone (a reboot). Such a run never ends on its own, and laight
// doesn't resume it (CLAUDE.md §4). When tmux can't say, it says no.
func engineDied(srv tmux.Server, r *state.Run) bool {
	if !r.Live() {
		return false
	}
	alive, err := srv.Alive(r.Session, rig.EngineWindow)
	return !alive && (err == nil || errors.Is(err, tmux.ErrGone))
}

func deadEngine(r *state.Run) string {
	return fmt.Sprintf("run %s: its engine died, so it will never finish; clean it up with: laight abort %s", r.Short(), r.Short())
}

// findRun resolves [run] for attach and abort: a short or full id prefix, or the project's only
// live run when none is given (that needs to be inside the project).
func findRun(args []string, live func(*state.Run) bool) (string, tmux.Server, *state.Run, error) {
	home, err := state.Home()
	if err != nil {
		return "", tmux.Server{}, nil, err
	}
	srv := tmux.Server{Socket: state.Socket(home)}
	ref, repo := "", ""
	if len(args) > 0 {
		ref = args[0]
	} else {
		p, err := spec.FindProject(".")
		if err != nil {
			return "", srv, nil, fmt.Errorf("name a run, or run this inside its project: %w", err)
		}
		repo = p.Root
	}
	r, err := state.Find(home, repo, ref, live)
	return home, srv, r, err
}

// confirm lists what will happen and asks; --yes skips the question. Without a terminal to ask
// in, it refuses rather than guessing.
func confirm(title string, plan []string, yes bool, stdout, stderr io.Writer) bool {
	fmt.Fprintln(stdout, title)
	for _, p := range plan {
		fmt.Fprintln(stdout, "  - "+p)
	}
	if yes {
		return true
	}
	if !stdinTerminal() {
		fmt.Fprintln(stderr, "laight: no terminal to confirm in; add --yes")
		return false
	}
	fmt.Fprint(stdout, "Go ahead? [y/N] ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(line)); a == "y" || a == "yes" {
		return true
	}
	fmt.Fprintln(stdout, "nothing changed")
	return false
}

func flagYes(args []string) ([]string, bool) {
	var rest []string
	yes := false
	for _, a := range args {
		if a == "--yes" || a == "-y" {
			yes = true
			continue
		}
		rest = append(rest, a)
	}
	return rest, yes
}

// homeAndBinary returns laight's home and the absolute path of this binary, which the rig puts
// in hooks and settings.
func homeAndBinary() (string, string, error) {
	home, err := state.Home()
	if err != nil {
		return "", "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	return home, exe, nil
}

func stdinTerminal() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

func interactive() bool { return stdinTerminal() && term.IsTerminal(int(os.Stdout.Fd())) }
