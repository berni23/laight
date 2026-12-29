// Package tmux drives laight's own tmux server through the tmux CLI.
//
// Every call goes to one named server socket (`tmux -L <socket>`), so the user's own tmux sessions
// are never listed, touched or killed.
package tmux

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Server is one tmux server, addressed by its socket name.
type Server struct {
	Socket string
}

// Window says how to start a tmux window. Its environment is set by Cmd itself (see EnvCmd):
// `-e` needs tmux 3.2, and values on the tmux client's argv would show in `ps`.
type Window struct {
	Name string
	Dir  string
	Cmd  string // a shell command line; empty starts the default shell
}

// Version returns the installed tmux version string, e.g. "tmux 3.4".
func Version() (string, error) {
	out, err := exec.Command("tmux", "-V").Output()
	if err != nil {
		return "", fmt.Errorf("tmux not found: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (s Server) cmd(args ...string) *exec.Cmd {
	c := exec.Command("tmux", append([]string{"-L", s.Socket}, args...)...)
	// Run the client outside any tmux the caller is in, so tmux never refuses to nest. Without
	// secrets either: a client that starts the server gives it its environment, which every
	// later window of every run would inherit (§12.4).
	c.Env = clientEnv(os.Environ())
	return c
}

func (s Server) run(args ...string) (string, error) {
	var stderr bytes.Buffer
	c := s.cmd(args...)
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("tmux %s: %s", args[0], msg)
	}
	return string(out), nil
}

// HasSession reports whether the session exists.
func (s Server) HasSession(name string) bool {
	return s.cmd("has-session", "-t", "="+name).Run() == nil
}

// NewSession starts a detached session whose first window is w. Panes stay open after their
// command exits (remain-on-exit), so a crash leaves its last output on screen.
func (s Server) NewSession(name string, w Window) error {
	// remain-on-exit is set in the same client call, before the window's command can exit.
	// The server is laight's own, so a global window option touches nothing of the user's.
	args := []string{"start-server", ";", "set-option", "-g", "-w", "remain-on-exit", "on", ";",
		"new-session", "-d", "-s", name, "-n", w.Name, "-x", "220", "-y", "50"}
	_, err := s.run(append(args, windowArgs(w)...)...)
	return err
}

// NewWindow adds w to the session.
func (s Server) NewWindow(session string, w Window) error {
	args := []string{"new-window", "-d", "-t", "=" + session + ":", "-n", w.Name}
	_, err := s.run(append(args, windowArgs(w)...)...)
	return err
}

// SplitWindow adds a pane running w.Cmd under the window's own, 40% of its height, and gives it
// the focus. The window's command stays its first pane (see Alive); w.Name is not used.
func (s Server) SplitWindow(session, window string, w Window) error {
	args := []string{"split-window", "-v", "-l", "40%", "-t", target(session, window)}
	_, err := s.run(append(args, windowArgs(w)...)...)
	return err
}

func windowArgs(w Window) []string {
	var args []string
	if w.Dir != "" {
		args = append(args, "-c", w.Dir)
	}
	if w.Cmd != "" {
		args = append(args, w.Cmd)
	}
	return args
}

// SecretPrefix starts the name of every environment variable that holds a secret.
const SecretPrefix = "LAIGHT_SECRET_"

// Environ returns environ as a window's environment, for WriteEnv: minus what belongs to the
// caller's shell or terminal (tmux sets a window's own TERM, TMUX and TMUX_PANE) or to the
// session it runs in (callerBound), names sh can't export and names it holds read-only.
func Environ(environ []string) map[string]string {
	env := map[string]string{}
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		if shellName.MatchString(k) && !tmuxOwned[k] && !readOnly[k] && !callerBound[k] && !gitLocal[k] {
			env[k] = v
		}
	}
	return env
}

var (
	shellName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	tmuxOwned = map[string]bool{"TMUX": true, "TMUX_PANE": true, "TERM": true, "TERM_PROGRAM": true,
		"TERM_PROGRAM_VERSION": true, "COLUMNS": true, "LINES": true, "PWD": true, "OLDPWD": true, "SHLVL": true, "_": true}
	// Read-only in bash's sh: assigning or unsetting one aborts the env file, and the window with it.
	readOnly = map[string]bool{"SHELLOPTS": true, "BASHOPTS": true, "BASH_VERSINFO": true, "UID": true, "EUID": true, "PPID": true}
	// The session `laight run` was started from, when it is a Claude Code session (an agent
	// running laight): a seat holding them would take itself for its child, reach its IDE and
	// hold its messaging token. User settings (CLAUDE_CODE_USE_BEDROCK…) are not on the list.
	callerBound = setOf("CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SSE_PORT", "CLAUDE_CODE_SESSION_ID",
		"CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_SESSION_ATTENDED", "CLAUDE_CODE_EXECPATH",
		"CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN")
	// Git's repo-local names (`git rev-parse --local-env-vars`), set inside a git hook or
	// `rebase -x`: they would point every git command at the caller's repo, not the worktree.
	gitLocal = setOf("GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
		"GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE",
		"GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX",
		"GIT_INTERNAL_SUPER_PREFIX", "GIT_SHALLOW_FILE", "GIT_COMMON_DIR")
)

