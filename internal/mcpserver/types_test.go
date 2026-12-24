package mcpserver

import (
	"bytes"
	"encoding/json"
	"slices"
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
			Stage:       "code",
			Status:      "completed",
			CommitSHA:   "abc1234",
			StartedAt:   "2026-05-18T10:00:00Z",
			CompletedAt: "2026-05-18T10:05:00Z",
			AgeMinutes:  12.5,
			Metrics:     map[string]any{"files": 42},
		}
		got, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		want := `{"stage":"code","status":"completed","commit_sha":"abc1234","started_at":"2026-05-18T10:00:00Z","completed_at":"2026-05-18T10:05:00Z","age_minutes":12.5,"metrics":{"files":42}}`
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
		AmbiguousMemberPayload{Query: "Greeter", AmbiguousRepo: true, CandidateRepos: []string{"alpha", "beta"}, Hint: "pass repo"},
		"query", "ambiguous_repo", "candidate_repos", "hint")
}

func TestSymbolContextPayloadJSONKeys(t *testing.T) {
	h := []SymbolHit{fullHit()}
	assertKeys(t, "populated SymbolContextPayload",
		SymbolContextPayload{
			Repo: "alpha", Query: "InvoiceService", Target: fullHit(),
			Callers: h, Callees: h, Implementors: h, Bases: h, Derived: h, Trust: &Trust{WorstClass: "inferred"},
		},
		"repo", "query", "target", "callers", "callees", "implementors", "bases", "derived", "trust")
	assertKeys(t, "SymbolContextPayload with http",
		SymbolContextPayload{Repo: "alpha", Query: "GetInvoice", Target: fullHit(), HTTP: &SymbolHTTP{Serves: []HTTPServed{{}}, Calls: []HTTPCaller{{}}}},
		"repo", "query", "target", "http")
	assertKeys(t, "not-found SymbolContextPayload", SymbolContextPayload{Repo: "alpha", Query: "Nope", NotFound: true},
		"repo", "query", "not_found", "target")
	assertKeys(t, "workspace not-found SymbolContextPayload", SymbolContextPayload{Query: "Nope", NotFound: true, Scope: fullScope()},
		"query", "not_found", "target", "scope")
}

