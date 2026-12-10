package workspace

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
)

func TestNewHTTPLinkRunView(t *testing.T) {
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	done := storage.HTTPLinkRun{ID: 3, StartedAt: at, CompletedAt: at, Trigger: "index-all", Status: "completed",
		Summary: json.RawMessage(`{"counts":{"matched":4,"model_linked":0,"possible":1,"unresolved":2,"external":3},
			"model":{"name":"nimble:9b","digest":"sha256:1","available":true,"enabled":true,"cutoff":null},
			"members":{"web":{"facts_commit":"abc"},"old":{"no_facts":true}}}`)}
	v := NewHTTPLinkRunView(done, done, true)
	if v.RunID != 3 || v.Status != "completed" || v.Counts == nil || v.Counts.Matched != 4 || v.Counts.External != 3 ||
		v.Model == nil || v.Model.Name != "nimble:9b" || !v.Model.Available || !v.Members["old"].NoFacts || v.Members["web"].FactsCommit != "abc" {
		t.Fatalf("completed view: %+v", v)
	}
	if got, want := v.Line(), "run 3 completed at 2026-05-01T12:00:00Z: matched 4, model_linked 0, possible 1, unresolved 2, external 3; model nimble:9b available"; got != want {
		t.Errorf("line:\n got %s\nwant %s", got, want)
	}

	// A failed latest row: status and error from it, counts from the completed one.
	failed := storage.HTTPLinkRun{ID: 4, StartedAt: at, CompletedAt: at, Trigger: "index-links", Status: "failed",
		Summary: json.RawMessage(`{"error":"boom","counts":{"matched":99}}`)}
	v = NewHTTPLinkRunView(failed, done, true)
	if v.RunID != 4 || v.Status != "failed" || v.Error != "boom" || v.Counts.Matched != 4 || v.Model.Name != "nimble:9b" {
		t.Fatalf("failed view: %+v", v)
	}
	if !strings.Contains(v.Line(), "run 4 failed") || !strings.Contains(v.Line(), "matched 4") {
		t.Errorf("failed line: %s", v.Line())
	}

	// No completed row: counts, model and members absent.
	v = NewHTTPLinkRunView(failed, storage.HTTPLinkRun{}, false)
	if v.Counts != nil || v.Model != nil || v.Members != nil || v.Error != "boom" {
		t.Fatalf("no completed: %+v", v)
	}
	if line := v.Line(); strings.Contains(line, "matched") || !strings.Contains(line, "run 4 failed") {
		t.Errorf("no-counts line: %s", line)
	}

	off := NewHTTPLinkRunView(done, done, true)
	off.Model = &HTTPLinkModel{Name: "m", Enabled: false}
	if !strings.HasSuffix(off.Line(), "model m off") {
		t.Errorf("off: %s", off.Line())
	}
	off.Model = &HTTPLinkModel{Name: "m", Enabled: true}
	if !strings.HasSuffix(off.Line(), "model m unavailable") {
		t.Errorf("unavailable: %s", off.Line())
	}
}
