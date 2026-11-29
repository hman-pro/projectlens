//go:build integration

// Integration tests for edges storage methods against a live database.
// Run with: go test ./internal/storage/ -tags integration -v
//
// Prerequisites:
//   - Postgres running on localhost:5433 with projectlens database
//   - Migrations applied.
//
// These tests use marker-based isolation so they can run safely against a
// shared dev database (the live DB has 217K+ edges). They do not truncate.
package storage

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/migrations"
)

func TestDeleteEdgesByType(t *testing.T) {
	db := connectForIntegration(t)
	ctx := context.Background()

	// Unique marker so we can isolate this test's rows on a shared dev DB.
	// IMPORTANT: the method under test performs a global DELETE keyed only on
	// (source_type, target_type, edge_type). The live DB already contains real
	// co_changes (file→file) edges (~741 rows), so if we invoked the method
	// with the literal production triple we would destroy them. Instead, we
	// use marker-scoped edge_type values. This still exercises the method's
	// behavior (scoped delete by the triple) without touching production rows.
	marker := fmt.Sprintf("test-de-bt-%d", time.Now().UnixNano())
	pathA := "/tmp/" + marker + "-a.go"
	pathB := "/tmp/" + marker + "-b.go"
	pathC := "/tmp/" + marker + "-c.go"

	// Marker-scoped edge types — not used anywhere in production.
	testCoChangesType := "test_co_changes_" + marker
	testCallsType := "test_calls_" + marker

	// Seed three files. Note: polymorphic edges table has no FK to files, so
	// we could use arbitrary IDs — but using real file IDs from UpsertFile
	// keeps the test closer to production behavior.
	fileAID, err := db.UpsertFile(ctx, &FileRecord{
		Path:        pathA,
		PackageName: "testpkg",
		Checksum:    "checksum-a-" + marker,
		Language:    "go",
		CommitSHA:   "commit-" + marker,
	})
	if err != nil {
		t.Fatalf("UpsertFile a: %v", err)
	}
	fileBID, err := db.UpsertFile(ctx, &FileRecord{
		Path:        pathB,
		PackageName: "testpkg",
		Checksum:    "checksum-b-" + marker,
		Language:    "go",
		CommitSHA:   "commit-" + marker,
	})
	if err != nil {
		t.Fatalf("UpsertFile b: %v", err)
	}
	fileCID, err := db.UpsertFile(ctx, &FileRecord{
		Path:        pathC,
		PackageName: "testpkg",
		Checksum:    "checksum-c-" + marker,
		Language:    "go",
		CommitSHA:   "commit-" + marker,
	})
	if err != nil {
		t.Fatalf("UpsertFile c: %v", err)
	}

	// Cleanup: delete any edges this test owns, then the files.
	// We must remove edges before the files because, while the edges table
	// itself has no FK to files, we still want a scoped cleanup tied to the
	// marker-owned IDs.
	t.Cleanup(func() {
		// Clean up by marker-scoped edge_type first (primary), then by our
		// file IDs (backstop for anything inserted with another type).
		if _, err := db.Pool.Exec(ctx,
			`DELETE FROM edges WHERE edge_type LIKE $1`, "test_%_"+marker,
		); err != nil {
			t.Logf("cleanup edges by marker: %v", err)
		}
		if _, err := db.Pool.Exec(ctx,
			`DELETE FROM edges WHERE source_type = 'file' AND source_id = ANY($1)`,
			[]int64{fileAID, fileBID, fileCID},
		); err != nil {
			t.Logf("cleanup edges: %v", err)
		}
		if _, err := db.Pool.Exec(ctx,
			`DELETE FROM files WHERE path = ANY($1)`,
			[]string{pathA, pathB, pathC},
		); err != nil {
			t.Logf("cleanup files: %v", err)
		}
	})

	// Insert three edges:
	//  - A -> B (file→file) of the coupling-like test type (the type we'll delete)
	//  - A -> C (file→file) of a different test type       (same source_type/target_type, different edge_type; must survive)
	//  - A -> symbol(fakeSymbolID) (file→symbol) with SAME edge_type as the deleted one
	//    (tests target_type discrimination — if the method accidentally used
	//    source_type as both predicates, this would also get deleted.)
	// The edges table is polymorphic with no FK to symbols, so a made-up
	// target_id is fine.
	const fakeSymbolID int64 = 999999
	conf := float32(0.5)
	if err := db.InsertEdges(ctx, []EdgeRecord{
		{
			SourceType: "file",
			SourceID:   fileAID,
			TargetType: "file",
			TargetID:   fileBID,
			EdgeType:   testCoChangesType,
			Confidence: &conf,
		},
		{
			SourceType: "file",
			SourceID:   fileAID,
			TargetType: "file",
			TargetID:   fileCID,
			EdgeType:   testCallsType,
			Confidence: &conf,
		},
		{
			SourceType: "file",
			SourceID:   fileAID,
			TargetType: "symbol",
			TargetID:   fakeSymbolID,
			EdgeType:   testCoChangesType,
			Confidence: &conf,
		},
	}); err != nil {
		t.Fatalf("InsertEdges: %v", err)
	}

	// Sanity check: both edges should exist before delete.
	var preCoChange, preCalls int
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM edges
		 WHERE source_type='file' AND source_id=$1 AND target_type='file' AND target_id=$2 AND edge_type=$3`,
		fileAID, fileBID, testCoChangesType,
	).Scan(&preCoChange); err != nil {
		t.Fatalf("pre-count co_changes: %v", err)
	}
	if preCoChange != 1 {
		t.Fatalf("precondition: expected 1 %s edge A->B, got %d", testCoChangesType, preCoChange)
	}
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM edges
		 WHERE source_type='file' AND source_id=$1 AND target_type='file' AND target_id=$2 AND edge_type=$3`,
		fileAID, fileCID, testCallsType,
	).Scan(&preCalls); err != nil {
		t.Fatalf("pre-count calls: %v", err)
	}
	if preCalls != 1 {
		t.Fatalf("precondition: expected 1 %s edge A->C, got %d", testCallsType, preCalls)
	}

	// Act: delete only edges matching (file, file, testCoChangesType).
	// This exercises DeleteEdgesByType exactly as IndexHistory will use it:
	// scoped to the triple (source_type, target_type, edge_type).
	removed, err := db.DeleteEdgesByType(ctx, "file", "file", testCoChangesType)
	if err != nil {
		t.Fatalf("DeleteEdgesByType: %v", err)
	}
	if removed != 1 {
		t.Errorf("expected RowsAffected=1 for (file,file,%s), got %d", testCoChangesType, removed)
	}

	// Assert: our testCoChangesType A->B edge is gone.
	var postCoChange int
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM edges
		 WHERE source_type='file' AND source_id=$1 AND target_type='file' AND target_id=$2 AND edge_type=$3`,
		fileAID, fileBID, testCoChangesType,
	).Scan(&postCoChange); err != nil {
		t.Fatalf("post-count co_changes: %v", err)
	}
	if postCoChange != 0 {
		t.Errorf("expected %s edge removed, still present: count=%d", testCoChangesType, postCoChange)
	}

	// Assert: our testCallsType A->C edge survives (different edge_type).
	var postCalls int
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM edges
		 WHERE source_type='file' AND source_id=$1 AND target_type='file' AND target_id=$2 AND edge_type=$3`,
		fileAID, fileCID, testCallsType,
	).Scan(&postCalls); err != nil {
		t.Fatalf("post-count calls: %v", err)
	}
	if postCalls != 1 {
		t.Errorf("expected %s edge to survive, got count=%d", testCallsType, postCalls)
	}

	// Assert: the file->symbol edge with the SAME edge_type survives.
	// This verifies target_type is an actual predicate (not a copy-paste of source_type).
	var postSymbol int
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM edges
		 WHERE source_type='file' AND source_id=$1 AND target_type='symbol' AND target_id=$2 AND edge_type=$3`,
		fileAID, fakeSymbolID, testCoChangesType,
	).Scan(&postSymbol); err != nil {
		t.Fatalf("post-count file->symbol: %v", err)
	}
	if postSymbol != 1 {
		t.Errorf("expected file->symbol %s edge to survive (target_type discrimination), got count=%d",
			testCoChangesType, postSymbol)
	}

	// Negative path: deleting a non-existent (file, file, edge_type) triple
	// should return (0, nil) — no rows matched is not an error.
	t.Run("no_rows_matched", func(t *testing.T) {
		n, err := db.DeleteEdgesByType(ctx, "file", "file", "nonexistent_"+marker)
		if err != nil {
			t.Fatalf("DeleteEdgesByType (negative path) returned error: %v", err)
		}
		if n != 0 {
			t.Errorf("expected RowsAffected=0 for nonexistent edge_type, got %d", n)
		}
	})
}

func TestInsertEdgesProvenance(t *testing.T) {
	db := connectForIntegration(t)
	ctx := context.Background()

	marker := fmt.Sprintf("test-prov-%d", time.Now().UnixNano())
	pathA := "/tmp/" + marker + "-a.go"
	pathB := "/tmp/" + marker + "-b.go"

	fileAID, err := db.UpsertFile(ctx, &FileRecord{
		Path: pathA, PackageName: "testpkg", Checksum: "ca-" + marker, Language: "go", CommitSHA: "c-" + marker,
	})
	if err != nil {
		t.Fatalf("UpsertFile A: %v", err)
	}
	fileBID, err := db.UpsertFile(ctx, &FileRecord{
		Path: pathB, PackageName: "testpkg", Checksum: "cb-" + marker, Language: "go", CommitSHA: "c-" + marker,
	})
	if err != nil {
		t.Fatalf("UpsertFile B: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.Pool.Exec(ctx,
			`DELETE FROM edges WHERE source_type='file' AND source_id = ANY($1)`,
			[]int64{fileAID, fileBID},
		); err != nil {
			t.Logf("cleanup edges: %v", err)
		}
		if _, err := db.Pool.Exec(ctx,
			`DELETE FROM files WHERE path = ANY($1)`,
			[]string{pathA, pathB},
		); err != nil {
			t.Logf("cleanup files: %v", err)
		}
	})

	edgeType := "test_prov_calls_" + marker
	conf := float32(0.75)
	if err := db.InsertEdges(ctx, []EdgeRecord{
		{
			SourceType: "file", SourceID: fileAID,
			TargetType: "file", TargetID: fileBID,
			EdgeType:        edgeType,
			Confidence:      &conf,
			Provenance:      "callgraph",
			ConfidenceClass: "inferred",
		},
	}); err != nil {
		t.Fatalf("InsertEdges: %v", err)
	}

	var prov, class string
	var gotConf float32
	if err := db.Pool.QueryRow(ctx, `
		SELECT provenance, confidence_class, confidence
		FROM edges WHERE source_id=$1 AND target_id=$2 AND edge_type=$3
	`, fileAID, fileBID, edgeType).Scan(&prov, &class, &gotConf); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if prov != "callgraph" || class != "inferred" || gotConf != 0.75 {
		t.Errorf("round-trip mismatch: prov=%q class=%q conf=%v", prov, class, gotConf)
	}

	// Upsert path: changing class on conflict should propagate via EXCLUDED.
	if err := db.InsertEdges(ctx, []EdgeRecord{
		{
			SourceType: "file", SourceID: fileAID,
			TargetType: "file", TargetID: fileBID,
			EdgeType:        edgeType,
			Confidence:      &conf,
			Provenance:      "callgraph",
			ConfidenceClass: "ambiguous",
		},
	}); err != nil {
		t.Fatalf("InsertEdges (upsert): %v", err)
	}
	if err := db.Pool.QueryRow(ctx, `
		SELECT confidence_class FROM edges WHERE source_id=$1 AND target_id=$2 AND edge_type=$3
	`, fileAID, fileBID, edgeType).Scan(&class); err != nil {
		t.Fatalf("scan upsert: %v", err)
	}
	if class != "ambiguous" {
		t.Errorf("upsert did not update confidence_class: got %q want %q", class, "ambiguous")
	}

	// Empty provenance + class round-trip as NULL (not empty string).
	edgeType2 := "test_prov_null_" + marker
	if err := db.InsertEdges(ctx, []EdgeRecord{
		{SourceType: "file", SourceID: fileAID, TargetType: "file", TargetID: fileBID, EdgeType: edgeType2},
	}); err != nil {
		t.Fatalf("InsertEdges (null): %v", err)
	}
	var nullProv, nullClass *string
	if err := db.Pool.QueryRow(ctx, `
		SELECT provenance, confidence_class FROM edges WHERE source_id=$1 AND target_id=$2 AND edge_type=$3
	`, fileAID, fileBID, edgeType2).Scan(&nullProv, &nullClass); err != nil {
		t.Fatalf("scan null: %v", err)
	}
	if nullProv != nil || nullClass != nil {
		t.Errorf("expected NULL provenance/class, got prov=%v class=%v", nullProv, nullClass)
	}

	// CHECK constraint rejects invalid class.
	bad := EdgeRecord{
		SourceType: "file", SourceID: fileAID, TargetType: "file", TargetID: fileBID,
		EdgeType: "test_prov_bad_" + marker, ConfidenceClass: "definitely",
	}
	if err := db.InsertEdges(ctx, []EdgeRecord{bad}); err == nil {
		t.Errorf("expected CHECK violation for invalid confidence_class")
	}
}

func TestBackfillProvenance_PartialRepair(t *testing.T) {
	db := connectForIntegration(t)
	ctx := context.Background()

	marker := fmt.Sprintf("test-backfill-%d", time.Now().UnixNano())
	pathA := "/tmp/" + marker + "-a.go"
	pathB := "/tmp/" + marker + "-b.go"
	fileAID, err := db.UpsertFile(ctx, &FileRecord{
		Path: pathA, PackageName: "testpkg", Checksum: "ca-" + marker, Language: "go", CommitSHA: "c-" + marker,
	})
	if err != nil {
		t.Fatalf("UpsertFile A: %v", err)
	}
	fileBID, err := db.UpsertFile(ctx, &FileRecord{
		Path: pathB, PackageName: "testpkg", Checksum: "cb-" + marker, Language: "go", CommitSHA: "c-" + marker,
	})
	if err != nil {
		t.Fatalf("UpsertFile B: %v", err)
	}

	// Use a marker-scoped edge_type to avoid touching production rows.
	edgeType := "test_backfill_" + marker
	t.Cleanup(func() {
		if _, err := db.Pool.Exec(ctx,
			`DELETE FROM edges WHERE edge_type = $1`, edgeType,
		); err != nil {
			t.Logf("cleanup edges: %v", err)
		}
		if _, err := db.Pool.Exec(ctx,
			`DELETE FROM files WHERE path = ANY($1)`, []string{pathA, pathB},
		); err != nil {
			t.Logf("cleanup files: %v", err)
		}
	})

	// Three rows: NULL/NULL, prov-only, class-only — partial rows must be
	// repaired by the backfill without overwriting set values.
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO edges (source_type, source_id, target_type, target_id, edge_type, provenance, confidence_class)
		VALUES
		    ('file', $1, 'file', $2, $3, NULL,         NULL),
		    ('file', $2, 'file', $1, $3, 'callgraph',  NULL),
		    ('file', $1, 'file', $2, $3 || '-x', NULL, 'extracted')
	`, fileAID, fileBID, edgeType); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Backfill the base edgeType with defaults that should fill missing values
	// but leave the already-set 'callgraph' provenance untouched.
	n, err := db.BackfillProvenance(ctx, edgeType, "history", "inferred")
	if err != nil {
		t.Fatalf("backfill base: %v", err)
	}
	if n != 2 {
		t.Errorf("expected 2 rows updated for %q, got %d", edgeType, n)
	}

	// Backfill the -x variant: row already has class, only prov needs filling.
	if _, err := db.BackfillProvenance(ctx, edgeType+"-x", "callgraph", "ambiguous"); err != nil {
		t.Fatalf("backfill x: %v", err)
	}

	// Verify final state.
	rows, err := db.Pool.Query(ctx, `
		SELECT source_id, target_id, edge_type, provenance, confidence_class
		FROM edges WHERE edge_type = ANY($1)
		ORDER BY edge_type, source_id, target_id
	`, []string{edgeType, edgeType + "-x"})
	if err != nil {
		t.Fatalf("verify query: %v", err)
	}
	defer rows.Close()
	type row struct {
		src, tgt  int64
		etype     string
		prov, cls *string
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.src, &r.tgt, &r.etype, &r.prov, &r.cls); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got = append(got, r)
	}

	for _, r := range got {
		if r.prov == nil || r.cls == nil {
			t.Errorf("row %+v still has NULL: prov=%v cls=%v", r, r.prov, r.cls)
		}
	}
	// The prov-only seed row must keep 'callgraph', not be overwritten with 'history'.
	for _, r := range got {
		if r.etype == edgeType && r.src == fileBID && r.tgt == fileAID {
			if r.prov == nil || *r.prov != "callgraph" {
				t.Errorf("expected preserved provenance=callgraph on prov-only row, got %v", r.prov)
			}
		}
	}
	// Class-only seed row must keep 'extracted', not be overwritten with 'ambiguous'.
	for _, r := range got {
		if r.etype == edgeType+"-x" {
			if r.cls == nil || *r.cls != "extracted" {
				t.Errorf("expected preserved confidence_class=extracted on class-only row, got %v", r.cls)
			}
		}
	}

	// Re-running on a fully-filled set is a no-op.
	n2, err := db.BackfillProvenance(ctx, edgeType, "history", "inferred")
	if err != nil {
		t.Fatalf("backfill rerun: %v", err)
	}
	if n2 != 0 {
		t.Errorf("expected 0 rows on idempotent rerun, got %d", n2)
	}
}

