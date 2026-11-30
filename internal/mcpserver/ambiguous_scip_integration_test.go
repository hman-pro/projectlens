//go:build integration

package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// Two definitions that share one SCIP id (several Go "func init" in a
// package) cannot be told apart by scip_symbol; file_path must pick.
func TestAmbiguous_SharedScipNarrowsByFilePath(t *testing.T) {
	srv := multilangServer(t)
	ctx := context.Background()
	const scip = "go . dup . init()."
	for _, path := range []string{"dup/a.go", "dup/b.go"} {
		fid, err := srv.db.UpsertFile(ctx, &storage.FileRecord{Path: path, PackageName: "dup", Checksum: "x", Language: "go", CommitSHA: "c"})
		if err != nil {
			t.Fatalf("upsert file: %v", err)
		}
		s := scip
		if err := srv.db.InsertSymbols(ctx, []storage.SymbolRecord{{
			FileID: fid, Name: "init", Kind: "function", PackageName: "dup", LineStart: 3, LineEnd: 5,
			Checksum: "x", Roles: 1, Language: "go", ScipSymbol: &s,
		}}); err != nil {
			t.Fatalf("insert symbol: %v", err)
		}
	}

	sc, res := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"scip_symbol": scip})
	if !sc.Ambiguous || sc.CandidateCount != 2 {
		t.Fatalf("symbol context by shared scip = %+v, want ambiguous with 2", sc)
	}
	if text := extractText(t, res); !strings.Contains(text, "file_path") || strings.Contains(text, "call again with scip_symbol") {
		t.Errorf("text should point at file_path: %s", text)
	}
	sc, _ = call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"scip_symbol": scip, "file_path": "dup/b.go"})
	if sc.Ambiguous || sc.NotFound || sc.Target.Evidence.FilePath != "dup/b.go" {
		t.Errorf("with file_path = %+v, want dup/b.go", sc)
	}

	ch, res := call[ChangeHistoryPayload](t, srv.handleGetChangeHistory, map[string]any{"scip_symbol": scip})
	if !ch.Ambiguous || ch.CandidateCount != 2 {
		t.Fatalf("change history by shared scip = %+v, want ambiguous with 2", ch)
	}
	if text := extractText(t, res); !strings.Contains(text, "file_path") {
		t.Errorf("text should mention file_path: %s", text)
	}
	ch, _ = call[ChangeHistoryPayload](t, srv.handleGetChangeHistory, map[string]any{"scip_symbol": scip, "file_path": "dup/a.go"})
	if ch.Ambiguous || ch.NotFound || ch.TargetKind != "symbol" {
		t.Errorf("with file_path = %+v, want one symbol", ch)
	}
}