// GitEnv returns environ minus git's repo-local variables, for laight's own git commands:
// with GIT_DIR set, `git -C <dir>` still works on the caller's repo (#102).
func GitEnv(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return gitLocal[k]
	})
}

func setOf(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// Stale returns the names in the server's global environment that env doesn't set, for WriteEnv
// to unset: a window starts from the server's environment, which is that of whichever shell
// started it, maybe for another run. None when the server isn't running; any other error is
// returned, since the window would then inherit all of it. A secret among them (a server an
// older laight started) is removed from the server too, where any window could read it.
func (s Server) Stale(env map[string]string) ([]string, error) {
	out, err := s.run("show-environment", "-g")
	if err != nil {
		if noServer(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		k, _, ok := strings.Cut(line, "=")
		if _, set := env[k]; ok && !set && shellName.MatchString(k) && !tmuxOwned[k] && !readOnly[k] {
			names = append(names, k)
			if strings.HasPrefix(k, SecretPrefix) {
				if _, err := s.run("set-environment", "-g", "-u", k); err != nil {
					return nil, err
				}
			}
		}
	}
	return names, nil
}

// EnvCmd returns a command line that exports the variables in envFile (written by WriteEnv),
// deletes the file and then runs cmd (the user's shell when cmd is empty). It runs under sh,
// whatever the user's default shell is.
func EnvCmd(envFile, cmd string) string {
	if cmd == "" {
		cmd = `"${SHELL:-sh}"`
	}
	f := Quote(envFile)
	return Join([]string{"sh", "-c", "set -a && . " + f + " && set +a && rm -f " + f + " && exec " + cmd})
}

// WriteEnv writes env as an sh script readable only by the user, for EnvCmd. The script unsets
// the names in unset first (see Stale).
func WriteEnv(file string, env map[string]string, unset []string) error {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range unset {
		fmt.Fprintf(&b, "unset %s\n", k)
	}
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%s\n", k, Quote(env[k]))
	}
	return os.WriteFile(file, []byte(b.String()), 0o600)
}

// CurrentWindow returns the name of the window of session that this process runs in, or "" when
// it doesn't run inside that session of this server.
func (s Server) CurrentWindow(session string) string {
	pane, sock := os.Getenv("TMUX_PANE"), os.Getenv("TMUX")
	sockPath, _, _ := strings.Cut(sock, ",")
	if pane == "" || sockPath == "" || filepath.Base(sockPath) != s.Socket {
		return ""
	}
	out, err := s.run("display-message", "-p", "-t", pane, "#{session_name}\t#{window_name}")
	if err != nil {
		return ""
	}
	sess, win, _ := strings.Cut(strings.TrimSpace(out), "\t")
	if sess != session {
		return ""
	}
	return win
}

// target is session:window, matched exactly.
func target(session, window string) string { return "=" + session + ":" + window }

// pane is the window's own pane, the one its command runs in: its first, whichever has the focus
// (a pane split off later, like the engine's inbox, is below or beside it).
func pane(session, window string) string { return target(session, window) + ".{top-left}" }

// KillWindow stops one window and its process. A missing window is not an error.
func (s Server) KillWindow(session, window string) error {
	if !s.HasWindow(session, window) {
		return nil
	}
	_, err := s.run("kill-window", "-t", target(session, window))
	return err
}

// KillSession stops the session and every process in it. A missing session is not an error.
func (s Server) KillSession(name string) error {
	if !s.HasSession(name) {
		return nil
	}
	_, err := s.run("kill-session", "-t", "="+name)
	return err
}

// Windows lists the session's window names.
func (s Server) Windows(session string) ([]string, error) {
	out, err := s.run("list-windows", "-t", "="+session, "-F", "#{window_name}")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

// HasWindow reports whether the session has a window with that name.
func (s Server) HasWindow(session, window string) bool {
	ws, err := s.Windows(session)
	if err != nil {
		return false
	}
	for _, w := range ws {
		if w == window {
			return true
		}
	}
	return false
}

// PaneDead reports whether the window's command has exited (its pane is kept by remain-on-exit).
func (s Server) PaneDead(session, window string) bool {
	out, err := s.run("display-message", "-p", "-t", pane(session, window), "#{pane_dead}")
	return err == nil && strings.TrimSpace(out) == "1"
}

// ErrGone is returned by Alive when the window, its session or the whole server no longer exists.
var ErrGone = errors.New("window gone")

// noServer reports whether err says the server isn't running. tmux says "error connecting to
// <socket> (No such file or directory)" when the socket is missing; any other connect error (a
// socket it can't open) is not that.
func noServer(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "no server running") ||
		strings.Contains(msg, "error connecting to") && strings.Contains(msg, "No such file or directory")
}

// Alive reports whether the window's command, its first pane, is still running (a pane split
// off later, like the engine's inbox, doesn't count). It returns ErrGone when the window
// doesn't exist any more, and any other error when tmux couldn't say: a caller deciding that an
// agent crashed must not mistake one for the other.
func (s Server) Alive(session, window string) (bool, error) {
	// Panes come window by window, each window's in index order: its first line is its first pane.
	out, err := s.run("list-panes", "-s", "-t", "="+session, "-F", "#{window_name}\t#{pane_dead}")
	if err != nil {
		if strings.Contains(err.Error(), "can't find session") || noServer(err) {
			return false, ErrGone
		}
		return false, err
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if name, dead, _ := strings.Cut(line, "\t"); name == window {
			return dead != "1", nil
		}
	}
	return false, ErrGone
}

// Capture returns the visible text of the window's pane.
func (s Server) Capture(session, window string) (string, error) {
	return s.run("capture-pane", "-p", "-J", "-t", pane(session, window))
}

// PipeTo appends everything the window's pane prints to file.
func (s Server) PipeTo(session, window, file string) error {
	_, err := s.run("pipe-pane", "-o", "-t", pane(session, window), "cat >> "+Quote(file))
	return err
}

// SendKeys sends tmux key names (Enter, Down, "2"…) to the window. For text, use Paste.
func (s Server) SendKeys(session, window string, keys ...string) error {
	_, err := s.run(append([]string{"send-keys", "-t", pane(session, window)}, keys...)...)
	return err
}

// Paste types text into the window as one bracketed paste, then presses Enter.
func (s Server) Paste(session, window, text string) error {
	// A buffer of its own: two pastes into one window (the engine and a person) must not
	// delete each other's buffer.
	var id [6]byte
	rand.Read(id[:])
	buf := fmt.Sprintf("laight-%s-%s-%x", session, window, id)
	c := s.cmd("load-buffer", "-b", buf, "-")
	c.Stdin = strings.NewReader(text)
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("tmux load-buffer: %s", strings.TrimSpace(string(out)))
	}
	if _, err := s.run("paste-buffer", "-p", "-d", "-b", buf, "-t", pane(session, window)); err != nil {
		return err
	}
	return s.SendKeys(session, window, "Enter")
}

