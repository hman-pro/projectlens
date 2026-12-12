//go:build integration

package storage_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// TestMigrationC004CarriesPattern checks catalog migration c004 (specs/011
// data-model.md): an existing call row's one path_pattern becomes a
// one-element path_patterns, so an open row does not read as `*` before
// the next link run rewrites it.
func TestMigrationC004CarriesPattern(t *testing.T) {
	ctx := context.Background()
	dir := findMigrationsDirForTest(t)
	// Every migration except the catalog chain from c004 on.
	before := t.TempDir()
	if err := fs.WalkDir(dir, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasPrefix(p, "catalog/") && filepath.Base(p) >= "c004_" {
			return nil
		}
		b, err := fs.ReadFile(dir, p)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(before, filepath.Dir(p)), 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(before, p), b, 0o644)
	}); err != nil {
		t.Fatalf("copy migrations: %v", err)
	}
	root := testdb.Root(t)
	schema := testdb.SchemaName(t, "ws_c004")
	testdb.DropOnCleanup(t, root, schema)
	if err := root.MigrateCatalog(ctx, os.DirFS(before), schema); err != nil {
		t.Fatalf("migrate to c003: %v", err)
	}
	db, err := storage.ConnectScoped(ctx, testdb.URL(t), schema, storage.PoolOptions{})
	if err != nil {
		t.Fatalf("connect scoped: %v", err)
	}
	t.Cleanup(db.Close)
	ins := `INSERT INTO http_link_calls(repo, file_path, line, symbol_name, language, method, url_expr,
		outcome, facts_commit, decided_at, path_state, path_pattern) VALUES ('r', 'f', $1, 's', 'python', 'GET', 'u',
		'unresolved', 'c', now(), $2, $3)`
	if _, err := db.Pool.Exec(ctx, ins, 1, "partial", "/users/*"); err != nil {
		t.Fatalf("seed patterned row: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, ins, 2, nil, nil); err != nil {
		t.Fatalf("seed pre-c003 row: %v", err)
	}
	if err := root.MigrateCatalog(ctx, dir, schema); err != nil {
		t.Fatalf("apply c004: %v", err)
	}
	rows, err := db.Pool.Query(ctx, `SELECT line, path_patterns FROM http_link_calls ORDER BY line`)
	if err != nil {
		t.Fatalf("read rows: %v", err)
	}
	got := map[int][]string{}
	for rows.Next() {
		var line int
		var ps []string
		if err := rows.Scan(&line, &ps); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got[line] = ps
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if want := map[int][]string{1: {"/users/*"}, 2: nil}; !reflect.DeepEqual(got, want) {
		t.Fatalf("path_patterns after c004 = %v, want %v", got, want)
	}
}
