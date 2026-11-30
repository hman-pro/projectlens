package workspace

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/storage"
)

func codeRun(sha, status, errText string, at time.Time) *storage.IndexRunRecord {
	r := &storage.IndexRunRecord{Stage: "code", Status: status, CommitSHA: sha, ErrorText: errText, StartedAt: at}
	if status == "completed" {
		r.CompletedAt = &at
	}
	return r
}

func TestDeriveMemberStatusState(t *testing.T) {
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	done := codeRun("aaa", "completed", "", at)
	failed := codeRun("bbb", "failed", "boom", at.Add(time.Hour))
	tests := []struct {
		name      string
		in        StatusInputs
		state     string
		stale     *bool
		lastRunOK bool
	}{
		{"missing", StatusInputs{NotReady: "missing"}, "missing", nil, false},
		{"not ready", StatusInputs{NotReady: "not_ready: no config"}, "not_ready", nil, false},
		{"never indexed", StatusInputs{Head: "h"}, "not_indexed", nil, false},
		{"only a failed run", StatusInputs{Latest: failed, Head: "h"}, "not_indexed", nil, true},
		{"ready and current", StatusInputs{Indexed: done, Latest: done, Head: "aaa"}, "ready", ptr(false), true},
		{"ready, HEAD moved", StatusInputs{Indexed: done, Latest: done, Head: "ccc"}, "ready", ptr(true), true},
		{"ready, unknown head", StatusInputs{Indexed: done, Latest: done}, "ready", ptr(true), true},
		{"ready, dirty", StatusInputs{Indexed: done, Latest: done, Head: "aaa", Dirty: true}, "ready", ptr(true), true},
		{"ready, later run failed", StatusInputs{Indexed: done, Latest: failed, Head: "aaa"}, "ready", ptr(false), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.Slug = "a"
			got := DeriveMemberStatus(tc.in)
			if got.Repo != "a" || got.State != tc.state {
				t.Fatalf("repo=%q state=%q, want a/%s", got.Repo, got.State, tc.state)
			}
			if (got.Stale == nil) != (tc.stale == nil) || (got.Stale != nil && *got.Stale != *tc.stale) {
				t.Fatalf("stale = %v, want %v", deref(got.Stale), deref(tc.stale))
			}
			if (got.LastRun != nil) != tc.lastRunOK {
				t.Fatalf("last_run = %+v", got.LastRun)
			}
		})
	}
}

func TestDeriveMemberStatusFields(t *testing.T) {
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	done := codeRun("aaa", "completed", "", at)
	failed := codeRun("bbb", "failed", "boom", at.Add(time.Hour))
	s := DeriveMemberStatus(StatusInputs{Slug: "a", Indexed: done, Latest: failed, Head: "aaa",
		ByStage: map[string]storage.IndexRunRecord{"code": *done}})
	if s.IndexedCommit != "aaa" || s.LastIndexedAt != at.Format(time.RFC3339) {
		t.Fatalf("indexed = %q at %q", s.IndexedCommit, s.LastIndexedAt)
	}
	if s.LastRun.Status != "failed" || s.LastRun.Error != "boom" || s.LastRun.Stage != "code" {
		t.Fatalf("last_run = %+v", s.LastRun)
	}
	if s.LastRun.CompletedAt != "" {
		t.Fatalf("failed run has completed_at %q", s.LastRun.CompletedAt)
	}
	if s.Stages["code"].Status != "completed" {
		t.Fatalf("stages = %+v", s.Stages)
	}
}

