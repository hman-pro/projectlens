//go:build integration

package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/testdb"
)

// TestMigration016InterfaceDispatch checks migration 016 (specs/012
// data-model.md): the tables, their constraints and the new column exist, and
// the down migration removes them.
func TestMigration016InterfaceDispatch(t *testing.T) {
	ctx := context.Background()
	dir := findMigrationsDirForTest(t)
	db, schema := testdb.ScratchFrom(t, "h016", migrationsBefore(t, dir, "016_"))
	if err := testdb.Root(t).MigrateInSchema(ctx, dir, schema); err != nil {
		t.Fatalf("apply 016: %v", err)
	}
	cols := [][2]string{{"dispatch_meta", "token"}, {"type_bases", "base_ids"}, {"dispatch_calls", "name_candidates"}, {"symbols", "explicit_interface"}}
	for _, c := range cols {
		if !columnExists(t, db, schema, c[0], c[1]) {
			t.Fatalf("missing %s.%s", c[0], c[1])
		}
	}
	for _, q := range []string{
		`INSERT INTO dispatch_meta(id, version, token) VALUES (2, '1', 1)`,
		`INSERT INTO type_bases(source_id, language, name, base_ids, targets, guessed) VALUES (1, 'csharp', 'I', NULL, '{}', false)`,
		`INSERT INTO dispatch_calls(source_type, source_id, language, name, line, type_ids, targets, types, name_candidates) VALUES ('type', 1, 'csharp', 'I', 1, '{}', '{}', 1, '{}')`,
	} {
		if _, err := db.Pool.Exec(ctx, q); err == nil {
			t.Fatalf("accepted: %s", q)
		}
	}
	down, err := os.ReadFile(filepath.Join("..", "..", "migrations", "016_interface_dispatch.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down 016: %v", err)
	}
	for _, c := range cols {
		if columnExists(t, db, schema, c[0], c[1]) {
			t.Fatalf("%s.%s left after down", c[0], c[1])
		}
	}
}
