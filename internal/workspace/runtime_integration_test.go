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

func TestOpenBuildsRuntime(t *testing.T) {
	f := newWSFixture(t, "alpha", "beta", "gamma")
	ctx := context.Background()
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	// Remove gamma's schema: the row stays active, the schema is gone.
	gamma := MemberSchemaName(f.ws.Slug, "gamma")
	if _, err := f.root.Pool.Exec(ctx, "DROP SCHEMA "+storage.QuoteSchema(gamma)+" CASCADE"); err != nil {
		t.Fatal(err)
	}
	// Remove beta's directory and sync: the row becomes missing.
	if err := os.RemoveAll(filepath.Join(f.dir, "beta")); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(ctx, f.root, f.reg, f.ws, f.migDir); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	// Sync re-migrates nothing for gamma (unchanged), so it stays unready.

	rt, err := Open(ctx, f.reg, f.ws)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer rt.Close()

	if got := strings.Join(rt.Order, ","); got != "alpha,beta,gamma" {
		t.Fatalf("Order = %s", got)
	}
	if rt.Catalog == nil || rt.Catalog.Pool.Config().MaxConns != 4 {
		t.Fatalf("catalog pool wrong: %+v", rt.Catalog)
	}
	a := rt.Members["alpha"]
	if a.DB == nil || a.NotReady != "" || a.Status != "active" {
		t.Fatalf("alpha: %+v", a)
	}
	if c := a.DB.Pool.Config(); c.MaxConns != 2 || c.MaxConnIdleTime.Seconds() != 60 {
		t.Fatalf("alpha pool config: max=%d idle=%v", c.MaxConns, c.MaxConnIdleTime)
	}
	if a.Config == nil || a.Config.RepoPath != a.Path || a.Config.DatabaseURL != f.url {
		t.Fatalf("alpha config: %+v", a.Config)
	}
	b := rt.Members["beta"]
	if b.DB != nil || b.NotReady != "missing" || b.Status != "missing" {
		t.Fatalf("beta: %+v", b)
	}
	g := rt.Members["gamma"]
	if g.DB != nil || !strings.HasPrefix(g.NotReady, "not_ready:") {
		t.Fatalf("gamma: %+v", g)
	}

	if _, err := rt.Member("alpha"); err != nil {
		t.Fatalf("Member(alpha): %v", err)
	}
	_, err = rt.Member("nope")
	mustContain(t, err, "nope", "alpha", "beta", "gamma")

	rt.Close()
	if err := a.DB.Pool.Ping(ctx); err == nil {
		t.Fatal("alpha pool still open after Close")
	}
	var nilRT *Runtime
	nilRT.Close() // nil-safe
}

func TestOpenWithoutCatalogHintsMigrate(t *testing.T) {
	f := newWSFixture(t, "alpha")
	_, err := Open(context.Background(), f.reg, f.ws)
	mustContain(t, err, "lens migrate --workspace "+f.ws.Slug)
}

func TestOpenMemberOpensOnlyOnePool(t *testing.T) {
	f := newWSFixture(t, "alpha", "beta")
	ctx := context.Background()
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatal(err)
	}
	rt, err := OpenMember(ctx, f.reg, f.ws, "beta", 0)
	if err != nil {
		t.Fatalf("OpenMember: %v", err)
	}
	defer rt.Close()
	if rt.Members["beta"].DB == nil {
		t.Fatal("beta pool not opened")
	}
	if got := rt.Members["beta"].DB.Pool.Config().MaxConns; got != 2 {
		t.Fatalf("default member pool MaxConns = %d, want 2", got)
	}
	if a := rt.Members["alpha"]; a.DB != nil || a.NotReady != "" {
		t.Fatalf("alpha should be unopened and not flagged: %+v", a)
	}
	_, err = OpenMember(ctx, f.reg, f.ws, "zzz", 0)
	mustContain(t, err, "zzz", "alpha", "beta")
	if strings.Contains(err.Error(), "workspace sync") {
		t.Fatalf("an undeclared slug must not suggest sync: %v", err)
	}

	big, err := OpenMember(ctx, f.reg, f.ws, "beta", CLIMemberMaxConns)
	if err != nil {
		t.Fatal(err)
	}
	defer big.Close()
	if got := big.Members["beta"].DB.Pool.Config().MaxConns; got != 4 {
		t.Fatalf("CLI member pool MaxConns = %d, want 4", got)
	}
}

