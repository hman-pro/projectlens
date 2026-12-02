//go:build integration

package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/testdb"
)

// TestMigration014BoundTypes checks migration 014 (specs/004 data-model.md
// § Migration 014): outbound_calls.bound_types defaults to 0 on the rows
// 013 stored, and the down migration removes it.
func TestMigration014BoundTypes(t *testing.T) {
	ctx := context.Background()
	dir := findMigrationsDirForTest(t)

	db, schema := testdb.ScratchFrom(t, "dl014", migrationsBefore(t, dir, "014_"))
	root := testdb.Root(t)
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO outbound_calls(source_type, source_id, language, name, line, mode, targets)
		 VALUES ('symbol', 1, 'python', 'get', 3, 'qualified', ARRAY['shop_lib.db:Repo'])`); err != nil {
		t.Fatalf("seed outbound call: %v", err)
	}
	if err := root.MigrateInSchema(ctx, dir, schema); err != nil {
		t.Fatalf("apply 014: %v", err)
	}
	var n int
	if err := db.Pool.QueryRow(ctx, `SELECT bound_types FROM outbound_calls`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("bound_types default: %d err=%v", n, err)
	}

	down, err := os.ReadFile(filepath.Join("..", "..", "migrations", "014_outbound_bound_types.down.sql"))
	if err != nil {
		t.Fatalf("read down migration: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down 014: %v", err)
	}
	if columnExists(t, db, schema, "outbound_calls", "bound_types") {
		t.Fatal("outbound_calls.bound_types still present after down")
	}
}
