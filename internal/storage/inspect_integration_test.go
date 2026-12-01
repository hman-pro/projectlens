//go:build integration

package storage_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// seedInspectFixture inserts into an empty scratch schema a small known graph:
//   - 2 files in package "pkg/a", 1 file in package "pkg/b"
//   - 3 symbols in pkg/a (across both files), 1 symbol in pkg/b
//   - 1 datastore_table public.orders (engine postgres)
//   - 2 reads_table edges from pkg/a symbols, 1 writes_table edge from pkg/b
//   - file_history rows: two files in pkg/a co-changed 3 times
//   - 4 knowledge_entries across 2 categories
func seedInspectFixture(t *testing.T, db *storage.DB) {
	t.Helper()
	ctx := context.Background()
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	commit := false
	defer func() {
		if !commit {
			_ = tx.Rollback(ctx)
		}
	}()

	var fA1, fA2, fB1 int64
	const insertFile = `INSERT INTO files(path, package_name, checksum, commit_sha) VALUES ($1, $2, $3, 'testcommit') RETURNING id`
	if err := tx.QueryRow(ctx, insertFile, "pkg/a/x.go", "pkg/a", "x").Scan(&fA1); err != nil {
		t.Fatalf("file A1: %v", err)
	}
	if err := tx.QueryRow(ctx, insertFile, "pkg/a/y.go", "pkg/a", "y").Scan(&fA2); err != nil {
		t.Fatalf("file A2: %v", err)
	}
	if err := tx.QueryRow(ctx, insertFile, "pkg/b/z.go", "pkg/b", "z").Scan(&fB1); err != nil {
		t.Fatalf("file B1: %v", err)
	}

	var sA1, sA2, sA3, sB1 int64
	const insertSymbol = `INSERT INTO symbols(file_id, name, kind, package_name, signature, line_start, line_end, checksum) VALUES ($1, $2, 'func', $3, 'func()', 1, 2, $4) RETURNING id`
	if err := tx.QueryRow(ctx, insertSymbol, fA1, "F1", "pkg/a", "h-F1").Scan(&sA1); err != nil {
		t.Fatalf("sym A1: %v", err)
	}
	if err := tx.QueryRow(ctx, insertSymbol, fA1, "F2", "pkg/a", "h-F2").Scan(&sA2); err != nil {
		t.Fatalf("sym A2: %v", err)
	}
	if err := tx.QueryRow(ctx, insertSymbol, fA2, "F3", "pkg/a", "h-F3").Scan(&sA3); err != nil {
		t.Fatalf("sym A3: %v", err)
	}
	if err := tx.QueryRow(ctx, insertSymbol, fB1, "G1", "pkg/b", "h-G1").Scan(&sB1); err != nil {
		t.Fatalf("sym B1: %v", err)
	}

	var tID int64
	if err := tx.QueryRow(ctx, `INSERT INTO datastore_tables(name, engine, schema_name) VALUES ('orders','postgres','public') RETURNING id`).Scan(&tID); err != nil {
		t.Fatalf("table: %v", err)
	}

	if _, err := tx.Exec(ctx, `INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, properties, confidence) VALUES
		('symbol',$1,'datastore_table',$4,'reads_table','{}',1.0),
		('symbol',$2,'datastore_table',$4,'reads_table','{}',1.0),
		('symbol',$3,'datastore_table',$4,'writes_table','{}',1.0)
	`, sA1, sA3, sB1, tID); err != nil {
		t.Fatalf("edges: %v", err)
	}

	for _, h := range []string{"c1", "c2", "c3"} {
		if _, err := tx.Exec(ctx, `INSERT INTO file_history(file_id, commit_hash, author, committed_at, change_type) VALUES
			($1,$2,'a',NOW(),'M'),($3,$2,'a',NOW(),'M')`, fA1, h, fA2); err != nil {
			t.Fatalf("history %s: %v", h, err)
		}
	}

	if _, err := tx.Exec(ctx, `INSERT INTO knowledge_entries(category,title,body,source,created_at) VALUES
		('lesson','l1','b','test', NOW() - INTERVAL '1 day'),
		('lesson','l2','b','test', NOW() - INTERVAL '2 days'),
		('convention','c1','b','test', NOW()),
		('convention','c2','b','test', NOW() - INTERVAL '3 days')
	`); err != nil {
		t.Fatalf("knowledge: %v", err)
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	commit = true
}

func TestTopPackagesBySymbolCount(t *testing.T) {
	db := testdb.Scratch(t, "inspect")
	seedInspectFixture(t, db)

	got, err := db.TopPackagesBySymbolCount(context.Background(), 10)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	want := []storage.PackageStat{
		{ImportPath: "pkg/a", SymbolCount: 3, FileCount: 2},
		{ImportPath: "pkg/b", SymbolCount: 1, FileCount: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("packages: got %+v want %+v", got, want)
	}
}

func TestTopDatastoreTablesByEdgeCount(t *testing.T) {
	db := testdb.Scratch(t, "inspect")
	seedInspectFixture(t, db)

	got, err := db.TopDatastoreTablesByEdgeCount(context.Background(), 10)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("want exactly 1 table, got %+v", got)
	}
	ts := got[0]
	if ts.Schema != "public" || ts.Name != "orders" {
		t.Errorf("table: got %s.%s want public.orders", ts.Schema, ts.Name)
	}
	if ts.Engine != "postgres" {
		t.Errorf("engine: got %s want postgres", ts.Engine)
	}
	if ts.ReadRefs != 2 || ts.WriteRefs != 1 {
		t.Errorf("refs: got R=%d W=%d want 2/1", ts.ReadRefs, ts.WriteRefs)
	}
	if ts.SourceFileCount != 3 {
		t.Errorf("source files: got %d want 3", ts.SourceFileCount)
	}
}

func TestHighCouplingPairs(t *testing.T) {
	db := testdb.Scratch(t, "inspect")
	seedInspectFixture(t, db)

	got, err := db.HighCouplingPairs(context.Background(), 10, 3)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("want exactly 1 pair, got %+v", got)
	}
	if p := got[0]; p.FileA != "pkg/a/x.go" || p.FileB != "pkg/a/y.go" || p.CoChangeCount != 3 {
		t.Errorf("pair: got %+v want (x.go, y.go, 3)", p)
	}
}

func TestKnowledgeStatsByCategory(t *testing.T) {
	db := testdb.Scratch(t, "inspect")
	seedInspectFixture(t, db)

	got, err := db.KnowledgeStatsByCategory(context.Background())
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if want := map[string]int{"lesson": 2, "convention": 2}; !reflect.DeepEqual(got, want) {
		t.Errorf("counts: got %+v want %+v", got, want)
	}
}

func TestRecentKnowledgeEntries(t *testing.T) {
	db := testdb.Scratch(t, "inspect")
	seedInspectFixture(t, db)

	got, err := db.RecentKnowledgeEntries(context.Background(), 10)
	if err != nil {
		t.Fatalf("query: %v", err)
	}

	// Fixture timestamps (all relative to NOW() in the seeding transaction):
	//   c1: NOW()           newest
	//   l1: NOW()-1day
	//   l2: NOW()-2days
	//   c2: NOW()-3days     oldest
	wantOrder := []string{"c1", "l1", "l2", "c2"}
	if len(got) != len(wantOrder) {
		t.Fatalf("want %d entries, got %d: %+v", len(wantOrder), len(got), got)
	}
	for i, e := range got {
		if e.Title != wantOrder[i] {
			t.Errorf("entry[%d]: got %s want %s", i, e.Title, wantOrder[i])
		}
	}
}
