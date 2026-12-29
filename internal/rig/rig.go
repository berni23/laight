// Package rig spins up and tears down the agents of one run: their git worktrees and their tmux
// windows. A rig lives exactly as long as its run.
package rig

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/berni23/laight/internal/inbox"
	"github.com/berni23/laight/internal/proc"
	"github.com/berni23/laight/internal/runtime"
	"github.com/berni23/laight/internal/spec"
	"github.com/berni23/laight/internal/state"
	"github.com/berni23/laight/internal/tmux"
)

// EngineWindow is window 0 of every rig: the engine.
const EngineWindow = "engine"

// ReadyTimeout bounds how long a seat may take to start.
var ReadyTimeout = 90 * time.Second

// Rig drives the runs of one laight home.
type Rig struct {
	Home   string
	Laight string // absolute path of the laight binary, for hooks and `laight done`
	Tmux   tmux.Server
	Log    io.Writer // progress lines, shown in the engine window
}

// New returns the rig driver for home.
func New(home, laight string, log io.Writer) *Rig {
	return &Rig{Home: home, Laight: laight, Tmux: tmux.Server{Socket: state.Socket(home)}, Log: log}
}

func (g *Rig) logf(format string, args ...any) {
	if g.Log != nil {
		fmt.Fprintf(g.Log, format+"\n", args...)
	}
}

func (g *Rig) event(id, typ, seat string, data map[string]any) {
	if err := state.Append(g.Home, state.Event{Run: id, Type: typ, Seat: seat, Data: data}); err != nil {
		g.logf("warning: can't write events.jsonl: %v", err)
	}
}

// Up starts every seat of the run that isn't up yet: worktree, setup, window, ready. A seat that
// only matrix steps use doesn't start: the engine starts one instance of it per copy.
func (g *Rig) Up(ctx context.Context, id string) error {
	r, err := state.Load(g.Home, id)
	if err != nil {
		return err
	}
	if needsWorktree(r.Spec) && r.Base == "" {
		ref, err := baseRef(ctx, r.Repo, r.Spec.Base, g.logf)
		if err != nil {
			return err
		}
		if r, err = state.Update(g.Home, id, func(r *state.Run) error { r.Base = ref; return nil }); err != nil {
			return err
		}
	}
	names := make([]string, 0, len(r.Spec.Seats))
	for n := range r.Spec.Seats {
		if !r.Spec.MatrixOnly(n) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if s := r.Seats[name]; s != nil && s.Up && g.Tmux.HasWindow(r.Session, s.Window) && !g.Tmux.PaneDead(r.Session, s.Window) {
			continue
		}
		if err := g.seatUp(ctx, r, name); err != nil {
			return &SeatError{Seat: name, Err: err}
		}
	}
	return nil
}

// SeatError is a seat that couldn't start, so a failure report can name it.
type SeatError struct {
	Seat string
	Err  error
}

func (e *SeatError) Error() string { return "seat " + e.Seat + ": " + e.Err.Error() }

func (e *SeatError) Unwrap() error { return e.Err }

func needsWorktree(w *spec.Workflow) bool {
	for _, s := range w.Seats {
		if s.Cwd == "worktree" {
			return true
		}
	}
	return false
}

