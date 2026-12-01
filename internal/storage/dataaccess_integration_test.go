//go:build integration

package storage_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

func dataAccessFixture(t *testing.T) (*storage.DB, int64, int64) {
	t.Helper()
	db := testdb.Scratch(t, "da008")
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

// TestDataAccessQueries is T012: the read API behind get_data_context and
// get_symbol_context's data_access (catalog values, nodes by filter, access
// lines per node and per source symbol, both provenances).
func TestDataAccessQueries(t *testing.T) {
	db, symID, fileID := dataAccessFixture(t)
	ctx := context.Background()

	// A second symbol in a second file, so ordering by file path shows.
	otherFile, err := db.UpsertFile(ctx, &storage.FileRecord{
		Path: "app/jobs.py", PackageName: "app.jobs", Checksum: "c", Language: "python", CommitSHA: "s",
	})
	if err != nil {
		t.Fatal(err)
	}
	recv := "Jobs"
	scip := "python . app.jobs . Jobs#run()."
	if err := db.InsertSymbols(ctx, []storage.SymbolRecord{{
		FileID: otherFile, Name: "run", Kind: "method", PackageName: "app.jobs", Receiver: &recv, Signature: "def run(self)",
		LineStart: 10, LineEnd: 20, Checksum: "b", Roles: 1, Language: "python", ScipSymbol: &scip,
	}}); err != nil {
		t.Fatal(err)
	}
	var runID int64
	if err := db.Pool.QueryRow(ctx, `SELECT id FROM symbols WHERE name = 'run'`).Scan(&runID); err != nil {
		t.Fatal(err)
	}

	// A migration table with a SQL scanner reader.
	if err := db.UpsertDatastoreTable(ctx, &storage.DatastoreTableRecord{
		Name: "orders", Engine: "postgres", Columns: json.RawMessage(`[{"name": "id"}]`),
	}); err != nil {
		t.Fatal(err)
	}
	orders, err := db.GetDatastoreTableByName(ctx, "orders", "postgres")
	if err != nil || orders == nil {
		t.Fatalf("orders: %+v %v", orders, err)
	}
	if err := db.InsertEdges(ctx, []storage.EdgeRecord{{
		SourceType: "symbol", SourceID: symID, TargetType: "datastore_table", TargetID: orders.ID,
		EdgeType: "reads_table", Provenance: "sql_scanner", ConfidenceClass: "extracted",
	}}); err != nil {
		t.Fatal(err)
	}

	users := storage.DataNode{Kind: "cosmos", Database: "main", Catalog: "shop_lib.catalog.Containers", Member: "users"}
	archived := storage.DataNode{Kind: "cosmos", Database: "archive", Name: "users"}
	values := []storage.CatalogValue{
		{Catalog: "shop_lib.catalog.Containers", Member: "users", Value: "users", FilePath: "shop_lib/catalog.py", Line: 7},
		{Catalog: "shop_lib.catalog.Containers", Member: "groups", Value: "groups", FilePath: "shop_lib/catalog.py", Line: 9},
	}
	edges := []storage.DataEdge{
		{SourceType: "symbol", SourceID: runID, Node: users, EdgeType: "writes_table", ConfidenceClass: "inferred", Confidence: 0.8,
			Properties: map[string]any{"line": 14, "via": "Repo.load", "via_scip": "python . svc.repo . load().", "hops": 1}},
		{SourceType: "symbol", SourceID: runID, Node: users, EdgeType: "reads_table", ConfidenceClass: "extracted", Confidence: 1,
			Properties: map[string]any{"line": 12}},
		{SourceType: "symbol", SourceID: symID, Node: users, EdgeType: "reads_table", ConfidenceClass: "extracted", Confidence: 1,
			Properties: map[string]any{"line": 2}},
		{SourceType: "file", SourceID: fileID, Node: users, EdgeType: "references_table", ConfidenceClass: "extracted", Confidence: 1,
			Properties: map[string]any{"line": 30}},
		{SourceType: "symbol", SourceID: symID, Node: archived, EdgeType: "reads_table", ConfidenceClass: "ambiguous", Confidence: 0.5,
			Properties: map[string]any{"line": 1, "candidate_databases": []string{"archive", "main"}}},
	}
	if err := db.ReplaceDataAccess(ctx, []storage.DataNode{users, archived}, values, edges); err != nil {
		t.Fatal(err)
	}

	gotValues, err := db.CatalogValues(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantValues := []storage.CatalogValue{values[1], values[0]} // by catalog, member
	if !reflect.DeepEqual(gotValues, wantValues) {
		t.Errorf("CatalogValues = %+v, want %+v", gotValues, wantValues)
	}

	all, err := db.DataNodes(ctx, storage.DataNodeFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	ids := map[string]int64{}
	for _, n := range all {
		k := n.Kind + "/" + n.Database + "/" + n.Name + "/" + n.Catalog + "/" + n.Member + "/" + n.Origin
		keys = append(keys, k)
		ids[k] = n.ID
		if n.Origin == "migration" && string(n.Columns) != `[{"name": "id"}]` {
			t.Errorf("migration node columns = %s", n.Columns)
		}
		if n.Origin == "code" && n.Columns != nil {
			t.Errorf("code node columns = %s, want nil", n.Columns)
		}
	}
	wantKeys := []string{
		"cosmos/archive/users///code",
		"cosmos/main//shop_lib.catalog.Containers/users/code",
		"postgres//orders///migration",
	}
	if !reflect.DeepEqual(keys, wantKeys) {
		t.Errorf("DataNodes({}) = %v, want %v", keys, wantKeys)
	}
	for _, tc := range []struct {
		f    storage.DataNodeFilter
		want []string
	}{
		{storage.DataNodeFilter{Kind: "cosmos"}, wantKeys[:2]},
		{storage.DataNodeFilter{Database: "main"}, wantKeys[1:2]},
		{storage.DataNodeFilter{Name: "users"}, wantKeys[:1]},
		{storage.DataNodeFilter{Catalog: "shop_lib.catalog.Containers", Member: "users"}, wantKeys[1:2]},
		{storage.DataNodeFilter{Name: "orders", Kind: "postgres"}, wantKeys[2:]},
		{storage.DataNodeFilter{Name: "nope"}, nil},
	} {
		got, err := db.DataNodes(ctx, tc.f)
		if err != nil {
			t.Fatal(err)
		}
		var gotKeys []string
		for _, n := range got {
			gotKeys = append(gotKeys, n.Kind+"/"+n.Database+"/"+n.Name+"/"+n.Catalog+"/"+n.Member+"/"+n.Origin)
		}
		if !reflect.DeepEqual(gotKeys, tc.want) {
			t.Errorf("DataNodes(%+v) = %v, want %v", tc.f, gotKeys, tc.want)
		}
	}

	render := func(ls []storage.DataAccessLine) []string {
		var out []string
		for _, l := range ls {
			props, _ := json.Marshal(l.Properties)
			out = append(out, strings.Join([]string{
				l.FilePath, strconv.Itoa(l.Line), l.SourceType, l.SymbolName, l.SymbolKind, l.Receiver, l.Scip,
				strconv.Itoa(l.LineStart), l.EdgeType, l.Provenance, l.ConfidenceClass,
				strconv.FormatFloat(l.Confidence, 'f', 2, 64), l.Node.Kind + "/" + l.Node.Database + "/" + l.Node.Name,
				string(props),
			}, "|"))
		}
		return out
	}
	usersID := ids["cosmos/main//shop_lib.catalog.Containers/users/code"]
	lines, err := db.DataAccessLines(ctx, []int64{usersID, orders.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		if l.NodeID != usersID && l.NodeID != orders.ID {
			t.Errorf("line for node %d not asked for", l.NodeID)
		}
	}
	wantLines := []string{
		`app/jobs.py|12|symbol|run|method|Jobs|python . app.jobs . Jobs#run().|10|reads_table|data_access|extracted|1.00|cosmos/main/|{"line":12}`,
		`app/jobs.py|14|symbol|run|method|Jobs|python . app.jobs . Jobs#run().|10|writes_table|data_access|inferred|0.80|cosmos/main/|{"hops":1,"line":14,"via":"Repo.load","via_scip":"python . svc.repo . load()."}`,
		`svc/repo.py|1|symbol|load|func|||1|reads_table|sql_scanner|extracted|0.00|postgres//orders|null`,
		`svc/repo.py|2|symbol|load|func|||1|reads_table|data_access|extracted|1.00|cosmos/main/|{"line":2}`,
		`svc/repo.py|30|file|||||0|references_table|data_access|extracted|1.00|cosmos/main/|{"line":30}`,
	}
	if got := render(lines); !reflect.DeepEqual(got, wantLines) {
		t.Errorf("DataAccessLines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantLines, "\n"))
	}
	if lines, err := db.DataAccessLines(ctx, nil); err != nil || len(lines) != 0 {
		t.Errorf("DataAccessLines(nil) = %v, %v", lines, err)
	}

	bySource, err := db.DataAccessBySource(ctx, symID)
	if err != nil {
		t.Fatal(err)
	}
	wantSource := []string{
		`svc/repo.py|1|symbol|load|func|||1|reads_table|sql_scanner|extracted|0.00|postgres//orders|null`,
		`svc/repo.py|1|symbol|load|func|||1|reads_table|data_access|ambiguous|0.50|cosmos/archive/users|{"candidate_databases":["archive","main"],"line":1}`,
		`svc/repo.py|2|symbol|load|func|||1|reads_table|data_access|extracted|1.00|cosmos/main/|{"line":2}`,
	}
	if got := render(bySource); !reflect.DeepEqual(got, wantSource) {
		t.Errorf("DataAccessBySource =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantSource, "\n"))
	}
}