// scratchDB migrates a fresh throwaway schema and returns a pool pinned to
// it; the schema is dropped in Cleanup. Tests that run global deletes or
// need exact row sets use it instead of the shared dev schema.
func scratchDB(t *testing.T, prefix string) *DB {
	t.Helper()
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("PROJECTLENS_DATABASE_URL not set")
	}
	ctx := context.Background()
	root, err := Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect root: %v", err)
	}
	schema := fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+QuoteSchema(schema)+" CASCADE")
		root.Close()
	})
	if err := root.MigrateInSchema(ctx, migrations.FS, schema); err != nil {
		t.Fatalf("migrate %s: %v", schema, err)
	}
	db, err := ConnectScoped(ctx, url, schema, PoolOptions{})
	if err != nil {
		t.Fatalf("connect scoped %s: %v", schema, err)
	}
	t.Cleanup(db.Close)
	return db
}

// seedGraphSymbols stores one file per (path) and the given symbols, keyed
// by name; it returns name → id. Each symbol is "path|lang|kind|name|scip|roles".
type graphSym struct {
	path, lang, kind, name, scip string
	roles                        int
}

func seedGraphSymbols(t *testing.T, db *DB, syms []graphSym) map[string]int64 {
	t.Helper()
	ctx := context.Background()
	fileIDs := map[string]int64{}
	ids := map[string]int64{}
	for i, s := range syms {
		fid, ok := fileIDs[s.path]
		if !ok {
			var err error
			fid, err = db.UpsertFile(ctx, &FileRecord{Path: s.path, PackageName: "p", Checksum: "x", Language: s.lang, CommitSHA: "c"})
			if err != nil {
				t.Fatalf("upsert file %s: %v", s.path, err)
			}
			fileIDs[s.path] = fid
		}
		var scip *string
		if s.scip != "" {
			v := s.scip
			scip = &v
		}
		if err := db.InsertSymbols(ctx, []SymbolRecord{{
			FileID: fid, Name: s.name, Kind: s.kind, PackageName: "p", Signature: s.name,
			LineStart: i + 1, LineEnd: i + 1, Checksum: "x", ScipSymbol: scip,
			Roles: s.roles, Language: s.lang, Exported: true,
		}}); err != nil {
			t.Fatalf("insert symbol %s: %v", s.name, err)
		}
		var id int64
		if err := db.Pool.QueryRow(ctx, `SELECT id FROM symbols WHERE file_id = $1 AND line_start = $2`, fid, i+1).Scan(&id); err != nil {
			t.Fatalf("lookup %s: %v", s.name, err)
		}
		ids[s.name] = id
	}
	return ids
}