// seatUp starts a seat, or a seat instance of a matrix copy (dev#2), which has a window, a
// worktree and a session of its own.
func (g *Rig) seatUp(ctx context.Context, r *state.Run, name string) error {
	seat := r.Spec.SeatOf(name)
	if seat == nil {
		return fmt.Errorf("no seat %q", name)
	}
	rt, err := runtime.For(seat.Runtime)
	if err != nil {
		return err
	}
	runDir := state.Dir(g.Home, r.ID)

	// Where the agent works. A seat started before (it crashed while idle) keeps its session
	// id, so the runtime can resume the conversation, and its setup record.
	// The engine's record of the seat (its step, turn…) carries over too.
	st := &state.Seat{}
	resume := false
	if prev := r.Seats[name]; prev != nil {
		*st = *prev
		st.Up = false
		if seat.Session == "fresh" {
			st.SessionID = ""
		}
		resume = st.SessionID != ""
	}
	st.Window = name
	save := func() error {
		_, err := state.Update(g.Home, r.ID, func(r *state.Run) error {
			if r.Seats == nil {
				r.Seats = map[string]*state.Seat{}
			}
			r.Seats[name] = st
			return nil
		})
		return err
	}
	switch seat.Cwd {
	case "worktree":
		if !st.Worktree { // a rerun's seat keeps the worktree of the run it reruns, where it is
			st.Dir, st.Worktree = filepath.Join(runDir, "worktrees", name), true
		}
		if _, err := os.Stat(st.Dir); errors.Is(err, os.ErrNotExist) {
			st.SetupDone = false // a new tree: a rerun's may have been deleted since it was handed over
			// Recorded before it exists, so an abort or a failure in between still finds it.
			if err := save(); err != nil {
				return err
			}
			g.logf("%s: worktree at %s (%s)", name, st.Dir, r.Base)
			if err := git(ctx, r.Repo, "worktree", "add", "--detach", st.Dir, r.Base); err != nil {
				return err
			}
		}
		if seat.Setup != "" && !st.SetupDone {
			g.logf("%s: setup: %s", name, seat.Setup)
			if err := setup(ctx, st.Dir, seat.Setup, filepath.Join(runDir, "seats", name+".setup.log")); err != nil {
				return err
			}
			st.SetupDone = true
			if err := save(); err != nil {
				return err
			}
		}
	case "repo":
		st.Dir = r.Repo
	default:
		st.Dir = seat.Cwd
		if !filepath.IsAbs(st.Dir) {
			st.Dir = filepath.Join(r.Repo, st.Dir)
		}
		if fi, err := os.Stat(st.Dir); err != nil || !fi.IsDir() {
			return fmt.Errorf("cwd %s is not a folder", st.Dir)
		}
	}

	// How it starts: from the run's environment (the engine's), not the tmux server's, which is
	// some other shell's; minus secrets, which reach a seat only through its env (§12.4).
	own, err := seatEnv(r, seat)
	if err != nil {
		return err
	}
	env := tmux.Environ(os.Environ())
	for k := range env {
		if strings.HasPrefix(k, tmux.SecretPrefix) || k == inbox.RedactEnv {
			delete(env, k)
		}
	}
	maps.Copy(env, own)
	env["LAIGHT_RUN"], env["LAIGHT_SEAT"], env["LAIGHT_HOME"] = r.ID, name, g.Home
	if g.Laight != "" {
		// Agents learn `laight done`: the binary running this rig is the one they find first,
		// even when it isn't installed or has another name (a build in bin/). Only a link to it
		// goes first, never its folder: with brew that is /opt/homebrew/bin, whose `claude`
		// would shadow the user's.
		bin := filepath.Join(runDir, "bin")
		if err := os.MkdirAll(bin, 0o700); err != nil {
			return err
		}
		if err := os.Symlink(g.Laight, filepath.Join(bin, "laight")); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		env["PATH"] = bin + string(os.PathListSeparator) + env["PATH"]
	}
	if st.SessionID == "" {
		st.SessionID = uuid()
	}
	l := runtime.Launch{Name: r.Short() + "/" + name, Seat: seat, SessionID: st.SessionID, Resume: resume}
	if seat.Guidance != "" {
		l.Guidance = filepath.Join(r.SpecDir, filepath.FromSlash(seat.Guidance))
	}
	if b := rt.Settings(g.Laight, r.Spec.Deny(seat)); b != nil {
		l.Settings = filepath.Join(runDir, "seats", name+".settings.json")
		if err := os.WriteFile(l.Settings, b, 0o600); err != nil {
			return err
		}
	}
	ready := filepath.Join(runDir, "seats", name+".ready")
	os.Remove(ready)

	g.Tmux.KillWindow(r.Session, name) // a dead pane left from a crash
	envFile := filepath.Join(runDir, "seats", name+".env")
	stale, err := g.Tmux.Stale(env)
	if err != nil {
		return err
	}
	if err := tmux.WriteEnv(envFile, env, stale); err != nil {
		return err
	}
	if err := g.Tmux.NewWindow(r.Session, tmux.Window{Name: name, Dir: st.Dir, Cmd: tmux.EnvCmd(envFile, rt.Command(l))}); err != nil {
		os.Remove(envFile)
		return err
	}
	if err := g.Tmux.PipeTo(r.Session, name, filepath.Join(runDir, "seats", name+".log")); err != nil {
		return err
	}
	if err := save(); err != nil {
		return err
	}
	if err := g.waitReady(ctx, r.Session, name, rt, ready, st.Worktree); err != nil {
		return err
	}
	st.Up = true
	if err := save(); err != nil {
		return err
	}
	g.event(r.ID, "seat.up", name, map[string]any{"dir": st.Dir, "runtime": seat.Runtime})
	g.logf("%s: up (%s)", name, seat.Runtime)
	return nil
}

