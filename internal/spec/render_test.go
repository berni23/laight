package spec

import (
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"
)

func TestRender(t *testing.T) {
	t.Setenv("LAIGHT_SECRET_GH_THIS_REPO", "s3cret")
	data := map[string]any{"inputs": map[string]any{"issue": "42"}, "base": "dev"}
	for _, tt := range []struct{ in, want, err string }{
		{in: "plain", want: "plain"},
		{in: "#{{ .inputs.issue }} into {{ .base }}", want: "#42 into dev"},
		{in: `{{ secret "gh-this-repo" }}`, want: "s3cret"},
		{in: "{{ .inputs.nope }}", err: "nope"},
		{in: `{{ secret "laight-test-missing-xyz" }}`, err: "LAIGHT_SECRET_LAIGHT_TEST_MISSING_XYZ"},
	} {
		got, used, err := RenderWithSecrets("t", tt.in, data)
		if tt.err == "" && strings.Contains(tt.in, "secret") && (len(used) != 1 || used[0] != "s3cret") {
			t.Errorf("Render(%q) used secrets %q", tt.in, used)
		}
		switch {
		case tt.err != "" && (err == nil || !strings.Contains(err.Error(), tt.err)):
			t.Errorf("Render(%q) error = %v, want %q", tt.in, err, tt.err)
		case tt.err == "" && (err != nil || got != tt.want):
			t.Errorf("Render(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
	// Plain Render renders what reaches panes: no secrets there.
	if got, err := Render("t", `{{ secret "gh-this-repo" }}`, data); err == nil || strings.Contains(got, "s3cret") {
		t.Errorf("Render with secret = %q, %v; want an error", got, err)
	}
}

// fakeKeychain puts a stand-in for the OS keychain's lookup (`security` on macOS, `secret-tool`
// on Linux) first on PATH, running script.
func fakeKeychain(t *testing.T, script string) {
	t.Helper()
	name := map[string]string{"darwin": "security", "linux": "secret-tool"}[goruntime.GOOS]
	if name == "" {
		t.Skip("no keychain lookup on " + goruntime.GOOS)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A keychain lookup that doesn't answer (a locked keychain waiting on a prompt nobody sees) says
// so, still as an access problem; one that answers "no" is not found (#94).
func TestSecretKeychain(t *testing.T) {
	defer func(d time.Duration) { secretTimeout = d }(secretTimeout)
	secretTimeout = 300 * time.Millisecond

	fakeKeychain(t, "echo kc-value")
	if v, err := Secret("laight-test-kc"); err != nil || v != "kc-value" {
		t.Errorf("found: %q, %v", v, err)
	}

	fakeKeychain(t, "exec sleep 5")
	start := time.Now()
	_, err := Secret("laight-test-kc")
	if !errors.Is(err, ErrNoSecret) || !strings.Contains(err.Error(), "didn't answer within 300ms") ||
		strings.Contains(err.Error(), "not found") || !strings.Contains(err.Error(), "LAIGHT_SECRET_LAIGHT_TEST_KC") {
		t.Errorf("timed out: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("waited %s for the lookup", time.Since(start))
	}

	fakeKeychain(t, "exit 44")
	if _, err := Secret("laight-test-kc"); !errors.Is(err, ErrNoSecret) || !strings.Contains(err.Error(), `secret "laight-test-kc" not found`) {
		t.Errorf("missing: %v", err)
	}

	t.Setenv("LAIGHT_SECRET_LAIGHT_TEST_KC", "from-env")
	if v, err := Secret("laight-test-kc"); err != nil || v != "from-env" {
		t.Errorf("env first: %q, %v", v, err)
	}
}