// Spec 012: every dispatch key is additive and absent when empty.
func TestDispatchJSONKeys(t *testing.T) {
	d := DispatchHit{Through: "IStore.Save", ThroughScip: "s", ThroughRepo: "shop", Implementations: 14}
	hit := fullHit()
	hit.Dispatch = &d
	assertKeys(t, "dispatched SymbolHit", hit,
		"repo", "kind", "name", "signature", "package_name", "language", "score", "doc_comment", "evidence", "provenance", "confidence_class", "dispatch")
	assertKeys(t, "DispatchHit", d, "through", "through_scip", "through_repo", "implementations")
	assertKeys(t, "DispatchOverCap", DispatchOverCap(d), "through", "through_scip", "through_repo", "implementations")
	assertKeys(t, "dispatched SymbolContextPayload",
		SymbolContextPayload{Repo: "alpha", Query: "Save", Target: fullHit(), DispatchOverCap: []DispatchOverCap{DispatchOverCap(d)}, ReindexNeeded: []string{"shop"}},
		"repo", "query", "target", "dispatch_over_cap", "reindex_needed")
	for name, v := range map[string]any{
		"DataLine": DataLine{Through: "IStore.Save"}, "DataAccessHit": DataAccessHit{Through: "IStore.Save"}, "UnresolvedCall": UnresolvedCall{Through: "IStore.Save"},
	} {
		if !slices.Contains(jsonKeys(t, v), "through") {
			t.Errorf("%s has no through key", name)
		}
	}
	for name, v := range map[string]any{"DataLine": DataLine{}, "DataAccessHit": DataAccessHit{}, "UnresolvedCall": UnresolvedCall{}} {
		if slices.Contains(jsonKeys(t, v), "through") {
			t.Errorf("empty %s has a through key", name)
		}
	}
	for name, v := range map[string]any{
		"DataContextPayload": DataContextPayload{ReindexNeeded: []string{"shop"}}, "DataListPayload": DataListPayload{ReindexNeeded: []string{"shop"}},
	} {
		if !slices.Contains(jsonKeys(t, v), "reindex_needed") {
			t.Errorf("%s has no reindex_needed key", name)
		}
	}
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

func TestDataContextPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "answer DataContextPayload",
		DataContextPayload{
			Name: "users", Kind: "cosmos", Database: "main", Columns: []TableColumn{{Name: "id"}},
			Repos:      []RepoDataAccess{{Repo: "alpha", Lines: []DataLine{}, ReferenceLines: []DataLine{}}},
			Unresolved: []UnresolvedAccess{{Repo: "alpha"}}, UnresolvedCount: 1,
			Trust: &Trust{WorstClass: "inferred"}, Scope: fullScope(),
		},
		"name", "kind", "database", "not_found", "ambiguous", "columns", "repos", "unresolved", "unresolved_count",
		"truncated", "trust", "scope")
	assertKeys(t, "ambiguous DataContextPayload",
		DataContextPayload{Name: "groups", Ambiguous: true, Candidates: []DataCandidate{{Kind: "cosmos", Database: "main"}}, Scope: fullScope()},
		"name", "kind", "database", "not_found", "ambiguous", "candidates", "truncated", "scope")
	assertKeys(t, "not-found DataContextPayload", DataContextPayload{Name: "nope", NotFound: true, Scope: fullScope()},
		"name", "kind", "database", "not_found", "ambiguous", "truncated", "scope")
	assertKeys(t, "RepoDataAccess", RepoDataAccess{Repo: "alpha", Lines: []DataLine{}, ReferenceLines: []DataLine{}},
		"repo", "readers", "writers", "references", "lines", "reference_lines")
	assertKeys(t, "extracted DataLine", DataLine{Direction: "read", ConfidenceClass: "extracted", Provenance: "data_access"},
		"direction", "symbol", "kind", "scip_symbol", "file_path", "line", "confidence_class", "provenance")
	assertKeys(t, "inferred DataLine", DataLine{Direction: "read", Via: "Db.find", Hops: 1},
		"direction", "symbol", "kind", "scip_symbol", "file_path", "line", "confidence_class", "provenance", "via", "hops")
	assertKeys(t, "linked DataLine", DataLine{Direction: "read", ConfidenceClass: "inferred", Via: "MainDb.find_user", ViaScip: "s", Calls: "MainDb.load_profile", ViaRepo: "shop-lib", Hops: 2},
		"direction", "symbol", "kind", "scip_symbol", "file_path", "line", "confidence_class", "provenance", "via", "via_scip", "calls", "via_repo", "hops")
	assertKeys(t, "UnresolvedCall", UnresolvedCall{Repo: "billing-svc", Symbol: "StoreConsumer.LookupRecord", FilePath: "Users/StoreConsumer.cs", Line: 60, Name: "FindRecord", Candidates: 2},
		"repo", "symbol", "file_path", "line", "name", "candidates")
	assertKeys(t, "answer DataContextPayload with unresolved calls",
		DataContextPayload{Name: "users", Repos: []RepoDataAccess{}, UnresolvedCalls: []UnresolvedCall{{Repo: "a"}}, UnresolvedCallCount: 1, Scope: fullScope()},
		"name", "kind", "database", "not_found", "ambiguous", "repos", "unresolved_calls", "unresolved_call_count", "truncated", "scope")
	assertKeys(t, "ambiguous DataLine", DataLine{Direction: "read", CandidateDatabases: []string{"archive", "main"}},
		"direction", "symbol", "kind", "scip_symbol", "file_path", "line", "confidence_class", "provenance", "candidate_databases")
	assertKeys(t, "UnresolvedAccess", UnresolvedAccess{Repo: "alpha", Catalog: "c", Member: "m", FilePath: "f.py", Line: 7},
		"repo", "catalog", "member", "file_path", "line")
	assertKeys(t, "DataCandidate", DataCandidate{Kind: "cosmos", Database: "main"}, "kind", "database")
	assertKeys(t, "migration DataCandidate", DataCandidate{Kind: "postgres", Repo: "alpha"}, "kind", "database", "repo")
	assertKeys(t, "not-found DataContextPayload with unresolved",
		DataContextPayload{Name: "nope", NotFound: true, Unresolved: []UnresolvedAccess{{Repo: "alpha"}}, UnresolvedCount: 1, Scope: fullScope()},
		"name", "kind", "database", "not_found", "ambiguous", "unresolved", "unresolved_count", "truncated", "scope")
}

