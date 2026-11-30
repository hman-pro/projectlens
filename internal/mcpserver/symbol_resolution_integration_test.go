//go:build integration

package mcpserver

import (
	"strings"
	"testing"
)

// The smoke fixture declares Save on several types (Go SQLStore and Store,
// C# SqlRepo, MemRepo and IRepo), so a bare "Save" is ambiguous.

func TestGetSymbolContext_Ambiguous(t *testing.T) {
	srv := multilangServer(t)
	p, res := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"name": "Save"})
	if p.NotFound || !p.Ambiguous {
		t.Fatalf("Save: not_found=%v ambiguous=%v, want ambiguous", p.NotFound, p.Ambiguous)
	}
	if p.CandidateCount < 2 || len(p.Candidates) != p.CandidateCount {
		t.Fatalf("candidate_count=%d len=%d, want >=2 and equal", p.CandidateCount, len(p.Candidates))
	}
	for _, c := range p.Candidates {
		if c.ScipSymbol == "" {
			t.Errorf("candidate %+v has no scip_symbol", c)
		}
	}
	if len(p.Callers) != 0 || len(p.Callees) != 0 {
		t.Errorf("ambiguous answer carries relations: %+v", p)
	}
	if text := extractText(t, res); !strings.Contains(text, "scip_symbol") {
		t.Errorf("text lacks scip_symbol hint: %s", text)
	}
}

func TestGetSymbolContext_ByScip(t *testing.T) {
	srv := multilangServer(t)
	amb, _ := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"name": "Save"})
	var scip string
	for _, c := range amb.Candidates {
		if c.Language == "go" && strings.Contains(c.ScipSymbol, "SQLStore") {
			scip = c.ScipSymbol
		}
	}
	if scip == "" {
		t.Fatalf("no Go SQLStore.Save candidate in %+v", amb.Candidates)
	}
	p, _ := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"scip_symbol": scip})
	if p.NotFound || p.Ambiguous || p.Target.ScipSymbol != scip {
		t.Fatalf("by scip = %+v, want target %q", p, scip)
	}
	if !containsHit(p.Callers, "go", "main") {
		t.Errorf("callers = %v, want main", hitNames(p.Callers))
	}
}

func TestGetSymbolContext_UnknownScip(t *testing.T) {
	srv := multilangServer(t)
	p, _ := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"scip_symbol": "go nope nope . Nope()."})
	if !p.NotFound {
		t.Fatalf("unknown scip = %+v, want not_found", p)
	}
}

func TestGetSymbolContext_MissingArgs(t *testing.T) {
	srv := multilangServer(t)
	res, err := srv.handleGetSymbolContext(t.Context(), makeRequest(map[string]any{}))
	if err != nil || !res.IsError || !strings.Contains(extractText(t, res), "'name' or 'scip_symbol'") {
		t.Fatalf("res=%+v err=%v, want missing-argument error", res, err)
	}
}

func TestGetChangeHistory_Ambiguous(t *testing.T) {
	srv := multilangServer(t)
	p, _ := call[ChangeHistoryPayload](t, srv.handleGetChangeHistory, map[string]any{"name": "Save"})
	if p.NotFound || !p.Ambiguous || p.CandidateCount < 2 || len(p.Candidates) != p.CandidateCount {
		t.Fatalf("Save history = %+v, want ambiguous with candidates", p)
	}
	if len(p.Records) != 0 {
		t.Errorf("ambiguous answer carries records: %+v", p.Records)
	}
	f, _ := call[ChangeHistoryPayload](t, srv.handleGetChangeHistory, map[string]any{"name": "widget/widget.go"})
	if f.TargetKind != "file" {
		t.Errorf("file path target_kind = %q, want file", f.TargetKind)
	}
	one, _ := call[ChangeHistoryPayload](t, srv.handleGetChangeHistory, map[string]any{"scip_symbol": p.Candidates[0].ScipSymbol})
	if one.Ambiguous || one.NotFound || one.TargetKind != "symbol" {
		t.Errorf("by scip = %+v, want one symbol", one)
	}
}