// AttachCmd returns the command that attaches the terminal to the session (at window, if set).
// Inside the user's own tmux it nests, since laight's sessions live on another server.
func (s Server) AttachCmd(session, window string) *exec.Cmd {
	t := "=" + session
	if window != "" {
		t = target(session, window)
	}
	c := s.cmd("attach-session", "-t", t)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c
}

// SelectWindow makes window the session's current one.
func (s Server) SelectWindow(session, window string) error {
	_, err := s.run("select-window", "-t", target(session, window))
	return err
}

// KillServer stops the whole server and removes its socket file. Only tests use it, on their
// own throwaway socket.
func (s Server) KillServer() error {
	err := s.cmd("kill-server").Run()
	// Where tmux puts -L sockets; the file outlives the server.
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	os.Remove(fmt.Sprintf("%s/tmux-%d/%s", dir, os.Getuid(), s.Socket))
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return nil // no server running
	}
	return err
}

// Quote quotes s for a POSIX shell (tmux runs window commands with the default shell).
func Quote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=:@,+%") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Join quotes each argument and joins them into one command line.
func Join(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = Quote(a)
	}
	return strings.Join(q, " ")
}

func clientEnv(env []string) []string {
	out := env[:0:0]
	for _, e := range env {
		if !strings.HasPrefix(e, "TMUX=") && !strings.HasPrefix(e, "TMUX_PANE=") && !strings.HasPrefix(e, SecretPrefix) {
			out = append(out, e)
		}
	}
	return out
}
