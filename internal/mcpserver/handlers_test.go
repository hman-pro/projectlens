package mcpserver

import (
	"strings"
	"testing"
)

// TestProbeRenderer_SummarizationDisabled pins the contract that when
// the summarizer prober reports state "disabled", the index_status
// providers block contains the canonical phrase
// `summarization: disabled` (rather than `summarizer: disabled` or
// dereferencing an absent provider). This is the user-visible signal
// that summarization is off by config — not by an outage.
func TestProbeRenderer_SummarizationDisabled(t *testing.T) {
	providers := []ProviderHealth{
		{Role: "embedder", Provider: "ollama", State: "reachable"},
		{Role: "summarizer", Provider: "", State: "disabled"},
	}

	var b strings.Builder
	renderProviders(&b, providers)

	got := b.String()
	if !strings.Contains(got, "summarization: disabled") {
		t.Fatalf("expected probe text to contain %q, got:\n%s", "summarization: disabled", got)
	}
	if strings.Contains(got, "summarizer: disabled") {
		t.Errorf("expected canonical phrase, but got fallback %q in:\n%s", "summarizer: disabled", got)
	}
}

// TestProbeRenderer_EnabledSummarizer keeps the previous rendering for
// the case where a summarizer is configured and reachable: the line
// reads `summarizer (ollama): reachable`. Adding the "disabled" branch
// must not regress this format.
func TestProbeRenderer_EnabledSummarizer(t *testing.T) {
	providers := []ProviderHealth{
		{Role: "summarizer", Provider: "ollama", State: "reachable"},
	}

	var b strings.Builder
	renderProviders(&b, providers)

	got := b.String()
	if !strings.Contains(got, "summarizer (ollama): reachable") {
		t.Fatalf("expected %q in probe text, got:\n%s", "summarizer (ollama): reachable", got)
	}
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
	got := languagesFromMetrics(metrics)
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
		if got := languagesFromMetrics(m); got != nil {
			t.Errorf("languagesFromMetrics(%v) = %v, want nil", m, got)
		}
	}
}

// TestRenderLanguages prints one line per language, Go first, then sorted,
// with the reason for a degraded language.
func TestRenderLanguages(t *testing.T) {
	var b strings.Builder
	renderLanguages(&b, map[string]LanguageStatus{
		"python": {Files: 1, Symbols: 4, Edges: 0, Status: "ok", DroppedEdges: 2},
		"csharp": {Files: 3, Symbols: 20, Edges: 7, Status: "degraded", Reason: "parse errors"},
		"go":     {Files: 2, Symbols: 9, Edges: 3, Status: "ok"},
	})
	want := "\nLanguages:\n" +
		"  go: status=ok files=2 symbols=9 edges=3\n" +
		"  csharp: status=degraded files=3 symbols=20 edges=7 (parse errors)\n" +
		"  python: status=ok files=1 symbols=4 edges=0 dropped_edges=2\n"
	if got := b.String(); got != want {
		t.Errorf("renderLanguages:\n got: %q\nwant: %q", got, want)
	}
}