func edgeNames(rs []EdgeResult) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.EdgeType+":"+r.SymbolName)
	}
	sort.Strings(out)
	return out
}

func symEdge(src, dst int64, typ, prov, class string) EdgeRecord {
	return EdgeRecord{SourceType: "symbol", SourceID: src, TargetType: "symbol", TargetID: dst,
		EdgeType: typ, Provenance: prov, ConfidenceClass: class}
}

// TestCallersCalleesOnlyCalls checks research R7: callers and callees carry
// only edge_type 'calls'; hierarchy edges (implements, inherits) and import
// edges are reported through GetBases, GetDerived and GetImplementors.
func TestCallersCalleesOnlyCalls(t *testing.T) {
	db := scratchDB(t, "ml_calls")
	ctx := context.Background()
	ids := seedGraphSymbols(t, db, []graphSym{
		{"a.cs", "csharp", "class", "Svc", "csharp . N . Svc#", 1},
		{"a.cs", "csharp", "method", "Run", "csharp . N . Svc#Run().", 1},
		{"a.cs", "csharp", "method", "Helper", "csharp . N . Svc#Helper().", 1},
		{"b.cs", "csharp", "class", "Base", "csharp . N . Base#", 1},
		{"b.cs", "csharp", "interface", "IThing", "csharp . N . IThing#", 1},
		{"b.cs", "csharp", "method", "Main", "csharp . N . Base#Main().", 1},
	})
	if err := db.InsertEdges(ctx, []EdgeRecord{
		symEdge(ids["Run"], ids["Helper"], "calls", "syntax", "inferred"),
		symEdge(ids["Main"], ids["Run"], "calls", "syntax", "ambiguous"),
		symEdge(ids["Svc"], ids["Base"], "inherits", "syntax", "inferred"),
		symEdge(ids["Svc"], ids["IThing"], "implements", "syntax", "inferred"),
		symEdge(ids["Run"], ids["Base"], "imports", "parser", "extracted"),
	}); err != nil {
		t.Fatalf("insert edges: %v", err)
	}

	cases := []struct {
		name string
		get  func(context.Context, int64) ([]EdgeResult, error)
		id   int64
		want []string
	}{
		{"callees(Run)", db.GetCallees, ids["Run"], []string{"calls:Helper"}},
		{"callers(Run)", db.GetCallers, ids["Run"], []string{"calls:Main"}},
		{"callees(Svc)", db.GetCallees, ids["Svc"], []string{}},
		{"callers(Base)", db.GetCallers, ids["Base"], []string{}},
		{"callers(IThing)", db.GetCallers, ids["IThing"], []string{}},
	}
	for _, c := range cases {
		got, err := c.get(ctx, c.id)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if g := edgeNames(got); !reflect.DeepEqual(g, c.want) {
			t.Errorf("%s = %v, want %v", c.name, g, c.want)
		}
	}
}

