//go:build integration

package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/testdb"
)

// TestMigration011DataAccess checks migration 011 (specs/003 data-model.md §
// Migration 011): datastore_tables gains database/catalog/catalog_member/origin
// and a wider unique key, data_catalog_values exists, the provenance CHECK
// accepts 'data_access', and the down migration restores the 010 shape.
func TestMigration011DataAccess(t *testing.T) {
	ctx := context.Background()
	dir := findMigrationsDirForTest(t)

	db, schema := testdb.ScratchFrom(t, "da011", migrationsBefore(t, dir, "011_"))
	root := testdb.Root(t)
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO datastore_tables(name, engine) VALUES ('invoices', 'postgres')`); err != nil {
		t.Fatalf("seed migration table: %v", err)
	}
	if err := root.MigrateInSchema(ctx, dir, schema); err != nil {
		t.Fatalf("apply 011: %v", err)
	}

	for _, col := range []string{"database", "catalog", "catalog_member", "origin"} {
		if !columnExists(t, db, schema, "datastore_tables", col) {
			t.Fatalf("datastore_tables.%s missing after 011", col)
		}
	}
	var database, origin string
	if err := db.Pool.QueryRow(ctx,
		`SELECT database, origin FROM datastore_tables WHERE name = 'invoices'`).Scan(&database, &origin); err != nil {
		t.Fatal(err)
	}
	if database != "" || origin != "migration" {
		t.Fatalf("existing row: database=%q origin=%q, want '' and 'migration'", database, origin)
	}

	// Same name in two databases coexists; an exact duplicate does not.
	for _, d := range []string{"main", "archive"} {
		if _, err := db.Pool.Exec(ctx,
			`INSERT INTO datastore_tables(name, engine, database, origin) VALUES ('users', 'docstore', $1, 'code')`, d); err != nil {
			t.Fatalf("insert users in %s: %v", d, err)
		}
	}
	_, err := db.Pool.Exec(ctx,
		`INSERT INTO datastore_tables(name, engine, database, origin) VALUES ('users', 'docstore', 'main', 'code')`)
	if pgCode(err) != "23505" {
		t.Fatalf("duplicate node: want unique violation, got %v", err)
	}
	_, err = db.Pool.Exec(ctx,
		`INSERT INTO datastore_tables(name, engine, origin) VALUES ('x', 'docstore', 'bogus')`)
	if pgCode(err) != "23514" {
		t.Fatalf("bogus origin: want check violation, got %v", err)
	}

	// data_catalog_values is unique on (catalog, member).
	ins := `INSERT INTO data_catalog_values(catalog, member, value, file_path, line) VALUES ('shop_lib.Containers', 'USERS', 'users', 'a.py', 3)`
	if _, err := db.Pool.Exec(ctx, ins); err != nil {
		t.Fatalf("insert catalog value: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, ins); pgCode(err) != "23505" {
		t.Fatalf("duplicate catalog value: want unique violation, got %v", err)
	}

	// Provenance CHECK accepts data_access, still rejects bogus.
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance, confidence_class)
		 VALUES ('symbol', 1, 'datastore_table', 2, 'reads_table', 'data_access', 'extracted')`); err != nil {
		t.Fatalf("data_access provenance rejected: %v", err)
	}
	_, err = db.Pool.Exec(ctx,
		`INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance)
		 VALUES ('symbol', 1, 'datastore_table', 3, 'reads_table', 'bogus')`)
	if pgCode(err) != "23514" {
		t.Fatalf("bogus provenance: want check violation, got %v", err)
	}

	// Down restores the 010 shape.
	down, err := os.ReadFile(filepath.Join("..", "..", "migrations", "011_data_access.down.sql"))
	if err != nil {
		t.Fatalf("read down migration: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down 011: %v", err)
	}
	for _, col := range []string{"database", "catalog", "catalog_member", "origin"} {
		if columnExists(t, db, schema, "datastore_tables", col) {
			t.Fatalf("datastore_tables.%s still present after down", col)
		}
	}
	var nTables, nEdges int
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM datastore_tables`).Scan(&nTables); err != nil {
		t.Fatal(err)
	}
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM edges WHERE provenance = 'data_access'`).Scan(&nEdges); err != nil {
		t.Fatal(err)
	}
	if nTables != 1 || nEdges != 0 {
		t.Fatalf("after down: tables=%d (want 1 migration row) data_access edges=%d (want 0)", nTables, nEdges)
	}
	_, err = db.Pool.Exec(ctx, `INSERT INTO datastore_tables(name, engine) VALUES ('invoices', 'postgres')`)
	if pgCode(err) != "23505" {
		t.Fatalf("after down: UNIQUE(name, engine) should be back, got %v", err)
	}
	_, err = db.Pool.Exec(ctx,
		`INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance)
		 VALUES ('symbol', 1, 'datastore_table', 4, 'reads_table', 'data_access')`)
	if pgCode(err) != "23514" {
		t.Fatalf("after down: data_access should be rejected, got %v", err)
	}
	var n int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = $1 AND table_name = 'data_catalog_values'`,
		schema).Scan(&n); err != nil || n != 0 {
		t.Fatalf("after down: data_catalog_values count=%d err=%v", n, err)
	}
}
