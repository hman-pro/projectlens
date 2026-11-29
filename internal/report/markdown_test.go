package report

import (
	"bytes"
	"strings"
	"testing"
)

func TestMarkdownRenderer_SectionsPresent(t *testing.T) {
	var buf bytes.Buffer
	if err := (MarkdownRenderer{}).Render(&buf, fixtureReport()); err != nil {
		t.Fatalf("render: %v", err)
	}
	s := buf.String()
	for _, header := range []string{
		"# ProjectLens Report",
		"## Stages",
		"## Providers",
		"## Top Packages",
		"## Top Datastore Tables",
		"## High-Coupling File Pairs",
		"## Edge Trust (provenance + confidence)",
		"## Knowledge Inventory",
		"## Degraded / Missing",
		"## Suggested Agent Questions",
	} {
		if !strings.Contains(s, header) {
			t.Errorf("missing header %q in:\n%s", header, s)
		}
	}
	for _, frag := range []string{
		"abc123",
		"pkg/a",
		"public.orders",
		"a.go",
		"run lens index-embed",
		"| calls | callgraph | 0 | 100 | 0 | 0 | 100 |",
		"| implements | parser | 7 | 0 | 0 | 0 | 7 |",
	} {
		if !strings.Contains(s, frag) {
			t.Errorf("missing fragment %q in:\n%s", frag, s)
		}
	}
}

func TestMarkdownRenderer_EmptyReport(t *testing.T) {
	var buf bytes.Buffer
	if err := (MarkdownRenderer{}).Render(&buf, &Report{}); err != nil {
		t.Fatalf("render empty: %v", err)
	}
	if !strings.Contains(buf.String(), "# ProjectLens Report") {
		t.Errorf("missing header on empty report:\n%s", buf.String())
	}
}

// TestMarkdownRenderer_PerLanguageLines: the code stage gets one row per
// language right under it (Go first, then sorted), and the languages map is
// not dumped into the code row's metrics cell (T031, FR-028).
func TestMarkdownRenderer_PerLanguageLines(t *testing.T) {
	r := fixtureReport()
	r.Stages["code"] = StageDetail{
		StageFreshness: r.Stages["code"].StageFreshness,
		Metrics: map[string]any{
			"files": float64(6), "symbols": float64(33), "edges": float64(10), "chunks": float64(30),
			"languages": map[string]any{
				"python": map[string]any{"files": float64(1), "symbols": float64(4), "edges": float64(0), "status": "ok"},
				"go":     map[string]any{"files": float64(2), "symbols": float64(9), "edges": float64(3), "status": "degraded", "reason": "go/packages: broken.go"},
				"csharp": map[string]any{"files": float64(3), "symbols": float64(20), "edges": float64(7), "status": "ok"},
			},
		},
	}
	var buf bytes.Buffer
	if err := (MarkdownRenderer{}).Render(&buf, r); err != nil {
		t.Fatalf("render: %v", err)
	}
	s := buf.String()
	want := "| code | completed |  | 5m | - | chunks=30 edges=10 files=6 symbols=33 |  |\n" +
		"| code · go | degraded |  |  |  | files=2 symbols=9 edges=3 | go/packages: broken.go |\n" +
		"| code · csharp | ok |  |  |  | files=3 symbols=20 edges=7 |  |\n" +
		"| code · python | ok |  |  |  | files=1 symbols=4 edges=0 |  |\n" +
		"| embed |"
	if !strings.Contains(s, want) {
		t.Errorf("missing per-language rows under code:\nwant:\n%s\ngot:\n%s", want, s)
	}
	if strings.Contains(s, "languages=map") {
		t.Errorf("languages map leaked into the metrics cell:\n%s", s)
	}
}

// TestMarkdownRenderer_NoLanguages keeps the code row alone when the run has
// no per-language metrics (older runs, or no supported files).
func TestMarkdownRenderer_NoLanguages(t *testing.T) {
	var buf bytes.Buffer
	if err := (MarkdownRenderer{}).Render(&buf, fixtureReport()); err != nil {
		t.Fatalf("render: %v", err)
	}
	if strings.Contains(buf.String(), "code · ") {
		t.Errorf("unexpected per-language row:\n%s", buf.String())
	}
}