// TestHierarchyQueries checks the US3 storage half (T045): bases are the
// outgoing inherits + implements edges, derived are the incoming inherits
// edges, and implementors work for any target kind (a C# interface, a Go
// interface, or a class that something implements).
func TestHierarchyQueries(t *testing.T) {
	db := scratchDB(t, "ml_hier")
	ctx := context.Background()
	ids := seedGraphSymbols(t, db, []graphSym{
		{"a.cs", "csharp", "class", "InvoiceService", "csharp . N . InvoiceService#", 1},
		{"a.cs", "csharp", "class", "ServiceBase", "csharp . N . ServiceBase#", 1},
		{"a.cs", "csharp", "interface", "IRepo", "csharp . N . IRepo#", 1},
		{"a.cs", "csharp", "class", "SqlRepo", "csharp . N . SqlRepo#", 1},
		{"a.cs", "csharp", "class", "MemRepo", "csharp . N . MemRepo#", 1},
		{"r.py", "python", "class", "BaseReport", "python . r . BaseReport#", 1},
		{"r.py", "python", "class", "SalesReport", "python . r . SalesReport#", 1},
		{"r.py", "python", "class", "TaxReport", "python . r . TaxReport#", 1},
		{"w.go", "go", "struct", "SQLStore", "go . w . SQLStore", 1},
		{"w.go", "go", "interface", "Store", "go . w . Store", 1},
	})
	if err := db.InsertEdges(ctx, []EdgeRecord{
		symEdge(ids["InvoiceService"], ids["ServiceBase"], "inherits", "syntax", "inferred"),
		symEdge(ids["InvoiceService"], ids["IRepo"], "implements", "syntax", "ambiguous"),
		symEdge(ids["SqlRepo"], ids["IRepo"], "implements", "syntax", "inferred"),
		symEdge(ids["MemRepo"], ids["IRepo"], "implements", "syntax", "inferred"),
		symEdge(ids["SalesReport"], ids["BaseReport"], "inherits", "syntax", "inferred"),
		symEdge(ids["TaxReport"], ids["BaseReport"], "inherits", "syntax", "inferred"),
		symEdge(ids["SQLStore"], ids["Store"], "implements", "parser", "extracted"),
		// A calls edge between types must never show up as hierarchy.
		symEdge(ids["MemRepo"], ids["ServiceBase"], "calls", "syntax", "inferred"),
		// A class "implemented" by something: implementors is kind-agnostic.
		symEdge(ids["TaxReport"], ids["SalesReport"], "implements", "syntax", "inferred"),
	}); err != nil {
		t.Fatalf("insert edges: %v", err)
	}

	cases := []struct {
		name string
		get  func(context.Context, int64) ([]EdgeResult, error)
		id   int64
		want []string
	}{
		{"bases(InvoiceService)", db.GetBases, ids["InvoiceService"], []string{"implements:IRepo", "inherits:ServiceBase"}},
		{"bases(MemRepo)", db.GetBases, ids["MemRepo"], []string{"implements:IRepo"}},
		{"bases(ServiceBase)", db.GetBases, ids["ServiceBase"], []string{}},
		{"derived(ServiceBase)", db.GetDerived, ids["ServiceBase"], []string{"inherits:InvoiceService"}},
		{"derived(BaseReport)", db.GetDerived, ids["BaseReport"], []string{"inherits:SalesReport", "inherits:TaxReport"}},
		{"derived(IRepo)", db.GetDerived, ids["IRepo"], []string{}},
		{"implementors(IRepo)", db.GetImplementors, ids["IRepo"], []string{"implements:InvoiceService", "implements:MemRepo", "implements:SqlRepo"}},
		{"implementors(Store)", db.GetImplementors, ids["Store"], []string{"implements:SQLStore"}},
		{"implementors(SalesReport)", db.GetImplementors, ids["SalesReport"], []string{"implements:TaxReport"}},
	}
	for _, c := range cases {
		got, err := c.get(ctx, c.id)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if g := edgeNames(got); !reflect.DeepEqual(g, c.want) {
			t.Errorf("%s = %v, want %v", c.name, g, c.want)
		}
		for _, r := range got {
			if r.Provenance == "" || r.ConfidenceClass == "" {
				t.Errorf("%s: missing trust labels on %+v", c.name, r)
			}
		}
	}
}

