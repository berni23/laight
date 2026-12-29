package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckVersion(t *testing.T) {
	for _, c := range []struct{ out, v, err string }{
		{"2.1.352 (Claude Code)\n", "2.1.352", ""},
		{MinClaude + " (Claude Code)", MinClaude, ""},
		{"2.2.0 (Claude Code)", "2.2.0", ""},
		{"3.0.1", "3.0.1", ""},
		{"2.10.0 (Claude Code)", "2.10.0", ""}, // numbers, not text: 10 > 1
		{"2.1.318 (Claude Code)", "2.1.318", "version 2.1.318 is older than " + MinClaude},
		{"2.0.999 (Claude Code)", "2.0.999", "older than"},
		{"1.9.999", "1.9.999", "older than"},
		{"Claude Code", "", ErrNoVersion.Error()},
		{"", "", ErrNoVersion.Error()},
	} {
		v, err := checkVersion(c.out)
		if v != c.v || (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("checkVersion(%q) = %q, %v; want %q, %q", c.out, v, err, c.v, c.err)
		}
	}
}

// CheckClaude runs the `claude` on PATH: one too old, none at all, one that prints no version.
func TestCheckClaude(t *testing.T) {
	bin := t.TempDir()
	fake := func(script string) {
		if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")

	fake(`echo "9.0.0 (Claude Code)"`)
	if v, err := CheckClaude(context.Background()); v != "9.0.0" || err != nil {
		t.Errorf("new: %q, %v", v, err)
	}
	fake(`echo "2.1.100 (Claude Code)"`)
	if _, err := CheckClaude(context.Background()); err == nil || !strings.Contains(err.Error(), "older than "+MinClaude) {
		t.Errorf("old: %v", err)
	}
	fake(`echo hello`)
	if _, err := CheckClaude(context.Background()); !errors.Is(err, ErrNoVersion) {
		t.Errorf("no version: %v", err)
	}
	fake(`echo broken >&2; exit 3`)
	if _, err := CheckClaude(context.Background()); err == nil || errors.Is(err, ErrNoVersion) {
		t.Errorf("failing: %v", err)
	}
	os.Remove(filepath.Join(bin, "claude"))
	if _, err := CheckClaude(context.Background()); err == nil || !strings.Contains(err.Error(), "no `claude` on PATH") {
		t.Errorf("missing: %v", err)
	}
}
