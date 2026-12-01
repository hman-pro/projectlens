//go:build integration

package storage_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/migrations"
)

func TestMigrateInSchemaIsolatesTwoProjects(t *testing.T) {
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()

	root, err := storage.ConnectRoot(ctx, url)
	if err != nil {
		t.Fatalf("connect root: %v", err)
	}
	defer root.Close()
	t.Cleanup(func() {
		_, _ = root.Pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS ri_proj_a CASCADE`)
		_, _ = root.Pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS ri_proj_b CASCADE`)
	})

	dir := findMigrationsDirForTest(t)
	if err := root.MigrateInSchema(ctx, dir, "ri_proj_a"); err != nil {
		t.Fatalf("migrate proj_a: %v", err)
	}
	if err := root.MigrateInSchema(ctx, dir, "ri_proj_b"); err != nil {
		t.Fatalf("migrate proj_b: %v", err)
	}

	var nA, nB int
	if err := root.Pool.QueryRow(ctx,
		`SELECT count(*) FROM information_schema.tables WHERE table_schema='ri_proj_a' AND table_name='files'`).Scan(&nA); err != nil {
		t.Fatalf("count A: %v", err)
	}
	if err := root.Pool.QueryRow(ctx,
		`SELECT count(*) FROM information_schema.tables WHERE table_schema='ri_proj_b' AND table_name='files'`).Scan(&nB); err != nil {
		t.Fatalf("count B: %v", err)
	}
	if nA != 1 || nB != 1 {
		t.Fatalf("expected files in both schemas: nA=%d nB=%d", nA, nB)
	}

	var mA, mB int
	_ = root.Pool.QueryRow(ctx, `SELECT count(*) FROM ri_proj_a.schema_migrations`).Scan(&mA)
	_ = root.Pool.QueryRow(ctx, `SELECT count(*) FROM ri_proj_b.schema_migrations`).Scan(&mB)
	if mA == 0 || mB == 0 {
		t.Fatalf("expected schema_migrations rows in each schema, got A=%d B=%d", mA, mB)
	}
}

// findMigrationsDirForTest returns the embedded migrations, the same chains
// the binaries run.
func findMigrationsDirForTest(t *testing.T) fs.FS {
	t.Helper()
	return migrations.FS
}

// scratchSchemaName returns a unique, valid storage-schema name for a
// throwaway test schema. Tests drop it in Cleanup; nothing in public or any
// other existing schema is touched.
func scratchSchemaName(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}

// migrateScratchSchema runs every migration in migrationsDir inside a fresh
// throwaway schema and returns a pool pinned to it. The schema is dropped in
// t.Cleanup. Skips when PROJECTLENS_DATABASE_URL is unset.
func migrateScratchSchema(t *testing.T, prefix string, migrationsDir fs.FS) (*storage.DB, *storage.DB, string) {
	t.Helper()
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("PROJECTLENS_DATABASE_URL not set")
	}
	ctx := context.Background()
	root, err := storage.ConnectRoot(ctx, url)
	if err != nil {
		t.Fatalf("connect root: %v", err)
	}
	schema := scratchSchemaName(prefix)
	t.Cleanup(func() {
		_, _ = root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(schema)+" CASCADE")
		root.Close()
	})
	if err := root.MigrateInSchema(ctx, migrationsDir, schema); err != nil {
		t.Fatalf("migrate %s: %v", schema, err)
	}
	db, err := storage.ConnectScoped(ctx, url, schema, storage.PoolOptions{})
	if err != nil {
		t.Fatalf("connect scoped %s: %v", schema, err)
	}
	t.Cleanup(db.Close)
	return root, db, schema
}

// migrationsBefore copies every *.up.sql file in dir whose name sorts before
// stop into a temp dir, so a test can stop the schema at an earlier version.
func migrationsBefore(t *testing.T, dir fs.FS, stop string) fs.FS {
	t.Helper()
	files, err := storage.ReadMigrationFiles(dir)
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	out := t.TempDir()
	for _, f := range files {
		if f.Name >= stop {
			continue
		}
		if err := os.WriteFile(filepath.Join(out, f.Name), []byte(f.SQL), 0o644); err != nil {
			t.Fatalf("copy %s: %v", f.Name, err)
		}
	}
	return os.DirFS(out)
}

