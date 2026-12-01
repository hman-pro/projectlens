//go:build integration

package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
	"github.com/hman-pro/projectlens/migrations"
)

type wsFixture struct {
	url    string
	root   *storage.DB
	reg    *Registry
	ws     *Workspace
	dir    string // workspace root
	migDir fs.FS
}

// newWSFixture builds a registry with a random workspace slug, "it<8 hex>",
// whose root is a temp dir holding one empty git repo per name. Every
// ws_<slug>* schema (catalog, members, and decoys a test makes under that
// prefix) is dropped in cleanup, before the root pool closes.
func newWSFixture(t *testing.T, repos ...string) *wsFixture {
	t.Helper()
	url := testdb.URL(t)
	root := testdb.Root(t)
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("random slug: %v", err)
	}
	slug := "it" + hex.EncodeToString(b)
	dir := resolved(t, t.TempDir())
	for _, r := range repos {
		mkRepo(t, filepath.Join(dir, r))
	}
	// Registered after testdb.Root, so it runs before the pool closes.
	t.Cleanup(func() { dropWorkspaceSchemas(t, root, slug) })
	reg := &Registry{DatabaseURL: url, Workspaces: []Workspace{{Slug: slug, Root: dir}}}
	return &wsFixture{url: url, root: root, reg: reg, ws: &reg.Workspaces[0], dir: dir, migDir: migrations.FS}
}

// dropWorkspaceSchemas drops every schema named ws_<slug>*. A failed lookup
// or drop fails the test, so a leaked schema never goes unnoticed.
func dropWorkspaceSchemas(t *testing.T, root *storage.DB, slug string) {
	t.Helper()
	ctx := context.Background()
	rows, err := root.Pool.Query(ctx, `SELECT schema_name FROM information_schema.schemata WHERE schema_name LIKE $1`,
		strings.ReplaceAll(CatalogSchemaName(slug), "_", `\_`)+"%")
	if err != nil {
		t.Errorf("list workspace schemas: %v", err)
		return
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Errorf("list workspace schemas: %v", err)
		return
	}
	for _, n := range names {
		if _, err := root.Pool.Exec(ctx, "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(n)+" CASCADE"); err != nil {
			t.Errorf("drop schema %s: %v", n, err)
		}
	}
}

func schemaExists(t *testing.T, root *storage.DB, schema string) bool {
	t.Helper()
	var ok bool
	if err := root.Pool.QueryRow(context.Background(),
		`SELECT EXISTS(SELECT 1 FROM information_schema.schemata WHERE schema_name = $1)`, schema).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}
