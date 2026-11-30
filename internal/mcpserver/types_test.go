package mcpserver

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/workspace"
)

func TestEvidenceSpanJSONShape(t *testing.T) {
	e := EvidenceSpan{FilePath: "internal/foo/bar.go", LineStart: 10, LineEnd: 20}
	got, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"file_path":"internal/foo/bar.go","line_start":10,"line_end":20}`
	if string(got) != want {
		t.Fatalf("EvidenceSpan JSON shape:\n  got:  %s\n  want: %s", got, want)
	}
}

func TestDegradationJSONShape(t *testing.T) {
	d := Degradation{Degraded: true, Reason: "embedder unreachable", Fallback: "lexical-only"}
	got, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"degraded":true,"reason":"embedder unreachable","fallback":"lexical-only"}`
	if string(got) != want {
		t.Fatalf("Degradation JSON shape:\n  got:  %s\n  want: %s", got, want)
	}
}

func TestStageFreshnessJSONShape(t *testing.T) {
	t.Run("zero value omits optional fields", func(t *testing.T) {
		got, err := json.Marshal(StageFreshness{})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		want := `{"stage":"","status":""}`
		if string(got) != want {
			t.Fatalf("zero StageFreshness JSON:\n  got:  %s\n  want: %s", got, want)
		}
	})

	t.Run("populated emits all fields", func(t *testing.T) {
		s := StageFreshness{
			Stage:          "code",
			Status:         "completed",
			CommitSHA:      "abc1234",
			StartedAt:      "2026-05-18T10:00:00Z",
			CompletedAt:    "2026-05-18T10:05:00Z",
			AgeMinutes:     12.5,
			FilesProcessed: 42,
		}
		got, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		want := `{"stage":"code","status":"completed","commit_sha":"abc1234","started_at":"2026-05-18T10:00:00Z","completed_at":"2026-05-18T10:05:00Z","age_minutes":12.5,"files_processed":42}`
		if string(got) != want {
			t.Fatalf("populated StageFreshness JSON:\n  got:  %s\n  want: %s", got, want)
		}
	})
}