// TestGetSymbolIDsByLanguage checks the resolver's SCIP → id map: one
// language, roles = 1 rows only, rows without a SCIP id skipped.
func TestGetSymbolIDsByLanguage(t *testing.T) {
	db := scratchDB(t, "ml_scipmap")
	ctx := context.Background()
	ids := seedGraphSymbols(t, db, []graphSym{
		{"Ledger.Posting.cs", "csharp", "class", "Ledger", "csharp . N . Ledger#", 1},
		{"Ledger.cs", "csharp", "class", "LedgerPart", "csharp . N . Ledger#", 0},
		{"Ledger.cs", "csharp", "method", "Balance", "csharp . N . Ledger#Balance().", 1},
		{"Ledger.cs", "csharp", "method", "NoScip", "", 1},
		{"r.py", "python", "func", "save", "python . r . save().", 1},
		{"w.go", "go", "func", "Save", "go . w . Save", 1},
	})

	got, err := db.GetSymbolIDsByLanguage(ctx, "csharp")
	if err != nil {
		t.Fatalf("GetSymbolIDsByLanguage: %v", err)
	}
	want := map[string]int64{
		"csharp . N . Ledger#":           ids["Ledger"],
		"csharp . N . Ledger#Balance().": ids["Balance"],
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("csharp map = %v, want %v", got, want)
	}
	py, err := db.GetSymbolIDsByLanguage(ctx, "python")
	if err != nil {
		t.Fatalf("GetSymbolIDsByLanguage(python): %v", err)
	}
	if !reflect.DeepEqual(py, map[string]int64{"python . r . save().": ids["save"]}) {
		t.Errorf("python map = %v", py)
	}
	none, err := db.GetSymbolIDsByLanguage(ctx, "ruby")
	if err != nil || len(none) != 0 {
		t.Errorf("ruby map = %v, %v; want empty", none, err)
	}
}

