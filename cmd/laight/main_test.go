package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/berni23/laight/schema"
)

func TestRun(t *testing.T) {
	tests := []struct {
		args     []string
		code     int
		inStdout string
		inStderr string
	}{
		{args: []string{"version"}, code: 0, inStdout: "laight dev"},
		{args: []string{"help"}, code: 0, inStdout: "Usage:"},
		{args: nil, code: 2, inStderr: "Usage:"},
		{args: []string{"nope"}, code: 2, inStderr: `unknown command "nope"`},
		{args: []string{"init", "x"}, code: 1, inStderr: "usage: laight init"},
	}
	for _, tt := range tests {
		var out, errOut bytes.Buffer
		if code := run(tt.args, &out, &errOut); code != tt.code {
			t.Errorf("run(%q) = %d, want %d", tt.args, code, tt.code)
		}
		if !strings.Contains(out.String(), tt.inStdout) {
			t.Errorf("run(%q) stdout = %q, want it to contain %q", tt.args, out.String(), tt.inStdout)
		}
		if !strings.Contains(errOut.String(), tt.inStderr) {
			t.Errorf("run(%q) stderr = %q, want it to contain %q", tt.args, errOut.String(), tt.inStderr)
		}
	}
}

// gitRepo makes an empty git repo on branch main and changes into it.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "-b", "main", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	t.Chdir(dir)
	return dir
}

func runOK(t *testing.T, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := run(args, &out, &errOut); code != 0 {
		t.Fatalf("laight %s = %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, out.String(), errOut.String())
	}
	return out.String()
}

func TestInitValidate(t *testing.T) {
	dir := gitRepo(t)
	home := t.TempDir() // never the real ~/.laight, whose config.yaml would be warned about
	t.Setenv("LAIGHT_HOME", home)
	out := runOK(t, "init")
	if !strings.Contains(out, "✓ issue-cycle: 6 steps, 2 seats") {
		t.Errorf("init output:\n%s", out)
	}
	wf := filepath.Join(dir, ".laight", "workflows", "issue-cycle.yaml")
	b, err := os.ReadFile(wf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "base: main") {
		t.Error("base not filled in")
	}
	// A test binary isn't a release: the editor reads main's schema (#108).
	if first, _, _ := strings.Cut(string(b), "\n"); first != "# yaml-language-server: $schema="+schema.WorkflowURL {
		t.Errorf("schema line: %s", first)
	}
	// No temporary folder left behind.
	if m, _ := filepath.Glob(filepath.Join(dir, ".laight-init-*")); len(m) > 0 {
		t.Errorf("left behind: %v", m)
	}

	// A second init changes nothing.
	var o, e bytes.Buffer
	if code := run([]string{"init"}, &o, &e); code != 1 || !strings.Contains(e.String(), "already exists") {
		t.Errorf("second init = %d, %q", code, e.String())
	}

	// validate works from a subfolder, by id and for everything.
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	runOK(t, "validate")
	runOK(t, "validate", "issue-cycle")

	// The parked inbox's config files are not read: validate says so, and still passes (#107).
	if out := runOK(t, "validate"); strings.Contains(out, "not read") {
		t.Errorf("warned with no config file:\n%s", out)
	}
	for _, f := range []string{filepath.Join(dir, ".laight", "laight.yaml"), filepath.Join(home, "config.yaml")} {
		if err := os.WriteFile(f, []byte("queue: { type: files }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if out := runOK(t, "validate"); !strings.Contains(out, f+": warning: not read by this laight") {
			t.Errorf("no warning for %s:\n%s", f, out)
		}
		os.Remove(f)
	}

	// A broken workflow fails with file, line and the reason.
	broken := strings.Replace(string(b), "pass: approve", "pass: aprove", 1)
	if err := os.WriteFile(wf, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	o.Reset()
	e.Reset()
	code := run([]string{"validate"}, &o, &e)
	if code != 1 || !regexpMatch(`issue-cycle\.yaml:\d+: error: steps\[3\]\.next_hop\.on\.pass: unknown step "aprove"`, o.String()) {
		t.Errorf("validate = %d\n%s%s", code, o.String(), e.String())
	}

	o.Reset()
	e.Reset()
	if code := run([]string{"validate", "nope"}, &o, &e); code != 1 || !strings.Contains(e.String(), "workflows: issue-cycle") {
		t.Errorf("validate nope = %d, %q", code, e.String())
	}
}

func TestInitOutsideGit(t *testing.T) {
	t.Chdir(t.TempDir())
	var o, e bytes.Buffer
	if code := run([]string{"init"}, &o, &e); code != 1 || !strings.Contains(e.String(), "git repository") {
		t.Errorf("init outside git = %d, %q", code, e.String())
	}
}

func regexpMatch(pattern, s string) bool { return regexp.MustCompile(pattern).MatchString(s) }

func TestVersionFrom(t *testing.T) {
	info := func(v string) *debug.BuildInfo { return &debug.BuildInfo{Main: debug.Module{Version: v}} }
	for _, c := range []struct {
		ldflags string
		bi      *debug.BuildInfo
		want    string
	}{
		{"0.1.0", info("v0.1.0"), "0.1.0"}, // GoReleaser's ldflags win
		{"dev", info("v0.1.0"), "v0.1.0"},  // go install …@v0.1.0
		{"dev", info("v0.0.0-20261122093000-abcdef123456"), "v0.0.0-20261122093000-abcdef123456"},
		{"dev", info("(devel)"), "dev"},
		{"dev", info(""), "dev"},
		{"dev", nil, "dev"},
	} {
		if got := versionFrom(c.ldflags, c.bi); got != c.want {
			t.Errorf("versionFrom(%q, %v): %q, want %q", c.ldflags, c.bi, got, c.want)
		}
	}
}

// Inside a git hook or `rebase -x` the calling shell names its repo in GIT_DIR, which `git -C`
// doesn't override: init works on the repo it is run in, with that repo's branch (#102).
func TestInitIgnoresCallerGitDir(t *testing.T) {
	other := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "-b", "theirs", other).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	dir := gitRepo(t)
	t.Setenv("LAIGHT_HOME", t.TempDir())
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	runOK(t, "init")
	b, err := os.ReadFile(filepath.Join(dir, ".laight", "workflows", "issue-cycle.yaml"))
	if err != nil {
		t.Fatalf("init wrote nothing in the repo it ran in: %v", err)
	}
	if !strings.Contains(string(b), "base: main") {
		t.Errorf("base isn't this repo's branch:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(other, ".laight")); err == nil {
		t.Error("init wrote into the caller's repo")
	}
}
