package mcpserver

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/retrieval"
)

func TestSymbolCandidatesCap(t *testing.T) {
	var rs []retrieval.SearchResult
	for i := 0; i < 25; i++ {
		rs = append(rs, retrieval.SearchResult{
			SymbolName: "Save", Kind: "method", FilePath: fmt.Sprintf("f%02d.go", i), LineStart: i + 1,
			ScipSymbol: fmt.Sprintf("go . p . T%02d.Save().", i),
		})
	}
	hits, total := symbolCandidates("r", rs)
	if len(hits) != maxSymbolCandidates || total != 25 {
		t.Fatalf("got %d hits, total %d; want %d and 25", len(hits), total, maxSymbolCandidates)
	}
	if hits[0].ScipSymbol != "go . p . T00.Save()." || hits[19].ScipSymbol != "go . p . T19.Save()." {
		t.Errorf("cap did not keep the first 20 in order: %q ... %q", hits[0].ScipSymbol, hits[19].ScipSymbol)
	}
	text := ambiguousText("Save", hits, total)
	for _, want := range []string{"matches 25 symbols", "... and 5 more", "call again with scip_symbol"} {
		if !strings.Contains(strings.ToLower(text), strings.ToLower(want)) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}
