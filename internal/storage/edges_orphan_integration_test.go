//go:build integration

package storage_test

import (
	"context"
	"sort"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// TestDeleteOrphanSymbolEdges checks data-model.md § Lifecycle step 3: edges
// whose symbol-typed endpoint no longer exists are deleted for any
// provenance; edges with live or non-symbol endpoints stay. Runs in a scratch
// schema because the delete is global by design.
func TestDeleteOrphanSymbolEdges(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ml_orphan", findMigrationsDirForTest(t))
	ctx := context.Background()

	seedLanguageSymbols(t, db, []storage.SymbolRecord{
		{Name: "A", PackageName: "p", Language: "go", Exported: true, Roles: 1},
		{Name: "B", PackageName: "p", Language: "go", Exported: true, Roles: 1},
	})
	ids := map[string]int64{}
	for _, n := range []string{"A", "B"} {
		recs, err := db.GetSymbolByName(ctx, "go", n)
		if err != nil || len(recs) != 1 {
			t.Fatalf("lookup %s: %v (%d rows)", n, err, len(recs))
		}
		ids[n] = recs[0].ID
	}
	const gone = int64(1 << 40) // no symbol has this id

	edges := []storage.EdgeRecord{
		// kept: both symbol endpoints exist
		{SourceType: "symbol", SourceID: ids["A"], TargetType: "symbol", TargetID: ids["B"], EdgeType: "calls", Provenance: "callgraph", ConfidenceClass: "extracted"},
		// kept: non-symbol endpoints are not this method's concern
		{SourceType: "symbol", SourceID: ids["A"], TargetType: "datastore_table", TargetID: gone, EdgeType: "reads_table", Provenance: "sql_scanner", ConfidenceClass: "extracted"},
		{SourceType: "file", SourceID: gone, TargetType: "file", TargetID: gone + 1, EdgeType: "co_changes", Provenance: "history", ConfidenceClass: "inferred"},
		// deleted: missing symbol target / source, across provenances
		{SourceType: "symbol", SourceID: ids["A"], TargetType: "symbol", TargetID: gone, EdgeType: "calls", Provenance: "syntax", ConfidenceClass: "inferred"},
		{SourceType: "symbol", SourceID: gone, TargetType: "symbol", TargetID: ids["B"], EdgeType: "implements", Provenance: "parser", ConfidenceClass: "extracted"},
		{SourceType: "knowledge", SourceID: 1, TargetType: "symbol", TargetID: gone, EdgeType: "knowledge_about", Provenance: "knowledge", ConfidenceClass: "extracted"},
		{SourceType: "symbol", SourceID: gone, TargetType: "datastore_table", TargetID: 7, EdgeType: "writes_table", Provenance: "sql_scanner", ConfidenceClass: "extracted"},
	}
	if err := db.InsertEdges(ctx, edges); err != nil {
		t.Fatalf("insert edges: %v", err)
	}

	n, err := db.DeleteOrphanSymbolEdges(ctx)
	if err != nil {
		t.Fatalf("DeleteOrphanSymbolEdges: %v", err)
	}
	if n != 4 {
		t.Fatalf("deleted %d edges, want 4", n)
	}

	rows, err := db.Pool.Query(ctx, `SELECT edge_type FROM edges ORDER BY edge_type`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	var left []string
	for rows.Next() {
		var et string
		if err := rows.Scan(&et); err != nil {
			t.Fatalf("scan: %v", err)
		}
		left = append(left, et)
	}
	sort.Strings(left)
	if want := []string{"calls", "co_changes", "reads_table"}; !equalStrings(left, want) {
		t.Fatalf("remaining edges: got %v, want %v", left, want)
	}

	// Idempotent.
	if n, err := db.DeleteOrphanSymbolEdges(ctx); err != nil || n != 0 {
		t.Fatalf("second run: n=%d err=%v, want 0 and nil", n, err)
	}
}
