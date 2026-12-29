package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/berni23/laight/internal/spec"
)

func TestNewID(t *testing.T) {
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	a, b := NewID(now), NewID(now.Add(time.Millisecond))
	if len(a) != 26 || strings.Trim(a, "0123456789ABCDEFGHJKMNPQRSTVWXYZ") != "" {
		t.Fatalf("NewID = %q, not a ULID", a)
	}
	if a >= b {
		t.Errorf("ids don't sort by time: %s >= %s", a, b)
	}
	if a[:10] != NewID(now)[:10] || a == NewID(now) {
		t.Error("same millisecond: want the same time part and a different random part")
	}
	// The ULID spec's example: 1469922850259 ms encodes as 01ARZ3NDEK.
	if got := NewID(time.UnixMilli(1469922850259))[:10]; got != "01ARZ3NDEK" {
		t.Errorf("time part = %s, want 01ARZ3NDEK", got)
	}
}

func TestShortOfShortID(t *testing.T) {
	if got := Short("AB12"); got != "ab12" {
		t.Errorf("Short(AB12) = %q", got)
	}
}

func TestCreateUpdateFind(t *testing.T) {
	ninety := spec.Duration(90 * time.Minute)
	home := t.TempDir()
	mk := func(id, repo, status string) {
		w := &spec.Workflow{ID: "wf", Timeouts: spec.Timeouts{Step: &ninety}}
		if err := Create(home, &Run{ID: id, Workflow: "wf", Repo: repo, Status: status, Spec: w}); err != nil {
			t.Fatal(err)
		}
	}
	mk("01M50RN02M7ZEN7P5Z5R18H4Z7", "/a", Running)
	mk("01M50RN02M7ZEN7P5Z5R18AAAA", "/a", Aborted)
	mk("01M50RN02M7ZEN7P5Z5R18BBBB", "/b", Running)

	r, err := Update(home, "01M50RN02M7ZEN7P5Z5R18H4Z7", func(r *Run) error { r.Status = Failed; return nil })
	if err != nil || r.Status != Failed {
		t.Fatalf("Update = %v, %v", r, err)
	}
	r, err = Load(home, "01M50RN02M7ZEN7P5Z5R18H4Z7")
	if err != nil || r.Status != Failed || r.Spec.Timeouts.Step == nil || *r.Spec.Timeouts.Step != ninety {
		t.Fatalf("Load after Update = %+v, %v", r, err)
	}

	live := func(r *Run) bool { return r.Live() }
	for _, tt := range []struct{ repo, ref, want, err string }{
		{ref: "18h4", want: "18h4z7"},
		{ref: "18H4Z7", want: "18h4z7"},
		{ref: "01M50RN02M7ZEN7P5Z5R18A", want: "18aaaa"},
		{ref: "18", err: "matches 3 runs"},
		{ref: "zz", err: `no run "zz"`},
		{repo: "/b", want: "18bbbb"},
		{repo: "/a", err: "no live run in this project; name one: 18h4z7 (wf, failed), 18aaaa (wf, aborted)"},
		{repo: "/c", err: "no runs in this project yet"},
	} {
		r, err := Find(home, tt.repo, tt.ref, live)
		switch {
		case tt.err != "" && (err == nil || !strings.Contains(err.Error(), tt.err)):
			t.Errorf("Find(%q, %q) error = %v, want %q", tt.repo, tt.ref, err, tt.err)
		case tt.err == "" && (err != nil || r.Short() != tt.want):
			t.Errorf("Find(%q, %q) = %v, %v; want %s", tt.repo, tt.ref, r, err, tt.want)
		}
	}
}

func TestEventsAndRegister(t *testing.T) {
	home := t.TempDir()
	if err := Create(home, &Run{ID: "01M50RN02M7ZEN7P5Z5R18H4Z7"}); err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"run.started", "seat.up"} {
		if err := Append(home, Event{Run: "01M50RN02M7ZEN7P5Z5R18H4Z7", Type: typ}); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := Events(home, "01M50RN02M7ZEN7P5Z5R18H4Z7")
	if err != nil || len(evs) != 2 || evs[1].Type != "seat.up" || evs[0].TS.IsZero() {
		t.Errorf("Events = %+v, %v", evs, err)
	}

	for range 2 {
		if err := Register(home, "/x/proj"); err != nil {
			t.Fatal(err)
		}
	}
	if err := Register(home, "/y/other"); err != nil {
		t.Fatal(err)
	}
	if s := Socket(home); s == "laight" || s == Socket(t.TempDir()) {
		t.Errorf("Socket(%s) = %s: want a name of its own", home, s)
	}
}

// Many writers finishing the same hop at once: exactly one wins, and the file is its write.
func TestWriteDoneFirstWins(t *testing.T) {
	home, id := t.TempDir(), "RUN"
	errs := make(chan error, 20)
	for i := range 20 {
		go func() {
			errs <- WriteDone(home, id, Done{Step: "s", Hop: 1, Exit: fmt.Sprint("e", i)})
		}()
	}
	won := 0
	for range 20 {
		switch err := <-errs; {
		case err == nil:
			won++
		case !errors.Is(err, ErrAlreadyDone):
			t.Fatal(err)
		}
	}
	d, err := ReadDone(home, id, "s", 1)
	if won != 1 || err != nil || d == nil || !strings.HasPrefix(d.Exit, "e") {
		t.Errorf("won %d, done %+v, %v", won, d, err)
	}
}

