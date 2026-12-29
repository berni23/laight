package rig

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/berni23/laight/internal/inbox"
	"github.com/berni23/laight/internal/proc"
	"github.com/berni23/laight/internal/spec"
	"github.com/berni23/laight/internal/state"
)

// After a reboot the pgid in run.json may be any process of the user's: Down must not signal
// it. A group started since the boot is still stopped.
func TestDownSparesGroupsFromBeforeBoot(t *testing.T) {
	home := t.TempDir()
	group := func() (*exec.Cmd, <-chan error) {
		c := exec.Command("sleep", "300")
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Process.Kill() })
		done := make(chan error, 1)
		go func() { done <- c.Wait() }()
		return c, done
	}
	stranger, strangerDone := group()
	ours, oursDone := group()
	r := &state.Run{
		ID: state.NewID(time.Now()), Workflow: "demo", Status: state.Running, Session: "laight-demo-x",
		Spec: &spec.Workflow{OnFinish: spec.OnFinish{Success: "destroy", Failure: "keep"}},
		Active: []*state.Hop{
			{Step: "before", N: 1, Pgid: stranger.Process.Pid}, // started before the boot
			{Step: "since", N: 2, Pgid: ours.Process.Pid, Started: time.Now()},
		},
	}
	if err := state.Create(home, r); err != nil {
		t.Fatal(err)
	}
	if hops, err := Groups(r); err != nil || len(hops) != 1 || hops[0].Step != "since" {
		t.Errorf("groups = %+v, %v", hops, err)
	}
	// With no boot time, no group is trusted, and the caller hears why.
	bootTime = func() (time.Time, error) { return time.Time{}, errors.New("no sysctl") }
	if hops, err := Groups(r); err == nil || len(hops) != 0 {
		t.Errorf("groups without a boot time = %+v, %v", hops, err)
	}
	bootTime = proc.BootTime
	if err := New(home, "laight", io.Discard).Down(r.ID, state.Aborted, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-oursDone:
	case <-time.After(10 * time.Second):
		t.Error("the run's own group was not stopped")
	}
	select {
	case err := <-strangerDone:
		t.Errorf("a group from before the boot was signalled: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
}

// An engine tick runs under the run's lock and may raise an item while Down tears the run down.
// Down withdraws the run's items only once its final status is recorded under that lock, after
// which no tick acts: none is left behind.
func TestDownWithdrawsLateItems(t *testing.T) {
	home := t.TempDir()
	r := &state.Run{ID: state.NewID(time.Now()), Workflow: "demo", Status: state.Running, Session: "laight-demo-x",
		Spec: &spec.Workflow{OnFinish: spec.OnFinish{Success: "destroy", Failure: "keep"}}}
	if err := state.Create(home, r); err != nil {
		t.Fatal(err)
	}
	locked, release, ticked := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := state.Update(home, r.ID, func(r *state.Run) error {
			close(locked)
			<-release
			return inbox.Put(home, inbox.Item{ID: state.NewID(time.Now()), Run: r.ID, Kind: inbox.Failed, Title: "late"})
		})
		ticked <- err
	}()
	<-locked
	down := make(chan error, 1)
	go func() { down <- New(home, "laight", io.Discard).Down(r.ID, state.Aborted, "") }()
	time.Sleep(300 * time.Millisecond) // Down is now waiting for the lock
	close(release)
	if err := <-ticked; err != nil {
		t.Fatal(err)
	}
	if err := <-down; err != nil {
		t.Fatal(err)
	}
	if items, _ := inbox.Pending(home); len(items) != 0 {
		t.Errorf("left behind: %+v", items[0])
	}
}

