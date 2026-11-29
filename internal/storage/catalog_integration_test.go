//go:build integration

package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/pgvector/pgvector-go"

	"github.com/hman-pro/projectlens/internal/storage"
)

// migrateScratchCatalog migrates a fresh catalog schema (repo chain plus
// migrations/catalog) and returns a scoped DB for it.
func migrateScratchCatalog(t *testing.T) (*storage.DB, *storage.DB) {
	t.Helper()
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("PROJECTLENS_DATABASE_URL not set")
	}
	ctx := context.Background()
	root, err := storage.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect root: %v", err)
	}
	schema := scratchSchemaName("ws_cat")
	t.Cleanup(func() {
		_, _ = root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(schema)+" CASCADE")
		root.Close()
	})
	dir := findMigrationsDirForTest(t)
	if err := root.MigrateCatalog(ctx, dir, schema); err != nil {
		t.Fatalf("MigrateCatalog: %v", err)
	}
	// Idempotent on a second run.
	if err := root.MigrateCatalog(ctx, dir, schema); err != nil {
		t.Fatalf("MigrateCatalog (second run): %v", err)
	}
	db, err := storage.ConnectScoped(ctx, url, schema, storage.PoolOptions{})
	if err != nil {
		t.Fatalf("connect scoped: %v", err)
	}
	t.Cleanup(db.Close)
	return root, db
}

func TestMigrateCatalogCreatesCatalogTables(t *testing.T) {
	root, db := migrateScratchCatalog(t)
	ctx := context.Background()
	for _, tbl := range []string{"repos", "workspace_runs", "knowledge_member_anchors", "knowledge_entries", "symbols"} {
		var ok bool
		if err := db.Pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&ok); err != nil || !ok {
			t.Fatalf("table %s missing (err=%v)", tbl, err)
		}
	}
	_ = root
}