func TestProviderHealthTristate(t *testing.T) {
	cases := []struct {
		name string
		p    ProviderHealth
		want string
	}{
		{"reachable", ProviderHealth{Role: "embedder", Provider: "ollama", State: "reachable"}, `{"role":"embedder","provider":"ollama","state":"reachable"}`},
		{"configured", ProviderHealth{Role: "summarizer", Provider: "anthropic", State: "configured"}, `{"role":"summarizer","provider":"anthropic","state":"configured"}`},
		{"error", ProviderHealth{Role: "embedder", Provider: "ollama", State: "error", Error: "dial tcp: connection refused"}, `{"role":"embedder","provider":"ollama","state":"error","error":"dial tcp: connection refused"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(tc.p)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("ProviderHealth JSON:\n  got:  %s\n  want: %s", got, tc.want)
			}
		})
	}
}

// jsonKeys returns v's top-level JSON object keys in encoding order, so a
// test can pin the exact field set and placement of a payload (T021).
func jsonKeys(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("expected a JSON object, got %s", raw)
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatalf("decode key: %v", err)
		}
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatalf("decode value: %v", err)
		}
	}
	return keys
}

func assertKeys(t *testing.T, name string, v any, want ...string) {
	t.Helper()
	got := jsonKeys(t, v)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s JSON keys:\n  got:  %v\n  want: %v", name, got, want)
	}
}

func fullHit() SymbolHit {
	return SymbolHit{
		Repo: "alpha", Kind: "class", Name: "InvoiceService", Signature: "public class InvoiceService : ServiceBase",
		PackageName: "Acme.Billing", Language: "csharp", Score: 10, DocComment: "Charges invoices.",
		Evidence:   EvidenceSpan{FilePath: "services/billing/InvoiceService.cs", LineStart: 6, LineEnd: 48},
		Provenance: "syntax", ConfidenceClass: "inferred",
	}
}

func fullScope() *ScopeReport {
	return &ScopeReport{
		Requested: "*", Members: []string{"alpha", "beta"}, Counts: map[string]int{"alpha": 1},
		Skipped: []SkippedMember{{Repo: "beta", Reason: "not_indexed"}}, Truncated: true,
	}
}

func TestSymbolHitJSONKeys(t *testing.T) {
	assertKeys(t, "populated SymbolHit", fullHit(),
		"repo", "kind", "name", "signature", "package_name", "language", "score", "doc_comment", "evidence", "provenance", "confidence_class")
	assertKeys(t, "zero SymbolHit", SymbolHit{}, "repo", "kind", "name", "score", "evidence")
}

func TestScopeReportJSONKeys(t *testing.T) {
	assertKeys(t, "populated ScopeReport", fullScope(), "requested", "members", "counts", "skipped", "truncated")
	assertKeys(t, "ScopeReport without skips", ScopeReport{Requested: "home", Members: []string{"a"}, Counts: map[string]int{}},
		"requested", "members", "counts", "truncated")
	assertKeys(t, "SkippedMember", SkippedMember{Repo: "beta", Reason: "missing"}, "repo", "reason")
}

func TestFindSymbolPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "populated FindSymbolPayload",
		FindSymbolPayload{Query: "Save", Kind: "method", Language: "python", Hits: []SymbolHit{fullHit()}, Total: 1, Scope: fullScope()},
		"query", "kind", "language", "hits", "total", "scope")
	assertKeys(t, "unfiltered FindSymbolPayload", FindSymbolPayload{Query: "Save"}, "query", "hits", "total")
}

func TestSearchCodePayloadJSONKeys(t *testing.T) {
	assertKeys(t, "populated SearchCodePayload",
		SearchCodePayload{Query: "build rows", QueryType: "implementation_search", Language: "python", Total: 0, Scope: fullScope()},
		"query", "query_type", "language", "hits", "total", "degradation", "scope")
	assertKeys(t, "unfiltered SearchCodePayload", SearchCodePayload{Query: "x"},
		"query", "query_type", "hits", "total", "degradation")
}

func TestPackageSummaryJSONKeys(t *testing.T) {
	assertKeys(t, "populated PackageSummary",
		PackageSummary{
			Repo: "alpha", PackageName: "Acme.Billing", Language: "csharp", Summary: "s", ModelVersion: "llm",
			GeneratedAt: "2026-11-29T10:00:00Z", AgeMinutes: 1, Stale: false, ExportedSymbols: []string{"public class X"},
		},
		"repo", "package_name", "language", "summary", "model_version", "generated_at", "age_minutes", "stale", "exported_symbols")
	assertKeys(t, "unfiltered PackageSummary", PackageSummary{Repo: "alpha", PackageName: "widget"}, "repo", "package_name", "stale")
}

func TestPackageSummaryListPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "populated PackageSummaryListPayload",
		PackageSummaryListPayload{PackageName: "widget", Language: "go", Packages: []PackageSummary{{Repo: "a"}}, Scope: fullScope()},
		"package_name", "language", "packages", "scope")
	assertKeys(t, "empty PackageSummaryListPayload", PackageSummaryListPayload{PackageName: "widget", Packages: []PackageSummary{}, Scope: fullScope()},
		"package_name", "packages", "scope")
}

func TestAmbiguousMemberPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "AmbiguousMemberPayload",
		AmbiguousMemberPayload{Query: "Greeter", AmbiguousRepo: true, Candidates: []string{"alpha", "beta"}, Hint: "pass repo"},
		"query", "ambiguous_repo", "candidates", "hint")
}

func TestSymbolContextPayloadJSONKeys(t *testing.T) {
	h := []SymbolHit{fullHit()}
	assertKeys(t, "populated SymbolContextPayload",
		SymbolContextPayload{
			Repo: "alpha", Query: "InvoiceService", Target: fullHit(), ScipSymbol: "csharp . Acme.Billing . InvoiceService#",
			Callers: h, Callees: h, Implementors: h, Bases: h, Derived: h, Trust: &Trust{WorstClass: "inferred"},
		},
		"repo", "query", "target", "scip_symbol", "callers", "callees", "implementors", "bases", "derived", "trust")
	assertKeys(t, "not-found SymbolContextPayload", SymbolContextPayload{Repo: "alpha", Query: "Nope", NotFound: true},
		"repo", "query", "not_found", "target")
	assertKeys(t, "workspace not-found SymbolContextPayload", SymbolContextPayload{Query: "Nope", NotFound: true, Scope: fullScope()},
		"query", "not_found", "target", "scope")
}

func TestChangeHistoryPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "populated ChangeHistoryPayload",
		ChangeHistoryPayload{Repo: "alpha", Target: "Greeter", TargetKind: "symbol", Evidence: &EvidenceSpan{}, Records: []ChangeRecord{}},
		"repo", "target", "target_kind", "evidence", "records")
	assertKeys(t, "workspace not-found ChangeHistoryPayload",
		ChangeHistoryPayload{Target: "x", NotFound: true, Records: []ChangeRecord{}, Scope: fullScope()},
		"target", "not_found", "records", "scope")
}

func TestCouplingPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "populated CouplingPayload",
		CouplingPayload{Repo: "alpha", Target: "a.go", MinStrength: 0.3, Coupled: []CouplingEntry{}, Trust: &Trust{WorstClass: "inferred"}},
		"repo", "target", "min_strength", "coupled", "trust")
	assertKeys(t, "workspace not-found CouplingPayload",
		CouplingPayload{Target: "a.go", NotFound: true, MinStrength: 0.3, Coupled: []CouplingEntry{}, Scope: fullScope()},
		"target", "not_found", "min_strength", "coupled", "scope")
}

func TestTableContextPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "populated TableContextPayload",
		TableContextPayload{Repo: "alpha", TableName: "widgets", Engine: "postgres", Columns: []TableColumn{{Name: "id"}}},
		"repo", "table_name", "engine", "columns")
	assertKeys(t, "workspace not-found TableContextPayload",
		TableContextPayload{TableName: "widgets", NotFound: true, Scope: fullScope()},
		"table_name", "not_found", "scope")
}

func TestLanguageStatusJSONShape(t *testing.T) {
	cases := []struct {
		name string
		v    LanguageStatus
		want string
	}{
		{"ok omits reason", LanguageStatus{Files: 3, Symbols: 12, Edges: 4, Status: "ok"},
			`{"files":3,"symbols":12,"edges":4,"status":"ok"}`},
		{"degraded carries reason", LanguageStatus{Files: 1, Status: "degraded", Reason: "go/packages: broken.go"},
			`{"files":1,"symbols":0,"edges":0,"status":"degraded","reason":"go/packages: broken.go"}`},
		{"dropped edges shown when nonzero", LanguageStatus{Files: 2, Symbols: 5, Edges: 1, Status: "ok", DroppedEdges: 3},
			`{"files":2,"symbols":5,"edges":1,"status":"ok","dropped_edges":3}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(tc.v)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("LanguageStatus JSON:\n  got:  %s\n  want: %s", got, tc.want)
			}
		})
	}
}

