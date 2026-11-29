//go:build integration

package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// pruneFixture migrates a two-member workspace and opens its catalog.
func pruneFixture(t *testing.T) (*wsFixture, *storage.DB) {
	t.Helper()
	f := newWSFixture(t, "alpha", "beta")
	ctx := context.Background()
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatal(err)
	}
	cat, err := storage.ConnectScoped(ctx, f.url, f.ws.CatalogSchema(), storage.PoolOptions{MaxConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cat.Close)
	return f, cat
}

func anchorCount(t *testing.T, cat *storage.DB, repo string) int {
	t.Helper()
	var n int
	if err := cat.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM knowledge_member_anchors WHERE repo = $1`, repo).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPruneMissingMember(t *testing.T) {
	f, cat := pruneFixture(t)
	ctx := context.Background()
	betaSchema := MemberSchemaName(f.ws.Slug, "beta")

	if err := os.Rename(filepath.Join(f.dir, "beta"), filepath.Join(f.dir, "beta.off")); err != nil {
		t.Fatal(err)
	}
	f.ws.Discover.Exclude = []string{"beta.off"}
	rep, err := Sync(ctx, f.root, f.reg, f.ws, f.migDir)
	if err != nil || len(rep.Missing) != 1 {
		t.Fatalf("sync: %+v, %v", rep, err)
	}
	var kid int64
	if err := cat.Pool.QueryRow(ctx,
		`INSERT INTO knowledge_entries (category, title, body) VALUES ('decision', 't', 'b') RETURNING id`).Scan(&kid); err != nil {
		t.Fatal(err)
	}
	if err := cat.InsertMemberAnchor(ctx, storage.MemberAnchor{KnowledgeID: kid, Repo: "beta", AnchorType: "file", Ref: "a.go", RawRef: "a.go"}); err != nil {
		t.Fatal(err)
	}
	if anchorCount(t, cat, "beta") != 1 {
		t.Fatal("anchor not inserted")
	}

	if got, err := Prune(ctx, f.root, f.reg, f.ws, "beta"); err != nil || got != betaSchema {
		t.Fatalf("Prune = %q, %v", got, err)
	}
	if schemaExists(t, f.root, betaSchema) {
		t.Fatal("schema survived prune")
	}
	rows, _ := cat.ListRepos(ctx)
	for _, r := range rows {
		if r.Slug == "beta" {
			t.Fatal("repos row survived prune")
		}
	}
	if anchorCount(t, cat, "beta") != 0 {
		t.Fatal("anchors survived prune")
	}
	if !schemaExists(t, f.root, MemberSchemaName(f.ws.Slug, "alpha")) {
		t.Fatal("prune dropped another member")
	}
}

func TestPruneRefusesActiveMember(t *testing.T) {
	f, _ := pruneFixture(t)
	_, err := Prune(context.Background(), f.root, f.reg, f.ws, "alpha")
	mustContain(t, err, `repo "alpha" is active; prune only removes missing members (run lens workspace sync first)`)
	if !schemaExists(t, f.root, MemberSchemaName(f.ws.Slug, "alpha")) {
		t.Fatal("active member schema dropped")
	}
}

func TestPruneUnknownRepo(t *testing.T) {
	f, _ := pruneFixture(t)
	_, err := Prune(context.Background(), f.root, f.reg, f.ws, "nope")
	mustContain(t, err, `"nope"`, "alpha", "beta")
}

func TestPruneRefusesTamperedSchema(t *testing.T) {
	f, cat := pruneFixture(t)
	ctx := context.Background()
	decoy := "ws_" + f.ws.Slug + "decoy" // outside the ws_<w>__ member prefix
	if _, err := f.root.Pool.Exec(ctx, "CREATE SCHEMA "+storage.QuoteSchema(decoy)); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.Pool.Exec(ctx,
		`UPDATE repos SET status = 'missing', storage_schema = $1 WHERE slug = 'beta'`, decoy); err != nil {
		t.Fatal(err)
	}
	_, err := Prune(ctx, f.root, f.reg, f.ws, "beta")
	mustContain(t, err, "beta", decoy)
	if !schemaExists(t, f.root, decoy) {
		t.Fatal("decoy schema was dropped")
	}
	rows, _ := cat.ListRepos(ctx)
	found := false
	for _, r := range rows {
		found = found || r.Slug == "beta"
	}
	if !found {
		t.Fatal("repos row deleted despite refusal")
	}
}

func TestPruneDropsPrefixMatchedSchema(t *testing.T) {
	f, cat := pruneFixture(t)
	ctx := context.Background()
	custom := "ws_" + f.ws.Slug + "__beta_custom" // under the member prefix, not derived
	if _, err := f.root.Pool.Exec(ctx, "CREATE SCHEMA "+storage.QuoteSchema(custom)); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.Pool.Exec(ctx,
		`UPDATE repos SET status = 'missing', storage_schema = $1 WHERE slug = 'beta'`, custom); err != nil {
		t.Fatal(err)
	}
	got, err := Prune(ctx, f.root, f.reg, f.ws, "beta")
	if err != nil || got != custom {
		t.Fatalf("Prune = %q, %v; want %q", got, err, custom)
	}
	if schemaExists(t, f.root, custom) {
		t.Fatal("custom schema survived")
	}
	if !schemaExists(t, f.root, MemberSchemaName(f.ws.Slug, "beta")) {
		t.Fatal("derived schema was dropped instead")
	}
}
