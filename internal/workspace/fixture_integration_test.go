//go:build integration

package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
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

// newWSFixture builds a registry with a random workspace slug whose root is a
// temp dir holding one empty git repo per name. It drops every ws_<slug>*
// schema in cleanup.
func newWSFixture(t *testing.T, repos ...string) *wsFixture {
	t.Helper()
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("PROJECTLENS_DATABASE_URL not set")
	}
	ctx := context.Background()
	root, err := storage.ConnectRoot(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	slug := "t" + hex.EncodeToString(b)
	dir := resolved(t, t.TempDir())
	for _, r := range repos {
		mkRepo(t, filepath.Join(dir, r))
	}
	t.Cleanup(func() {
		bg := context.Background()
		rows, err := root.Pool.Query(bg, `SELECT schema_name FROM information_schema.schemata WHERE schema_name LIKE $1`,
			strings.ReplaceAll("ws_"+slug, "_", `\_`)+"%")
		if err == nil {
			var names []string
			for rows.Next() {
				var n string
				_ = rows.Scan(&n)
				names = append(names, n)
			}
			rows.Close()
			for _, n := range names {
				_, _ = root.Pool.Exec(bg, "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(n)+" CASCADE")
			}
		}
		root.Close()
	})
	reg := &Registry{DatabaseURL: url, Workspaces: []Workspace{{Slug: slug, Root: dir}}}
	return &wsFixture{url: url, root: root, reg: reg, ws: &reg.Workspaces[0], dir: dir, migDir: migrations.FS}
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