func TestLanguageStatusJSONKeys(t *testing.T) {
	assertKeys(t, "ok LanguageStatus", LanguageStatus{Files: 1, Status: "ok"},
		"files", "symbols", "edges", "status")
	assertKeys(t, "full LanguageStatus", LanguageStatus{Files: 1, Status: "degraded", Reason: "r", DroppedEdges: 2},
		"files", "symbols", "edges", "status", "reason", "dropped_edges")
}

func TestIndexStatusPayloadJSONKeys(t *testing.T) {
	full := IndexStatusPayload{
		Workspace: "w", Home: "a", Members: []workspace.MemberStatus{}, Providers: []ProviderHealth{},
		WorkspaceRun: &workspace.WorkspaceRunView{ID: 1}, Scope: fullScope(),
	}
	assertKeys(t, "full IndexStatusPayload", full,
		"workspace", "home", "members", "workspace_run", "providers", "scope")
	assertKeys(t, "IndexStatusPayload without home and run", IndexStatusPayload{},
		"workspace", "members", "providers", "scope")
}

func TestSaveKnowledgePayloadJSONKeys(t *testing.T) {
	assertKeys(t, "repo SaveKnowledgePayload",
		SaveKnowledgePayload{Repo: "alpha", KnowledgeScope: "repo", ID: 1, Embedded: true, Deduped: true, AnchorsResolved: 1, AnchorsUnresolved: []string{"symbol:X (not found)"}},
		"repo", "knowledge_scope", "id", "embedded", "deduped", "anchors_resolved", "anchors_unresolved")
	assertKeys(t, "workspace SaveKnowledgePayload", SaveKnowledgePayload{KnowledgeScope: "workspace", ID: 1},
		"knowledge_scope", "id", "embedded", "anchors_resolved")
}

func TestKnowledgeHitJSONKeys(t *testing.T) {
	assertKeys(t, "repo KnowledgeHit",
		KnowledgeHit{Repo: "alpha", KnowledgeScope: "repo", ID: 1, Category: "lesson", Title: "t", Body: "b", Tags: []string{"x"}, Score: 1, MatchedVia: "vector"},
		"repo", "knowledge_scope", "id", "category", "title", "body", "tags", "score", "matched_via")
	assertKeys(t, "workspace KnowledgeHit", KnowledgeHit{KnowledgeScope: "workspace", ID: 1, MatchedVia: "anchor"},
		"knowledge_scope", "id", "category", "title", "body", "matched_via")
}

func TestSearchKnowledgePayloadJSONKeys(t *testing.T) {
	assertKeys(t, "single-member SearchKnowledgePayload",
		SearchKnowledgePayload{Repo: "alpha", Query: "q", Total: 0, Entries: []KnowledgeHit{}, Scope: fullScope()},
		"repo", "query", "total", "entries", "scope")
	assertKeys(t, "all-members SearchKnowledgePayload", SearchKnowledgePayload{Entries: []KnowledgeHit{}, Scope: fullScope()},
		"total", "entries", "scope")
}
