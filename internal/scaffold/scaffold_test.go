package scaffold

import (
	"strings"
	"testing"
)

// The schema URL `init` is given is the one the workflow's first line names (#108), and the
// literal fill leaves the workflow's own templates alone.
func TestFilesSchemaURL(t *testing.T) {
	const url = "https://raw.githubusercontent.com/berni23/laight/v0.1.0/schema/workflow.schema.json"
	files, err := Files("dev", url)
	if err != nil {
		t.Fatal(err)
	}
	wf := string(files["workflows/issue-cycle.yaml"])
	if first, _, _ := strings.Cut(wf, "\n"); first != "# yaml-language-server: $schema="+url {
		t.Errorf("schema line: %s", first)
	}
	if strings.Contains(wf, "{{SCHEMA}}") || strings.Contains(wf, "{{BASE}}") {
		t.Error("placeholder left unfilled")
	}
	if !strings.Contains(wf, "base: dev") || !strings.Contains(wf, "{{ .base }}") {
		t.Error("base not filled, or the workflow's own templates touched")
	}
}