// Spec 013 adds models and model_tables_missing, both absent when empty.
func TestModelTablesJSONKeys(t *testing.T) {
	assertKeys(t, "DataContextPayload with models",
		DataContextPayload{Name: "shop_orders", Repos: []RepoDataAccess{}, Models: []MappedModelRef{{}}, ModelTablesMissing: []string{"a"}, Scope: fullScope()},
		"name", "kind", "database", "not_found", "ambiguous", "models", "repos", "truncated", "scope", "model_tables_missing")
	assertKeys(t, "built-in MappedModelRef", MappedModelRef{Repo: "a", Model: "django.contrib.auth.models.User", NameSource: "builtin"},
		"repo", "model", "file_path", "line", "name_source")
	assertKeys(t, "DataListPayload with model_tables_missing",
		DataListPayload{Databases: []DataDatabase{}, ModelTablesMissing: []string{"a"}, Scope: fullScope()},
		"databases", "unresolved_count", "unresolved_call_count", "scope", "model_tables_missing")
}

func TestDataAccessPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "extracted DataAccessHit", DataAccessHit{Direction: "read", Kind: "cosmos", Database: "main", Name: "users", Line: 4},
		"direction", "kind", "database", "name", "line", "confidence_class", "provenance")
	assertKeys(t, "inferred ambiguous unresolved DataAccessHit",
		DataAccessHit{Direction: "read", Via: "Db.find", CandidateDatabases: []string{"a"}, Catalog: "c", Member: "m"},
		"direction", "kind", "database", "name", "catalog", "member", "line", "confidence_class", "via", "candidate_databases", "provenance")
	assertKeys(t, "SymbolContextPayload with data_access",
		SymbolContextPayload{Repo: "alpha", DataAccess: []DataAccessHit{{}}},
		"repo", "target", "data_access")
	assertKeys(t, "DataListPayload", DataListPayload{Databases: []DataDatabase{{Containers: []DataContainer{{}}}}, Scope: fullScope()},
		"databases", "unresolved_count", "unresolved_call_count", "scope")
	assertKeys(t, "DataDatabase", DataDatabase{}, "kind", "database", "containers")
	assertKeys(t, "DataContainer", DataContainer{}, "name", "readers", "writers", "references", "repos")
	assertKeys(t, "migration DataContainer", DataContainer{Repo: "alpha"}, "name", "repo", "readers", "writers", "references", "repos")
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
		DataDeclarationsUnmatched: []string{"catalogs[0] a.B"}, HTTPLinks: &workspace.HTTPLinkRunView{RunID: 1},
	}
	assertKeys(t, "full IndexStatusPayload", full,
		"workspace", "home", "members", "workspace_run", "providers", "scope", "data_declarations_unmatched", "http_links")
	assertKeys(t, "IndexStatusPayload without home and run", IndexStatusPayload{},
		"workspace", "members", "providers", "scope")
	assertKeys(t, "IndexStatusPayload judged, all matched", IndexStatusPayload{DataDeclarationsUnmatched: []string{}},
		"workspace", "members", "providers", "scope", "data_declarations_unmatched")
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

