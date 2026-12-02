//go:build integration

package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/testdb"
)

// TestMigration013DataLinks checks migration 013 (specs/004 data-model.md §
// Migration 013): outbound_calls (with local_candidates and bound_types),
// python_reexports and symbols.data_excluded exist with their constraints and
// defaults, and the down migration removes them.
func TestMigration013DataLinks(t *testing.T) {
	ctx := context.Background()
	dir := findMigrationsDirForTest(t)

	db, schema := testdb.ScratchFrom(t, "dl013", migrationsBefore(t, dir, "013_"))
	root := testdb.Root(t)
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO files(path, package_name, checksum, language, commit_sha) VALUES ('a.py', 'shop_lib', 'x', 'python', 'c')`); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO symbols(file_id, name, kind, package_name, signature, line_start, line_end, checksum, scip_symbol)
		 SELECT id, 'Get', 'function', 'shop_lib', 'def Get()', 1, 2, 'x', 's1' FROM files`); err != nil {
		t.Fatalf("seed symbol: %v", err)
	}
	if err := root.MigrateInSchema(ctx, dir, schema); err != nil {
		t.Fatalf("apply 013: %v", err)
	}

	var excluded bool
	if err := db.Pool.QueryRow(ctx, `SELECT data_excluded FROM symbols WHERE scip_symbol = 's1'`).Scan(&excluded); err != nil || excluded {
		t.Fatalf("data_excluded default: %v err=%v, want false", excluded, err)
	}

	ins := `INSERT INTO outbound_calls(source_type, source_id, language, name, line, mode, targets)
	        VALUES ($1, 1, 'python', 'get', 3, $2, ARRAY['shop_lib.db:Repo'])`
	if _, err := db.Pool.Exec(ctx, ins, "symbol", "qualified"); err != nil {
		t.Fatalf("insert outbound call: %v", err)
	}
	var lc, bound int
	if err := db.Pool.QueryRow(ctx, `SELECT local_candidates, bound_types FROM outbound_calls`).Scan(&lc, &bound); err != nil || lc != 0 || bound != 0 {
		t.Fatalf("local_candidates, bound_types defaults: %d, %d err=%v", lc, bound, err)
	}
	if _, err := db.Pool.Exec(ctx, ins, "bogus", "qualified"); pgCode(err) != "23514" {
		t.Fatalf("bogus source_type: want check violation, got %v", err)
	}
	if _, err := db.Pool.Exec(ctx, ins, "file", "bogus"); pgCode(err) != "23514" {
		t.Fatalf("bogus mode: want check violation, got %v", err)
	}
	for _, idx := range []string{"outbound_calls_language_name_idx", "outbound_calls_source_idx"} {
		var n int
		if err := db.Pool.QueryRow(ctx,
			`SELECT count(*) FROM pg_indexes WHERE schemaname = $1 AND indexname = $2`, schema, idx).Scan(&n); err != nil || n != 1 {
			t.Fatalf("index %s: n=%d err=%v", idx, n, err)
		}
	}

	re := `INSERT INTO python_reexports(module, name, target_module, target_name, file_path, line)
	       VALUES ('shop_lib', 'MainDb', 'shop_lib.db', 'MainDb', 'shop_lib/__init__.py', 1)`
	if _, err := db.Pool.Exec(ctx, re); err != nil {
		t.Fatalf("insert reexport: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, re); pgCode(err) != "23505" {
		t.Fatalf("duplicate reexport: want unique violation, got %v", err)
	}

	down, err := os.ReadFile(filepath.Join("..", "..", "migrations", "013_data_links.down.sql"))
	if err != nil {
		t.Fatalf("read down migration: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down 013: %v", err)
	}
	if columnExists(t, db, schema, "symbols", "data_excluded") {
		t.Fatal("symbols.data_excluded still present after down")
	}
	for _, tbl := range []string{"outbound_calls", "python_reexports"} {
		var n int
		if err := db.Pool.QueryRow(ctx,
			`SELECT count(*) FROM information_schema.tables WHERE table_schema = $1 AND table_name = $2`,
			schema, tbl).Scan(&n); err != nil || n != 0 {
			t.Fatalf("after down: %s count=%d err=%v", tbl, n, err)
		}
	}
}
