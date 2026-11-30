//go:build integration

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/datastore"
	"github.com/hman-pro/projectlens/internal/indexer"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/migrations"
)

// get_data_context tests (spec 003 T013). The fixture's members are indexed
// through the real indexer with the fixture's data declaration, each into
// its own throwaway schema (dropped afterwards), and served as workspaces.

const dataFixture = "../../testdata/data-workspace"

// scratchMemberDB migrates a fresh schema and returns a pool scoped to it.
func scratchMemberDB(t *testing.T, prefix string) *storage.DB {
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
	schema := fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(schema)+" CASCADE")
		root.Close()
	})
	if err := root.MigrateInSchema(ctx, migrations.FS, schema); err != nil {
		t.Fatalf("migrate %s: %v", schema, err)
	}
	db, err := storage.ConnectScoped(ctx, url, schema, storage.PoolOptions{MaxConns: 2})
	if err != nil {
		t.Fatalf("connect scoped %s: %v", schema, err)
	}
	t.Cleanup(db.Close)
	return db
}

// indexDataMember indexes one fixture member with the fixture declaration.
func indexDataMember(t *testing.T, slug string) *storage.DB {
	t.Helper()
	db, _ := indexDataMemberWith(t, slug, nil)
	return db
}

// indexDataMemberWith is indexDataMember after amend edited the fixture
// declaration (nil leaves it alone); it also returns that declaration.
func indexDataMemberWith(t *testing.T, slug string, amend func(*config.DataDeclaration)) (*storage.DB, *config.DataDeclaration) {
	t.Helper()
	cfg, err := config.Load(filepath.Join(dataFixture, "index.yaml"))
	if err != nil {
		t.Fatalf("load fixture config: %v", err)
	}
	if amend != nil {
		amend(cfg.Datastore.Data)
	}
	compiled, err := dataaccess.Compile(cfg.Datastore.Data, cfg.Resolution.AmbiguityCap)
	if err != nil {
		t.Fatalf("compile declaration: %v", err)
	}
	db := scratchMemberDB(t, "dc_"+strings.ReplaceAll(slug, "-", "_"))
	repo := copyFixtureRepo(t, filepath.Join(dataFixture, slug))
	opts := indexer.Options{Data: compiled, AmbiguityCap: cfg.Resolution.AmbiguityCap}
	if _, err := indexer.New(db, nil, nil, repo, classifier.DefaultConfig(), opts).Run(context.Background(), true); err != nil {
		t.Fatalf("index %s: %v", slug, err)
	}
	return db, cfg.Datastore.Data
}

func dataWorkspace(dbs map[string]*storage.DB, slugs ...string) *Workspace {
	var parts []MemberParts
	for _, s := range slugs {
		parts = append(parts, MemberParts{Slug: s, StorageSchema: s, DB: dbs[s]})
	}
	return NewWorkspaceFromParts("shop", nil, parts, nil)
}

// lineRows renders a repo's lines as comparable strings.
func lineRows(lines []DataLine) []string {
	out := []string{}
	for _, l := range lines {
		s := fmt.Sprintf("%s %s %s %s:%d", l.Direction, l.ConfidenceClass, l.Symbol, l.FilePath, l.Line)
		if l.Via != "" {
			s += fmt.Sprintf(" via=%s hops=%d", l.Via, l.Hops)
		}
		if len(l.CandidateDatabases) > 0 {
			s += " candidates=" + strings.Join(l.CandidateDatabases, ",")
		}
		out = append(out, s)
	}
	return out
}

type repoWant struct {
	repo                   string
	readers, writers, refs int
	lines, refLines        []string
}