func TestMemberStatusJSONKeys(t *testing.T) {
	keys := func(v any) string {
		raw, _ := json.Marshal(v)
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		var ks []string
		for k := range m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		return strings.Join(ks, ",")
	}
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	done := codeRun("aaa", "completed", "", at)
	full := DeriveMemberStatus(StatusInputs{Slug: "a", Indexed: done, Latest: done, Head: "aaa",
		ByStage: map[string]storage.IndexRunRecord{"code": *done}})
	full.Languages = map[string]LanguageStatus{"go": {Files: 1, Status: "ok"}}
	if got, want := keys(full), "dirty,head,indexed_commit,languages,last_indexed_at,last_run,repo,stages,stale,state"; got != want {
		t.Errorf("ready keys = %s, want %s", got, want)
	}
	if got, want := keys(DeriveMemberStatus(StatusInputs{Slug: "a", NotReady: "missing"})), "dirty,repo,state"; got != want {
		t.Errorf("missing keys = %s, want %s", got, want)
	}
	run := &WorkspaceRunView{ID: 1, Command: "index-all", Status: "completed", StartedAt: "x", CompletedAt: "y",
		Members: map[string]MemberOutcomeView{"a": {Outcome: "failed", Reason: "r"}}}
	if got, want := keys(run), "command,completed_at,id,members,started_at,status"; got != want {
		t.Errorf("run keys = %s, want %s", got, want)
	}
}

func ptr(b bool) *bool { return &b }

func deref(b *bool) any {
	if b == nil {
		return nil
	}
	return *b
}

// TestLanguagesFromMetrics reads index_status.languages from a code run's
// metrics as stored in JSONB (numbers decode as float64). Languages with
// zero files and malformed entries are dropped; a missing or empty map
// yields nil so the payload omits the field.
func TestLanguagesFromMetrics(t *testing.T) {
	metrics := map[string]any{
		"files": float64(5),
		"languages": map[string]any{
			"go":     map[string]any{"files": float64(2), "symbols": float64(9), "edges": float64(3), "status": "ok"},
			"csharp": map[string]any{"files": float64(3), "symbols": float64(20), "edges": float64(7), "status": "degraded", "reason": "parse errors"},
			"python": map[string]any{"files": float64(0), "symbols": float64(0), "edges": float64(0), "status": "ok"},
			"ruby":   map[string]any{"files": float64(1), "symbols": float64(2), "edges": float64(0), "status": "ok", "dropped_edges": float64(4)},
			"bogus":  "not a map",
		},
	}
	got := LanguagesFromMetrics(metrics)
	want := map[string]LanguageStatus{
		"go":     {Files: 2, Symbols: 9, Edges: 3, Status: "ok"},
		"csharp": {Files: 3, Symbols: 20, Edges: 7, Status: "degraded", Reason: "parse errors"},
		"ruby":   {Files: 1, Symbols: 2, Status: "ok", DroppedEdges: 4},
	}
	if len(got) != len(want) {
		t.Fatalf("languages = %+v, want %+v", got, want)
	}
	for lang, w := range want {
		if got[lang] != w {
			t.Errorf("languages[%s] = %+v, want %+v", lang, got[lang], w)
		}
	}

	for _, m := range []map[string]any{nil, {}, {"languages": map[string]any{}}, {"languages": "x"}} {
		if got := LanguagesFromMetrics(m); got != nil {
			t.Errorf("LanguagesFromMetrics(%v) = %v, want nil", m, got)
		}
	}
}

func TestDataFromMetrics(t *testing.T) {
	metrics := map[string]any{"data": map[string]any{
		"accesses": float64(12), "extracted": float64(9), "inferred": float64(2),
		"ambiguous": float64(1), "references": float64(1),
		"matched_decls": []any{"catalogs[0] a.B", "access_classes[0] a.C"},
	}}
	d := DataFromMetrics(metrics, 3)
	want := MemberData{Accesses: 12, Extracted: 9, Inferred: 2, Ambiguous: 1, References: 1, Unresolved: 3,
		MatchedDecls: []string{"catalogs[0] a.B", "access_classes[0] a.C"}}
	if !reflect.DeepEqual(*d, want) {
		t.Fatalf("data = %+v, want %+v", *d, want)
	}
	b, _ := json.Marshal(d)
	if got := string(b); got != `{"accesses":12,"extracted":9,"inferred":2,"ambiguous":1,"references":1,"unresolved":3}` {
		t.Fatalf("json = %s", got)
	}
	// A run from before the declaration has no data metric: zero counts, no
	// matched list (so the unmatched check knows it cannot judge).
	z := DataFromMetrics(map[string]any{}, 0)
	if z == nil || z.Accesses != 0 || z.MatchedDecls != nil {
		t.Fatalf("zero = %+v", z)
	}
}