// A write that fails at the rename (here: a directory in the way) leaves no temp file behind.
func TestWriteFileFailedRenameCleansUp(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "x.idle")
	if err := os.MkdirAll(filepath.Join(file, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(file, []byte("x")); err == nil {
		t.Fatal("WriteFile over a non-empty directory succeeded")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".x.idle-*")); len(left) > 0 {
		t.Errorf("temp files left behind: %v", left)
	}
}

// A shell step's hop has no seat; it must not look like the step of a seat named "".
func TestActiveOnShellHop(t *testing.T) {
	r := &Run{Active: []*Hop{{Step: "merge", N: 1}, {Step: "fix", Seat: "impl", N: 2}}}
	if h := r.ActiveOn(""); h != nil {
		t.Errorf("ActiveOn(\"\") = %+v", h)
	}
	if h := r.ActiveOn("impl"); h == nil || h.Step != "fix" {
		t.Errorf("ActiveOn(impl) = %+v", h)
	}
}

// Run formats (#109): a new run is format 1, a run from before formats reads as 1, and a format
// this laight doesn't know is refused by Load, Update and Find, and never rewritten.
func TestRunFormat(t *testing.T) {
	home := t.TempDir()
	const id, legacy, newer = "01M50RN02M7ZEN7P5Z5R18H4Z7", "01M50RN02M7ZEN7P5Z5R18AAAA", "01M50RN02M7ZEN7P5Z5R18BBBB"
	if err := Create(home, &Run{ID: id, Repo: "/a", Status: Running}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(Dir(home, id), "run.json")); !strings.Contains(string(b), `"format": 1,`) {
		t.Errorf("new run.json has no format 1:\n%s", b)
	}
	write := func(id, body string) string {
		file := filepath.Join(Dir(home, id), "run.json")
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	write(legacy, `{"id": "`+legacy+`", "repo": "/a", "status": "failed"}`)
	if r, err := Load(home, legacy); err != nil || r.Format != 1 || r.Status != Failed {
		t.Errorf("Load(run with no format) = %+v, %v; want format 1", r, err)
	}
	body := `{"format": 2, "id": "` + newer + `", "repo": "/a", "status": "running", "new_field": {}}`
	file := write(newer, body)
	var fe *FormatError
	if _, err := Load(home, newer); !errors.As(err, &fe) || fe.Format != 2 || !strings.Contains(err.Error(), "run 18bbbb was written by a newer laight (run format 2; this one reads 1)") {
		t.Errorf("Load(format 2) = %v", err)
	}
	if _, err := Update(home, newer, func(r *Run) error { r.Status = Aborted; return nil }); !errors.As(err, &fe) {
		t.Errorf("Update(format 2) = %v", err)
	}
	if b, _ := os.ReadFile(file); string(b) != body {
		t.Errorf("run.json of format 2 was rewritten:\n%s", b)
	}
	if _, err := Find(home, "/a", "18bb", func(*Run) bool { return true }); !errors.As(err, &fe) {
		t.Errorf("Find(18bb) = %v, want the format error", err)
	}
	if r, err := Find(home, "/a", "", func(r *Run) bool { return r.Live() }); err != nil || r.ID != id {
		t.Errorf("Find(only live run) = %v, %v: a run it can't read must not count", r, err)
	}
	if err := Create(home, &Run{ID: "01M50RN02M7ZEN7P5Z5R18BBB0", Repo: "/a"}); err != nil {
		t.Fatal(err)
	}
	// A prefix naming a run it reads and one it doesn't is ambiguous, not the run it reads (#121).
	if r, err := Find(home, "/a", "18bbb", nil); err == nil || !strings.Contains(err.Error(), `"18bbb" matches 2 runs: 18bbb0 (), 18bbbb (run format 2)`) {
		t.Errorf("Find(18bbb) = %v, %v: want both runs named", r, err)
	}
	// Two runs it doesn't read under one prefix are named, not "no run".
	write("01M50RN02M7ZEN7P5Z5R18CCC1", `{"format": 3}`)
	write("01M50RN02M7ZEN7P5Z5R18CCC2", `{"format": 0}`)
	if r, err := Find(home, "/a", "18ccc", nil); err == nil || !strings.Contains(err.Error(), `"18ccc" matches 2 runs: 18ccc1 (run format 3), 18ccc2 (run format 0)`) {
		t.Errorf("Find(18ccc) = %v, %v: want both runs named with their format", r, err)
	}
	// A format of 0 is a format, not a missing field (#121).
	if _, err := Load(home, "01M50RN02M7ZEN7P5Z5R18CCC2"); err == nil || !strings.Contains(err.Error(), "run 18ccc2 is in run format 0, which this laight no longer reads (it reads 1)") {
		t.Errorf("Load(format 0) = %v", err)
	}
}