// TestOpenMemberDeclaredButNotSynced: a repo on disk that the catalog does
// not list yet gets a hint to run lens workspace sync.
func TestOpenMemberDeclaredButNotSynced(t *testing.T) {
	f := newWSFixture(t, "alpha")
	ctx := context.Background()
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatal(err)
	}
	mkRepo(t, filepath.Join(f.dir, "fresh"))
	_, err := OpenMember(ctx, f.reg, f.ws, "fresh", 0)
	mustContain(t, err, `no member "fresh"`, "lens workspace sync --workspace "+f.ws.Slug)
}

// TestOpenRejectsInvalidCatalogSchema: a catalog row whose schema name fails
// CheckSchemaName is marked not ready and never connected to.
func TestOpenRejectsInvalidCatalogSchema(t *testing.T) {
	f := newWSFixture(t, "alpha", "beta")
	ctx := context.Background()
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatal(err)
	}
	cat, err := storage.ConnectScoped(ctx, f.url, f.ws.CatalogSchema(), storage.PoolOptions{MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, err = cat.Pool.Exec(ctx, `UPDATE repos SET storage_schema = 'Bad"Name' WHERE slug = 'beta'`)
	cat.Close()
	if err != nil {
		t.Fatal(err)
	}
	rt, err := Open(ctx, f.reg, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	b := rt.Members["beta"]
	if b.DB != nil || !strings.HasPrefix(b.NotReady, `not_ready: invalid schema "Bad\"Name"`) {
		t.Fatalf("beta: %+v", b)
	}
	if rt.Members["alpha"].DB == nil {
		t.Fatal("alpha should still be ready")
	}
}

func TestOpenKeepsConfigForSluglessDecl(t *testing.T) {
	f := newWSFixture(t)
	ctx := context.Background()
	repo := mkRepo(t, filepath.Join(t.TempDir(), "svc"))
	cfgPath := writeFile(t, filepath.Join(t.TempDir(), "m.yaml"), "history:\n  window_months: 7\n")
	f.ws.Root = ""
	f.ws.Repos = []RepoDecl{{Path: repo, ConfigPath: cfgPath}}
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatal(err)
	}
	rt, err := Open(ctx, f.reg, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	want, err := LoadMemberConfig(f.ws, Member{Slug: "svc", Path: repo, ConfigPath: cfgPath}, f.url)
	if err != nil {
		t.Fatal(err)
	}
	if got := rt.Members["svc"].Config; got == nil || got.History.WindowMonths != 7 || !reflect.DeepEqual(got.History, want.History) {
		t.Fatalf("config not taken from config_path: %+v", got)
	}
}

func TestOpenBadMemberConfigDoesNotFailOpen(t *testing.T) {
	f := newWSFixture(t, "alpha", "beta")
	ctx := context.Background()
	cfgPath := writeFile(t, filepath.Join(t.TempDir(), "m.yaml"), "history: [unclosed\n")
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatal(err)
	}
	f.ws.Repos = []RepoDecl{{Path: filepath.Join(f.dir, "beta"), ConfigPath: cfgPath}}
	rt, err := Open(ctx, f.reg, f.ws)
	if err != nil {
		t.Fatalf("Open must tolerate a bad member config: %v", err)
	}
	defer rt.Close()
	b := rt.Members["beta"]
	if b.DB != nil || !strings.HasPrefix(b.NotReady, "not_ready:") {
		t.Fatalf("beta: %+v", b)
	}
	if rt.Members["alpha"].DB == nil {
		t.Fatal("alpha should still be ready")
	}
}

func TestOpenHintOnlyForMissingCatalog(t *testing.T) {
	f := newWSFixture(t, "alpha")
	f.reg.DatabaseURL = "postgres://projectlens:projectlens@localhost:1/none?sslmode=disable&connect_timeout=1"
	_, err := Open(context.Background(), f.reg, f.ws)
	if err == nil || strings.Contains(err.Error(), "lens migrate") {
		t.Fatalf("unexpected hint on a connect error: %v", err)
	}
}