// Down's reason is raw text from its caller: it reaches run.json's error and the run event
// redacted and without control characters, like the failure report (#96).
func TestDownScrubsReason(t *testing.T) {
	home := t.TempDir()
	r := &state.Run{ID: state.NewID(time.Now()), Workflow: "demo", Status: state.Running, Session: "laight-demo-x",
		Spec: &spec.Workflow{OnFinish: spec.OnFinish{Success: "destroy", Failure: "keep"}}}
	if err := state.Create(home, r); err != nil {
		t.Fatal(err)
	}
	const token = "ghp_Abc123Def456Ghi789Jkl012Mno345Pqr678"
	if err := New(home, "laight", io.Discard).Down(r.ID, state.Failed, "engine: token "+token+" \x1b[31mred"); err != nil {
		t.Fatal(err)
	}
	got, err := state.Load(home, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	events, err := os.ReadFile(filepath.Join(state.Dir(home, r.ID), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for what, s := range map[string]string{"error": got.Error, "failure": got.Failure.Reason, "events": string(events)} {
		if strings.Contains(s, token) || strings.Contains(s, "\x1b") || strings.Contains(s, `\u001b`) {
			t.Errorf("%s not scrubbed: %q", what, s)
		}
	}
	if !strings.Contains(got.Error, "engine: token") {
		t.Errorf("error = %q", got.Error)
	}
}

// A seat's env names the keys that hold a secret, never the values, and its hooks read them back.
func TestSeatEnvNamesSecrets(t *testing.T) {
	t.Setenv("LAIGHT_SECRET_GH", "s3cret-value")
	r := &state.Run{Spec: &spec.Workflow{Env: spec.StringMap{"PLAIN": "x", "TOKEN": `{{ secret "gh" }}`}}}
	env, err := seatEnv(r, &spec.Seat{Env: spec.StringMap{"OTHER": `pre-{{ secret "gh" }}`}})
	if err != nil {
		t.Fatal(err)
	}
	if env[inbox.RedactEnv] != "OTHER,TOKEN" {
		t.Errorf("%s = %q", inbox.RedactEnv, env[inbox.RedactEnv])
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	if got := inbox.SeatSecrets(); len(got) != 2 || got[0] != "pre-s3cret-value" || got[1] != "s3cret-value" {
		t.Errorf("SeatSecrets = %q", got)
	}
}

// A seat's secret that can't be read is an error, not a value left out: the engine then quotes
// none of the pane rather than one with that secret in it.
func TestSecrets(t *testing.T) {
	t.Setenv("LAIGHT_SECRET_ONE", "v1")
	w := &spec.Workflow{Seats: map[string]*spec.Seat{"a": {Env: spec.StringMap{"A": `{{ secret "one" }}`, "B": "plain"}}}}
	r := &state.Run{Spec: w}
	if got, err := Secrets(r, "a#2"); err != nil || len(got) != 1 || got[0] != "v1" {
		t.Errorf("Secrets = %v, %v", got, err)
	}
	w.Seats["a"].Env["C"] = `{{ secret "laight-test-missing-xyz" }}`
	if got, err := Secrets(r, "a"); err == nil {
		t.Errorf("a missing secret: %v, no error", got)
	}
}

// alive waits up to a second for process pid to be gone, and reports whether it still runs.
func alive(pid int) bool {
	for range 20 {
		if syscall.Kill(pid, 0) != nil {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}

// leftover reads the pid a setup command wrote to file, waiting for it to appear.
func leftover(t *testing.T, file string) int {
	t.Helper()
	for range 100 {
		if b, err := os.ReadFile(file); err == nil && strings.HasSuffix(string(b), "\n") {
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
			return pid
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("setup never wrote %s", file)
	return 0
}

// A seat's setup runs in its own session, with no terminal for a prompt to stop on, and what
// it leaves running (a dev server, a watcher) is stopped once it exits (#95).
func TestSetupOwnSessionAndLeftovers(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "setup.log")
	// A session leader's process group is its own pid; a child of the test's isn't.
	if err := setup(context.Background(), dir, `[ "$(ps -o pgid= -p $$ | tr -d ' ')" = "$$" ]`, log); err != nil {
		t.Errorf("setup doesn't lead its own process group: %v", err)
	}
	if err := setup(context.Background(), dir, "sleep 300 & echo $! > pid", log); err != nil {
		t.Fatal(err)
	}
	if pid := leftover(t, filepath.Join(dir, "pid")); alive(pid) {
		t.Errorf("what setup left running (pid %d) outlived it", pid)
	}
	// A failing setup's leftovers go too, and the error still shows its output.
	err := setup(context.Background(), dir, "sleep 300 & echo $! > pid2; echo boom; exit 3", log)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("failed setup: %v", err)
	}
	if pid := leftover(t, filepath.Join(dir, "pid2")); alive(pid) {
		t.Errorf("what a failed setup left running (pid %d) outlived it", pid)
	}
}

// An interrupted run (Ctrl-C, abort) stops a setup under way, children included.
func TestSetupStoppedWhole(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- setup(ctx, dir, "sleep 300 & echo $! > pid; wait", filepath.Join(dir, "setup.log")) }()
	pid := leftover(t, filepath.Join(dir, "pid"))
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("an interrupted setup reported success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("setup didn't stop when its context ended")
	}
	if alive(pid) {
		t.Errorf("setup's child (pid %d) outlived the interrupt", pid)
	}
}

// The rig's git commands work on the repo they name, whatever GIT_DIR the calling shell holds
// (`laight abort` from a git hook, #102).
func TestGitIgnoresCallerGitDir(t *testing.T) {
	repo, other := t.TempDir(), t.TempDir()
	for _, d := range []string{repo, other} {
		if out, err := exec.Command("git", "init", "-q", d).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
	}
	if out, err := exec.Command("git", "-C", repo, "config", "laight.mark", "1").CombinedOutput(); err != nil {
		t.Fatalf("git config: %v %s", err, out)
	}
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	if err := git(context.Background(), repo, "config", "--get", "laight.mark"); err != nil {
		t.Errorf("git ran on the caller's repo: %v", err)
	}
}