// TestPartialSiblingPathsAndStaleFiles covers the work-list helpers for C#
// partial types: the other files holding a part of a type declared in the
// given files, and the stored paths that are no longer on disk.
func TestPartialSiblingPathsAndStaleFiles(t *testing.T) {
	db := scratchDB(t, "ml_partial")
	ctx := context.Background()
	seedGraphSymbols(t, db, []graphSym{
		{"Ledger.Posting.cs", "csharp", "class", "Ledger", "csharp . N . Ledger#", 1},
		{"Ledger.cs", "csharp", "class", "Ledger2", "csharp . N . Ledger#", 0},
		{"Ledger.Extra.cs", "csharp", "class", "Ledger3", "csharp . N . Ledger#", 0},
		// Members share the type's prefix but are not parts.
		{"Other.cs", "csharp", "method", "Post", "csharp . N . Ledger#Post().", 1},
		// Same SCIP text in another language never counts.
		{"x.py", "python", "class", "Ledger4", "csharp . N . Ledger#", 1},
		{"Solo.cs", "csharp", "class", "Solo", "csharp . N . Solo#", 1},
	})

	got, err := db.PartialSiblingPaths(ctx, []string{"Ledger.cs"})
	if err != nil {
		t.Fatalf("PartialSiblingPaths: %v", err)
	}
	if want := []string{"Ledger.Extra.cs", "Ledger.Posting.cs"}; !reflect.DeepEqual(got, want) {
		t.Errorf("siblings(Ledger.cs) = %v, want %v", got, want)
	}
	got, err = db.PartialSiblingPaths(ctx, []string{"Ledger.cs", "Ledger.Posting.cs"})
	if err != nil {
		t.Fatalf("PartialSiblingPaths: %v", err)
	}
	if want := []string{"Ledger.Extra.cs"}; !reflect.DeepEqual(got, want) {
		t.Errorf("siblings(two parts) = %v, want %v", got, want)
	}
	for _, in := range [][]string{{"Solo.cs"}, {"Other.cs"}, {}, nil} {
		got, err := db.PartialSiblingPaths(ctx, in)
		if err != nil || len(got) != 0 {
			t.Errorf("siblings(%v) = %v, %v; want none", in, got, err)
		}
	}

	stale, err := db.StaleFilePaths(ctx, []string{"Ledger.cs", "Solo.cs", "x.py", "Other.cs"})
	if err != nil {
		t.Fatalf("StaleFilePaths: %v", err)
	}
	if want := []string{"Ledger.Extra.cs", "Ledger.Posting.cs"}; !reflect.DeepEqual(stale, want) {
		t.Errorf("stale = %v, want %v", stale, want)
	}
	all, err := db.StaleFilePaths(ctx, nil)
	if err != nil || len(all) != 6 {
		t.Errorf("stale(nil) = %v, %v; want all 6 files", all, err)
	}
}

