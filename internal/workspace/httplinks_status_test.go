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

// TestHTTPLinkRunViewHostMapAndPathStates (T030): the view decodes the run
// summary's host_map and each member's path_states and path_sources, and
// renders them as detail lines.
func TestHTTPLinkRunViewHostMapAndPathStates(t *testing.T) {
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	done := storage.HTTPLinkRun{ID: 3, StartedAt: at, CompletedAt: at, Trigger: "index-all", Status: "completed",
		Summary: json.RawMessage(`{"counts":{"matched":1},"host_map":{"declared":true,"entries":2},
			"members":{"web":{"facts_commit":"abc","path_states":{"resolved":40,"partial":12,"unresolved":31},"path_sources":true},
			"old":{"facts_commit":"d","path_states":{"resolved":1,"partial":0,"unresolved":0},"path_sources":false},
			"none":{"no_facts":true}}}`)}
	v := NewHTTPLinkRunView(done, done, true)
	if v.HostMap == nil || !v.HostMap.Declared || v.HostMap.Entries != 2 {
		t.Fatalf("host_map = %+v", v.HostMap)
	}
	w := v.Members["web"]
	if w.PathStates == nil || *w.PathStates != (HTTPLinkPathStates{Resolved: 40, Partial: 12, Unresolved: 31}) || !w.PathSources {
		t.Fatalf("web member = %+v", w)
	}
	want := []string{
		"host map: declared, 2 entries",
		"old: paths 1 resolved, 0 partial, 0 unresolved; no path sources, re-index",
		"web: paths 40 resolved, 12 partial, 31 unresolved",
	}
	if got := v.DetailLines(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("detail lines:\n%q\nwant\n%q", got, want)
	}
	raw, _ := json.Marshal(v)
	if !strings.Contains(string(raw), `"path_sources":false`) {
		t.Errorf("view JSON lacks path_sources:false for the version-1 member: %s", raw)
	}
	if !strings.Contains(string(raw), `"host_map":{"declared":true,"entries":2}`) || !strings.Contains(string(raw), `"path_states":{"resolved":40,"partial":12,"unresolved":31}`) {
		t.Errorf("view JSON: %s", raw)
	}

	// A summary from before spec 010 has neither: no host map line is invented.
	old := storage.HTTPLinkRun{ID: 2, StartedAt: at, CompletedAt: at, Status: "completed",
		Summary: json.RawMessage(`{"counts":{"matched":1},"members":{"web":{"facts_commit":"abc"}}}`)}
	v = NewHTTPLinkRunView(old, old, true)
	if v.HostMap != nil || v.Members["web"].PathStates != nil || len(v.DetailLines()) != 0 {
		t.Errorf("old summary view = %+v lines %q", v, v.DetailLines())
	}
	v = NewHTTPLinkRunView(done, storage.HTTPLinkRun{}, false)
	if v.HostMap != nil || len(v.DetailLines()) != 0 {
		t.Errorf("no completed run: %+v", v)
	}
	none := NewHTTPLinkRunView(storage.HTTPLinkRun{ID: 1, StartedAt: at, CompletedAt: at, Status: "completed",
		Summary: json.RawMessage(`{"host_map":{"declared":false,"entries":0}}`)}, storage.HTTPLinkRun{ID: 1, StartedAt: at, CompletedAt: at, Status: "completed",
		Summary: json.RawMessage(`{"host_map":{"declared":false,"entries":0}}`)}, true)
	if got := none.DetailLines(); len(got) != 1 || got[0] != "host map: none declared" {
		t.Errorf("no map lines = %q", got)
	}
}
