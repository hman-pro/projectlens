//go:build integration

package workspace

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func TestSyncLifecycle(t *testing.T) {
	f := newWSFixture(t, "alpha", "beta")
	ctx := context.Background()

	if err := f.root.MigrateCatalog(ctx, f.migDir, f.ws.CatalogSchema()); err != nil {
		t.Fatal(err)
	}
	// First sync: both added, schemas created.
	rep, err := Sync(ctx, f.root, f.reg, f.ws, f.migDir)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if !reflect.DeepEqual(rep.Added, []string{"alpha", "beta"}) || rep.Workspace != f.ws.Slug {
		t.Fatalf("first report: %+v", rep)
	}
	for _, s := range []string{"alpha", "beta"} {
		if !schemaExists(t, f.root, MemberSchemaName(f.ws.Slug, s)) {
			t.Fatalf("schema for %s not migrated", s)
		}
	}

	// Write data into beta so we can prove it survives.
	betaSchema := MemberSchemaName(f.ws.Slug, "beta")
	bdb, err := storage.ConnectScoped(ctx, f.url, betaSchema, storage.PoolOptions{MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer bdb.Close()
	count := func() int {
		var n int
		if err := bdb.Pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()

	// Second sync: unchanged.
	rep, err = Sync(ctx, f.root, f.reg, f.ws, f.migDir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rep.Unchanged, []string{"alpha", "beta"}) || len(rep.Added)+len(rep.Missing)+len(rep.Reactivated) != 0 {
		t.Fatalf("second report: %+v", rep)
	}

	// Directory gone: beta becomes missing; its schema and data stay (FR-006).
	if err := os.Rename(filepath.Join(f.dir, "beta"), filepath.Join(f.dir, "beta.off")); err != nil {
		t.Fatal(err)
	}
	// beta.off is itself a repo; hide it from discovery.
	f.ws.Discover.Exclude = []string{"beta.off"}
	rep, err = Sync(ctx, f.root, f.reg, f.ws, f.migDir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rep.Missing, []string{"beta"}) || !reflect.DeepEqual(rep.Unchanged, []string{"alpha"}) {
		t.Fatalf("missing report: %+v", rep)
	}
	if !schemaExists(t, f.root, betaSchema) || count() != before {
		t.Fatal("sync deleted member data")
	}
	// Still missing on the next sync: reported as missing, not re-marked.
	rep, _ = Sync(ctx, f.root, f.reg, f.ws, f.migDir)
	if !reflect.DeepEqual(rep.Missing, []string{"beta"}) {
		t.Fatalf("still-missing report: %+v", rep)
	}

	// Directory back: reactivated.
	if err := os.Rename(filepath.Join(f.dir, "beta.off"), filepath.Join(f.dir, "beta")); err != nil {
		t.Fatal(err)
	}
	rep, err = Sync(ctx, f.root, f.reg, f.ws, f.migDir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rep.Reactivated, []string{"beta"}) || len(rep.Missing) != 0 {
		t.Fatalf("reactivated report: %+v", rep)
	}
}

func TestSyncMarksUndeclaredExplicitMemberMissing(t *testing.T) {
	f := newWSFixture(t)
	ctx := context.Background()
	extra := mkRepo(t, t.TempDir())
	f.ws.Root = ""
	f.ws.Repos = []RepoDecl{{Slug: "extra", Path: extra}}
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatal(err)
	}
	// Remove the declaration, keep a different one so Members() is non-empty.
	other := mkRepo(t, t.TempDir())
	f.ws.Repos = []RepoDecl{{Slug: "other", Path: other}}
	rep, err := Sync(ctx, f.root, f.reg, f.ws, f.migDir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rep.Missing, []string{"extra"}) || !reflect.DeepEqual(rep.Added, []string{"other"}) {
		t.Fatalf("report: %+v", rep)
	}
	if !schemaExists(t, f.root, MemberSchemaName(f.ws.Slug, "extra")) {
		t.Fatal("undeclared member's schema was deleted")
	}
}

func TestMigrateOnlyRepo(t *testing.T) {
	f := newWSFixture(t, "alpha", "beta")
	ctx := context.Background()
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatalf("Migrate all: %v", err)
	}
	// Drop alpha's schema and migrate only alpha: it comes back, beta untouched.
	alpha := MemberSchemaName(f.ws.Slug, "alpha")
	if _, err := f.root.Pool.Exec(ctx, "DROP SCHEMA "+storage.QuoteSchema(alpha)+" CASCADE"); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, "alpha"); err != nil {
		t.Fatalf("Migrate only: %v", err)
	}
	if !schemaExists(t, f.root, alpha) {
		t.Fatal("alpha not re-migrated")
	}
	_, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, "nope")
	mustContain(t, err, "nope", "alpha", "beta")
	if strings.Contains(err.Error(), "<nil>") {
		t.Fatal("bad message")
	}
}

func TestSyncReportsRemovedExplicitRepoMissing(t *testing.T) {
	f := newWSFixture(t)
	ctx := context.Background()
	keep := mkRepo(t, t.TempDir())
	gone := mkRepo(t, t.TempDir())
	f.ws.Root = ""
	f.ws.Repos = []RepoDecl{{Slug: "keep", Path: keep}, {Slug: "gone", Path: gone}}
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	rep, err := Sync(ctx, f.root, f.reg, f.ws, f.migDir)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if !reflect.DeepEqual(rep.Missing, []string{"gone"}) || !reflect.DeepEqual(rep.Unchanged, []string{"keep"}) {
		t.Fatalf("report: %+v", rep)
	}
	if !schemaExists(t, f.root, MemberSchemaName(f.ws.Slug, "gone")) {
		t.Fatal("schema deleted")
	}
}