func checkRepos(t *testing.T, got []RepoDataAccess, want []repoWant) {
	t.Helper()
	if len(got) != len(want) {
		var names []string
		for _, r := range got {
			names = append(names, r.Repo)
		}
		t.Fatalf("repos = %v, want %d", names, len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.Repo != w.repo || g.Readers != w.readers || g.Writers != w.writers || g.References != w.refs {
			t.Errorf("repo %d = %s readers %d writers %d references %d, want %s %d %d %d",
				i, g.Repo, g.Readers, g.Writers, g.References, w.repo, w.readers, w.writers, w.refs)
		}
		if w.lines == nil {
			w.lines = []string{}
		}
		if w.refLines == nil {
			w.refLines = []string{}
		}
		if rows := lineRows(g.Lines); !reflect.DeepEqual(rows, w.lines) {
			t.Errorf("%s lines:\n  got:  %s\n  want: %s", w.repo, strings.Join(rows, "\n        "), strings.Join(w.lines, "\n        "))
		}
		if rows := lineRows(g.ReferenceLines); !reflect.DeepEqual(rows, w.refLines) {
			t.Errorf("%s reference lines:\n  got:  %s\n  want: %s", w.repo, strings.Join(rows, "\n        "), strings.Join(w.refLines, "\n        "))
		}
	}
}

func TestIntegration_GetDataContext(t *testing.T) {
	dbs := map[string]*storage.DB{}
	for _, slug := range []string{"shop-lib", "orders-svc", "billing-svc"} {
		dbs[slug] = indexDataMember(t, slug)
	}
	all := dataWorkspace(dbs, "billing-svc", "orders-svc", "shop-lib")

	t.Run("users in main: every reader and writer across members", func(t *testing.T) {
		p, text := wsCall[DataContextPayload](t, all, "", "get_data_context", map[string]any{"name": "users", "database": "main"})
		if p.NotFound || p.Ambiguous || p.Name != "users" || p.Kind != "cosmos" || p.Database != "main" ||
			p.Truncated || len(p.Columns) != 0 || len(p.Unresolved) != 0 || p.UnresolvedCount != 0 {
			t.Fatalf("payload head = %+v", p)
		}
		checkRepos(t, p.Repos, []repoWant{
			{repo: "billing-svc", readers: 3, writers: 1, lines: []string{
				"write extracted SharedRecords.SaveUserAsync Data/SharedRecords.cs:21",
				"read extracted UserReader.All Users/UserReader.cs:20",
				"read extracted UserReader.Fresh Users/UserReader.cs:25",
				"read ambiguous UserReader.Raw Users/UserReader.cs:29 candidates=archive,main",
			}},
			{repo: "orders-svc", readers: 3, lines: []string{
				"read extracted get_user src/orders_svc/users_api.py:9",
				"read extracted read_user src/orders_svc/users_api.py:15",
				"read ambiguous search_users src/orders_svc/users_api.py:20 candidates=archive,main",
			}},
			{repo: "shop-lib", readers: 6, writers: 3, lines: []string{
				"read ambiguous read_user_raw src/shop_lib/admin.py:9 candidates=archive,main",
				"write extracted  src/shop_lib/admin.py:28",
				"read extracted MainDb.find_user src/shop_lib/db.py:46",
				"read inferred MainDb.load_profile src/shop_lib/db.py:49 via=MainDb.find_user hops=1",
				"read inferred MainDb.load_account src/shop_lib/db.py:52 via=MainDb.find_user hops=2",
				"read inferred MainDb.load_summary src/shop_lib/db.py:55 via=MainDb.find_user hops=3",
				"write extracted MainDb.save_user src/shop_lib/db.py:61",
				"both extracted MainDb.merge_user src/shop_lib/db.py:64",
			}},
		})
		for _, r := range p.Repos {
			for _, l := range r.Lines {
				if l.Provenance != "data_access" || (l.Symbol != "" && (l.ScipSymbol == "" || l.Kind == "")) {
					t.Errorf("%s line %+v lacks provenance, scip_symbol or kind", r.Repo, l)
				}
			}
		}
		if p.Trust == nil || p.Trust.WorstClass != "ambiguous" {
			t.Errorf("trust = %+v, want ambiguous", p.Trust)
		}
		if p.Scope == nil || p.Scope.Requested != "*" || strings.Join(p.Scope.Members, ",") != "billing-svc,orders-svc,shop-lib" ||
			len(p.Scope.Skipped) != 0 || p.Scope.Truncated {
			t.Errorf("scope = %+v", p.Scope)
		}
		for _, want := range []string{"cosmos", "main", "users",
			"  read  extracted  MainDb.find_user  src/shop_lib/db.py:46", "orders-svc"} {
			if !strings.Contains(text, want) {
				t.Errorf("text lacks %q:\n%s", want, text)
			}
		}
	})

	t.Run("users alone answers main: archive is reached only by ambiguous lines", func(t *testing.T) {
		bare, _ := wsCall[DataContextPayload](t, all, "", "get_data_context", map[string]any{"name": "users"})
		withDB, _ := wsCall[DataContextPayload](t, all, "", "get_data_context", map[string]any{"name": "users", "database": "main"})
		if bare.Ambiguous || bare.NotFound || bare.Kind != "cosmos" || bare.Database != "main" {
			t.Fatalf("users = %+v, want the main answer", bare)
		}
		if !reflect.DeepEqual(bare.Repos, withDB.Repos) {
			t.Errorf("users without database differs from users/main:\n  %+v\n  %+v", bare.Repos, withDB.Repos)
		}
		// Only ambiguous lines reach archive: naming it still answers.
		p, _ := wsCall[DataContextPayload](t, all, "", "get_data_context", map[string]any{"name": "users", "database": "archive"})
		if p.Ambiguous || p.Database != "archive" || len(p.Repos) != 3 {
			t.Errorf("users/archive = %+v, want the ambiguous lines of three repos", p)
		}
	})

	t.Run("invoices in main: references are their own group", func(t *testing.T) {
		p, text := wsCall[DataContextPayload](t, all, "", "get_data_context", map[string]any{"name": "invoices", "database": "main", "kind": "cosmos"})
		checkRepos(t, p.Repos, []repoWant{
			{repo: "billing-svc", writers: 1, refs: 1,
				lines:    []string{"write extracted SharedRecords.DeleteInvoiceAsync Data/SharedRecords.cs:24"},
				refLines: []string{"reference ambiguous UserReader.Trace Users/UserReader.cs:32 candidates=archive,main"}},
			{repo: "orders-svc", refs: 1,
				refLines: []string{"reference ambiguous log_invoice_container src/orders_svc/users_api.py:24 candidates=archive,main"}},
			{repo: "shop-lib", readers: 1, refs: 1,
				lines:    []string{"read extracted MainDb.list_invoices src/shop_lib/db.py:70"},
				refLines: []string{"reference extracted MainDb.describe src/shop_lib/db.py:79"}},
		})
		if !strings.Contains(text, "References") {
			t.Errorf("text lacks a References sub-list:\n%s", text)
		}
	})

	t.Run("groups without a database is ambiguous", func(t *testing.T) {
		p, _ := wsCall[DataContextPayload](t, all, "", "get_data_context", map[string]any{"name": "groups"})
		want := []DataCandidate{{Kind: "cosmos", Database: "archive"}, {Kind: "cosmos", Database: "main"}}
		if !p.Ambiguous || p.NotFound || !reflect.DeepEqual(p.Candidates, want) || p.Repos != nil || p.Trust != nil {
			t.Fatalf("payload = %+v, want ambiguous over %v with no lines", p, want)
		}
		// The database filter narrows it.
		p, _ = wsCall[DataContextPayload](t, all, "", "get_data_context", map[string]any{"name": "groups", "database": "archive"})
		if p.Ambiguous || p.Database != "archive" {
			t.Fatalf("groups/archive = %+v", p)
		}
		checkRepos(t, p.Repos, []repoWant{
			{repo: "orders-svc", readers: 1, lines: []string{"read extracted archived_group_count src/orders_svc/reports.py:9"}},
			{repo: "shop-lib", readers: 2, refs: 1,
				lines: []string{
					"read extracted ArchiveDb.count_groups src/shop_lib/db.py:17",
					"read extracted MainDb.list_archived_groups src/shop_lib/db.py:76",
				},
				refLines: []string{"reference ambiguous reset_group_keys src/shop_lib/admin.py:18 candidates=archive,main"}},
		})
	})

	t.Run("an unknown database is database ''", func(t *testing.T) {
		p, _ := wsCall[DataContextPayload](t, all, "", "get_data_context", map[string]any{"name": "orders"})
		if p.Ambiguous || p.NotFound || p.Kind != "docstore" || p.Database != "" {
			t.Fatalf("orders = %+v", p)
		}
		checkRepos(t, p.Repos, []repoWant{{repo: "orders-svc", readers: 1, writers: 1, lines: []string{
			"read ambiguous find_order src/orders_svc/reports.py:14",
			"write ambiguous save_order src/orders_svc/reports.py:19",
		}}})
	})

	t.Run("repo limits the accesses; catalog values still come from every member", func(t *testing.T) {
		p, _ := wsCall[DataContextPayload](t, all, "shop-lib", "get_data_context", map[string]any{"name": "users", "database": "main", "repo": "orders-svc"})
		if p.Scope == nil || p.Scope.Requested != "orders-svc" {
			t.Fatalf("scope = %+v", p.Scope)
		}
		checkRepos(t, p.Repos, []repoWant{{repo: "orders-svc", readers: 3, lines: []string{
			"read extracted get_user src/orders_svc/users_api.py:9",
			"read extracted read_user src/orders_svc/users_api.py:15",
			"read ambiguous search_users src/orders_svc/users_api.py:20 candidates=archive,main",
		}}})
		if p.UnresolvedCount != 0 {
			t.Errorf("unresolved = %+v, want none: shop-lib defines the catalog", p.Unresolved)
		}
		// A home endpoint still asks every member by default.
		p, _ = wsCall[DataContextPayload](t, all, "shop-lib", "get_data_context", map[string]any{"name": "users", "database": "main"})
		if p.Scope.Requested != "*" || len(p.Repos) != 3 {
			t.Errorf("home default scope = %+v with %d repos, want * and 3", p.Scope, len(p.Repos))
		}
	})

	t.Run("a catalog member with no value in any member is unresolved", func(t *testing.T) {
		w := dataWorkspace(dbs, "billing-svc", "orders-svc")
		p, text := wsCall[DataContextPayload](t, w, "", "get_data_context", map[string]any{"name": "users", "database": "main"})
		if len(p.Repos) != 1 || p.Repos[0].Repo != "billing-svc" {
			t.Fatalf("repos = %+v, want billing-svc only", p.Repos)
		}
		const cat = "shop_lib.catalog.Containers"
		want := []UnresolvedAccess{
			{Repo: "orders-svc", Catalog: cat, Member: "groups", FilePath: "src/orders_svc/reports.py", Line: 9},
			{Repo: "orders-svc", Catalog: cat, Member: "users", FilePath: "src/orders_svc/users_api.py", Line: 9},
			{Repo: "orders-svc", Catalog: cat, Member: "users", FilePath: "src/orders_svc/users_api.py", Line: 15},
			{Repo: "orders-svc", Catalog: cat, Member: "users", FilePath: "src/orders_svc/users_api.py", Line: 20},
			{Repo: "orders-svc", Catalog: cat, Member: "invoices", FilePath: "src/orders_svc/users_api.py", Line: 24},
		}
		if !reflect.DeepEqual(p.Unresolved, want) || p.UnresolvedCount != len(want) {
			t.Errorf("unresolved = %+v (count %d)\nwant %+v", p.Unresolved, p.UnresolvedCount, want)
		}
		if !strings.Contains(text, "Unresolved") {
			t.Errorf("text lacks the unresolved list:\n%s", text)
		}
	})

	t.Run("not found", func(t *testing.T) {
		res := wsRaw(t, all, "", "get_data_context", map[string]any{"name": "nope"})
		if res.IsError {
			t.Fatalf("tool error: %s", resultText(res))
		}
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var keys map[string]any
		if err := json.Unmarshal(raw, &keys); err != nil {
			t.Fatal(err)
		}
		var got []string
		for k := range keys {
			got = append(got, k)
		}
		sort.Strings(got)
		if want := "ambiguous,database,kind,name,not_found,scope,truncated"; strings.Join(got, ",") != want || keys["not_found"] != true {
			t.Errorf("not-found payload %s, want keys %s", raw, want)
		}
		if !strings.Contains(resultText(res), "lens index-datastore") {
			t.Errorf("not-found text lacks the indexing hint: %s", resultText(res))
		}
	})

	t.Run("missing argument and unknown repo are tool errors", func(t *testing.T) {
		if res := wsRaw(t, all, "", "get_data_context", map[string]any{}); !res.IsError {
			t.Errorf("no name: %s", resultText(res))
		}
		if res := wsRaw(t, all, "", "get_data_context", map[string]any{"name": "users", "repo": "nope"}); !res.IsError {
			t.Errorf("unknown repo: %s", resultText(res))
		}
	})
}

// TestIntegration_GetDataContext_SQLTable (FR-015): a migration table
// answers with the columns and the readers and writers the SQL scanner
// recorded, exactly those get_table_context listed.
func TestIntegration_GetDataContext_SQLTable(t *testing.T) {
	db := scratchMemberDB(t, "dc_sql")
	ctx := context.Background()
	repo := copySmokeRepo(t)
	if _, err := indexer.New(db, nil, nil, repo, classifier.DefaultConfig(), indexer.Options{}).Run(ctx, true); err != nil {
		t.Fatalf("index smoke repo: %v", err)
	}
	if _, err := datastore.IndexDatastore(ctx, db, repo, datastore.Config{
		Engines:      []datastore.EngineConfig{{Name: "postgres", MigrationPaths: []string{"migrations/*.up.sql"}}},
		SQLScanPaths: []string{"**/*.go"},
	}); err != nil {
		t.Fatalf("index datastore: %v", err)
	}

	// What get_table_context read: the table and its scanner edges.
	table, err := db.GetDatastoreTableByName(ctx, "widgets", "postgres")
	if err != nil || table == nil {
		t.Fatalf("widgets table = %v, %v", table, err)
	}
	var want []string
	for dir, edge := range map[string]string{"read": "reads_table", "write": "writes_table"} {
		edges, err := db.GetEdgesTargetingDatastoreTable(ctx, table.ID, edge)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range edges {
			want = append(want, fmt.Sprintf("%s %s %s %s:%d %s", dir, e.ConfidenceClass, e.ScipSymbol, e.FilePath, e.LineStart, e.Provenance))
		}
	}
	sort.Strings(want)
	if len(want) < 2 {
		t.Fatalf("setup: scanner recorded %v, want a reader and a writer", want)
	}

	w := NewWorkspaceFromParts("smoke", nil, []MemberParts{{Slug: "smoke", StorageSchema: "smoke", DB: db}}, nil)
	for _, name := range []string{"widgets", "public.widgets"} {
		p, _ := wsCall[DataContextPayload](t, w, "", "get_data_context", map[string]any{"name": name})
		if name == "public.widgets" {
			// Today's match: the stored name, or a schema-qualified suffix;
			// a qualified query does not match a bare stored name.
			if !p.NotFound {
				t.Errorf("public.widgets = %+v, want not_found (stored bare)", p)
			}
			continue
		}
		if p.NotFound || p.Ambiguous || p.Kind != "postgres" || p.Database != "" || p.Name != "widgets" {
			t.Fatalf("widgets = %+v", p)
		}
		hasPK := false
		for _, c := range p.Columns {
			if c.Name == "id" && c.IsPrimaryKey {
				hasPK = true
			}
		}
		if !hasPK {
			t.Errorf("columns = %+v, want primary key id", p.Columns)
		}
		var got []string
		for _, r := range p.Repos {
			for _, l := range r.Lines {
				if l.Direction == "both" {
					got = append(got, fmt.Sprintf("read %s %s %s:%d %s", l.ConfidenceClass, l.ScipSymbol, l.FilePath, l.Line, l.Provenance),
						fmt.Sprintf("write %s %s %s:%d %s", l.ConfidenceClass, l.ScipSymbol, l.FilePath, l.Line, l.Provenance))
					continue
				}
				got = append(got, fmt.Sprintf("%s %s %s %s:%d %s", l.Direction, l.ConfidenceClass, l.ScipSymbol, l.FilePath, l.Line, l.Provenance))
			}
		}
		sort.Strings(got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("widgets lines:\n  got:  %v\n  want: %v", got, want)
		}
	}
}

// index_status (spec 003 T017): member data blocks come from the run
// metrics and match the stored edges; a declared catalog no member defines is
// listed as unmatched; nothing else is.
func TestIntegration_IndexStatusData(t *testing.T) {
	slugs := []string{"billing-svc", "orders-svc", "shop-lib"}
	statusOf := func(extra bool) (IndexStatusPayload, map[string]*storage.DB) {
		dbs := map[string]*storage.DB{}
		var decl *config.DataDeclaration
		for _, slug := range slugs {
			var amend func(*config.DataDeclaration)
			if extra {
				amend = func(d *config.DataDeclaration) {
					d.Catalogs = append(d.Catalogs, config.DataCatalog{Language: "python", Class: "shop_lib.catalog.Nowhere", Kind: "cosmos"})
				}
			}
			dbs[slug], decl = indexDataMemberWith(t, slug, amend)
		}
		w := dataWorkspace(dbs, slugs...)
		w.data = decl
		p, _ := wsCall[IndexStatusPayload](t, w, "", "index_status", nil)
		return p, dbs
	}

	base, _ := statusOf(false)
	p, dbs := statusOf(true)

	if len(p.Members) != 3 {
		t.Fatalf("members = %+v", p.Members)
	}
	total := 0
	for _, m := range p.Members {
		if m.State != "ready" || m.Data == nil {
			t.Fatalf("member %s = %+v", m.Repo, m)
		}
		var edges, refs int
		for _, q := range []struct {
			dst *int
			sql string
		}{
			{&edges, `SELECT count(*) FROM edges WHERE provenance = 'data_access'`},
			{&refs, `SELECT count(*) FROM edges WHERE provenance = 'data_access' AND edge_type = 'references_table'`},
		} {
			if err := dbs[m.Repo].Pool.QueryRow(context.Background(), q.sql).Scan(q.dst); err != nil {
				t.Fatal(err)
			}
		}
		d := m.Data
		if d.Accesses != edges || d.References != refs || d.Extracted+d.Inferred+d.Ambiguous != edges {
			t.Errorf("%s data = %+v, stored edges %d (references %d)", m.Repo, *d, edges, refs)
		}
		total += d.Accesses
	}
	if total == 0 {
		t.Fatal("fixture recorded no accesses")
	}

	if p.DataDeclarationsUnmatched == nil {
		t.Fatal("every member is indexed: unmatched must be computed")
	}
	// (An empty baseline is omitted by omitempty, so only the extra shows.)
	// The undefined catalog is the last catalog, so it shifts no other index
	// in the id list's catalogs section; it is the one addition.
	var added []string
	have := map[string]bool{}
	for _, id := range base.DataDeclarationsUnmatched {
		have[id] = true
	}
	for _, id := range p.DataDeclarationsUnmatched {
		if !have[id] {
			added = append(added, id)
		}
	}
	if len(added) != 1 || !strings.HasSuffix(added[0], " shop_lib.catalog.Nowhere") || !strings.HasPrefix(added[0], "catalogs[") {
		t.Fatalf("added unmatched = %v (base %v, got %v)", added, base.DataDeclarationsUnmatched, p.DataDeclarationsUnmatched)
	}
}