func columnExists(t *testing.T, db *storage.DB, schema, table, column string) bool {
	t.Helper()
	var n int
	if err := db.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM information_schema.columns
		 WHERE table_schema = $1 AND table_name = $2 AND column_name = $3`,
		schema, table, column).Scan(&n); err != nil {
		t.Fatalf("column lookup %s.%s: %v", table, column, err)
	}
	return n == 1
}

func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// TestMigration010MultiLanguage checks migration 010 (data-model.md §
// Migration 010): symbols.language/exported with the Go backfill, the
// (language, package_name) summaries key, the provenance CHECK gaining
// 'syntax', and a down migration that restores the 009 shape.
func TestMigration010MultiLanguage(t *testing.T) {
	ctx := context.Background()
	dir := findMigrationsDirForTest(t)
	const m010 = "010_multi_language.up.sql"
	if _, err := fs.Stat(dir, m010); err != nil {
		t.Fatalf("migration %s missing: %v", m010, err)
	}

	// Stop at 009, seed Go rows, then apply 010 so the backfill is exercised.
	root, db, schema := migrateScratchSchema(t, "ml010", migrationsBefore(t, dir, "010_"))

	var fileID int64
	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO files(path, package_name, checksum, commit_sha) VALUES ('a/a.go','a','x','c') RETURNING id`,
	).Scan(&fileID); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	for _, name := range []string{"Exported", "unexported"} {
		if _, err := db.Pool.Exec(ctx,
			`INSERT INTO symbols(file_id, name, kind, package_name, signature, line_start, line_end, checksum, roles)
			 VALUES ($1, $2, 'func', 'a', '', 1, 1, 'x', 1)`, fileID, name); err != nil {
			t.Fatalf("seed symbol %s: %v", name, err)
		}
	}
	// Migration 002 added roles with DEFAULT 0, so real pre-010 Go rows can
	// have roles = 0 (FR-026); 010 must backfill them to 1. The Unicode name
	// checks that the exported backfill is not ASCII-only.
	for _, name := range []string{"Legacy", "Äpfel"} {
		if _, err := db.Pool.Exec(ctx,
			`INSERT INTO symbols(file_id, name, kind, package_name, signature, line_start, line_end, checksum)
			 VALUES ($1, $2, 'func', 'a', '', 1, 1, 'x')`, fileID, name); err != nil {
			t.Fatalf("seed roles-0 symbol %s: %v", name, err)
		}
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO summaries(package_name, summary_text, model_version) VALUES ('a', 's', 'heuristic')`); err != nil {
		t.Fatalf("seed summary: %v", err)
	}

	if err := root.MigrateInSchema(ctx, dir, schema); err != nil {
		t.Fatalf("apply 010: %v", err)
	}

	// Columns and backfill.
	for _, col := range []string{"language", "exported"} {
		if !columnExists(t, db, schema, "symbols", col) {
			t.Fatalf("symbols.%s missing after 010", col)
		}
	}
	rows, err := db.Pool.Query(ctx, `SELECT name, language, exported, roles FROM symbols ORDER BY name`)
	if err != nil {
		t.Fatalf("read symbols: %v", err)
	}
	got := map[string]string{}
	for rows.Next() {
		var name, lang string
		var exp bool
		var roles int
		if err := rows.Scan(&name, &lang, &exp, &roles); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got[name] = fmt.Sprintf("%s/%v/%d", lang, exp, roles)
	}
	rows.Close()
	wantBackfill := map[string]string{
		"Exported":   "go/true/1",
		"unexported": "go/false/1",
		"Legacy":     "go/true/1",
		"Äpfel":      "go/true/1",
	}
	for name, want := range wantBackfill {
		if got[name] != want {
			t.Errorf("backfill %s: got %q, want %q", name, got[name], want)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	// The backfilled roles-0 row is visible to the roles <> 0 lookups.
	if recs, err := db.GetSymbolByName(ctx, "go", "Legacy"); err != nil || len(recs) != 1 {
		t.Fatalf("GetSymbolByName(go, Legacy) after 010: %d rows, err %v; want 1", len(recs), err)
	}
	// New rows that omit roles default to 1 (a definition).
	var defRoles int
	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO symbols(file_id, name, kind, package_name, signature, line_start, line_end, checksum)
		 VALUES ($1, 'Defaulted', 'func', 'a', '', 1, 1, 'x') RETURNING roles`, fileID).Scan(&defRoles); err != nil {
		t.Fatalf("insert without roles: %v", err)
	}
	if defRoles != 1 {
		t.Fatalf("roles default after 010 = %d, want 1", defRoles)
	}
	var idx int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM pg_indexes WHERE schemaname = $1 AND indexname = 'idx_symbols_language_name'`,
		schema).Scan(&idx); err != nil || idx != 1 {
		t.Fatalf("idx_symbols_language_name: count=%d err=%v", idx, err)
	}

	// summaries is unique on (language, package_name).
	if !columnExists(t, db, schema, "summaries", "language") {
		t.Fatal("summaries.language missing after 010")
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO summaries(language, package_name, summary_text, model_version) VALUES ('python', 'a', 's', 'heuristic')`); err != nil {
		t.Fatalf("same package_name in another language should be allowed: %v", err)
	}
	_, err = db.Pool.Exec(ctx,
		`INSERT INTO summaries(language, package_name, summary_text, model_version) VALUES ('go', 'a', 's', 'heuristic')`)
	if pgCode(err) != "23505" {
		t.Fatalf("duplicate (go, a) summary: want unique violation, got %v", err)
	}

	// Provenance CHECK accepts 'syntax', still rejects 'bogus'.
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance, confidence_class)
		 VALUES ('symbol', 1, 'symbol', 2, 'calls', 'syntax', 'inferred')`); err != nil {
		t.Fatalf("syntax provenance rejected: %v", err)
	}
	_, err = db.Pool.Exec(ctx,
		`INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance)
		 VALUES ('symbol', 1, 'symbol', 3, 'calls', 'bogus')`)
	if pgCode(err) != "23514" {
		t.Fatalf("bogus provenance: want check violation, got %v", err)
	}

	// A non-Go symbol, which the down migration must remove first.
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO symbols(file_id, name, kind, package_name, signature, line_start, line_end, checksum, roles, language, exported)
		 VALUES ($1, 'make_report', 'func', 'reports.service', '', 1, 1, 'x', 1, 'python', true)`, fileID); err != nil {
		t.Fatalf("seed python symbol: %v", err)
	}

	// Down migration restores the 009 shape.
	down, err := os.ReadFile(filepath.Join("..", "..", "migrations", "010_multi_language.down.sql"))
	if err != nil {
		t.Fatalf("read down migration: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down 010: %v", err)
	}
	for _, c := range []struct{ table, col string }{
		{"symbols", "language"}, {"symbols", "exported"}, {"summaries", "language"},
	} {
		if columnExists(t, db, schema, c.table, c.col) {
			t.Fatalf("%s.%s still present after down", c.table, c.col)
		}
	}
	var nSyms, nSyntax, nSummaries int
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM symbols`).Scan(&nSyms); err != nil {
		t.Fatal(err)
	}
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM edges WHERE provenance = 'syntax'`).Scan(&nSyntax); err != nil {
		t.Fatal(err)
	}
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM summaries`).Scan(&nSummaries); err != nil {
		t.Fatal(err)
	}
	if nSyms != 5 || nSyntax != 0 || nSummaries != 1 {
		t.Fatalf("after down: symbols=%d (want 5 Go) syntax edges=%d (want 0) summaries=%d (want 1 Go)",
			nSyms, nSyntax, nSummaries)
	}
	_, err = db.Pool.Exec(ctx,
		`INSERT INTO summaries(package_name, summary_text, model_version) VALUES ('a', 's', 'heuristic')`)
	if pgCode(err) != "23505" {
		t.Fatalf("after down: duplicate package_name summary should violate UNIQUE(package_name), got %v", err)
	}
	_, err = db.Pool.Exec(ctx,
		`INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance)
		 VALUES ('symbol', 1, 'symbol', 4, 'calls', 'syntax')`)
	if pgCode(err) != "23514" {
		t.Fatalf("after down: syntax provenance should be rejected, got %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO edges(source_type, source_id, target_type, target_id, edge_type, provenance)
		 VALUES ('symbol', 1, 'symbol', 5, 'calls', 'parser')`); err != nil {
		t.Fatalf("after down: parser provenance rejected: %v", err)
	}
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM pg_indexes WHERE schemaname = $1 AND indexname = 'idx_symbols_language_name'`,
		schema).Scan(&idx); err != nil || idx != 0 {
		t.Fatalf("after down: idx_symbols_language_name count=%d err=%v", idx, err)
	}
	var rolesDefault string
	if err := db.Pool.QueryRow(ctx,
		`SELECT column_default FROM information_schema.columns
		 WHERE table_schema = $1 AND table_name = 'symbols' AND column_name = 'roles'`,
		schema).Scan(&rolesDefault); err != nil {
		t.Fatalf("after down: roles default: %v", err)
	}
	if rolesDefault != "0" {
		t.Fatalf("after down: roles default = %q, want 0 (the 002 default)", rolesDefault)
	}
}
