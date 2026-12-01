//go:build integration

package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/migrations"
)

// chargeSCIP is the canonical id of the Charge symbol seeded in beta.
const chargeSCIP = "go billing . Charge()."

// seedCharge adds billing/charge.go with a Charge func (with a SCIP id) to db.
func seedCharge(t *testing.T, ctx context.Context, db *storage.DB) {
	t.Helper()
	fileID, err := db.UpsertFile(ctx, &storage.FileRecord{
		Path: "billing/charge.go", PackageName: "billing", Checksum: "c-charge", Language: "go", CommitSHA: "sha-beta",
	})
	if err != nil {
		t.Fatal(err)
	}
	scip := chargeSCIP
	if err := db.InsertSymbols(ctx, []storage.SymbolRecord{{
		FileID: fileID, Name: "Charge", Kind: "func", PackageName: "billing", Signature: "func Charge() error",
		LineStart: 3, LineEnd: 5, Checksum: "s-charge", Roles: 1, Language: "go", Exported: true, ScipSymbol: &scip,
	}}); err != nil {
		t.Fatal(err)
	}
}

// knowledgeTitles lists the titles of a search's entries, in order, each as
// "title@repo" ("@workspace" for workspace entries).
func knowledgeTitles(p SearchKnowledgePayload) string {
	var out []string
	for _, e := range p.Entries {
		where := e.Repo
		if e.KnowledgeScope == "workspace" {
			where = "workspace"
		}
		out = append(out, e.Title+"@"+where)
	}
	return strings.Join(out, ",")
}

func hasTitle(p SearchKnowledgePayload, title string) bool {
	for _, e := range p.Entries {
		if e.Title == title {
			return true
		}
	}
	return false
}

