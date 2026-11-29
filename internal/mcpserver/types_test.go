package mcpserver

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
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
		Kind: "class", Name: "InvoiceService", Signature: "public class InvoiceService : ServiceBase",
		PackageName: "Acme.Billing", Language: "csharp", Score: 10, DocComment: "Charges invoices.",
		Evidence:   EvidenceSpan{FilePath: "services/billing/InvoiceService.cs", LineStart: 6, LineEnd: 48},
		Provenance: "syntax", ConfidenceClass: "inferred",
	}
}

func TestSymbolHitJSONKeys(t *testing.T) {
	assertKeys(t, "populated SymbolHit", fullHit(),
		"kind", "name", "signature", "package_name", "language", "score", "doc_comment", "evidence", "provenance", "confidence_class")
	assertKeys(t, "zero SymbolHit", SymbolHit{}, "kind", "name", "score", "evidence")
}

func TestFindSymbolPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "populated FindSymbolPayload",
		FindSymbolPayload{Query: "Save", Kind: "method", Language: "python", Hits: []SymbolHit{fullHit()}, Total: 1},
		"query", "kind", "language", "hits", "total")
	assertKeys(t, "unfiltered FindSymbolPayload", FindSymbolPayload{Query: "Save"}, "query", "hits", "total")
}

func TestSearchGoContextPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "populated SearchGoContextPayload",
		SearchGoContextPayload{Query: "build rows", QueryType: "implementation_search", Language: "python", Total: 0},
		"query", "query_type", "language", "hits", "total", "degradation")
	assertKeys(t, "unfiltered SearchGoContextPayload", SearchGoContextPayload{Query: "x"},
		"query", "query_type", "hits", "total", "degradation")
}

func TestPackageSummaryPayloadJSONKeys(t *testing.T) {
	assertKeys(t, "populated PackageSummaryPayload",
		PackageSummaryPayload{
			PackageName: "Acme.Billing", Language: "csharp", Summary: "s", ModelVersion: "llm",
			GeneratedAt: "2026-11-29T10:00:00Z", AgeMinutes: 1, Stale: false, ExportedSymbols: []string{"public class X"},
		},
		"package_name", "language", "summary", "model_version", "generated_at", "age_minutes", "stale", "exported_symbols")
	assertKeys(t, "unfiltered PackageSummaryPayload", PackageSummaryPayload{PackageName: "widget"}, "package_name", "stale")
}

func TestSymbolContextPayloadJSONKeys(t *testing.T) {
	h := []SymbolHit{fullHit()}
	assertKeys(t, "populated SymbolContextPayload",
		SymbolContextPayload{
			Query: "InvoiceService", Target: fullHit(), ScipSymbol: "csharp . Acme.Billing . InvoiceService#",
			Callers: h, Callees: h, Implementors: h, Bases: h, Derived: h, Trust: &Trust{WorstClass: "inferred"},
		},
		"query", "target", "scip_symbol", "callers", "callees", "implementors", "bases", "derived", "trust")
	assertKeys(t, "not-found SymbolContextPayload", SymbolContextPayload{Query: "Nope", NotFound: true},
		"query", "not_found", "target")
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
	p := indexStatusPayload{
		ProjectSlug: "demo", StorageSchema: "demo", Stages: map[string]StageFreshness{},
		Languages: map[string]LanguageStatus{"go": {Files: 1, Status: "ok"}},
	}
	assertKeys(t, "populated indexStatusPayload", p,
		"project_slug", "storage_schema", "stages", "git", "providers", "languages")
	assertKeys(t, "indexStatusPayload without languages", indexStatusPayload{Stages: map[string]StageFreshness{}},
		"stages", "git", "providers")
}
