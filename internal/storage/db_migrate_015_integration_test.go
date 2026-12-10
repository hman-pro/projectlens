//go:build integration

package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/testdb"
)

// TestMigration015HTTPFacts checks migration 015 (specs/009 data-model.md):
// the four HTTP fact tables exist with their constraints, and the down
// migration removes them.
func TestMigration015HTTPFacts(t *testing.T) {
	ctx := context.Background()
	dir := findMigrationsDirForTest(t)
	db, schema := testdb.ScratchFrom(t, "h015", migrationsBefore(t, dir, "015_"))
	if err := testdb.Root(t).MigrateInSchema(ctx, dir, schema); err != nil {
		t.Fatalf("apply 015: %v", err)
	}
	for _, c := range [][2]string{
		{"http_facts_meta", "metrics"}, {"http_endpoints", "methods"}, {"http_endpoints", "handler_scip"},
		{"http_calls", "caller"}, {"http_config_values", "id"},
	} {
		if !columnExists(t, db, schema, c[0], c[1]) {
			t.Fatalf("missing %s.%s", c[0], c[1])
		}
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO http_facts_meta(id, commit_sha, extractor_version, extracted_at, metrics) VALUES (2, 'c', 'v', now(), '{}')`); err == nil {
		t.Fatal("http_facts_meta accepted id = 2")
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO http_endpoints(identity, language, methods, template, norm, shown_template, shown_handler, handler, file_path, line)
		 VALUES ('a|b', 'go', NULL, 't', 'n', 't', 'h', 'h', 'f', 1)`); err == nil {
		t.Fatal("http_endpoints accepted NULL methods")
	}

	down, err := os.ReadFile(filepath.Join("..", "..", "migrations", "015_http_facts.down.sql"))
	if err != nil {
		t.Fatalf("read down: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down 015: %v", err)
	}
	var n int
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema=$1 AND table_name LIKE 'http_%'`, schema).Scan(&n); err != nil || n != 0 {
		t.Fatalf("http tables after down: %d err=%v", n, err)
	}
}