func TestMigrateCatalogRepoChainSkipsCatalogDir(t *testing.T) {
	files, err := storage.ReadMigrationFiles(findMigrationsDirForTest(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if filepath.Base(f.Name) == "c001_catalog.up.sql" {
			t.Fatal("catalog migration leaked into the repo chain")
		}
	}
}

func TestCatalogRepos(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()

	change, err := db.UpsertRepoSeen(ctx, "api", "/src/api", "ws_w__api")
	if err != nil || change != storage.RepoAdded {
		t.Fatalf("first upsert = %v, %v; want RepoAdded", change, err)
	}
	change, err = db.UpsertRepoSeen(ctx, "api", "/src/api", "ws_w__api")
	if err != nil || change != storage.RepoUnchanged {
		t.Fatalf("second upsert = %v, %v; want RepoUnchanged", change, err)
	}
	if _, err := db.UpsertRepoSeen(ctx, "web", "/src/web", "ws_w__web"); err != nil {
		t.Fatal(err)
	}

	if err := db.MarkRepoMissing(ctx, "api"); err != nil {
		t.Fatal(err)
	}
	repos, err := db.ListRepos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 2 || repos[0].Slug != "api" || repos[1].Slug != "web" {
		t.Fatalf("ListRepos = %+v", repos)
	}
	if repos[0].Status != "missing" || repos[0].MissingSince == nil {
		t.Fatalf("api should be missing with missing_since set: %+v", repos[0])
	}
	if repos[1].Status != "active" || repos[1].MissingSince != nil {
		t.Fatalf("web should be active: %+v", repos[1])
	}

	change, err = db.UpsertRepoSeen(ctx, "api", "/src/api2", "ws_w__api")
	if err != nil || change != storage.RepoReactivated {
		t.Fatalf("reactivate = %v, %v", change, err)
	}
	repos, _ = db.ListRepos(ctx)
	if repos[0].Status != "active" || repos[0].MissingSince != nil || repos[0].Path != "/src/api2" {
		t.Fatalf("api not reactivated: %+v", repos[0])
	}

	if err := db.DeleteRepo(ctx, "api"); err != nil {
		t.Fatal(err)
	}
	repos, _ = db.ListRepos(ctx)
	if len(repos) != 1 || repos[0].Slug != "web" {
		t.Fatalf("after delete: %+v", repos)
	}
}

func TestCatalogWorkspaceRuns(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()

	if run, err := db.LatestWorkspaceRun(ctx); err != nil || run != nil {
		t.Fatalf("empty latest = %v, %v; want nil, nil", run, err)
	}
	id1, err := db.StartWorkspaceRun(ctx, "index-all")
	if err != nil {
		t.Fatal(err)
	}
	run, _ := db.LatestWorkspaceRun(ctx)
	if run == nil || run.ID != id1 || run.Status != "running" || run.CompletedAt != nil {
		t.Fatalf("running run = %+v", run)
	}
	members := map[string]storage.MemberOutcome{
		"api": {Outcome: "succeeded", DurationMS: 120},
		"web": {Outcome: "failed", Reason: "boom", DurationMS: 5},
	}
	if err := db.FinishWorkspaceRun(ctx, id1, "failed", members); err != nil {
		t.Fatal(err)
	}
	id2, _ := db.StartWorkspaceRun(ctx, "reindex")
	if err := db.FinishWorkspaceRun(ctx, id2, "completed", nil); err != nil {
		t.Fatal(err)
	}
	run, _ = db.LatestWorkspaceRun(ctx)
	if run.ID != id2 || run.Status != "completed" || run.CompletedAt == nil || len(run.Members) != 0 {
		t.Fatalf("latest = %+v", run)
	}

	if err := db.FinishWorkspaceRun(ctx, id1, "bogus", nil); err == nil {
		t.Fatal("bogus status should violate the CHECK")
	}
	var got map[string]storage.MemberOutcome
	run1, err := db.WorkspaceRun(ctx, id1)
	if err != nil {
		t.Fatal(err)
	}
	got = run1.Members
	if !reflect.DeepEqual(got, members) {
		t.Fatalf("members round trip = %+v, want %+v", got, members)
	}
}

func TestCatalogMemberAnchors(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()

	k1, _, err := db.InsertKnowledgeEntry(ctx, &storage.KnowledgeEntry{Category: "lesson", Title: "t1", Body: "b1"})
	if err != nil {
		t.Fatal(err)
	}
	k2, _, err := db.InsertKnowledgeEntry(ctx, &storage.KnowledgeEntry{Category: "lesson", Title: "t2", Body: "b2"})
	if err != nil {
		t.Fatal(err)
	}
	a := func(id int64, repo, typ, ref, raw string) storage.MemberAnchor {
		return storage.MemberAnchor{KnowledgeID: id, Repo: repo, AnchorType: typ, Ref: ref, RawRef: raw}
	}
	for _, m := range []storage.MemberAnchor{
		a(k1, "api", "symbol", "go . pkg . Foo()", "Foo"),
		a(k2, "api", "symbol", "go . pkg . Foo()", "pkg.Foo"),
		a(k1, "web", "file", "src/a.ts", "a.ts"),
	} {
		if err := db.InsertMemberAnchor(ctx, m); err != nil {
			t.Fatalf("insert %+v: %v", m, err)
		}
	}
	// Re-inserting the same key is a no-op, not an error.
	if err := db.InsertMemberAnchor(ctx, a(k1, "api", "symbol", "go . pkg . Foo()", "Foo")); err != nil {
		t.Fatalf("duplicate insert: %v", err)
	}
	if err := db.InsertMemberAnchor(ctx, a(k1, "api", "weird", "x", "x")); err == nil {
		t.Fatal("invalid anchor_type should fail")
	}

	ids, err := db.KnowledgeIDsForMemberAnchor(ctx, "api", "symbol", "go . pkg . Foo()", 10)
	if err != nil || !reflect.DeepEqual(ids, []int64{k1, k2}) {
		t.Fatalf("by ref = %v, %v", ids, err)
	}
	ids, _ = db.KnowledgeIDsForMemberAnchor(ctx, "api", "symbol", "pkg.Foo", 10)
	if !reflect.DeepEqual(ids, []int64{k2}) {
		t.Fatalf("by raw_ref = %v", ids)
	}
	ids, _ = db.KnowledgeIDsForMemberAnchor(ctx, "api", "symbol", "go . pkg . Foo()", 1)
	if len(ids) != 1 {
		t.Fatalf("limit ignored: %v", ids)
	}

	if err := db.DeleteMemberAnchorsForRepo(ctx, "api"); err != nil {
		t.Fatal(err)
	}
	if ids, _ := db.KnowledgeIDsForMemberAnchor(ctx, "api", "symbol", "go . pkg . Foo()", 10); len(ids) != 0 {
		t.Fatalf("api anchors remain: %v", ids)
	}
	if ids, _ := db.KnowledgeIDsForMemberAnchor(ctx, "web", "file", "src/a.ts", 10); len(ids) != 1 {
		t.Fatalf("web anchors should survive: %v", ids)
	}
}

// TestResolveAnchorRef covers the read-only anchor resolver used for
// workspace knowledge (research R11): it returns the canonical ref per type
// and writes nothing.
func TestResolveAnchorRef(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ws_anchor", findMigrationsDirForTest(t))
	ctx := context.Background()

	fileID, err := db.UpsertFile(ctx, &storage.FileRecord{
		Path: "billing/charge.go", PackageName: "billing", Checksum: "c", Language: "go", CommitSHA: "s",
	})
	if err != nil {
		t.Fatal(err)
	}
	scip := "go billing . Charge()."
	if err := db.InsertSymbols(ctx, []storage.SymbolRecord{
		{FileID: fileID, Name: "Charge", Kind: "func", PackageName: "billing", Signature: "func Charge()",
			LineStart: 1, LineEnd: 2, Checksum: "a", Roles: 1, Language: "go", ScipSymbol: &scip},
		{FileID: fileID, Name: "Plain", Kind: "func", PackageName: "billing", Signature: "func Plain()",
			LineStart: 3, LineEnd: 4, Checksum: "b", Roles: 1, Language: "go"},
		{FileID: fileID, Name: "Dup", Kind: "func", PackageName: "billing", Signature: "func Dup()",
			LineStart: 5, LineEnd: 6, Checksum: "c", Roles: 1, Language: "go"},
		{FileID: fileID, Name: "Dup", Kind: "method", PackageName: "billing", Signature: "func (T) Dup()",
			LineStart: 7, LineEnd: 8, Checksum: "d", Roles: 1, Language: "go"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertDatastoreTable(ctx, &storage.DatastoreTableRecord{Name: "invoices", Engine: "postgres"}); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		typ, ref, want, reason string
		ok                     bool
	}{
		{"symbol", "Charge", scip, "", true},
		{"symbol", scip, scip, "", true},
		{"symbol", "Plain", "Plain", "", true}, // no SCIP id: the name
		{"symbol", "Dup", "", "ambiguous: 2 matches — use SCIP id", false},
		{"symbol", "Nope", "", "not found", false},
		{"file", "billing/charge.go", "billing/charge.go", "", true},
		{"file", "nope.go", "", "not found", false},
		{"package", "billing", "billing", "", true},
		{"package", "acme/core/billing", "billing", "", true},
		{"table", "invoices", "invoices", "", true},
	} {
		got, ok, reason, err := db.ResolveAnchorRef(ctx, storage.AnchorRequest{Type: c.typ, Ref: c.ref})
		if err != nil {
			t.Fatalf("%s:%s: %v", c.typ, c.ref, err)
		}
		if got != c.want || ok != c.ok || reason != c.reason {
			t.Errorf("%s:%s = (%q, %v, %q), want (%q, %v, %q)", c.typ, c.ref, got, ok, reason, c.want, c.ok, c.reason)
		}
	}
	var edges int
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM edges`).Scan(&edges); err != nil || edges != 0 {
		t.Fatalf("resolver wrote %d edges (%v)", edges, err)
	}
}

// TestKnowledgeVectorTiesAndBatchGet: equal distances come back by id, and
// GetKnowledgeEntries returns entries in the order of the ids asked for,
// skipping unknown ids.
func TestKnowledgeVectorTiesAndBatchGet(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	vec := make([]float32, 1024)
	vec[0] = 1
	var ids []int64
	for i := 0; i < 6; i++ {
		id, chunkID, err := db.InsertKnowledgeEntry(ctx, &storage.KnowledgeEntry{Category: "lesson", Title: "t" + strconv.Itoa(i), Body: "b"})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertEmbedding(ctx, &storage.EmbeddingRecord{ChunkID: chunkID, ModelVersion: "m", Embedding: pgvector.NewHalfVector(vec)}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	hits, err := db.SearchKnowledgeByVector(ctx, vec, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, h := range hits {
		got = append(got, h.Entry.ID)
	}
	if !reflect.DeepEqual(got, ids) {
		t.Fatalf("tie order = %v, want ids ascending %v", got, ids)
	}

	entries, err := db.GetKnowledgeEntries(ctx, []int64{ids[3], 999999, ids[1]})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].ID != ids[3] || entries[1].ID != ids[1] || entries[0].Title != "t3" {
		t.Fatalf("batch get = %+v", entries)
	}
	if none, err := db.GetKnowledgeEntries(ctx, nil); err != nil || len(none) != 0 {
		t.Fatalf("empty batch = %v, %v", none, err)
	}
}
