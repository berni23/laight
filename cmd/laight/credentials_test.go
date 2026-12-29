package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/berni23/laight/internal/runtime"
	"github.com/berni23/laight/internal/spec"
	"github.com/berni23/laight/internal/state"
	"github.com/berni23/laight/internal/tmux"
)

// The preflight (#62): a failing check with a login runs it (in the terminal) and checks again;
// without a terminal, or without a login, or still failing, the run doesn't start. Secrets the
// env reads are looked up too.
func TestPreflight(t *testing.T) {
	repo := t.TempDir()
	session := filepath.Join(t.TempDir(), "session")
	var logins []string
	defer func(f func(string, string) error) { loginCmd = f }(loginCmd)
	loginCmd = func(dir, command string) error {
		logins = append(logins, command)
		if command == "fix" {
			return os.WriteFile(session, nil, 0o600)
		}
		return nil
	}
	aws := spec.Credential{Check: "test -f " + session + " || { echo 'Token has expired' >&2; exit 255; }", Login: "fix"}
	for _, c := range []struct {
		name     string
		cred     spec.Credential
		terminal bool
		logins   int
		err      string // "" means the run may start
	}{
		{"login fixes it", aws, true, 1, ""},
		{"no terminal", aws, false, 0, "log in first (no terminal here): fix"},
		{"login doesn't help", spec.Credential{Check: aws.Check, Login: "noop"}, true, 1, "credential aws fails its check (exit 255: Token has expired)"},
		{"no login", spec.Credential{Check: aws.Check}, true, 0, "it has no login"},
	} {
		t.Run(c.name, func(t *testing.T) {
			os.Remove(session)
			logins = nil
			w := &spec.Workflow{Credentials: map[string]spec.Credential{"aws": c.cred, "gh": {Check: "true"}}}
			var out bytes.Buffer
			_, err := preflight(context.Background(), w, repo, c.terminal, &out)
			if len(logins) != c.logins {
				t.Errorf("logins %q", logins)
			}
			if (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
				t.Errorf("err %v, want %q\n%s", err, c.err, out.String())
			}
			if !strings.Contains(out.String(), "✓ credential gh") {
				t.Errorf("output:\n%s", out.String())
			}
		})
	}

	t.Setenv("LAIGHT_SECRET_LAIGHT_TEST_FOUND", "x")
	w := &spec.Workflow{Env: spec.StringMap{"A": `{{ secret "laight-test-found" }}`, "B": `{{ secret "laight-test-no-such-secret" }}`}}
	var out bytes.Buffer
	read, err := preflight(context.Background(), w, repo, true, &out)
	if read != nil || err == nil || !strings.Contains(err.Error(), `secret "laight-test-no-such-secret" not found`) ||
		!strings.Contains(out.String(), "✓ secret laight-test-found") || !strings.Contains(out.String(), "✕ secret laight-test-no-such-secret") {
		t.Errorf("secrets: %v\n%s", err, out.String())
	}
	if _, err := preflight(context.Background(), &spec.Workflow{}, repo, true, &out); err != nil {
		t.Errorf("nothing to check: %v", err)
	}
	// What it read, it hands on for the engine (#94).
	delete(w.Env, "B")
	if read, err := preflight(context.Background(), w, repo, true, &out); err != nil || len(read) != 1 || read["laight-test-found"] != "x" {
		t.Errorf("read %q, %v", read, err)
	}
}

// The engine's env holds each secret the preflight read, under its variable, unless the run's
// environment already sets that variable or the name makes none (#94).
func TestEngineEnvSecrets(t *testing.T) {
	env := engineEnv([]string{"LAIGHT_SECRET_SET=exported"}, "/h", map[string]string{"kc-only": "kc", "set": "other", "a b": "x"})
	if env["LAIGHT_SECRET_KC_ONLY"] != "kc" || env["LAIGHT_SECRET_SET"] != "exported" {
		t.Errorf("env %q", env)
	}
	for k := range env {
		if strings.Contains(k, " ") {
			t.Errorf("not a variable name: %q", k)
		}
	}
}

