//go:build integration

package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/testdb"
)

// TestMigration014ReceiverTypes checks migration 014 (specs/005 data-model.md
// § Migration 014): symbols.abstract and outbound_calls.declared exist with a
// false default for existing rows, and the down migration removes them.
func TestMigration014ReceiverTypes(t *testing.T) {
	ctx := context.Background()
	dir := findMigrationsDirForTest(t)

	db, schema := testdb.ScratchFrom(t, "rt014", migrationsBefore(t, dir, "014_"))
	root := testdb.Root(t)
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO files(path, package_name, checksum, language, commit_sha) VALUES ('a.py', 'shop_lib', 'x', 'python', 'c')`); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	var symbolID int64
	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO symbols(file_id, name, kind, package_name, signature, line_start, line_end, checksum, scip_symbol)
		 SELECT id, 'Get', 'function', 'shop_lib', 'def Get()', 1, 2, 'x', 's1' FROM files RETURNING id`).Scan(&symbolID); err != nil {
		t.Fatalf("seed symbol: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO outbound_calls(source_type, source_id, language, name, line, mode, targets)
		 VALUES ('symbol', $1, 'python', 'get', 3, 'qualified', ARRAY['shop_lib.db:Repo'])`, symbolID); err != nil {
		t.Fatalf("seed outbound call: %v", err)
	}
	if err := root.MigrateInSchema(ctx, dir, schema); err != nil {
		t.Fatalf("apply 014: %v", err)
	}

	var abstract, declared bool
	if err := db.Pool.QueryRow(ctx, `SELECT abstract FROM symbols WHERE scip_symbol = 's1'`).Scan(&abstract); err != nil || abstract {
		t.Fatalf("abstract default: %v err=%v, want false", abstract, err)
	}
	if err := db.Pool.QueryRow(ctx, `SELECT declared FROM outbound_calls`).Scan(&declared); err != nil || declared {
		t.Fatalf("declared default: %v err=%v, want false", declared, err)
	}

	down, err := os.ReadFile(filepath.Join("..", "..", "migrations", "014_receiver_types.down.sql"))
	if err != nil {
		t.Fatalf("read down migration: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down 014: %v", err)
	}
	if columnExists(t, db, schema, "symbols", "abstract") || columnExists(t, db, schema, "outbound_calls", "declared") {
		t.Fatal("014 columns still present after down")
	}
}
