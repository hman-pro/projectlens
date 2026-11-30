//go:build integration

package storage_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func dataAccessFixture(t *testing.T) (*storage.DB, int64, int64) {
	t.Helper()
	_, db, _ := migrateScratchSchema(t, "da008", findMigrationsDirForTest(t))
	ctx := context.Background()
	fileID, err := db.UpsertFile(ctx, &storage.FileRecord{
		Path: "svc/repo.py", PackageName: "svc.repo", Checksum: "c", Language: "python", CommitSHA: "s",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.InsertSymbols(ctx, []storage.SymbolRecord{{
		FileID: fileID, Name: "load", Kind: "func", PackageName: "svc.repo", Signature: "def load()",
		LineStart: 1, LineEnd: 2, Checksum: "a", Roles: 1, Language: "python",
	}}); err != nil {
		t.Fatal(err)
	}
	var symID int64
	if err := db.Pool.QueryRow(ctx, `SELECT id FROM symbols WHERE name = 'load'`).Scan(&symID); err != nil {
		t.Fatal(err)
	}
	return db, symID, fileID
}

func nodeIDs(t *testing.T, db *storage.DB) map[string]int64 {
	t.Helper()
	rows, err := db.Pool.Query(context.Background(),
		`SELECT engine || '/' || database || '/' || name || '/' || catalog || '/' || catalog_member || '/' || origin, id FROM datastore_tables`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var k string
		var id int64
		if err := rows.Scan(&k, &id); err != nil {
			t.Fatal(err)
		}
		out[k] = id
	}
	return out
}

func count(t *testing.T, db *storage.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.Pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestReplaceDataAccessIdempotentAndStable(t *testing.T) {
	db, symID, fileID := dataAccessFixture(t)
	ctx := context.Background()

	// A migration row and a code node with the same name coexist.
	if err := db.UpsertDatastoreTable(ctx, &storage.DatastoreTableRecord{Name: "users", Engine: "postgres"}); err != nil {
		t.Fatal(err)
	}
	users := storage.DataNode{Kind: "postgres", Name: "users"}
	cat := storage.DataNode{Kind: "docstore", Catalog: "shop_lib.Containers", Member: "GROUPS"}
	main := storage.DataNode{Kind: "docstore", Database: "main", Name: "groups"}
	nodes := []storage.DataNode{users, cat, main}
	values := []storage.CatalogValue{{Catalog: "shop_lib.Containers", Member: "GROUPS", Value: "groups", FilePath: "a.py", Line: 4}}
	edges := []storage.DataEdge{
		{SourceType: "symbol", SourceID: symID, Node: users, EdgeType: "reads_table", ConfidenceClass: "extracted", Confidence: 1,
			Properties: map[string]any{"line": 7}},
		{SourceType: "file", SourceID: fileID, Node: cat, EdgeType: "writes_table", ConfidenceClass: "ambiguous", Confidence: 0.5,
			Properties: map[string]any{"line": 9, "candidate_databases": []string{"main", "archive"}}},
		{SourceType: "symbol", SourceID: symID, Node: main, EdgeType: "references_table", ConfidenceClass: "inferred", Confidence: 0.8},
		// duplicate of the first: one edge per (source, node, type)
		{SourceType: "symbol", SourceID: symID, Node: users, EdgeType: "reads_table", ConfidenceClass: "extracted", Confidence: 1},
	}

	if err := db.ReplaceDataAccess(ctx, nodes, values, edges); err != nil {
		t.Fatalf("first replace: %v", err)
	}
	first := nodeIDs(t, db)
	if err := db.ReplaceDataAccess(ctx, nodes, values, edges); err != nil {
		t.Fatalf("second replace: %v", err)
	}
	second := nodeIDs(t, db)

	if len(first) != 4 { // migration users + 3 code nodes
		t.Fatalf("nodes = %v, want 4", first)
	}
	for k, id := range first {
		if second[k] != id {
			t.Errorf("node %s id changed %d -> %d", k, id, second[k])
		}
	}
	if first["postgres//users///migration"] == first["postgres//users///code"] {
		t.Fatal("code node and migration row must be distinct rows")
	}
	if n := count(t, db, `SELECT count(*) FROM edges WHERE provenance = 'data_access'`); n != 3 {
		t.Fatalf("data_access edges = %d, want 3", n)
	}
	if n := count(t, db, `SELECT count(*) FROM data_catalog_values`); n != 1 {
		t.Fatalf("catalog values = %d, want 1", n)
	}

	// The file-sourced edge stores with its properties and confidence.
	var props []byte
	var conf float32
	var class string
	if err := db.Pool.QueryRow(ctx,
		`SELECT properties, confidence, confidence_class FROM edges WHERE source_type = 'file' AND source_id = $1`, fileID).
		Scan(&props, &conf, &class); err != nil {
		t.Fatal(err)
	}
	var p map[string]any
	if err := json.Unmarshal(props, &p); err != nil || p["line"] != float64(9) {
		t.Fatalf("properties = %s (%v)", props, err)
	}
	if conf != 0.5 || class != "ambiguous" {
		t.Fatalf("confidence = %v class %q", conf, class)
	}

	// Migration row survives and is what the legacy accessors see.
	rec, err := db.GetDatastoreTableByName(ctx, "users", "postgres")
	if err != nil || rec == nil || rec.ID != first["postgres//users///migration"] {
		t.Fatalf("GetDatastoreTableByName = %+v, %v", rec, err)
	}
}

func TestReplaceDataAccessDropsUnreferencedCodeNodes(t *testing.T) {
	db, symID, _ := dataAccessFixture(t)
	ctx := context.Background()
	if err := db.UpsertDatastoreTable(ctx, &storage.DatastoreTableRecord{Name: "invoices", Engine: "postgres"}); err != nil {
		t.Fatal(err)
	}
	a := storage.DataNode{Kind: "docstore", Database: "main", Name: "users"}
	b := storage.DataNode{Kind: "docstore", Database: "main", Name: "groups"}
	edge := func(n storage.DataNode) storage.DataEdge {
		return storage.DataEdge{SourceType: "symbol", SourceID: symID, Node: n, EdgeType: "reads_table", ConfidenceClass: "extracted", Confidence: 1}
	}
	if err := db.ReplaceDataAccess(ctx, []storage.DataNode{a, b}, nil, []storage.DataEdge{edge(a), edge(b)}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceDataAccess(ctx, []storage.DataNode{a, b}, nil, []storage.DataEdge{edge(a)}); err != nil {
		t.Fatal(err)
	}
	ids := nodeIDs(t, db)
	if _, ok := ids["docstore/main/groups///code"]; ok {
		t.Fatalf("unreferenced code node survived: %v", ids)
	}
	if _, ok := ids["docstore/main/users///code"]; !ok {
		t.Fatalf("referenced node missing: %v", ids)
	}
	if _, ok := ids["postgres//invoices///migration"]; !ok {
		t.Fatalf("migration row lost: %v", ids)
	}
	// An edge naming a node that was not passed is an error and writes nothing.
	ghost := storage.DataNode{Kind: "docstore", Name: "ghost"}
	if err := db.ReplaceDataAccess(ctx, []storage.DataNode{a}, nil, []storage.DataEdge{edge(ghost)}); err == nil {
		t.Fatal("edge to unknown node: want error")
	}
	if n := count(t, db, `SELECT count(*) FROM edges WHERE provenance = 'data_access'`); n != 1 {
		t.Fatalf("failed replace must roll back; data_access edges = %d, want 1", n)
	}
}

func TestClearDataAccess(t *testing.T) {
	db, symID, _ := dataAccessFixture(t)
	ctx := context.Background()
	if err := db.UpsertDatastoreTable(ctx, &storage.DatastoreTableRecord{Name: "invoices", Engine: "postgres"}); err != nil {
		t.Fatal(err)
	}
	// An SQL scanner edge to the migration table must survive.
	var tid int64
	if err := db.Pool.QueryRow(ctx, `SELECT id FROM datastore_tables WHERE name = 'invoices'`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance, confidence_class)
		 VALUES ('symbol', $1, 'datastore_table', $2, 'reads_table', 'sql_scanner', 'extracted')`, symID, tid); err != nil {
		t.Fatal(err)
	}
	had, err := db.ClearDataAccess(ctx)
	if err != nil || had {
		t.Fatalf("clear on empty = %v, %v; want false", had, err)
	}
	n := storage.DataNode{Kind: "docstore", Database: "main", Name: "users"}
	if err := db.ReplaceDataAccess(ctx, []storage.DataNode{n},
		[]storage.CatalogValue{{Catalog: "c.K", Member: "M", Value: "v", FilePath: "a.py", Line: 1}},
		[]storage.DataEdge{{SourceType: "symbol", SourceID: symID, Node: n, EdgeType: "reads_table", ConfidenceClass: "extracted", Confidence: 1}}); err != nil {
		t.Fatal(err)
	}
	had, err = db.ClearDataAccess(ctx)
	if err != nil || !had {
		t.Fatalf("clear = %v, %v; want true", had, err)
	}
	if c := count(t, db, `SELECT count(*) FROM edges WHERE provenance = 'data_access'`) +
		count(t, db, `SELECT count(*) FROM data_catalog_values`) +
		count(t, db, `SELECT count(*) FROM datastore_tables WHERE origin = 'code'`); c != 0 {
		t.Fatalf("rows left after clear: %d", c)
	}
	if c := count(t, db, `SELECT count(*) FROM edges WHERE provenance = 'sql_scanner'`); c != 1 {
		t.Fatalf("sql_scanner edge lost: %d", c)
	}
	if c := count(t, db, `SELECT count(*) FROM datastore_tables WHERE origin = 'migration'`); c != 1 {
		t.Fatalf("migration row lost: %d", c)
	}
}

func TestReaderScopingToMigrationRows(t *testing.T) {
	db, symID, _ := dataAccessFixture(t)
	ctx := context.Background()
	if err := db.UpsertDatastoreTable(ctx, &storage.DatastoreTableRecord{Name: "invoices", Engine: "postgres"}); err != nil {
		t.Fatal(err)
	}
	// A code node named like a migration table (and a second code node).
	same := storage.DataNode{Kind: "postgres", Name: "invoices"}
	other := storage.DataNode{Kind: "docstore", Database: "main", Name: "orders_c"}
	if err := db.ReplaceDataAccess(ctx, []storage.DataNode{same, other}, nil, []storage.DataEdge{
		{SourceType: "symbol", SourceID: symID, Node: same, EdgeType: "reads_table", ConfidenceClass: "extracted", Confidence: 1},
		{SourceType: "symbol", SourceID: symID, Node: other, EdgeType: "writes_table", ConfidenceClass: "extracted", Confidence: 1},
	}); err != nil {
		t.Fatal(err)
	}
	// Knowledge table anchor resolves to the migration row only.
	ref, ok, _, err := db.ResolveAnchorRef(ctx, storage.AnchorRequest{Type: "table", Ref: "invoices"})
	if err != nil || !ok || ref != "invoices" {
		t.Fatalf("anchor invoices = %q %v %v", ref, ok, err)
	}
	if _, ok, _, err := db.ResolveAnchorRef(ctx, storage.AnchorRequest{Type: "table", Ref: "orders_c"}); err != nil || ok {
		t.Fatalf("code-only node must not resolve as a table anchor: ok=%v err=%v", ok, err)
	}
	tables, err := db.ListDatastoreTables(ctx)
	if err != nil || len(tables) != 1 || tables[0].Name != "invoices" {
		t.Fatalf("ListDatastoreTables = %+v, %v", tables, err)
	}
}
