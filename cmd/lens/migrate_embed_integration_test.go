//go:build integration

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// TestMigrateIgnoresCwdMigrations runs lens migrate from a directory holding
// a decoy migrations/ tree (as a member repo might): the embedded chains run,
// and the decoy SQL never touches the ProjectLens schemas.
func TestMigrateIgnoresCwdMigrations(t *testing.T) {
	url := testdb.URL(t)
	ctx := context.Background()
	root := testdb.Root(t)
	slug := workspaceSlug(t, root)

	dir := t.TempDir()
	gitRepo(t, filepath.Join(dir, "src", "alpha"))
	decoy := "CREATE TABLE decoy_marker (id int);"
	for _, f := range []string{"migrations/000_decoy.up.sql", "migrations/catalog/c001_catalog.up.sql"} {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(decoy), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reg := writeRegistry(t, dir, "database_url: "+url+"\nworkspaces:\n  - slug: "+slug+"\n    root: src\n")
	t.Chdir(dir)

	if _, err := lensRun(t, "--registry", reg, "--workspace", slug, "migrate"); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for _, schema := range []string{workspace.CatalogSchemaName(slug), workspace.MemberSchemaName(slug, "alpha")} {
		var decoyTable, symbols bool
		if err := root.Pool.QueryRow(ctx,
			`SELECT to_regclass($1) IS NOT NULL, to_regclass($2) IS NOT NULL`,
			storage.QuoteSchema(schema)+".decoy_marker", storage.QuoteSchema(schema)+".symbols",
		).Scan(&decoyTable, &symbols); err != nil {
			t.Fatalf("inspect %s: %v", schema, err)
		}
		if decoyTable {
			t.Errorf("%s: the cwd's decoy migration ran", schema)
		}
		if !symbols {
			t.Errorf("%s: the embedded migrations did not run", schema)
		}
	}
}