// waitReady waits for the SessionStart hook (runtimes with hooks) and answers the launch prompts
// the runtime allows, but only in a worktree laight created: elsewhere trusting a folder is the
// user's call.
func (g *Rig) waitReady(ctx context.Context, session, window string, rt runtime.Runtime, readyFile string, ownDir bool) error {
	deadline := time.Now().Add(ReadyTimeout)
	// After a key, wait for the screen to change before pressing another: a prompt that
	// repaints slowly would otherwise get extra keys, and a stray Enter would reach the agent.
	var sentOn string
	var sentAt time.Time
	for {
		if g.Tmux.PaneDead(session, window) {
			screen, _ := g.Tmux.Capture(session, window)
			return fmt.Errorf("exited while starting:\n%s", tail(screen, 15))
		}
		if !rt.Hooks() {
			return nil
		}
		if _, err := os.Stat(readyFile); err == nil {
			return nil
		}
		screen, err := g.Tmux.Capture(session, window)
		if err != nil {
			return err
		}
		settled := screen != sentOn || time.Since(sentAt) > 3*time.Second
		if key := runtime.Choose(screen, rt.Accept()); key != "" && settled {
			if !ownDir {
				return fmt.Errorf("waiting on a launch prompt; laight only answers it in its own worktrees, so answer it once with `laight attach`:\n%s", tail(screen, 15))
			}
			if err := g.Tmux.SendKeys(session, window, key); err != nil {
				return err
			}
			sentOn, sentAt = screen, time.Now()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not ready after %s:\n%s", ReadyTimeout, tail(screen, 15))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// Restart relaunches one seat: a fresh session, or a pane that died.
func (g *Rig) Restart(ctx context.Context, id, name string) error {
	r, err := state.Load(g.Home, id)
	if err != nil {
		return err
	}
	return g.seatUp(ctx, r, name)
}

// seatEnv renders the workflow's and the seat's env (the seat's wins). inbox.RedactEnv names the keys
// that hold a secret, never the values, so the seat's hooks can strip them from what they raise.
func seatEnv(r *state.Run, seat *spec.Seat) (map[string]string, error) {
	data := r.TemplateData(nil)
	env := map[string]string{}
	secret := map[string]bool{}
	for _, m := range []spec.StringMap{r.Spec.Env, seat.Env} {
		for k, v := range m {
			out, used, err := spec.RenderWithSecrets("env "+k, v, data)
			if err != nil {
				return nil, fmt.Errorf("env %s: %w", k, err)
			}
			env[k], secret[k] = out, len(used) > 0
		}
	}
	var keys []string
	for k, s := range secret {
		if s {
			keys = append(keys, k)
		}
	}
	if len(keys) > 0 {
		sort.Strings(keys)
		env[inbox.RedactEnv] = strings.Join(keys, ",")
	}
	return env, nil
}

// Secrets returns the values of a seat's secret env, so what the engine quotes of its pane can
// be stripped of them. The seat started with every one of them, so one that can't be read now
// is an error: the caller must not quote the pane.
func Secrets(r *state.Run, seat string) ([]string, error) {
	data := r.TemplateData(nil)
	var vals []string
	for _, m := range []spec.StringMap{r.Spec.Env, r.Spec.SeatOf(seat).Env} {
		for k, v := range m {
			_, used, err := spec.RenderWithSecrets("env "+k, v, data)
			if err != nil {
				return nil, fmt.Errorf("env %s: %w", k, err)
			}
			vals = append(vals, used...)
		}
	}
	return vals, nil
}

// Groups returns the run's shell steps whose process group is still the one their command
// started: the pgid in run.json, from a hop that started since the machine last booted. After
// a reboot pids are reused, so that number may be any process of the user's; when the boot
// time is unknown, no group is trusted, and the error says why.
func Groups(r *state.Run) ([]*state.Hop, error) {
	boot, err := bootTime()
	if err != nil {
		return nil, fmt.Errorf("can't read the boot time: %w", err)
	}
	var hops []*state.Hop
	for _, h := range r.Active {
		if h.Pgid > 0 && h.Started.After(boot) {
			hops = append(hops, h)
		}
	}
	return hops, nil
}

var bootTime = proc.BootTime // a test can make it fail

// Down ends the run: it stops the engine (unless Down runs in it) and the seats, applies
// on_finish to the worktrees, records the final status and stops the tmux session last. The
// window Down itself runs in (the engine, or a seat where someone typed `laight abort`) is
// spared until then, so Down always gets to finish. status is Succeeded, Failed or Aborted.
func (g *Rig) Down(id, status, reason string) error {
	// Callers pass raw text (an error, a line of output): it goes to run.json and an event.
	reason = inbox.Scrub(inbox.Clean(reason))
	r, err := state.Load(g.Home, id)
	if err != nil {
		return err
	}
	self := g.Tmux.CurrentWindow(r.Session)
	windows := []string{EngineWindow} // first, so it can't race the teardown
	for _, s := range r.Seats {
		windows = append(windows, s.Window)
	}
	for _, w := range windows {
		if w == self {
			continue
		}
		if err := g.Tmux.KillWindow(r.Session, w); err != nil {
			g.logf("%s: %v", w, err)
		}
	}
	// A shell step's command has its own process group, which closing the engine's window
	// doesn't reach. A live engine stops it itself; this is for one that died.
	hops, err := Groups(r)
	if err != nil {
		g.logf("shell steps left running: %v", err)
	}
	for _, h := range hops {
		proc.StopGroup(h.Pgid, 5*time.Second)
	}
	policy := r.Spec.OnFinish.Failure
	if status == state.Succeeded {
		policy = r.Spec.OnFinish.Success
	}
	var errs []error
	removed := []string{}
	if policy == "destroy" {
		removed, errs = g.RemoveWorktrees(id)
	}
	now := time.Now().UTC()
	var failure *state.Failure
	if _, err := state.Update(g.Home, id, func(r *state.Run) error {
		r.Status, r.Error, r.Finished = status, reason, &now
		if status != state.Succeeded && r.Failure == nil {
			r.Failure = endFailure(r, status, reason, now)
		}
		failure = r.Failure
		return nil
	}); err != nil {
		errs = append(errs, err)
	}
	// Nobody is waiting on the run's items any more. Only now: an engine tick raises items under
	// the run's lock, and once the status above is recorded, no tick acts.
	inbox.Withdraw(g.Home, id)
	typ := "run.finished"
	switch status {
	case state.Failed:
		typ = "run.failed"
	case state.Aborted:
		typ = "run.aborted"
	}
	data := map[string]any{"status": status, "worktrees": policy, "removed": len(removed)}
	if reason != "" {
		data["error"] = reason
	}
	if failure != nil {
		data["failure"] = failure
	}
	g.event(id, typ, "", data)
	if err := g.Tmux.KillSession(r.Session); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// EngineDied is the reason a run whose engine died is aborted with: its report is a crash.
const EngineDied = "its engine died"

// endFailure is the failure report of a run that ends red without a step failing: an abort, or
// the rig or engine failing. It names the steps that were running.
func endFailure(r *state.Run, status, reason string, at time.Time) *state.Failure {
	f := &state.Failure{Kind: state.KindCrash, Reason: reason, At: at}
	if status == state.Aborted && reason != EngineDied {
		f.Kind = state.KindAborted
		if f.Reason == "" {
			f.Reason = "aborted with laight abort"
		}
	}
	if len(r.Active) > 0 {
		h := r.Active[0]
		f.Step, f.Hop, f.Seat, f.Copy = h.Step, h.N, h.Seat, h.Copy
	}
	return f
}

// Worktrees returns the run's worktrees that still exist. A run that was rerun has none: they
// went to the rerun, which works in them.
func (g *Rig) Worktrees(r *state.Run) []string {
	if r.RerunAs != "" {
		return nil
	}
	var dirs []string
	for _, s := range r.Seats {
		if s.Worktree {
			dirs = append(dirs, s.Dir)
		}
	}
	dirs = append(dirs, r.Kept...) // handed over by the run this one reruns, no seat's any more
	sort.Strings(dirs)
	dirs = slices.Compact(dirs)
	return slices.DeleteFunc(dirs, func(d string) bool { _, err := os.Stat(d); return err != nil })
}

// RemoveWorktrees deletes the run's worktrees, uncommitted changes included, and returns the ones
// it removed. It holds the run's lock, under which a rerun takes them over: a worktree is either
// handed over or deleted, never both.
func (g *Rig) RemoveWorktrees(id string) ([]string, []error) {
	var removed []string
	var errs []error
	if _, err := state.Update(g.Home, id, func(r *state.Run) error {
		removed, errs = g.removeWorktrees(r)
		return nil
	}); err != nil {
		errs = append(errs, err)
	}
	return removed, errs
}

func (g *Rig) removeWorktrees(r *state.Run) ([]string, []error) {
	var removed []string
	var errs []error
	ctx := context.Background()
	for _, dir := range g.Worktrees(r) {
		if err := git(ctx, r.Repo, "worktree", "remove", "--force", dir); err != nil {
			// The repo moved or the worktree is broken: delete the folder, then let git forget it.
			if err := os.RemoveAll(dir); err != nil {
				errs = append(errs, err)
				continue
			}
			git(ctx, r.Repo, "worktree", "prune")
		}
		removed = append(removed, dir)
		g.logf("removed worktree %s", dir)
	}
	return removed, errs
}

// baseRef is the ref worktrees start from: origin/<base> after a fetch, else the local branch.
func baseRef(ctx context.Context, repo, base string, logf func(string, ...any)) (string, error) {
	if git(ctx, repo, "remote", "get-url", "origin") == nil {
		fctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := git(fctx, repo, "fetch", "--quiet", "origin", base)
		cancel()
		if err != nil {
			logf("warning: can't fetch origin/%s, using what's local: %v", base, err)
		}
		if git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+base) == nil {
			return "origin/" + base, nil
		}
	}
	if git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+base) == nil {
		return base, nil
	}
	return "", fmt.Errorf("base branch %q not found locally or on origin (set `base:` in the workflow)", base)
}

func git(ctx context.Context, repo string, args ...string) error {
	c := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
	c.Env = tmux.GitEnv(os.Environ()) // `laight abort` in a git hook must not follow its GIT_DIR (#102)
	out, err := c.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("git %s: %s", args[0], msg)
	}
	return nil
}

// setupGrace is how long a setup's process group gets between SIGTERM and SIGKILL.
var setupGrace = 5 * time.Second

// setup runs a seat's setup command in its new worktree, output to logFile.
func setup(ctx context.Context, dir, cmd, logFile string) error {
	f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	c := exec.CommandContext(ctx, "sh", "-c", cmd)
	c.Dir, c.Stdout, c.Stderr = dir, f, f
	// Its log is not redacted: no secret, as for the seat (§12.4).
	c.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, tmux.SecretPrefix) })
	// Its own session, as a shell step's: no terminal for a prompt to stop on, and a process
	// group, so an interrupted setup and whatever a finished one left running are stopped whole.
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGTERM) }
	c.WaitDelay = setupGrace
	err = c.Run()
	if c.Process != nil {
		proc.StopGroup(c.Process.Pid, setupGrace)
	}
	if err != nil {
		b, _ := os.ReadFile(logFile)
		return fmt.Errorf("setup %q failed (%v):\n%s", cmd, err, tail(string(b), 15))
	}
	return nil
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n "), "\n")
	var keep []string
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			keep = append(keep, l)
		}
	}
	if len(keep) > n {
		keep = keep[len(keep)-n:]
	}
	return strings.Join(keep, "\n")
}

func uuid() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
