package spec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"regexp"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"
)

// Render executes a workflow template against data (.inputs, .steps, .matrix, .base, .run).
// A missing key is an error, never an empty string. It has no `secret`: what it renders may be
// pasted into a pane, and panes are logged.
func Render(name, text string, data map[string]any) (string, error) {
	return render(name, text, data, template.FuncMap{})
}

// RenderWithSecrets is Render plus `secret "x"`, which reads $LAIGHT_SECRET_X, then the OS
// keychain (service "laight", account "x"). Only for values that never reach a pane or a log:
// env. It also returns the secret values it read, so a log of what uses them can strip them.
func RenderWithSecrets(name, text string, data map[string]any) (string, []string, error) {
	var used []string
	out, err := render(name, text, data, template.FuncMap{"secret": func(n string) (string, error) {
		v, err := Secret(n)
		if err == nil && v != "" {
			used = append(used, v)
		}
		return v, err
	}})
	return out, used, err
}

func render(name, text string, data map[string]any, funcs template.FuncMap) (string, error) {
	if !strings.Contains(text, "{{") {
		return text, nil
	}
	t, err := template.New(name).Option("missingkey=error").Funcs(funcs).Parse(text)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

// ErrNoSecret is what Secret's error matches (errors.Is) when it can't read a secret, because
// none is found or the lookup timed out: an access problem, not a template that is wrong.
// text/template keeps it reachable.
var ErrNoSecret = errors.New("secret not found")

// secretTimeout is the keychain lookup's limit: a locked keychain may wait on a password prompt.
var secretTimeout = 10 * time.Second

// unreadable is a secret lookup that didn't finish: errors.Is it ErrNoSecret, but its message
// doesn't claim the secret is missing.
type unreadable struct{ msg string }

func (e unreadable) Error() string        { return e.msg }
func (e unreadable) Is(target error) bool { return target == ErrNoSecret }

// SecretEnv is the environment variable that holds the named secret: LAIGHT_SECRET_ and the
// name in upper case, `-` and `.` as `_`.
func SecretEnv(name string) string {
	return "LAIGHT_SECRET_" + strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(name))
}

// Secret returns the named secret. The error never contains the value.
func Secret(name string) (string, error) {
	env := SecretEnv(name)
	if v, ok := os.LookupEnv(env); ok {
		return v, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), secretTimeout)
	defer cancel()
	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "security", "find-generic-password", "-s", "laight", "-a", name, "-w")
	case "linux":
		cmd = exec.CommandContext(ctx, "secret-tool", "lookup", "service", "laight", "account", name)
	}
	if cmd != nil {
		out, err := cmd.Output()
		if err == nil {
			return strings.TrimRight(string(out), "\r\n"), nil
		}
		if ctx.Err() != nil {
			return "", unreadable{fmt.Sprintf("secret %q: the OS keychain didn't answer within %s (a locked keychain may be waiting on a password prompt): unlock it, or set %s", name, secretTimeout, env)}
		}
	}
	return "", fmt.Errorf("secret %q not found: set %s or add it to the OS keychain (service laight, account %s): %w", name, env, name, ErrNoSecret)
}

// secretCall is a `secret "name"` call in a template.
var secretCall = regexp.MustCompile(`\bsecret\s+("(?:[^"\\]|\\.)*"|` + "`[^`]*`" + `)`)

// SecretNames is every secret the workflow's env reads by a literal name (the workflow's, the
// seats' and the shell steps'), sorted, each once: what `laight run` looks up before the rig
// starts.
func (w *Workflow) SecretNames() []string {
	seen := map[string]bool{}
	add := func(env StringMap) {
		for _, v := range env {
			if !strings.Contains(v, "{{") {
				continue
			}
			for _, m := range secretCall.FindAllStringSubmatch(v, -1) {
				if name, err := strconv.Unquote(m[1]); err == nil {
					seen[name] = true
				}
			}
		}
	}
	add(w.Env)
	for _, s := range w.Seats {
		add(s.Env)
	}
	for _, st := range w.Steps {
		add(st.Env)
	}
	return slices.Sorted(maps.Keys(seen))
}