func TestDeriveMemberStatusDataBlock(t *testing.T) {
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	done := codeRun("aaa", "completed", "", at)
	done.Metrics = map[string]any{"data": map[string]any{"accesses": float64(4)}}
	in := StatusInputs{Slug: "a", Indexed: done, Latest: done, Head: "aaa", DataDeclared: true, Unresolved: 2}
	s := DeriveMemberStatus(in)
	if s.Data == nil || s.Data.Accesses != 4 || s.Data.Unresolved != 2 {
		t.Fatalf("data = %+v", s.Data)
	}
	in.DataDeclared = false
	if DeriveMemberStatus(in).Data != nil {
		t.Fatal("no declaration, no data block")
	}
	in.DataDeclared, in.Indexed = true, nil
	if DeriveMemberStatus(in).Data != nil {
		t.Fatal("a member never indexed has no data block")
	}
}

func TestCountUnresolved(t *testing.T) {
	node := func(cat, mem string) storage.DataNodeRow {
		return storage.DataNodeRow{DataNode: storage.DataNode{Kind: "cosmos", Name: mem, Catalog: cat, Member: mem}}
	}
	nodes := []storage.DataNodeRow{
		node("c", "USERS"), node("c", "GONE"), node("c", "GONE"), // duplicates count once
		{DataNode: storage.DataNode{Kind: "cosmos", Name: "users"}}, // not a catalog node
	}
	known := CatalogKeys{}
	known.Add([]storage.CatalogValue{{Catalog: "c", Member: "USERS", Value: "users"}})
	if got := CountUnresolved(nodes, known); got != 1 {
		t.Fatalf("unresolved = %d, want 1", got)
	}
}

func TestUnmatchedDecls(t *testing.T) {
	decl := &config.DataDeclaration{
		Catalogs:      []config.DataCatalog{{Class: "a.B"}, {Class: "x.Y"}},
		AccessClasses: []config.DataAccessClass{{Class: "a.C", Methods: []config.DataMethod{{Name: "q"}}}},
	}
	ready := func(matched ...string) MemberStatus {
		return MemberStatus{State: StateReady, Data: &MemberData{MatchedDecls: matched}}
	}
	got, ok := UnmatchedDecls(decl, []MemberStatus{ready("catalogs[0] a.B"), ready("access_classes[0] a.C")})
	if !ok || !reflect.DeepEqual(got, []string{"catalogs[1] x.Y", "access_classes[0].methods[0] q"}) {
		t.Fatalf("unmatched = %v ok=%v", got, ok)
	}
	for name, ms := range map[string][]MemberStatus{
		"member not indexed": {ready("catalogs[0] a.B"), {State: StateNotIndexed}},
		"member missing":     {ready(), {State: StateMissing}},
		"no data metric":     {ready("catalogs[0] a.B"), {State: StateReady, Data: &MemberData{}}},
		"no members":         nil,
	} {
		if _, ok := UnmatchedDecls(decl, ms); ok {
			t.Errorf("%s: must not compute", name)
		}
	}
	if _, ok := UnmatchedDecls(nil, []MemberStatus{ready()}); ok {
		t.Error("no declaration: must not compute")
	}
	// Everything matched: computed, empty.
	all := decl.IDs()
	if got, ok := UnmatchedDecls(decl, []MemberStatus{ready(all...)}); !ok || len(got) != 0 {
		t.Fatalf("all matched = %v ok=%v", got, ok)
	}
}