// TestDeleteEdgesByProvenanceAndLanguageCounts covers the resolve-step
// helpers: deleting every edge of one provenance (all syntax edges are
// replaced each run) and the per-language definition-symbol and
// symbol→symbol edge totals behind metrics.languages.
func TestDeleteEdgesByProvenanceAndLanguageCounts(t *testing.T) {
	db := scratchDB(t, "ml_prov")
	ctx := context.Background()
	ids := seedGraphSymbols(t, db, []graphSym{
		{"a.cs", "csharp", "method", "A", "csharp . N . T#A().", 1},
		{"a.cs", "csharp", "method", "B", "csharp . N . T#B().", 1},
		{"a.cs", "csharp", "class", "Part", "csharp . N . P#", 0},
		{"w.go", "go", "func", "G", "go . w . G", 1},
		{"w.go", "go", "func", "H", "go . w . H", 1},
		{"r.py", "python", "func", "f", "python . r . f().", 1},
	})
	if err := db.InsertEdges(ctx, []EdgeRecord{
		symEdge(ids["A"], ids["B"], "calls", "syntax", "inferred"),
		symEdge(ids["B"], ids["A"], "calls", "syntax", "ambiguous"),
		symEdge(ids["G"], ids["H"], "calls", "callgraph", "inferred"),
		{SourceType: "symbol", SourceID: ids["G"], TargetType: "datastore_table", TargetID: 1, EdgeType: "reads_table", Provenance: "sql_scanner", ConfidenceClass: "extracted"},
		{SourceType: "knowledge", SourceID: 1, TargetType: "symbol", TargetID: ids["A"], EdgeType: "knowledge_about", Provenance: "knowledge", ConfidenceClass: "extracted"},
	}); err != nil {
		t.Fatalf("insert edges: %v", err)
	}

	counts, err := db.CountByLanguage(ctx)
	if err != nil {
		t.Fatalf("CountByLanguage: %v", err)
	}
	want := map[string]LanguageCount{
		"csharp": {Symbols: 2, Edges: 2},
		"go":     {Symbols: 2, Edges: 1},
		"python": {Symbols: 1, Edges: 0},
	}
	if !reflect.DeepEqual(counts, want) {
		t.Errorf("CountByLanguage = %v, want %v", counts, want)
	}

	n, err := db.DeleteEdgesByProvenance(ctx, "syntax")
	if err != nil {
		t.Fatalf("DeleteEdgesByProvenance: %v", err)
	}
	if n != 2 {
		t.Errorf("deleted %d syntax edges, want 2", n)
	}
	left := queryEdgeTypes(t, db)
	if want := []string{"calls", "knowledge_about", "reads_table"}; !reflect.DeepEqual(left, want) {
		t.Errorf("remaining edges = %v, want %v", left, want)
	}
	if _, err := db.DeleteEdgesByProvenance(ctx, ""); err == nil {
		t.Error("DeleteEdgesByProvenance(\"\") succeeded; want an error")
	}
}

func queryEdgeTypes(t *testing.T, db *DB) []string {
	t.Helper()
	rows, err := db.Pool.Query(context.Background(), `SELECT edge_type FROM edges ORDER BY edge_type`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, s)
	}
	return out
}
