package engine

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/berni23/laight/internal/spec"
	"github.com/berni23/laight/internal/state"
)

// scrubRun is a run whose seat "lead" holds the secret LAIGHT_SECRET_TOK, started.
func scrubRun(t *testing.T, secret string) *state.Run {
	t.Helper()
	t.Setenv("LAIGHT_SECRET_TOK", secret)
	w := &spec.Workflow{Seats: map[string]*spec.Seat{"lead": {Env: spec.StringMap{"TOK": `{{ secret "tok" }}`}}}}
	return &state.Run{Spec: w, Seats: map[string]*state.Seat{"lead": {Up: true}}}
}

func scrubOne(e *Engine, r *state.Run, data map[string]any) map[string]any {
	return e.scrubEvents(r, []state.Event{{Type: "step.done", Data: data}})[0].Data
}

func TestScrubEventsValues(t *testing.T) {
	r := scrubRun(t, "hunter2-xyz")
	out := scrubOne(&Engine{}, r, map[string]any{"out": map[string]any{
		"hunter2-xyz": "key", // a key
		"nested":      []any{map[string]any{"k": "is hunter2-xyz"}},
		"num":         json.Number("7"), // a number stays one
	}})["out"].(map[string]any)
	if _, ok := out["***"]; !ok || len(out) != 3 {
		t.Errorf("key not scrubbed: %v", out)
	}
	if got := out["nested"].([]any)[0].(map[string]any)["k"]; got != "is ***" {
		t.Errorf("nested = %v", got)
	}
	if out["num"] != json.Number("7") {
		t.Errorf("num = %#v", out["num"])
	}
}

// A secret made of digits reaches `laight done` as a JSON number (#124 review).
func TestScrubEventsNumber(t *testing.T) {
	r := scrubRun(t, "987654")
	out := scrubOne(&Engine{}, r, map[string]any{"out": map[string]any{"pin": json.Number("987654")}})["out"].(map[string]any)
	if out["pin"] != "***" {
		t.Errorf("pin = %#v", out["pin"])
	}
}

// Secrets are stripped before control characters are, as inbox.Put does (#124 review).
func TestScrubEventsSecretWithControlChar(t *testing.T) {
	r := scrubRun(t, "s3c\x1bret")
	out := scrubOne(&Engine{}, r, map[string]any{"out": map[string]any{"k": "x s3c\x1bret"}})["out"].(map[string]any)
	if out["k"] != "x ***" {
		t.Errorf("k = %q", out["k"])
	}
	f := &state.Failure{Seat: "lead", Reason: "r s3c\x1bret", Detail: "d s3c\x1bret"}
	(&Engine{}).redact(r, f)
	if f.Reason != "r ***" || f.Detail != "d ***" {
		t.Errorf("failure = %q, %q", f.Reason, f.Detail)
	}
}

// When a started seat's secrets can't be read, what an agent wrote is left out of the event; the
// rest of it, and the caller's map, are untouched.
func TestScrubEventsUnreadableSecret(t *testing.T) {
	r := scrubRun(t, "x")
	r.Spec.Seats["lead"].Env["MISSING"] = `{{ secret "laight-test-missing-xyz" }}`
	var log bytes.Buffer
	data := map[string]any{"out": map[string]any{"k": "v"}, "matrix": map[string]any{"t": "a"}, "exit": "handoff"}
	got := scrubOne(&Engine{Log: &log}, r, data)
	if _, has := got["out"]; has {
		t.Errorf("out kept: %v", got)
	}
	if _, has := got["matrix"]; has {
		t.Errorf("matrix kept: %v", got)
	}
	if got["exit"] != "handoff" || data["out"] == nil || data["matrix"] == nil {
		t.Errorf("event %v, caller's map %v", got, data)
	}
	if !strings.Contains(log.String(), "left out of events") {
		t.Errorf("no warning: %q", log.String())
	}
}

// A seat that hasn't started yet may have an env that can't render until an earlier step's output
// exists (a matrix-only seat, started with its copy): it doesn't hide outputs (#124 review).
func TestScrubEventsSeatNotStarted(t *testing.T) {
	r := scrubRun(t, "hunter2-xyz")
	r.Spec.Seats["dev"] = &spec.Seat{Env: spec.StringMap{"F": "{{ .steps.plan.out.file }}"}}
	var log bytes.Buffer
	got := scrubOne(&Engine{Log: &log}, r, map[string]any{"out": map[string]any{"k": "is hunter2-xyz"}})
	if out, _ := got["out"].(map[string]any); out == nil || out["k"] != "is ***" {
		t.Errorf("event %v; log %q", got, log.String())
	}
}