// TestIntegration_WorkspaceKnowledge covers US4 (FR-023, FR-024, FR-025):
// repo- and workspace-scoped saves, scoped search, and workspace anchors in
// knowledge_member_anchors.
func TestIntegration_WorkspaceKnowledge(t *testing.T) {
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("PROJECTLENS_DATABASE_URL not set")
	}
	ctx := context.Background()
	root, err := storage.ConnectRoot(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer root.Close()

	b := make([]byte, 4)
	_, _ = rand.Read(b)
	prefix := "ws_k" + hex.EncodeToString(b)
	catalogSchema := prefix
	schemas := []string{catalogSchema}
	memberSchema := func(slug string) string { return prefix + "__" + slug }

	if err := root.MigrateCatalog(ctx, migrations.FS, catalogSchema); err != nil {
		t.Fatalf("migrate catalog: %v", err)
	}
	catalog, err := storage.ConnectScoped(ctx, url, catalogSchema, storage.PoolOptions{MaxConns: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()

	dbs := map[string]*storage.DB{}
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		s := memberSchema(slug)
		schemas = append(schemas, s)
		if err := root.MigrateInSchema(ctx, migrations.FS, s); err != nil {
			t.Fatalf("migrate %s: %v", s, err)
		}
		db, err := storage.ConnectScoped(ctx, url, s, storage.PoolOptions{MaxConns: 2})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		dbs[slug] = db
	}
	// Registered after the pool Close defers, so the drops run first.
	defer func() {
		for _, s := range schemas {
			_, _ = root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(s)+" CASCADE")
		}
	}()

	// alpha and beta are indexed; gamma has no code run (knowledge does not
	// need one); omega is missing.
	seedMember(t, ctx, dbs["alpha"], "alpha", 0)
	seedMember(t, ctx, dbs["beta"], "beta", 1)
	seedCharge(t, ctx, dbs["beta"])
	for _, slug := range []string{"alpha", "beta", "gamma", "omega"} {
		if _, err := catalog.UpsertRepoSeen(ctx, slug, "/repos/"+slug, memberSchema(slug)); err != nil {
			t.Fatal(err)
		}
	}
	w := NewWorkspaceFromParts("acme", catalog, []MemberParts{
		{Slug: "alpha", StorageSchema: memberSchema("alpha"), DB: dbs["alpha"]},
		{Slug: "beta", StorageSchema: memberSchema("beta"), DB: dbs["beta"]},
		{Slug: "gamma", StorageSchema: memberSchema("gamma"), DB: dbs["gamma"]},
		{Slug: "omega", StorageSchema: memberSchema("omega"), NotReady: "missing"},
	}, fixedEmbedder{})

	const (
		wsTitle    = "Errors are RFC 7807 problem details"
		alphaTitle = "Billing rounds in the service layer"
		betaTitle  = "Charge retries are idempotent"
		gammaTitle = "Gamma keeps its own clock"
		anchTitle  = "Charge and Greeter share the visitor id"
	)
	save := func(home string, args map[string]any) SaveKnowledgePayload {
		t.Helper()
		full := map[string]any{"category": "convention", "body": "Body of " + args["title"].(string) + "."}
		for k, v := range args {
			full[k] = v
		}
		p, _ := wsCall[SaveKnowledgePayload](t, w, home, "save_knowledge", full)
		return p
	}

	ws := save("alpha", map[string]any{"title": wsTitle, "scope": "workspace"})
	if ws.ID == 0 || ws.KnowledgeScope != "workspace" || ws.Repo != "" || !ws.Embedded {
		t.Fatalf("workspace save = %+v", ws)
	}
	alpha := save("alpha", map[string]any{"title": alphaTitle})
	if alpha.KnowledgeScope != "repo" || alpha.Repo != "alpha" || !alpha.Embedded {
		t.Fatalf("repo save = %+v", alpha)
	}

	t.Run("US4-1 a workspace entry is found from every home", func(t *testing.T) {
		for _, home := range []string{"alpha", "beta", ""} {
			p, _ := wsCall[SearchKnowledgePayload](t, w, home, "search_knowledge", map[string]any{"query": "error format"})
			var hit *KnowledgeHit
			for i := range p.Entries {
				if p.Entries[i].Title == wsTitle {
					hit = &p.Entries[i]
				}
			}
			if hit == nil || hit.KnowledgeScope != "workspace" || hit.Repo != "" || hit.ID != ws.ID || hit.MatchedVia != "vector" {
				t.Fatalf("home %q: entries %s, hit %+v", home, knowledgeTitles(p), hit)
			}
			if p.Scope == nil {
				t.Fatalf("home %q: no scope", home)
			}
		}
		// The catalog row is an ordinary knowledge entry there.
		e, err := catalog.GetKnowledgeEntry(ctx, ws.ID)
		if err != nil || e == nil || e.Title != wsTitle {
			t.Fatalf("catalog entry = %+v, %v", e, err)
		}
	})

	t.Run("US4-2 a repo entry follows the scope", func(t *testing.T) {
		fromB, _ := wsCall[SearchKnowledgePayload](t, w, "beta", "search_knowledge", map[string]any{"query": "rounding"})
		if hasTitle(fromB, alphaTitle) {
			t.Fatalf("home beta default scope found alpha's entry: %s", knowledgeTitles(fromB))
		}
		if fromB.Scope.Requested != "home" || strings.Join(fromB.Scope.Members, ",") != "beta" {
			t.Fatalf("scope = %+v", fromB.Scope)
		}
		named, _ := wsCall[SearchKnowledgePayload](t, w, "beta", "search_knowledge", map[string]any{"query": "rounding", "repo": "alpha"})
		if got := knowledgeTitles(named); got != alphaTitle+"@alpha,"+wsTitle+"@workspace" {
			t.Fatalf("named alpha from beta = %s, want alpha's entry then the workspace one", got)
		}
		if named.Entries[0].KnowledgeScope != "repo" || named.Scope.Requested != "alpha" {
			t.Fatalf("named = %+v scope %+v", named.Entries[0], named.Scope)
		}
	})

	t.Run("US4-3 home A saves for B", func(t *testing.T) {
		p := save("alpha", map[string]any{
			"title": betaTitle, "repo": "beta",
			"anchors": []any{map[string]any{"type": "symbol", "ref": "Charge"}},
		})
		if p.Repo != "beta" || p.KnowledgeScope != "repo" || p.AnchorsResolved != 1 || len(p.AnchorsUnresolved) != 0 {
			t.Fatalf("save for beta = %+v", p)
		}
		if e, err := dbs["beta"].GetKnowledgeEntry(ctx, p.ID); err != nil || e == nil || e.Title != betaTitle {
			t.Fatalf("beta entry = %+v, %v", e, err)
		}
		inAlpha, err := dbs["alpha"].ListKnowledgeEntries(ctx, storage.KnowledgeListFilters{})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range inAlpha {
			if e.Title == betaTitle {
				t.Fatalf("beta's entry was written to alpha")
			}
		}
		byAnchor, _ := wsCall[SearchKnowledgePayload](t, w, "beta", "search_knowledge",
			map[string]any{"anchor_type": "symbol", "anchor_ref": "Charge"})
		if knowledgeTitles(byAnchor) != betaTitle+"@beta" || byAnchor.Entries[0].MatchedVia != "anchor" {
			t.Fatalf("anchor search from beta = %s", knowledgeTitles(byAnchor))
		}
	})

	t.Run("US4-4 repo-scoped anchors spanning repos are rejected", func(t *testing.T) {
		before, _ := dbs["alpha"].ListKnowledgeEntries(ctx, storage.KnowledgeListFilters{})
		res := wsRaw(t, w, "alpha", "save_knowledge", map[string]any{
			"category": "lesson", "title": "spans", "body": "b",
			"anchors": []any{
				map[string]any{"type": "symbol", "ref": "Greeter", "repo": "alpha"},
				map[string]any{"type": "symbol", "ref": "Charge", "repo": "beta"},
			},
		})
		if !res.IsError || !strings.Contains(resultText(res), "anchors span repos alpha, beta: save with scope workspace") {
			t.Fatalf("spanning save: %q", resultText(res))
		}
		after, _ := dbs["alpha"].ListKnowledgeEntries(ctx, storage.KnowledgeListFilters{})
		if len(after) != len(before) {
			t.Fatalf("a rejected save wrote an entry")
		}
	})

	t.Run("workspace anchors are stored per member and searchable", func(t *testing.T) {
		p := save("alpha", map[string]any{
			"title": anchTitle, "scope": "workspace",
			"anchors": []any{
				map[string]any{"type": "symbol", "ref": "Charge", "repo": "beta"},
				map[string]any{"type": "symbol", "ref": "Greeter"}, // home alpha
				map[string]any{"type": "symbol", "ref": "Nope", "repo": "beta"},
				map[string]any{"type": "file", "ref": "x.go", "repo": "zeta"},
			},
		})
		if p.KnowledgeScope != "workspace" || p.AnchorsResolved != 2 || len(p.AnchorsUnresolved) != 2 {
			t.Fatalf("workspace anchored save = %+v", p)
		}
		rows, err := catalog.Pool.Query(ctx,
			`SELECT repo, anchor_type, ref, raw_ref FROM knowledge_member_anchors WHERE knowledge_id = $1 ORDER BY repo`, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for rows.Next() {
			var repo, typ, ref, raw string
			if err := rows.Scan(&repo, &typ, &ref, &raw); err != nil {
				t.Fatal(err)
			}
			got = append(got, repo+"|"+typ+"|"+ref+"|"+raw)
		}
		rows.Close()
		want := "alpha|symbol|Greeter|Greeter;beta|symbol|" + chargeSCIP + "|Charge"
		if strings.Join(got, ";") != want {
			t.Fatalf("member anchors = %v, want %s", got, want)
		}
		// No edges were written in the members for a workspace entry.
		var n int
		if err := dbs["beta"].Pool.QueryRow(ctx,
			`SELECT count(*) FROM edges WHERE source_type = 'knowledge' AND source_id = $1`, p.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("workspace save wrote %d edges in beta", n)
		}

		for _, ref := range []string{"Charge", chargeSCIP} {
			byAnchor, _ := wsCall[SearchKnowledgePayload](t, w, "beta", "search_knowledge",
				map[string]any{"anchor_type": "symbol", "anchor_ref": ref})
			if got := knowledgeTitles(byAnchor); got != betaTitle+"@beta,"+anchTitle+"@workspace" {
				t.Fatalf("anchor %q from beta = %s", ref, got)
			}
			if byAnchor.Entries[1].MatchedVia != "anchor" {
				t.Fatalf("matched_via = %q", byAnchor.Entries[1].MatchedVia)
			}
		}
		// Home alpha's scope does not cover beta's anchor; naming beta does.
		fromA, _ := wsCall[SearchKnowledgePayload](t, w, "alpha", "search_knowledge",
			map[string]any{"anchor_type": "symbol", "anchor_ref": "Charge"})
		if hasTitle(fromA, anchTitle) {
			t.Fatalf("home alpha found beta's anchor: %s", knowledgeTitles(fromA))
		}
		named, _ := wsCall[SearchKnowledgePayload](t, w, "alpha", "search_knowledge",
			map[string]any{"anchor_type": "symbol", "anchor_ref": "Charge", "repo": "beta"})
		if !hasTitle(named, anchTitle) {
			t.Fatalf("home alpha naming beta: %s", knowledgeTitles(named))
		}
		// Query and anchor together: the workspace entry matches both ways.
		both, _ := wsCall[SearchKnowledgePayload](t, w, "beta", "search_knowledge",
			map[string]any{"query": "visitor id", "anchor_type": "symbol", "anchor_ref": "Charge"})
		for _, e := range both.Entries {
			if e.Title == anchTitle && e.MatchedVia != "both" {
				t.Fatalf("anchored workspace entry matched via %q, want both", e.MatchedVia)
			}
		}
	})

	t.Run("all members plus workspace, ties home first and workspace last", func(t *testing.T) {
		gamma := save("beta", map[string]any{"title": gammaTitle, "repo": "gamma"})
		if gamma.Repo != "gamma" {
			t.Fatalf("gamma save = %+v", gamma)
		}
		p, text := wsCall[SearchKnowledgePayload](t, w, "beta", "search_knowledge", map[string]any{"query": "anything", "repo": "*"})
		// Every embedding is e0, so every score ties at 1: home, then the
		// other members by slug, then the workspace entries, oldest first
		// (the vector search breaks equal distances by id).
		want := betaTitle + "@beta," + alphaTitle + "@alpha," + gammaTitle + "@gamma," + wsTitle + "@workspace," + anchTitle + "@workspace"
		if got := knowledgeTitles(p); got != want {
			t.Fatalf("merged = %s\nwant      %s", got, want)
		}
		if p.Scope.Requested != "*" || len(p.Scope.Skipped) != 1 || p.Scope.Skipped[0] != (SkippedMember{Repo: "omega", Reason: "missing"}) {
			t.Fatalf("scope = %+v", p.Scope)
		}
		if p.Repo != "" {
			t.Fatalf("payload repo = %q, want omitted for *", p.Repo)
		}
		if !strings.Contains(text, "[beta]") || !strings.Contains(text, "[workspace]") || !strings.Contains(text, "omega (missing)") {
			t.Fatalf("text:\n%s", text)
		}
		capped, _ := wsCall[SearchKnowledgePayload](t, w, "", "search_knowledge", map[string]any{"query": "anything", "limit": 2})
		if len(capped.Entries) != 2 || !capped.Scope.Truncated {
			t.Fatalf("capped = %s scope %+v", knowledgeTitles(capped), capped.Scope)
		}
	})

	t.Run("a catalog failure keeps member hits and is a skip (FR-020)", func(t *testing.T) {
		broken, err := storage.ConnectScoped(ctx, url, catalogSchema, storage.PoolOptions{MaxConns: 1})
		if err != nil {
			t.Fatal(err)
		}
		broken.Close()
		bw := NewWorkspaceFromParts("acme", broken, []MemberParts{
			{Slug: "alpha", StorageSchema: memberSchema("alpha"), DB: dbs["alpha"]},
		}, fixedEmbedder{})
		p, text := wsCall[SearchKnowledgePayload](t, bw, "alpha", "search_knowledge", map[string]any{"query": "rounding"})
		if !hasTitle(p, alphaTitle) {
			t.Fatalf("member hits dropped: %s", knowledgeTitles(p))
		}
		if len(p.Scope.Skipped) != 1 || p.Scope.Skipped[0].Repo != "workspace" ||
			!strings.HasPrefix(p.Scope.Skipped[0].Reason, "error: ") {
			t.Fatalf("skipped = %+v, want the workspace catalog with an error reason", p.Scope.Skipped)
		}
		if !strings.Contains(text, "workspace (error: ") {
			t.Fatalf("text lacks the catalog skip:\n%s", text)
		}
		// Nothing else to return: the catalog failure is the tool error.
		gone := NewWorkspaceFromParts("acme", broken, []MemberParts{
			{Slug: "omega", StorageSchema: memberSchema("omega"), NotReady: "missing"},
		}, fixedEmbedder{})
		res := wsRaw(t, gone, "omega", "search_knowledge", map[string]any{"query": "x"})
		if !res.IsError || !strings.Contains(resultText(res), "search_knowledge: workspace knowledge: ") {
			t.Fatalf("all sources failed: %q", resultText(res))
		}
	})

	t.Run("workspace dedup and argument errors", func(t *testing.T) {
		again := save("beta", map[string]any{"title": wsTitle, "scope": "workspace"})
		if !again.Deduped || again.ID != ws.ID || again.KnowledgeScope != "workspace" {
			t.Fatalf("workspace retry = %+v", again)
		}
		for _, c := range []struct {
			home string
			args map[string]any
			want string
		}{
			{"", map[string]any{}, "save_knowledge: name the owning member with repo"},
			{"alpha", map[string]any{"repo": "*"}, `save_knowledge: repo "*" is not allowed`},
			{"alpha", map[string]any{"scope": "team"}, `save_knowledge: scope must be "repo" or "workspace"`},
			{"alpha", map[string]any{"repo": "omega"}, `repo "omega" is not available (missing)`},
		} {
			args := map[string]any{"category": "lesson", "title": "t", "body": "b"}
			for k, v := range c.args {
				args[k] = v
			}
			res := wsRaw(t, w, c.home, "save_knowledge", args)
			if !res.IsError || !strings.Contains(resultText(res), c.want) {
				t.Errorf("home %q args %v: %q, want %q", c.home, c.args, resultText(res), c.want)
			}
		}
		// A workspace save from the no-home endpoint needs no repo.
		p := save("", map[string]any{"title": "no-home workspace entry", "scope": "workspace"})
		if p.KnowledgeScope != "workspace" || p.ID == 0 {
			t.Fatalf("no-home workspace save = %+v", p)
		}
	})

	// Last: it disables the anchor table.
	t.Run("a failed anchor write is an unresolved anchor, not a failed save", func(t *testing.T) {
		if _, err := catalog.Pool.Exec(ctx, `ALTER TABLE knowledge_member_anchors RENAME TO knowledge_member_anchors_off`); err != nil {
			t.Fatal(err)
		}
		defer func() {
			_, _ = catalog.Pool.Exec(ctx, `ALTER TABLE knowledge_member_anchors_off RENAME TO knowledge_member_anchors`)
		}()
		p := save("alpha", map[string]any{
			"title": "anchor write fails", "scope": "workspace",
			"anchors": []any{map[string]any{"type": "symbol", "ref": "Charge", "repo": "beta"}},
		})
		if p.ID == 0 || p.AnchorsResolved != 0 || len(p.AnchorsUnresolved) != 1 ||
			!strings.Contains(p.AnchorsUnresolved[0], "symbol:Charge (error storing anchor for beta: ") {
			t.Fatalf("save = %+v", p)
		}
	})
}