func fullHTTPCaller() HTTPCaller {
	c := 1.0
	return HTTPCaller{Repo: "web", File: "a.py", Line: 1, Symbol: "f", ScipSymbol: "s", Method: "GET", URLExpr: "/x",
		Label: "possible", Provenance: "http_model", ConfidenceClass: "ambiguous", Confidence: &c, Model: "m",
		ModelDigest: "d", Evidence: "e", ModelNote: "n", Rank: 2, ExternalHost: "h", FactsCommit: "c", Endpoint: "api|/x|h",
		PathState: "unresolved", PathSource: "parameter", PathSourceName: "base",
		PathValues: 2, PathPatterns: []string{"/x/*"}, PathOpenReason: "no_call_site",
		Measured: &HTTPMeasured{Precision: &c, N: 19, Low: &c, High: &c, Source: "s"}}
}

func TestHTTPPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "full HTTPCaller", fullHTTPCaller(),
		"repo", "file", "line", "symbol", "scip_symbol", "method", "url_expr", "label", "provenance", "confidence_class",
		"confidence", "model", "model_digest", "evidence", "model_note", "rank", "external_host", "facts_commit", "endpoint",
		"path_state", "path_source", "path_source_name", "path_values", "path_patterns", "path_open_reason", "measured")
	assertKeys(t, "minimal HTTPCaller", HTTPCaller{Repo: "web", File: "a.py", Line: 1, Symbol: "f", Method: "GET", URLExpr: "/x", Label: "unresolved", FactsCommit: "c", PathState: "resolved"},
		"repo", "file", "line", "symbol", "method", "url_expr", "label", "facts_commit", "path_state")
	assertKeys(t, "HTTPMeasured", *fullHTTPCaller().Measured, "precision", "n", "low", "high", "source")
	assertKeys(t, "not measured", HTTPMeasured{Status: "not_measured"}, "status")
	assertKeys(t, "HTTPEndpoint", HTTPEndpoint{Methods: []string{}, ScipSymbol: "s"},
		"identity", "repo", "methods", "route", "handler", "scip_symbol", "file", "line", "facts_commit")
	assertKeys(t, "HTTPEndpoint without scip", HTTPEndpoint{Methods: []string{}},
		"identity", "repo", "methods", "route", "handler", "file", "line", "facts_commit")
	assertKeys(t, "HTTPCallersPayload", HTTPCallersPayload{Mode: "callers", Endpoint: &HTTPEndpoint{}, Candidates: []HTTPEndpoint{{}}, LinkRun: &LinkRunView{}},
		"mode", "endpoint", "ambiguous", "candidates", "callers", "unresolved", "unresolved_total", "unresolved_capped",
		"members_without_facts", "link_run", "not_ruled_out", "not_ruled_out_total", "not_ruled_out_by_member", "not_ruled_out_capped", "not_fit", "not_fit_total", "not_fit_by_member", "host_map_declared", "members_without_path_state", "members_without_value_sets")
	assertKeys(t, "not-found HTTPCallersPayload", HTTPCallersPayload{Mode: "callers", NotFound: true},
		"mode", "not_found", "ambiguous", "callers", "unresolved", "unresolved_total", "unresolved_capped", "members_without_facts", "not_ruled_out", "not_ruled_out_total", "not_ruled_out_by_member", "not_ruled_out_capped", "not_fit", "not_fit_total", "not_fit_by_member", "host_map_declared", "members_without_path_state", "members_without_value_sets")
	assertKeys(t, "HTTPDependenciesPayload", HTTPDependenciesPayload{Mode: "dependencies", LinkRun: &LinkRunView{}},
		"mode", "repo", "endpoints", "external", "unresolved", "members_without_facts", "link_run")
	assertKeys(t, "HTTPDependencyEndpoint", HTTPDependencyEndpoint{}, "endpoint", "calls")
	assertKeys(t, "HTTPDependencyExternal", HTTPDependencyExternal{}, "host", "calls")
	assertKeys(t, "HTTPDependencyUnresolved", HTTPDependencyUnresolved{}, "call", "candidates")
	assertKeys(t, "HTTPDependentsPayload", HTTPDependentsPayload{Mode: "dependents", LinkRun: &LinkRunView{}},
		"mode", "repo", "members", "unresolved_candidates", "members_without_facts", "link_run")
	assertKeys(t, "HTTPDependentMember", HTTPDependentMember{}, "repo", "counts")
	assertKeys(t, "HTTPLinkedCounts", HTTPLinkedCounts{}, "matched", "model_linked", "possible")
	assertKeys(t, "HTTPMapPayload", HTTPMapPayload{Mode: "map", LinkRun: &LinkRunView{}},
		"mode", "edges", "self", "external", "unresolved", "members_without_facts", "link_run")
	assertKeys(t, "HTTPMapEdge", HTTPMapEdge{}, "from", "to", "counts")
	assertKeys(t, "HTTPMapSelf", HTTPMapSelf{}, "repo", "counts")
	assertKeys(t, "HTTPMapExternal", HTTPMapExternal{}, "from", "host", "calls")
	assertKeys(t, "HTTPMapUnresolved", HTTPMapUnresolved{}, "repo", "calls")
	assertKeys(t, "HTTPCallersByLabel", HTTPCallersByLabel{}, "matched", "model_linked", "possible")
	assertKeys(t, "SymbolHTTP", SymbolHTTP{}, "serves", "calls")
	assertKeys(t, "SymbolHTTP with members", SymbolHTTP{MembersWithoutFacts: []string{"x"}}, "serves", "calls", "members_without_facts")
	assertKeys(t, "HTTPServed", HTTPServed{}, "endpoint", "counts", "callers")
	assertKeys(t, "HTTPServedCounts", HTTPServedCounts{}, "matched", "model_linked", "possible", "unresolved", "not_ruled_out", "not_fit")
	assertKeys(t, "full LinkRunView", LinkRunView{Error: "x", Counts: &LinkCounts{}, Model: &LinkModel{}, Members: map[string]LinkMember{"a": {}}},
		"run_id", "trigger", "status", "error", "started_at", "completed_at", "counts", "model", "members")
	assertKeys(t, "LinkRunView with host map", LinkRunView{HostMap: &workspace.HTTPLinkHostMap{Declared: true, Entries: 2}},
		"run_id", "trigger", "status", "started_at", "completed_at", "host_map")
	assertKeys(t, "host map", workspace.HTTPLinkHostMap{}, "declared", "entries")
	assertKeys(t, "bare LinkRunView", LinkRunView{}, "run_id", "trigger", "status", "started_at", "completed_at")
	assertKeys(t, "LinkCounts", LinkCounts{}, "matched", "model_linked", "possible", "unresolved", "external")
	assertKeys(t, "LinkModel", LinkModel{}, "name", "digest", "available", "enabled", "cutoff")
	assertKeys(t, "LinkMember", LinkMember{FactsCommit: "c"}, "facts_commit")
	assertKeys(t, "LinkMember with path states", LinkMember{FactsCommit: "c", PathStates: &workspace.HTTPLinkPathStates{}},
		"facts_commit", "path_states", "open_reasons", "path_sources", "value_sets")
	assertKeys(t, "LinkMember with path states and sources", LinkMember{FactsCommit: "c", PathStates: &workspace.HTTPLinkPathStates{}, PathSources: true},
		"facts_commit", "path_states", "open_reasons", "path_sources", "value_sets")
	assertKeys(t, "path states", workspace.HTTPLinkPathStates{}, "resolved", "several", "partial", "unresolved")
	assertKeys(t, "open reasons", workspace.HTTPLinkOpenReasons{}, "unknown_binding", "library_call", "no_call_site", "too_many_values", "ambiguous_call", "go")
	assertKeys(t, "LinkMember no facts", LinkMember{NoFacts: true}, "no_facts")
}
