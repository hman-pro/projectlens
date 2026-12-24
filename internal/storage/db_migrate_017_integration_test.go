//go:build integration

package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/testdb"
)

// TestMigration017ModelTables checks migration 017 (specs/013 data-model.md):
// the widened CHECKs, the two new tables and their constraints, and that the
// down migration deletes orm edges and model rows before restoring the CHECKs.
func TestMigration017ModelTables(t *testing.T) {
	ctx := context.Background()
	dir := findMigrationsDirForTest(t)
	db, schema := testdb.ScratchFrom(t, "h017", migrationsBefore(t, dir, "017_"))
	const modelRow = `INSERT INTO datastore_tables(engine, name, origin) VALUES ('sql', 'app_user', 'model')`
	const ormEdge = `INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance) VALUES ('symbol', 1, 'datastore_table', 1, 'reads_table', 'orm')`
	for _, q := range []string{modelRow, ormEdge} {
		if _, err := db.Pool.Exec(ctx, q); pgCode(err) != "23514" {
			t.Fatalf("before 017: %q = %v, want a check violation", q, err)
		}
	}
	if err := testdb.Root(t).MigrateInSchema(ctx, dir, schema); err != nil {
		t.Fatalf("apply 017: %v", err)
	}
	cols := [][2]string{
		{"mapped_models", "id"}, {"mapped_models", "framework"}, {"mapped_models", "model"},
		{"mapped_models", "table_id"}, {"mapped_models", "name_source"},
		{"mapped_models", "file_path"}, {"mapped_models", "line"},
		{"model_tables_meta", "id"}, {"model_tables_meta", "version"}, {"model_tables_meta", "metrics"},
	}
	for _, c := range cols {
		if !columnExists(t, db, schema, c[0], c[1]) {
			t.Fatalf("missing %s.%s", c[0], c[1])
		}
	}
	for _, q := range []string{
		modelRow, ormEdge,
		`INSERT INTO datastore_tables(engine, name, origin) VALUES ('sql', 'kept', 'migration'), ('postgres', 'kept', 'code')`,
		`INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance) VALUES ('symbol', 2, 'symbol', 3, 'calls', 'syntax')`,
		// An edge of another producer into a model row goes with the row.
		`INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance)
			SELECT 'symbol', 4, 'datastore_table', id, 'reads_table', 'sql_scanner' FROM datastore_tables WHERE origin = 'model'`,
		`INSERT INTO mapped_models(framework, model, table_id, name_source, file_path, line)
			VALUES ('django', 'a.User', 1, 'explicit', 'a.py', 1), ('django', 'a.B', 1, 'default', 'a.py', 2),
			       ('django', 'auth.User', 1, 'builtin', '', 0), ('django', 'a.C', NULL, 'unreadable', 'a.py', 3)`,
		`INSERT INTO model_tables_meta(id, version, metrics) VALUES (1, '1', '{}')`,
	} {
		if _, err := db.Pool.Exec(ctx, q); err != nil {
			t.Fatalf("rejected %q: %v", q, err)
		}
	}
	for q, code := range map[string]string{
		`INSERT INTO datastore_tables(engine, name, origin) VALUES ('sql', 'x', 'other')`:                                                              "23514",
		`INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance) VALUES ('symbol', 9, 'symbol', 9, 'calls', 'other')`: "23514",
		`INSERT INTO mapped_models(framework, model, name_source, file_path, line) VALUES ('django', 'm', 'other', '', 0)`:                             "23514",
		`INSERT INTO mapped_models(framework, model, name_source, file_path, line) VALUES (NULL, 'm', 'default', '', 0)`:                               "23502",
		`INSERT INTO mapped_models(framework, model, name_source, file_path, line) VALUES ('django', NULL, 'default', '', 0)`:                          "23502",
		`INSERT INTO mapped_models(framework, model, name_source, file_path, line) VALUES ('django', 'm', NULL, '', 0)`:                                "23502",
		`INSERT INTO mapped_models(framework, model, name_source, file_path, line) VALUES ('django', 'm', 'default', NULL, 0)`:                         "23502",
		`INSERT INTO mapped_models(framework, model, name_source, file_path, line) VALUES ('django', 'm', 'default', '', NULL)`:                        "23502",
		`INSERT INTO model_tables_meta(id, version, metrics) VALUES (2, '1', '{}')`:                                                                    "23514",
		`UPDATE model_tables_meta SET version = NULL`:                                                                                                  "23502",
		`UPDATE model_tables_meta SET metrics = NULL`:                                                                                                  "23502",
	} {
		if _, err := db.Pool.Exec(ctx, q); pgCode(err) != code {
			t.Errorf("%q = %v, want code %s", q, err, code)
		}
	}

	down, err := os.ReadFile(filepath.Join("..", "..", "migrations", "017_model_tables.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down 017: %v", err)
	}
	for _, c := range cols {
		if columnExists(t, db, schema, c[0], c[1]) {
			t.Fatalf("%s.%s left after down", c[0], c[1])
		}
	}
	if n := count(t, db, `SELECT count(*) FROM datastore_tables`); n != 2 {
		t.Errorf("%d tables after down, want the migration and code rows", n)
	}
	if n := count(t, db, `SELECT count(*) FROM edges`); n != 1 {
		t.Errorf("%d edges after down, want the calls edge", n)
	}
	for _, q := range []string{modelRow, ormEdge} {
		if _, err := db.Pool.Exec(ctx, q); pgCode(err) != "23514" {
			t.Errorf("after down: %q = %v, want a check violation", q, err)
		}
	}
}