// `laight run` stops before the rig when a credential fails: no run, no tmux session.
func TestRunRefusedByPreflight(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	dir := gitRepo(t)
	home := t.TempDir()
	t.Setenv("LAIGHT_HOME", home)
	runOK(t, "init")
	wf := filepath.Join(dir, ".laight", "workflows", "issue-cycle.yaml")
	b, err := os.ReadFile(wf)
	if err != nil {
		t.Fatal(err)
	}
	src := strings.Replace(string(b), "\nseats:", "\ncredentials:\n  vault: { check: echo sealed >&2; exit 2 }\nseats:", 1)
	if src == string(b) {
		t.Fatal("no seats: in the scaffold")
	}
	if err := os.WriteFile(wf, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	// laight run warns about a config file it doesn't read, before the preflight (#107).
	unread := filepath.Join(dir, ".laight", "laight.yaml")
	if err := os.WriteFile(unread, []byte("queue: { type: files }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	code := run([]string{"run", "issue-cycle", "issue=1"}, &o, &e)
	if !strings.Contains(e.String(), unread+": warning: not read by this laight") {
		t.Errorf("run didn't warn about %s:\n%s", unread, e.String())
	}
	if code != 1 ||
		!strings.Contains(e.String(), "credential vault fails its check (exit 2: sealed)") || !strings.Contains(e.String(), "the run didn't start") {
		t.Fatalf("run = %d\nstdout: %s\nstderr: %s", code, o.String(), e.String())
	}
	if runs, _ := filepath.Glob(filepath.Join(home, "runs", "*")); len(runs) > 0 {
		t.Errorf("a run was created: %v", runs)
	}
}

// A seat whose secret can't be found at rig start fails the run as credential, naming the seat,
// its reason scrubbed. Here its name makes no variable name: the preflight reads it from the
// caller's environment, which can hold such a name, but can't hand it to the engine.
func TestEngineSeatSecretMissing(t *testing.T) {
	e := newRigEnv(t, "")
	t.Setenv(spec.SecretEnv("laight-test-no such-secret"), "x")
	writeWorkflow(t, e, fakeWorkflow(e.bin, `seats:
  a:
    runtime: shell
    command: sh
    cwd: repo
    env: { TOK: '{{ secret "laight-test-no such-secret" }}' }
steps:
  - { id: one, seat: a, objective: '"$L" done handoff' }
`))
	e.mustLaight("run", "demo")
	r := e.waitFailed(e.onlyRun().ID, state.KindCredential)
	if r.Failure.Seat != "a" || !strings.Contains(r.Failure.Reason, `secret "laight-test-no such-secret" not found`) {
		t.Errorf("failure %+v", r.Failure)
	}
}

// Ctrl-C during a check stops the check and the preflight at once; nothing is left running.
func TestPreflightInterrupted(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	w := &spec.Workflow{Credentials: map[string]spec.Credential{"slow": {Check: "echo $$ > " + pidFile + "; exec sleep 30"}}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := preflight(ctx, w, t.TempDir(), true, &bytes.Buffer{}); done <- err }()
	for range 100 {
		if _, err := os.Stat(pidFile); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "interrupted") {
			t.Errorf("err %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the preflight kept waiting for the check")
	}
	waitGone(t, readPid(t, pidFile))
}

// The engine runs with the environment `laight run` saw (and the preflight checked), even when
// laight's tmux server was started from another shell: a secret exported for this run reaches
// its seats.
func TestEngineGetsRunEnv(t *testing.T) {
	e := newRigEnv(t, "")
	// The server is already up, started without the secret.
	if err := e.srv.NewSession("other", tmux.Window{Name: "x", Cmd: "sleep 600"}); err != nil {
		t.Fatal(err)
	}
	writeWorkflow(t, e, fakeWorkflow(e.bin, `seats:
  a: { runtime: shell, command: sh, cwd: repo, env: { TOK: '{{ secret "laight-test-run-env" }}' } }
steps:
  - { id: one, seat: a, objective: 'test "$TOK" = from-this-shell && "$L" done handoff || "$L" done failed' }
`))
	c := exec.Command(e.bin, "run", "demo")
	c.Dir = e.repo
	c.Env = append(os.Environ(), "LAIGHT_HOME="+e.home, "LAIGHT_SECRET_LAIGHT_TEST_RUN_ENV=from-this-shell", "BAD-NAME=x")
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), "✓ secret laight-test-run-env") {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if r := e.waitEnded(e.onlyRun().ID); r.Status != state.Succeeded {
		t.Fatalf("status %s, failure %+v", r.Status, r.Failure)
	}
	if _, err := os.Stat(filepath.Join(state.Dir(e.home, e.onlyRun().ID), "engine.env")); !os.IsNotExist(err) {
		t.Errorf("engine.env left behind: %v", err)
	}
}

// A secret the preflight read from the keychain reaches the engine with the run: the engine
// never asks the keychain again, where a locked one's prompt would wait unseen (#94). The
// stand-in keychain answers once, so a second lookup fails the run.
func TestEngineGetsPreflightSecrets(t *testing.T) {
	name := map[string]string{"darwin": "security", "linux": "secret-tool"}[goruntime.GOOS]
	if name == "" {
		t.Skip("no keychain lookup on " + goruntime.GOOS)
	}
	e := newRigEnv(t, "")
	dir := t.TempDir()
	once := filepath.Join(dir, "asked")
	script := "#!/bin/sh\n[ -e " + once + " ] && exit 44\ntouch " + once + "\necho from-keychain\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	writeWorkflow(t, e, fakeWorkflow(e.bin, `seats:
  a: { runtime: shell, command: sh, cwd: repo, env: { TOK: '{{ secret "laight-test-kc-once" }}' } }
steps:
  - { id: one, seat: a, objective: 'test "$TOK" = from-keychain && "$L" done handoff || "$L" done failed' }
`))
	c := exec.Command(e.bin, "run", "demo")
	c.Dir = e.repo
	c.Env = append(os.Environ(), "LAIGHT_HOME="+e.home, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), "✓ secret laight-test-kc-once") {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if r := e.waitEnded(e.onlyRun().ID); r.Status != state.Succeeded {
		t.Fatalf("status %s, failure %+v", r.Status, r.Failure)
	}
}

// A seat starts from the environment of `laight run`, not from the tmux server's: what the
// server's shell had and this run's doesn't is gone, and no secret reaches the seat's window or
// its setup unless its env names it (#93, §12.4); nor does the caller's Claude Code session or
// git state.
func TestSeatGetsRunEnv(t *testing.T) {
	e := newRigEnv(t, "")
	// The server is already up, started from another shell with a secret and a stale value.
	other := exec.Command("tmux", "-L", e.srv.Socket, "new-session", "-d", "-s", "other", "sleep 600")
	other.Env = append(os.Environ(), "LAIGHT_SECRET_OLD=old-secret", "LAIGHT_TEST_STALE=old")
	if out, err := other.CombinedOutput(); err != nil {
		t.Fatalf("tmux: %v\n%s", err, out)
	}
	// A worktree seat, so its setup runs: its log isn't redacted, so it gets no secret either.
	writeWorkflow(t, e, fakeWorkflow(e.bin, `seats:
  a: { runtime: shell, command: sh, setup: '[ -z "$LAIGHT_SECRET_LAIGHT_TEST_NEW" ]' }
steps:
  - { id: one, seat: a, objective: '[ -z "$LAIGHT_SECRET_OLD$LAIGHT_SECRET_LAIGHT_TEST_NEW$LAIGHT_TEST_STALE$CLAUDECODE$CLAUDE_CODE_SESSION_ID$GIT_INDEX_FILE" ] && [ "$LAIGHT_TEST_FRESH$CLAUDE_CODE_USE_BEDROCK" = new1 ] && "$L" done handoff || "$L" done failed' }
`))
	c := exec.Command(e.bin, "run", "demo")
	c.Dir = e.repo
	// Started from inside a Claude Code session, or a git hook: none of that is the seat's.
	c.Env = append(os.Environ(), "LAIGHT_HOME="+e.home, "LAIGHT_SECRET_LAIGHT_TEST_NEW=new-secret", "LAIGHT_TEST_FRESH=new",
		"CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID=caller", "CLAUDE_CODE_USE_BEDROCK=1", "GIT_INDEX_FILE="+filepath.Join(t.TempDir(), "index"))
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if r := e.waitEnded(e.onlyRun().ID); r.Status != state.Succeeded {
		t.Fatalf("status %s, failure %+v", r.Status, r.Failure)
	}
}

// The engine's env file loads in sh whatever `laight run` inherited: a name bash's sh holds
// read-only would abort it, and the engine window with it.
func TestEngineEnvLoads(t *testing.T) {
	env := engineEnv([]string{"SHELLOPTS=braceexpand", "BASHOPTS=x", "UID=1", "EUID=1", "PPID=1", "FOO=bar", "BAD-NAME=x", "TMUX=/s,1,0"}, "/h", nil)
	file := filepath.Join(t.TempDir(), "engine.env")
	if err := tmux.WriteEnv(file, env, nil); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("sh", "-c", tmux.EnvCmd(file, `echo "$FOO $LAIGHT_HOME"`)).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "bar /h" {
		t.Fatalf("env file didn't load: %v\n%s", err, out)
	}
}

// A run with a claude-code seat checks Claude Code's version first (#111): too old, or none,
// and it doesn't start; a version laight can't read is said, not refused.
func TestPreflightClaudeVersion(t *testing.T) {
	old := claudeVersion
	t.Cleanup(func() { claudeVersion = old })
	calls := 0
	stand := func(v string, err error) {
		claudeVersion = func(context.Context) (string, error) { calls++; return v, err }
	}
	claude := &spec.Workflow{Seats: map[string]*spec.Seat{"impl": {Runtime: "claude-code"}, "sh": {Runtime: "shell"}}}
	run := func(w *spec.Workflow) (string, error) {
		var out bytes.Buffer
		_, err := preflight(context.Background(), w, t.TempDir(), false, &out)
		return out.String(), err
	}

	stand("2.1.352", nil)
	if out, err := run(claude); err != nil || !strings.Contains(out, "✓ claude-code 2.1.352") {
		t.Errorf("supported: %v\n%s", err, out)
	}
	stand("2.1.100", errors.New("version 2.1.100 is older than 2.1.319"))
	if out, err := run(claude); err == nil || !strings.Contains(err.Error(), "claude-code: version 2.1.100 is older") || !strings.Contains(out, "✕ claude-code") {
		t.Errorf("old: %v\n%s", err, out)
	}
	stand("", runtime.ErrNoVersion)
	if out, err := run(claude); err != nil || !strings.Contains(out, "? claude-code") {
		t.Errorf("unreadable: %v\n%s", err, out)
	}

	// No seat whose Claude Code the preflight can check: a shell seat, or a PATH of its own.
	calls = 0
	stand("", errors.New("must not run"))
	for _, w := range []*spec.Workflow{
		{Seats: map[string]*spec.Seat{"sh": {Runtime: "shell"}}},
		{Seats: map[string]*spec.Seat{"impl": {Runtime: "claude-code", Env: spec.StringMap{"PATH": "/opt/claude/bin"}}}},
	} {
		if out, err := run(w); err != nil || out != "" {
			t.Errorf("unchecked: %v\n%s", err, out)
		}
	}
	if calls != 0 {
		t.Errorf("checked %d times", calls)
	}
}
