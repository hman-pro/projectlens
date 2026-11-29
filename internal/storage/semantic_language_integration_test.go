//go:build integration

package storage

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"github.com/pgvector/pgvector-go"
)

// TestSemanticSearchLanguageFilter (T029): semantic search returns each hit's
// symbol id and language, honours an optional language filter, and never
// returns a non-canonical partial part (roles = 0).
func TestSemanticSearchLanguageFilter(t *testing.T) {
	db := scratchDB(t, "ml_sem")
	ctx := context.Background()
	ids := seedGraphSymbols(t, db, []graphSym{
		{"widget/widget.go", "go", "func", "SaveWidget", "", 1},
		{"svc/Ledger.cs", "csharp", "class", "Ledger", "csharp . Acme.Billing . Ledger#", 1},
		{"svc/Ledger.Posting.cs", "csharp", "class", "LedgerPart", "csharp . Acme.Billing . Ledger#", 0},
		{"reports/service.py", "python", "func", "build_rows", "python . reports.service . build_rows().", 1},
	})
	vec := make([]float32, 1024)
	vec[0] = 1
	for name, id := range ids {
		symID := id
		chunkID, err := db.UpsertChunk(ctx, &ChunkRecord{SymbolID: &symID, Content: name, TokenCount: 1, SourceType: "code"})
		if err != nil {
			t.Fatalf("chunk %s: %v", name, err)
		}
		if err := db.UpsertEmbedding(ctx, &EmbeddingRecord{ChunkID: chunkID, ModelVersion: "test", Embedding: pgvector.NewHalfVector(vec)}); err != nil {
			t.Fatalf("embedding %s: %v", name, err)
		}
	}
	partialID := ids["LedgerPart"]

	render := func(rs []SemanticSearchResult) []string {
		out := []string{}
		for _, r := range rs {
			if r.SymbolID == partialID {
				t.Errorf("roles = 0 symbol %d returned", partialID)
			}
			if r.SymbolID == 0 {
				t.Errorf("hit %s has no symbol id", r.SymbolName)
			}
			out = append(out, r.Language+":"+r.SymbolName)
		}
		sort.Strings(out)
		return out
	}

	cases := []struct {
		lang string
		want []string
	}{
		{"", []string{"csharp:Ledger", "go:SaveWidget", "python:build_rows"}},
		{"python", []string{"python:build_rows"}},
		{"csharp", []string{"csharp:Ledger"}},
		{"go", []string{"go:SaveWidget"}},
	}
	for _, c := range cases {
		got, err := db.SemanticSearch(ctx, vec, c.lang, 10)
		if err != nil {
			t.Fatalf("SemanticSearch(%q): %v", c.lang, err)
		}
		if g := render(got); !reflect.DeepEqual(g, c.want) {
			t.Errorf("SemanticSearch(%q) = %v, want %v", c.lang, g, c.want)
		}
	}
}

// TestEdgeResultLanguage: relationship rows carry the related symbol's
// language so graph hits report it like lexical ones.
func TestEdgeResultLanguage(t *testing.T) {
	db := scratchDB(t, "ml_edgelang")
	ctx := context.Background()
	ids := seedGraphSymbols(t, db, []graphSym{
		{"r.py", "python", "class", "BaseReport", "python . reports . BaseReport#", 1},
		{"r.py", "python", "class", "SalesReport", "python . reports . SalesReport#", 1},
	})
	if err := db.InsertEdges(ctx, []EdgeRecord{symEdge(ids["SalesReport"], ids["BaseReport"], "inherits", "syntax", "inferred")}); err != nil {
		t.Fatalf("insert edges: %v", err)
	}
	bases, err := db.GetBases(ctx, ids["SalesReport"])
	if err != nil || len(bases) != 1 || bases[0].Language != "python" {
		t.Fatalf("GetBases = %+v, %v; want one python row", bases, err)
	}
	derived, err := db.GetDerived(ctx, ids["BaseReport"])
	if err != nil || len(derived) != 1 || derived[0].Language != "python" {
		t.Fatalf("GetDerived = %+v, %v; want one python row", derived, err)
	}
}
