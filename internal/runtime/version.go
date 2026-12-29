package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"syscall"
	"time"

	"github.com/berni23/laight/internal/proc"
	"github.com/berni23/laight/internal/tmux"
)

// MinClaude is the oldest Claude Code laight supports: the newest version one of the
// behaviours it relies on was checked on (CLAUDE.md §12.2: the Stop hook's background_tasks
// and the transcripts as a seat's clock; hooks, deny rules and auto mode on older ones).
const MinClaude = "2.1.319"

// ErrNoVersion is CheckClaude's error when `claude --version` ran but showed no version:
// laight can't tell, which is no reason to refuse a run.
var ErrNoVersion = errors.New("can't read a version from `claude --version`")

var versionRE = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// claudeVersionTimeout is how long `claude --version` gets to answer.
var claudeVersionTimeout = 15 * time.Second

// CheckClaude runs `claude --version` and returns the version it reports, with an error when
// there is no `claude` to run, or it is older than MinClaude. It runs with the environment the
// engine and its seats will get, so it finds the `claude` they will.
func CheckClaude(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, claudeVersionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "--version")
	for k, v := range tmux.Environ(os.Environ()) {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	// Its own session, as a credential's check: no terminal to stop on, stopped whole.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if cmd.Process != nil {
		proc.StopGroup(cmd.Process.Pid, time.Second)
	}
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return "", fmt.Errorf("no `claude` on PATH: a claude-code seat needs Claude Code %s or newer", MinClaude)
	case ctx.Err() != nil:
		return "", fmt.Errorf("`claude --version` didn't answer in %s", claudeVersionTimeout)
	case err != nil:
		return "", fmt.Errorf("`claude --version`: %v", err)
	}
	return checkVersion(string(out))
}

// checkVersion reads the version in what `claude --version` printed ("2.1.352 (Claude Code)").
func checkVersion(out string) (string, error) {
	v := versionRE.FindString(out)
	if v == "" {
		return "", ErrNoVersion
	}
	if older(v, MinClaude) {
		return v, fmt.Errorf("version %s is older than %s, the oldest laight supports: update it (`claude update`)", v, MinClaude)
	}
	return v, nil
}

// older reports whether version a comes before b, both "X.Y.Z".
func older(a, b string) bool {
	pa, pb := versionRE.FindStringSubmatch(a), versionRE.FindStringSubmatch(b)
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x < y
		}
	}
	return false
}
