//go:build integration

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/dataexpect"
	"github.com/hman-pro/projectlens/internal/datastore"
	"github.com/hman-pro/projectlens/internal/indexer"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// get_data_context tests (spec 003 T013). The fixture's members are indexed
// through the real indexer with the fixture's data declaration, each into
// its own throwaway schema (dropped afterwards), and served as workspaces.

const dataFixture = "../../testdata/data-workspace"

func indexDataMember(t *testing.T, slug string) *storage.DB {
	t.Helper()
	db, _ := indexDataMemberWith(t, slug, nil)
	return db
}

// indexDataMemberWith is indexDataMember after amend edited the fixture
// declaration (nil leaves it alone); it also returns that declaration.
func indexDataMemberWith(t *testing.T, slug string, amend func(*config.DataDeclaration)) (*storage.DB, *config.DataDeclaration) {
	t.Helper()
	opts, decl := dataIndexOptions(t, amend)
	db := testdb.Scratch(t, "dc_"+strings.ReplaceAll(slug, "-", "_"))
	indexDataRepo(t, db, copyFixtureRepo(t, filepath.Join(dataFixture, slug)), opts)
	return db, decl
}

// dataIndexOptions compiles the fixture's data declaration (after amend,
// when not nil) into indexer options.
func dataIndexOptions(t *testing.T, amend func(*config.DataDeclaration)) (indexer.Options, *config.DataDeclaration) {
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
	return indexer.Options{Data: compiled, AmbiguityCap: cfg.Resolution.AmbiguityCap}, cfg.Datastore.Data
}

// indexDataRepo runs a full code index of repo into db.
func indexDataRepo(t *testing.T, db *storage.DB, repo string, opts indexer.Options) {
	t.Helper()
	if _, err := indexer.New(db, nil, nil, repo, classifier.DefaultConfig(), opts).Run(context.Background(), true); err != nil {
		t.Fatalf("index %s: %v", repo, err)
	}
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
		if len(l.ForClasses) > 0 {
			s += " for=" + strings.Join(l.ForClasses, ",")
		}
		out = append(out, s)
	}
	return out
}

// repoWant is one repo of a spec 003 answer: its counts (which include
// the lines consumers get through helpers in other projects, spec 004)
// and its lines with no such link; TestIntegration_GetDataContext_Links
// checks the linked ones.
type repoWant struct {
	repo                   string
	readers, writers, refs int
	lines, refLines        []string
}

// ownLines drops the lines linked across projects (via_repo set).
func ownLines(lines []DataLine) []DataLine {
	out := []DataLine{}
	for _, l := range lines {
		if l.ViaRepo == "" {
			out = append(out, l)
		}
	}
	return out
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
		if rows := lineRows(ownLines(g.Lines)); !reflect.DeepEqual(rows, w.lines) {
			t.Errorf("%s lines:\n  got:  %s\n  want: %s", w.repo, strings.Join(rows, "\n        "), strings.Join(w.lines, "\n        "))
		}
		if rows := lineRows(ownLines(g.ReferenceLines)); !reflect.DeepEqual(rows, w.refLines) {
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
			{repo: "orders-svc", readers: 17, writers: 9, lines: []string{ // 12 readers and 9 writers through shop-lib
				"read extracted user_with_direct_read src/orders_svc/consumers.py:125",
				"read extracted get_user src/orders_svc/users_api.py:9",
				"read extracted read_user src/orders_svc/users_api.py:15",
				"read ambiguous search_users src/orders_svc/users_api.py:20 candidates=archive,main",
				"read extracted get_user_by_value src/orders_svc/users_api.py:30",
			}},
			{repo: "shop-lib", readers: 7, writers: 3, lines: []string{
				"read ambiguous read_user_raw src/shop_lib/admin.py:9 candidates=archive,main",
				"write extracted  src/shop_lib/admin.py:28",
				"read extracted MainDb.find_user src/shop_lib/db.py:46",
				"read inferred MainDb.load_profile src/shop_lib/db.py:49 via=MainDb.find_user hops=1",
				"read inferred MainDb.load_account src/shop_lib/db.py:52 via=MainDb.find_user hops=2",
				"read inferred MainDb.load_summary src/shop_lib/db.py:55 via=MainDb.find_user hops=3",
				"write extracted MainDb.save_user src/shop_lib/db.py:61",
				"both extracted MainDb.merge_user src/shop_lib/db.py:64",
				"read extracted find_user_by_email src/shop_lib/db.py:86",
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
			{repo: "orders-svc", readers: 2, refs: 1, // the readers are invoices_of and invoices_typed, through shop-lib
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
			{repo: "orders-svc", readers: 2, lines: []string{"read extracted archived_group_count src/orders_svc/reports.py:9"}}, // + one through shop-lib
			{repo: "shop-lib", readers: 3, refs: 1,
				lines: []string{
					"read extracted ArchiveDb.count_groups src/shop_lib/db.py:17",
					"read extracted MainDb.list_archived_groups src/shop_lib/db.py:76",
					"read extracted ArchivedGroupStore.group_count src/shop_lib/groups.py:16",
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
		checkRepos(t, p.Repos, []repoWant{{repo: "orders-svc", readers: 17, writers: 9, lines: []string{
			"read extracted user_with_direct_read src/orders_svc/consumers.py:125",
			"read extracted get_user src/orders_svc/users_api.py:9",
			"read extracted read_user src/orders_svc/users_api.py:15",
			"read ambiguous search_users src/orders_svc/users_api.py:20 candidates=archive,main",
			"read extracted get_user_by_value src/orders_svc/users_api.py:30",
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
			{Repo: "orders-svc", Catalog: cat, Member: "users", FilePath: "src/orders_svc/consumers.py", Line: 125},
			{Repo: "orders-svc", Catalog: cat, Member: "groups", FilePath: "src/orders_svc/reports.py", Line: 9},
			{Repo: "orders-svc", Catalog: cat, Member: "users", FilePath: "src/orders_svc/users_api.py", Line: 9},
			{Repo: "orders-svc", Catalog: cat, Member: "users", FilePath: "src/orders_svc/users_api.py", Line: 15},
			{Repo: "orders-svc", Catalog: cat, Member: "users", FilePath: "src/orders_svc/users_api.py", Line: 20},
			{Repo: "orders-svc", Catalog: cat, Member: "invoices", FilePath: "src/orders_svc/users_api.py", Line: 24},
			{Repo: "orders-svc", Catalog: cat, Member: "users", FilePath: "src/orders_svc/users_api.py", Line: 30},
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
	db := testdb.Scratch(t, "dc_sql")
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
	slugs := []string{"billing-svc", "orders-svc", "records-lib", "shop-lib"}
	statusOf := func(extra bool) (IndexStatusPayload, map[string]*storage.DB, *Workspace) {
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
		return p, dbs, w
	}

	base, _, baseWS := statusOf(false)
	p, dbs, w := statusOf(true)

	// Judged, nothing unmatched: an empty array, not an absent key.
	res := wsRaw(t, baseWS, "", "index_status", nil)
	if raw, _ := json.Marshal(res.StructuredContent); !strings.Contains(string(raw), `"data_declarations_unmatched":[]`) {
		t.Errorf("all matched: payload lacks an empty unmatched list: %s", raw)
	}
	// A member endpoint still judges over every member (I6).
	scoped, _ := wsCall[IndexStatusPayload](t, w, "orders-svc", "index_status", nil)
	if len(scoped.Members) != 1 || !reflect.DeepEqual(scoped.DataDeclarationsUnmatched, p.DataDeclarationsUnmatched) {
		t.Errorf("member scope: %d members, unmatched %v; want 1 and %v", len(scoped.Members), scoped.DataDeclarationsUnmatched, p.DataDeclarationsUnmatched)
	}

	if len(p.Members) != len(slugs) {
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

// symbolData calls get_symbol_context for name in repo and returns data_access.
func symbolData(t *testing.T, w *Workspace, repo, name string) ([]DataAccessHit, string) {
	t.Helper()
	p, text := wsCall[SymbolContextPayload](t, w, "", "get_symbol_context", map[string]any{"name": name, "repo": repo})
	if p.NotFound || p.Ambiguous {
		t.Fatalf("get_symbol_context %s: %+v", name, p)
	}
	return p.DataAccess, text
}

func hitRows(hits []DataAccessHit) []string {
	out := []string{}
	for _, h := range hits {
		s := fmt.Sprintf("%s %s %s/%s/%s:%d %s", h.Direction, h.Kind, h.Database, h.Name, h.Provenance, h.Line, h.ConfidenceClass)
		if h.Via != "" {
			s += " via=" + h.Via
		}
		if len(h.CandidateDatabases) > 0 {
			s += " candidates=" + strings.Join(h.CandidateDatabases, ",")
		}
		if h.Catalog != "" {
			s += " unresolved=" + h.Catalog + "." + h.Member
		}
		out = append(out, s)
	}
	return out
}

// T019 / spec 003 US3: get_symbol_context carries the symbol's data access.
func TestIntegration_GetSymbolContext_DataAccess(t *testing.T) {
	dbs := map[string]*storage.DB{}
	for _, slug := range []string{"shop-lib", "orders-svc", "billing-svc"} {
		dbs[slug] = indexDataMember(t, slug)
	}
	all := dataWorkspace(dbs, "billing-svc", "orders-svc", "shop-lib")

	check := func(t *testing.T, repo, name string, want ...string) {
		t.Helper()
		hits, _ := symbolData(t, all, repo, name)
		if got := hitRows(hits); len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
			t.Errorf("%s data_access:\n  got:  %v\n  want: %v", name, got, want)
		}
	}

	t.Run("C# writer: the catalog lives in another member", func(t *testing.T) {
		check(t, "billing-svc", "SaveUserAsync", "write cosmos main/users/data_access:21 extracted")
	})
	t.Run("helper of a helper is inferred with via", func(t *testing.T) {
		check(t, "shop-lib", "load_account", "read cosmos main/users/data_access:52 inferred via=MainDb.find_user")
	})
	t.Run("read and write of one container is both", func(t *testing.T) {
		check(t, "shop-lib", "merge_user", "both cosmos main/users/data_access:64 extracted")
	})
	t.Run("an ambiguous edge is one hit with its candidates", func(t *testing.T) {
		check(t, "shop-lib", "read_user_raw", "read cosmos /users/data_access:9 ambiguous candidates=archive,main")
	})
	t.Run("a reference is its own direction", func(t *testing.T) {
		check(t, "shop-lib", "describe", "reference cosmos main/invoices/data_access:79 extracted")
	})
	t.Run("a symbol with no data edge has no data_access key", func(t *testing.T) {
		check(t, "shop-lib", "load_report")
		res := wsRaw(t, all, "", "get_symbol_context", map[string]any{"name": "load_report", "repo": "shop-lib"})
		raw, _ := json.Marshal(res.StructuredContent)
		if strings.Contains(string(raw), "data_access") {
			t.Errorf("payload has data_access: %s", raw)
		}
	})
	t.Run("text lists the access", func(t *testing.T) {
		_, text := symbolData(t, all, "billing-svc", "SaveUserAsync")
		if !strings.Contains(text, "Data access:") || !strings.Contains(text, "cosmos users / main") {
			t.Errorf("text lacks the data access section:\n%s", text)
		}
	})
	t.Run("a catalog member no member defines is unresolved", func(t *testing.T) {
		w := dataWorkspace(dbs, "billing-svc", "orders-svc")
		hits, _ := symbolData(t, w, "orders-svc", "get_user")
		if len(hits) != 1 || hits[0].Name != "" || hits[0].Catalog != "shop_lib.catalog.Containers" || hits[0].Member != "users" {
			t.Errorf("hits = %+v, want one unresolved users access", hits)
		}
	})
}

// A Go symbol with SQL scanner edges gets its table reads and writes.
func TestIntegration_GetSymbolContext_DataAccess_SQLScanner(t *testing.T) {
	db := testdb.Scratch(t, "sc_sql")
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
	table, err := db.GetDatastoreTableByName(ctx, "widgets", "postgres")
	if err != nil || table == nil {
		t.Fatalf("widgets table = %v, %v", table, err)
	}
	w := NewWorkspaceFromParts("smoke", nil, []MemberParts{{Slug: "smoke", StorageSchema: "smoke", DB: db}}, nil)
	checked := 0
	for dir, edge := range map[string]string{"read": "reads_table", "write": "writes_table"} {
		edges, err := db.GetEdgesTargetingDatastoreTable(ctx, table.ID, edge)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range edges {
			p, _ := wsCall[SymbolContextPayload](t, w, "", "get_symbol_context", map[string]any{"scip_symbol": e.ScipSymbol})
			found := false
			for _, h := range p.DataAccess {
				if h.Kind == "postgres" && h.Name == "widgets" && h.Provenance == "sql_scanner" &&
					(h.Direction == dir || h.Direction == "both") {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: data_access = %+v, want a %s of widgets", e.ScipSymbol, p.DataAccess, dir)
			}
			checked++
		}
	}
	if checked < 2 {
		t.Fatalf("setup: only %d scanner edges", checked)
	}
}

type listRow struct {
	kind, database, name   string
	readers, writers, refs int
	repos                  string
}

func listRows(p DataListPayload) []listRow {
	var out []listRow
	for _, d := range p.Databases {
		for _, c := range d.Containers {
			out = append(out, listRow{d.Kind, d.Database, c.Name, c.Readers, c.Writers, c.References, strings.Join(c.Repos, ",")})
		}
	}
	return out
}

// T021 / spec 003 US4: list_data_containers.
func TestIntegration_ListDataContainers(t *testing.T) {
	dbs := map[string]*storage.DB{}
	for _, slug := range []string{"shop-lib", "orders-svc", "billing-svc"} {
		dbs[slug] = indexDataMember(t, slug)
	}
	all := dataWorkspace(dbs, "billing-svc", "orders-svc", "shop-lib")
	list, text := wsCall[DataListPayload](t, all, "", "list_data_containers", map[string]any{})

	byKey := map[string]listRow{}
	for _, r := range listRows(list) {
		byKey[r.kind+"/"+r.database+"/"+r.name] = r
	}
	if list.UnresolvedCount != 0 || list.Scope == nil || list.Scope.Requested != "*" {
		t.Errorf("unresolved %d scope %+v", list.UnresolvedCount, list.Scope)
	}

	t.Run("main and archive apart, sorted", func(t *testing.T) {
		for _, k := range []string{"cosmos/main/users", "cosmos/main/groups", "cosmos/archive/groups", "cosmos/main/invoices"} {
			if _, ok := byKey[k]; !ok {
				t.Errorf("missing %s in %v", k, listRows(list))
			}
		}
		rows := listRows(list)
		for i := 1; i < len(rows); i++ {
			a, b := rows[i-1], rows[i]
			if a.kind+"\x00"+a.database+"\x00"+a.name >= b.kind+"\x00"+b.database+"\x00"+b.name {
				t.Errorf("not sorted at %v, %v", a, b)
			}
		}
	})

	t.Run("counts equal get_data_context", func(t *testing.T) {
		for _, c := range []struct{ name, database string }{
			{"users", "main"}, {"users", "archive"}, {"groups", "main"}, {"groups", "archive"}, {"invoices", "main"},
		} {
			p, _ := wsCall[DataContextPayload](t, all, "", "get_data_context", map[string]any{"name": c.name, "database": c.database})
			// Full counts: linked consumers (spec 004) included on both sides.
			want := contextRow(p)
			if got := byKey["cosmos/"+c.database+"/"+c.name]; got != want {
				t.Errorf("%s/%s: list %+v, get_data_context %+v", c.database, c.name, got, want)
			}
		}
		// 15 readers and 4 writers of spec 003, plus orders-svc's consumers of
		// shop-lib's helpers (spec 004, and spec 005's declared types).
		if u := byKey["cosmos/main/users"]; u.readers != 27 || u.writers != 13 || u.repos != "billing-svc,orders-svc,shop-lib" {
			t.Errorf("users/main = %+v", u)
		}
	})

	t.Run("unknown database is database ''", func(t *testing.T) {
		if o, ok := byKey["docstore//orders"]; !ok || o.readers != 1 || o.writers != 1 || o.repos != "orders-svc" {
			t.Errorf("docstore orders = %+v (%v)", o, ok)
		}
	})

	t.Run("filters", func(t *testing.T) {
		p, _ := wsCall[DataListPayload](t, all, "", "list_data_containers", map[string]any{"kind": "cosmos", "database": "archive"})
		for _, r := range listRows(p) {
			if r.kind != "cosmos" || r.database != "archive" {
				t.Errorf("filter kept %+v", r)
			}
		}
		if len(listRows(p)) == 0 {
			t.Error("archive filter lists nothing")
		}
		p, _ = wsCall[DataListPayload](t, all, "", "list_data_containers", map[string]any{"kind": "docstore"})
		if rows := listRows(p); len(rows) == 0 || rows[0].kind != "docstore" || rows[len(rows)-1].kind != "docstore" {
			t.Errorf("kind filter = %+v", rows)
		}
		p, _ = wsCall[DataListPayload](t, all, "", "list_data_containers", map[string]any{"repo": "orders-svc"})
		if u := listRows(p); len(u) == 0 || p.Scope.Requested != "orders-svc" {
			t.Fatalf("repo filter = %+v", p)
		}
		for _, r := range listRows(p) {
			if r.repos != "" && r.repos != "orders-svc" {
				t.Errorf("repo filter leaked %+v", r)
			}
		}
		if len(p.Databases) == 0 || p.UnresolvedCount != 0 {
			t.Errorf("catalog values must still come from every member: unresolved %d", p.UnresolvedCount)
		}
	})

	t.Run("unresolved catalog members are counted", func(t *testing.T) {
		w := dataWorkspace(dbs, "billing-svc", "orders-svc")
		p, _ := wsCall[DataListPayload](t, w, "", "list_data_containers", map[string]any{})
		if p.UnresolvedCount != 3 { // users, groups, invoices of the missing catalog
			t.Errorf("unresolved = %d", p.UnresolvedCount)
		}
	})

	t.Run("text", func(t *testing.T) {
		for _, want := range []string{"cosmos / main\n", "  users  readers 27  writers 13  references 0  [billing-svc, orders-svc, shop-lib]"} {
			if !strings.Contains(text, want) {
				t.Errorf("text lacks %q:\n%s", want, text)
			}
		}
	})
}

// SQL migration tables appear under their kind with an empty database and the
// counts the scanner edges give; 0 when none.
func TestIntegration_ListDataContainers_SQLTables(t *testing.T) {
	db := testdb.Scratch(t, "ld_sql")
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
	w := NewWorkspaceFromParts("smoke", nil, []MemberParts{{Slug: "smoke", StorageSchema: "smoke", DB: db}}, nil)
	list, _ := wsCall[DataListPayload](t, w, "", "list_data_containers", map[string]any{})
	ctxp, _ := wsCall[DataContextPayload](t, w, "", "get_data_context", map[string]any{"name": "widgets"})
	var r, wr int
	for _, ra := range ctxp.Repos {
		r, wr = r+ra.Readers, wr+ra.Writers
	}
	found := false
	for _, row := range listRows(list) {
		if row.kind == "postgres" && row.database == "" && row.name == "widgets" {
			found = true
			if row.readers != r || row.writers != wr || row.readers+row.writers == 0 {
				t.Errorf("widgets = %+v, get_data_context readers %d writers %d", row, r, wr)
			}
		}
	}
	if !found {
		t.Errorf("rows = %+v, want postgres widgets", listRows(list))
	}
}

// Two members with the same migration table are two databases: no merge,
// an ambiguous answer naming each repo, and one list entry per member (I2).
func TestIntegration_SQLTablesStayPerMember(t *testing.T) {
	ctx := context.Background()
	parts := []MemberParts{}
	for _, slug := range []string{"alpha", "beta"} {
		db := testdb.Scratch(t, "sqlpm_"+slug)
		repo := copySmokeRepo(t)
		if _, err := indexer.New(db, nil, nil, repo, classifier.DefaultConfig(), indexer.Options{}).Run(ctx, true); err != nil {
			t.Fatalf("index %s: %v", slug, err)
		}
		if _, err := datastore.IndexDatastore(ctx, db, repo, datastore.Config{
			Engines:      []datastore.EngineConfig{{Name: "postgres", MigrationPaths: []string{"migrations/*.up.sql"}}},
			SQLScanPaths: []string{"**/*.go"},
		}); err != nil {
			t.Fatalf("index datastore %s: %v", slug, err)
		}
		parts = append(parts, MemberParts{Slug: slug, StorageSchema: slug, DB: db})
	}
	w := NewWorkspaceFromParts("ws", nil, parts, nil)

	p, text := wsCall[DataContextPayload](t, w, "", "get_data_context", map[string]any{"name": "widgets"})
	want := []DataCandidate{{Kind: "postgres", Repo: "alpha"}, {Kind: "postgres", Repo: "beta"}}
	if !p.Ambiguous || !reflect.DeepEqual(p.Candidates, want) || p.Repos != nil {
		t.Fatalf("widgets = %+v, want ambiguous over %+v", p, want)
	}
	if !strings.Contains(text, "repo beta") {
		t.Errorf("text does not name the repos:\n%s", text)
	}

	p, _ = wsCall[DataContextPayload](t, w, "", "get_data_context", map[string]any{"name": "widgets", "repo": "beta"})
	if p.Ambiguous || p.NotFound || len(p.Columns) == 0 || len(p.Repos) != 1 || p.Repos[0].Repo != "beta" {
		t.Fatalf("widgets in beta = %+v, want beta's table", p)
	}

	list, _ := wsCall[DataListPayload](t, w, "", "list_data_containers", map[string]any{"kind": "postgres"})
	var repos []string
	for _, d := range list.Databases {
		for _, c := range d.Containers {
			if c.Name == "widgets" {
				repos = append(repos, c.Repo+":"+strings.Join(c.Repos, ","))
			}
		}
	}
	if want := []string{"alpha:alpha", "beta:beta"}; !reflect.DeepEqual(repos, want) {
		t.Errorf("listed widgets = %v, want %v", repos, want)
	}
}

// A not-found answer still lists unresolved catalog accesses: the container
// may be among them (FR-018, I3).
func TestIntegration_GetDataContext_NotFoundListsUnresolved(t *testing.T) {
	dbs := map[string]*storage.DB{}
	for _, slug := range []string{"orders-svc", "billing-svc"} {
		dbs[slug] = indexDataMember(t, slug)
	}
	w := dataWorkspace(dbs, "billing-svc", "orders-svc") // shop-lib, which defines the catalog, is absent
	p, text := wsCall[DataContextPayload](t, w, "", "get_data_context", map[string]any{"name": "people"})
	if !p.NotFound || p.UnresolvedCount == 0 || len(p.Unresolved) == 0 {
		t.Fatalf("not found = %+v, want unresolved accesses listed", p)
	}
	if !strings.Contains(text, "Unresolved (") {
		t.Errorf("text lacks the unresolved list:\n%s", text)
	}
	p, _ = wsCall[DataContextPayload](t, w, "", "get_data_context", map[string]any{"name": "people", "kind": "docstore"})
	if !p.NotFound || p.UnresolvedCount != 0 {
		t.Errorf("not found, kind docstore = %+v, want no unresolved", p)
	}
}

// --- spec 004: consumers in other projects --------------------------------

// allDataMembers are every member of the data fixture (specs 003 and 004).
var allDataMembers = []string{"billing-svc", "orders-svc", "records-lib", "shop-lib"}

// linkWants is what the fixture's spec 004 `expect:` entries promise, per
// container: linked rows and unresolved-call rows (see linkedRow and
// unresolvedRow), plus every spec 003 row (dataexpect.Rows).
type linkWants struct {
	links, unresolved, own map[dataexpect.Container][]string
	parsed                 []parsedLink
	// calls counts each repo's `unresolved` entries, `unresolved 0` included:
	// list_data_containers' unresolved_call_count is their total.
	calls map[string]int
	// unresolvedEntries are the `unresolved` entries themselves.
	unresolvedEntries []dataexpect.Unresolved
}

// filteredCalls counts the `unresolved` entries one of whose candidates
// reaches a container of database: a filtered overview's
// unresolved_call_count (a call that matches nothing reaches none).
func (w linkWants) filteredCalls(database string) int {
	n := 0
	for _, u := range w.unresolvedEntries {
		if slices.ContainsFunc(u.Containers, func(k dataexpect.Container) bool { return database == "" || k.Database == database }) {
			n++
		}
	}
	return n
}

// parsedLink is one `repo=` entry with where it sits.
type parsedLink struct {
	repo, file string
	line       int
	link       dataexpect.Link
}

func (p parsedLink) row() string {
	return linkRow(p.repo, p.file, p.line, p.link.Direction, "inferred", p.link.ViaRepo, p.link.Via, p.link.Calls, p.link.Hops)
}

func linkRow(repo, file string, line int, dir, class, viaRepo, via, calls string, hops int) string {
	s := fmt.Sprintf("%s %s:%d %s %s repo=%s via=%s", repo, file, line, dir, class, viaRepo, via)
	if calls != "" {
		s += " calls=" + calls
	}
	return s + fmt.Sprintf(" hops=%d", hops)
}

func unresolvedRow(repo, file string, line, candidates int) string {
	return fmt.Sprintf("%s %s:%d candidates=%d", repo, file, line, candidates)
}

// fixtureLinkWants parses the fixture under root.
func fixtureLinkWants(t *testing.T, root string) linkWants {
	t.Helper()
	comments, err := dataexpect.Members(root, allDataMembers)
	if err != nil {
		t.Fatal(err)
	}
	accesses, err := dataexpect.Accesses(comments)
	if err != nil {
		t.Fatal(err)
	}
	w := linkWants{links: map[dataexpect.Container][]string{}, unresolved: map[dataexpect.Container][]string{}, own: dataexpect.Rows(accesses), calls: map[string]int{}}
	for _, c := range comments {
		for _, f := range c.Entries {
			if !dataexpect.IsLink(f) {
				continue
			}
			if f[0] == "unresolved" {
				u, err := dataexpect.ParseUnresolved(f)
				if err != nil {
					t.Fatalf("%s/%s:%d: %v", c.Repo, c.File, c.Line, err)
				}
				w.calls[c.Repo]++
				w.unresolvedEntries = append(w.unresolvedEntries, u)
				for _, k := range u.Containers {
					w.unresolved[k] = append(w.unresolved[k], unresolvedRow(c.Repo, c.File, c.Line, u.Candidates))
				}
				continue
			}
			l, err := dataexpect.ParseLink(f)
			if err != nil {
				t.Fatalf("%s/%s:%d: %v", c.Repo, c.File, c.Line, err)
			}
			pl := parsedLink{repo: c.Repo, file: c.File, line: c.Line, link: l}
			w.parsed = append(w.parsed, pl)
			w.links[l.Container] = append(w.links[l.Container], pl.row())
		}
	}
	for _, m := range []map[dataexpect.Container][]string{w.links, w.unresolved} {
		for k := range m {
			sort.Strings(m[k])
		}
	}
	return w
}

// containers lists every container some expectation names, sorted.
func (w linkWants) containers() []dataexpect.Container {
	seen := map[dataexpect.Container]bool{}
	var out []dataexpect.Container
	for _, m := range []map[dataexpect.Container][]string{w.links, w.unresolved, w.own} {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Database != out[j].Database {
			return out[i].Database < out[j].Database
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// answerRows splits an answer's lines into linked rows (via_repo set) and
// own rows (spec 003's), and renders its unresolved calls; each sorted.
func answerRows(p DataContextPayload) (linked, own, unresolved []string) {
	linked, own, unresolved = []string{}, []string{}, []string{}
	for _, r := range p.Repos {
		for _, l := range append(append([]DataLine{}, r.Lines...), r.ReferenceLines...) {
			if l.ViaRepo != "" {
				linked = append(linked, linkRow(r.Repo, l.FilePath, l.Line, l.Direction, l.ConfidenceClass, l.ViaRepo, l.Via, l.Calls, l.Hops))
				continue
			}
			own = append(own, dataexpect.Row(r.Repo, l.FilePath, l.Line, l.Direction, l.ConfidenceClass, l.CandidateDatabases))
		}
	}
	for _, u := range p.UnresolvedCalls {
		unresolved = append(unresolved, unresolvedRow(u.Repo, u.FilePath, u.Line, u.Candidates))
	}
	sort.Strings(linked)
	sort.Strings(own)
	sort.Strings(unresolved)
	return linked, own, unresolved
}

// containerAnswer asks get_data_context for one container (an unknown
// database by name alone) and requires an answer.
func containerAnswer(t *testing.T, w *Workspace, k dataexpect.Container, extra map[string]any) (DataContextPayload, string) {
	t.Helper()
	args := map[string]any{"name": k.Name}
	if k.Database != "" {
		args["database"] = k.Database
	}
	for key, v := range extra {
		args[key] = v
	}
	p, text := wsCall[DataContextPayload](t, w, "", "get_data_context", args)
	if p.NotFound || p.Ambiguous || p.Database != k.Database {
		t.Fatalf("get_data_context %+v = not_found %v ambiguous %v database %q", k, p.NotFound, p.Ambiguous, p.Database)
	}
	return p, text
}

func indexDataMembers(t *testing.T, slugs ...string) map[string]*storage.DB {
	t.Helper()
	dbs := map[string]*storage.DB{}
	for _, slug := range slugs {
		dbs[slug] = indexDataMember(t, slug)
	}
	return dbs
}

// TestIntegration_GetDataContext_Links (spec 004 US1, SC-001, SC-006): every
// `repo=` expectation appears exactly once in its container's answer, with
// direction, helper, called function, helper repo and hops; every
// `unresolved` one among that container's unresolved calls; nothing else is
// linked; and the lines with no link are spec 003's.
func TestIntegration_GetDataContext_Links(t *testing.T) {
	want := fixtureLinkWants(t, dataFixture)
	if len(want.parsed) == 0 || len(want.unresolved) == 0 {
		t.Fatalf("fixture has no spec 004 expectations: %+v", want)
	}
	dbs := indexDataMembers(t, allDataMembers...)
	all := dataWorkspace(dbs, allDataMembers...)

	answers := map[dataexpect.Container]DataContextPayload{}
	for _, k := range want.containers() {
		p, _ := containerAnswer(t, all, k, nil)
		answers[k] = p
		linked, own, unresolved := answerRows(p)
		if w := orEmpty(want.links[k]); !reflect.DeepEqual(linked, w) {
			t.Errorf("%s/%s linked lines:\n  got:  %s\n  want: %s", k.Database, k.Name, strings.Join(linked, "\n        "), strings.Join(w, "\n        "))
		}
		if w := orEmpty(want.own[k]); !reflect.DeepEqual(own, w) {
			t.Errorf("%s/%s lines with no link (spec 003, SC-006):\n  got:  %s\n  want: %s", k.Database, k.Name, strings.Join(own, "\n        "), strings.Join(w, "\n        "))
		}
		if w := orEmpty(want.unresolved[k]); !reflect.DeepEqual(unresolved, w) || p.UnresolvedCallCount != len(w) {
			t.Errorf("%s/%s unresolved calls (count %d):\n  got:  %s\n  want: %s", k.Database, k.Name, p.UnresolvedCallCount, strings.Join(unresolved, "\n        "), strings.Join(w, "\n        "))
		}
		for _, r := range p.Repos {
			for _, l := range r.Lines {
				if l.ViaRepo != "" && (l.ViaScip == "" || l.ScipSymbol == "" || l.Kind == "" || l.Provenance != "data_access" || l.ViaRepo == r.Repo) {
					t.Errorf("%s linked line %+v lacks via_scip, scip_symbol, kind or provenance, or links within its repo", r.Repo, l)
				}
			}
		}
		if p.Truncated {
			t.Errorf("%s/%s truncated", k.Database, k.Name)
		}
	}

	t.Run("text names the helper, its repo, the function called and the hops", func(t *testing.T) {
		_, text := containerAnswer(t, all, dataexpect.Container{Database: "main", Name: "users"}, nil)
		for _, w := range []string{
			"  read  inferred  profile_for  src/orders_svc/consumers.py:59  via MainDb.find_user (shop-lib), calls MainDb.load_profile, 2 hops\n",
			"Unresolved calls (19 of 19): several helpers match; none is attributed\n",
			"  billing-svc  StoreConsumer.LookupRecord  Users/StoreConsumer.cs:60  FindRecord → 2 candidates\n",
			"  billing-svc  StoreConsumer.CountEither  Users/StoreConsumer.cs:108  CountAll → 2 candidates\n", // T027
		} {
			if !strings.Contains(text, w) {
				t.Errorf("users/main text lacks %q:\n%s", w, text)
			}
		}
	})

	t.Run("an ambiguous answer lists the unresolved calls of its candidates", func(t *testing.T) {
		p, _ := wsCall[DataContextPayload](t, all, "", "get_data_context", map[string]any{"name": "groups"})
		_, _, unresolved := answerRows(p)
		w := orEmpty(want.unresolved[dataexpect.Container{Database: "main", Name: "groups"}])
		if !p.Ambiguous || !reflect.DeepEqual(unresolved, w) {
			t.Errorf("groups: ambiguous %v unresolved calls %v, want %v", p.Ambiguous, unresolved, w)
		}
	})

	t.Run("repo limits the lines listed, not the helpers linked through", func(t *testing.T) {
		k := dataexpect.Container{Database: "main", Name: "users"}
		p, _ := containerAnswer(t, all, k, map[string]any{"repo": "orders-svc"})
		var full []string
		for _, r := range answers[k].Repos {
			if r.Repo == "orders-svc" {
				full = lineRows(r.Lines)
			}
		}
		if len(p.Repos) != 1 || p.Repos[0].Repo != "orders-svc" || !reflect.DeepEqual(lineRows(p.Repos[0].Lines), full) {
			t.Errorf("repo orders-svc = %+v\nwant the orders-svc lines of the full answer %v", p.Repos, full)
		}
		var unresolved []string
		for _, u := range answers[k].UnresolvedCalls {
			if u.Repo == "orders-svc" {
				unresolved = append(unresolved, unresolvedRow(u.Repo, u.FilePath, u.Line, u.Candidates))
			}
		}
		if _, _, got := answerRows(p); !reflect.DeepEqual(got, orEmpty(unresolved)) {
			t.Errorf("repo orders-svc unresolved calls = %v, want %v", got, unresolved)
		}
	})

	t.Run("a repo-limited answer finds a container its repo reaches only through links (T026 d)", func(t *testing.T) {
		// orders-svc names nothing in main/groups: its lines there are its
		// links through shop-lib, outside the scope.
		k := dataexpect.Container{Database: "main", Name: "groups"}
		p, _ := containerAnswer(t, all, k, map[string]any{"repo": "orders-svc"})
		var rows []string
		for _, r := range want.links[k] {
			if strings.HasPrefix(r, "orders-svc ") {
				rows = append(rows, r)
			}
		}
		linked, own, _ := answerRows(p)
		if len(rows) == 0 || !reflect.DeepEqual(linked, rows) || len(own) != 0 {
			t.Errorf("main/groups for orders-svc: linked %v own %v, want linked %v", linked, own, rows)
		}
		if p.Scope == nil || p.Scope.Requested != "orders-svc" || len(p.Repos) != 1 || p.Repos[0].Repo != "orders-svc" {
			t.Errorf("scope %+v repos %+v, want orders-svc only", p.Scope, p.Repos)
		}
	})

	t.Run("a repo with neither stored nor linked lines stays not found (spec 003)", func(t *testing.T) {
		p, _ := wsCall[DataContextPayload](t, all, "", "get_data_context", map[string]any{"name": "groups", "database": "main", "repo": "billing-svc"})
		if !p.NotFound || len(p.Repos) != 0 {
			t.Errorf("main/groups for billing-svc = %+v, want not found", p)
		}
	})

	t.Run("without the library, its consumers are not linked", func(t *testing.T) {
		w := dataWorkspace(dbs, "billing-svc", "orders-svc", "shop-lib")
		p, _ := containerAnswer(t, w, dataexpect.Container{Database: "main", Name: "users"}, nil)
		linked, _, unresolved := answerRows(p)
		for _, r := range append(linked, unresolved...) {
			if strings.HasPrefix(r, "billing-svc ") {
				t.Errorf("records-lib absent, yet billing-svc has %s", r)
			}
		}
	})
}

// contextRow is a get_data_context answer's counts as list_data_containers
// reports them: every repo's lines (only repo's when set), linked ones
// included.
func contextRow(p DataContextPayload, repo ...string) listRow {
	r := listRow{kind: p.Kind, database: p.Database, name: p.Name}
	var repos []string
	for _, ra := range p.Repos {
		if len(repo) > 0 && !slices.Contains(repo, ra.Repo) {
			continue
		}
		r.readers, r.writers, r.refs = r.readers+ra.Readers, r.writers+ra.Writers, r.refs+ra.References
		repos = append(repos, ra.Repo)
	}
	r.repos = strings.Join(repos, ",")
	return r
}

// TestIntegration_ListDataContainers_Links (spec 004 US3, FR-014, FR-015):
// every container's counts and repos equal its get_data_context answer,
// linked consumers included; a container a service reaches only through a
// library lists the service; the overview counts every unresolved call the
// fixture names, the one that matches no definition included.
func TestIntegration_ListDataContainers_Links(t *testing.T) {
	want := fixtureLinkWants(t, dataFixture)
	dbs := indexDataMembers(t, allDataMembers...)
	all := dataWorkspace(dbs, allDataMembers...)
	list, text := wsCall[DataListPayload](t, all, "", "list_data_containers", map[string]any{})

	// checkCounts compares every listed container with its full
	// get_data_context answer (only repo's part of it when set) and, when
	// repo is set, with the repo-limited answer (FR-014, T026 d).
	checkCounts := func(t *testing.T, list DataListPayload, repo ...string) {
		t.Helper()
		rows := listRows(list)
		if len(rows) == 0 {
			t.Fatal("nothing listed")
		}
		for _, row := range rows {
			args := map[string]any{"name": row.name, "kind": row.kind, "database": row.database}
			p, _ := wsCall[DataContextPayload](t, all, "", "get_data_context", args)
			if p.NotFound || p.Ambiguous {
				t.Errorf("get_data_context %v: not found %v ambiguous %v", args, p.NotFound, p.Ambiguous)
				continue
			}
			got := contextRow(p, repo...)
			got.kind, got.database, got.name = row.kind, row.database, row.name
			if row != got {
				t.Errorf("%s/%s/%s: list %+v, get_data_context %+v", row.kind, row.database, row.name, row, got)
			}
			if len(repo) == 0 {
				continue
			}
			args["repo"] = repo[0]
			p, _ = wsCall[DataContextPayload](t, all, "", "get_data_context", args)
			if p.NotFound || p.Ambiguous {
				t.Errorf("get_data_context %v: not found %v ambiguous %v", args, p.NotFound, p.Ambiguous)
				continue
			}
			got = contextRow(p)
			got.kind, got.database, got.name = row.kind, row.database, row.name
			if row != got {
				t.Errorf("%s/%s/%s repo %s: list %+v, repo-limited get_data_context %+v", row.kind, row.database, row.name, repo[0], row, got)
			}
		}
	}

	t.Run("counts equal get_data_context for every container", func(t *testing.T) {
		checkCounts(t, list)
	})

	t.Run("a container reached only through the library lists the service", func(t *testing.T) {
		var groups listRow
		for _, r := range listRows(list) {
			if r.kind == "cosmos" && r.database == "main" && r.name == "groups" {
				groups = r
			}
		}
		if !slices.Contains(strings.Split(groups.repos, ","), "orders-svc") {
			t.Errorf("main/groups = %+v, want orders-svc among its repos (main_groups through MainDb.list_groups)", groups)
		}
	})

	t.Run("unresolved calls", func(t *testing.T) {
		total := 0
		for _, n := range want.calls {
			total += n
		}
		if total == 0 || list.UnresolvedCallCount != total {
			t.Errorf("unresolved_call_count = %d, want the fixture's %d `unresolved` entries (%v)", list.UnresolvedCallCount, total, want.calls)
		}
		if w := fmt.Sprintf("\n%d unresolved call(s): several helpers or no definition match; none is attributed.\n", total); !strings.Contains(text, w) {
			t.Errorf("text lacks %q:\n%s", w, text)
		}
	})

	t.Run("repo limits the consumers counted, not the helpers linked through", func(t *testing.T) {
		// orders-svc names nothing in main/groups: its readers there are its
		// links through shop-lib, which is outside the scope.
		groupLinks := 0
		for _, r := range want.links[dataexpect.Container{Database: "main", Name: "groups"}] {
			if strings.HasPrefix(r, "orders-svc ") {
				groupLinks++
			}
		}
		p, _ := wsCall[DataListPayload](t, all, "", "list_data_containers", map[string]any{"repo": "orders-svc"})
		found := false
		for _, r := range listRows(p) {
			if r.repos != "" && r.repos != "orders-svc" {
				t.Errorf("repo filter leaked %+v", r)
			}
			if r.database == "main" && r.name == "groups" {
				found = true
				if groupLinks == 0 || r.readers != groupLinks || r.repos != "orders-svc" {
					t.Errorf("main/groups for orders-svc = %+v, want its %d readers through shop-lib", r, groupLinks)
				}
			}
		}
		if !found {
			t.Errorf("main/groups missing for orders-svc: %+v", listRows(p))
		}
		checkCounts(t, p, "orders-svc")
		if p.UnresolvedCallCount != want.calls["orders-svc"] {
			t.Errorf("orders-svc unresolved_call_count = %d, want %d", p.UnresolvedCallCount, want.calls["orders-svc"])
		}
	})

	t.Run("a filter limits the unresolved calls and keeps linked consumers (T026 e)", func(t *testing.T) {
		rows := map[listRow]bool{}
		for _, r := range listRows(list) {
			rows[r] = true
		}
		for _, args := range []map[string]any{{"database": "main"}, {"database": "archive"}, {"kind": "cosmos"}} {
			p, _ := wsCall[DataListPayload](t, all, "", "list_data_containers", args)
			db, _ := args["database"].(string)
			if len(listRows(p)) == 0 {
				t.Errorf("%v lists nothing", args)
			}
			for _, r := range listRows(p) {
				if !rows[r] {
					t.Errorf("%v: %+v differs from the unfiltered overview", args, r)
				}
			}
			if n := want.filteredCalls(db); n == 0 || p.UnresolvedCallCount != n {
				t.Errorf("%v: unresolved_call_count = %d, want %d (no call that matches nothing)", args, p.UnresolvedCallCount, n)
			}
		}
	})

	t.Run("without the library, calls into it are not counted", func(t *testing.T) {
		w := dataWorkspace(dbs, "billing-svc", "orders-svc", "shop-lib")
		p, _ := wsCall[DataListPayload](t, w, "", "list_data_containers", map[string]any{})
		if n := want.calls["orders-svc"]; p.UnresolvedCallCount != n {
			t.Errorf("unresolved_call_count without records-lib = %d, want orders-svc's %d", p.UnresolvedCallCount, n)
		}
	})
}

func orEmpty(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

// TestDataLinks_ReindexLibraryOnly (SC-002, FR-017): a library helper moves
// to another container and only the library is re-indexed; its consumers'
// lines move with it.
func TestDataLinks_ReindexLibraryOnly(t *testing.T) {
	opts, _ := dataIndexOptions(t, nil)
	dbs, repos := map[string]*storage.DB{}, map[string]string{}
	for _, slug := range allDataMembers {
		dbs[slug] = testdb.Scratch(t, "dlr_"+strings.ReplaceAll(slug, "-", "_"))
		repos[slug] = copyFixtureRepo(t, filepath.Join(dataFixture, slug))
		indexDataRepo(t, dbs[slug], repos[slug], opts)
	}
	w := dataWorkspace(dbs, allDataMembers...)
	users := dataexpect.Container{Database: "main", Name: "users"}
	invoices := dataexpect.Container{Database: "main", Name: "invoices"}

	// The consumers of shop-lib's find_user_by_email, which reads users.
	var moved []string
	for _, pl := range fixtureLinkWants(t, dataFixture).parsed {
		if pl.link.Via == "find_user_by_email" && pl.link.Container == users {
			moved = append(moved, pl.row())
		}
	}
	if len(moved) < 3 {
		t.Fatalf("fixture has %d consumers of find_user_by_email, want several: %v", len(moved), moved)
	}
	linkedOf := func(k dataexpect.Container) map[string]bool {
		p, _ := containerAnswer(t, w, k, nil)
		linked, _, _ := answerRows(p)
		out := map[string]bool{}
		for _, r := range linked {
			out[r] = true
		}
		return out
	}
	before, beforeInv := linkedOf(users), linkedOf(invoices)
	for _, r := range moved {
		if !before[r] || beforeInv[r] {
			t.Fatalf("before the change %s: in users %v, in invoices %v; want users only", r, before[r], beforeInv[r])
		}
	}

	db := filepath.Join(repos["shop-lib"], "src", "shop_lib", "db.py")
	src, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	const from, to = "return db.query(Containers.users, email)", "return db.query(Containers.invoices, email)"
	if strings.Count(string(src), from) != 1 {
		t.Fatalf("db.py has %d lines %q, want 1", strings.Count(string(src), from), from)
	}
	if err := os.WriteFile(db, []byte(strings.Replace(string(src), from, to, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repos["shop-lib"], "commit", "-q", "-am", "find_user_by_email reads invoices")
	indexDataRepo(t, dbs["shop-lib"], repos["shop-lib"], opts) // shop-lib only

	after, afterInv := linkedOf(users), linkedOf(invoices)
	for _, r := range moved {
		if after[r] || !afterInv[r] {
			t.Errorf("after re-indexing shop-lib %s: in users %v, in invoices %v; want invoices only", r, after[r], afterInv[r])
		}
	}
	// Every other link into users stays.
	for r := range before {
		if !slices.Contains(moved, r) && !after[r] {
			t.Errorf("re-indexing shop-lib dropped %s from users", r)
		}
	}
}

// TestDataLinks_IndexOrder (SC-003, FR-018): indexing the members in two
// orders gives identical answers.
func TestDataLinks_IndexOrder(t *testing.T) {
	opts, _ := dataIndexOptions(t, nil)
	containers := fixtureLinkWants(t, dataFixture).containers()
	answers := func(prefix string, order []string) map[dataexpect.Container]string {
		dbs := map[string]*storage.DB{}
		for _, slug := range order {
			dbs[slug] = testdb.Scratch(t, prefix+strings.ReplaceAll(slug, "-", "_"))
			indexDataRepo(t, dbs[slug], copyFixtureRepo(t, filepath.Join(dataFixture, slug)), opts)
		}
		w := dataWorkspace(dbs, allDataMembers...)
		out := map[dataexpect.Container]string{}
		for _, k := range append(containers, dataexpect.Container{Name: "groups"}) {
			args := map[string]any{"name": k.Name}
			if k.Database != "" {
				args["database"] = k.Database
			}
			res := wsRaw(t, w, "", "get_data_context", args)
			raw, err := json.Marshal(res.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			out[k] = string(raw) + "\n" + resultText(res)
		}
		return out
	}
	forward := answers("dlo_a_", allDataMembers)
	reversed := append([]string(nil), allDataMembers...)
	slices.Reverse(reversed)
	backward := answers("dlo_b_", reversed)
	for k, a := range forward {
		if b := backward[k]; a != b {
			t.Errorf("%s/%s differs by index order:\n  %s\n  %s", k.Database, k.Name, a, b)
		}
	}
	if !strings.Contains(forward[dataexpect.Container{Database: "main", Name: "users"}], `"via_repo":"records-lib"`) {
		t.Error("users/main has no linked line: the comparison proves nothing")
	}
}

// linkedHitRows renders hits with their spec 004 fields.
func linkedHitRows(hits []DataAccessHit) []string {
	out := []string{}
	for _, h := range hits {
		s := fmt.Sprintf("%s %s/%s:%d %s", h.Direction, h.Database, h.Name, h.Line, h.ConfidenceClass)
		if h.ViaRepo != "" {
			s += fmt.Sprintf(" repo=%s via=%s calls=%s hops=%d scip=%v", h.ViaRepo, h.Via, h.Calls, h.Hops, h.ViaScip != "")
		}
		out = append(out, s)
	}
	return out
}

// Spec 004 story 2: get_symbol_context on a consumer lists the containers it
// reaches through library helpers in other projects.
func TestIntegration_GetSymbolContext_Links(t *testing.T) {
	dbs := indexDataMembers(t, allDataMembers...)
	all := dataWorkspace(dbs, allDataMembers...)

	check := func(t *testing.T, w *Workspace, repo, name string, want ...string) {
		t.Helper()
		hits, _ := symbolData(t, w, repo, name)
		if got := linkedHitRows(hits); !reflect.DeepEqual(got, orEmpty(want)) {
			t.Errorf("%s data_access:\n  got:  %v\n  want: %v", name, got, want)
		}
	}

	t.Run("two helpers reach two containers: a read and a write", func(t *testing.T) {
		check(t, all, "orders-svc", "archive_and_store",
			"read archive/groups:143 inferred repo=shop-lib via=MainDb.list_archived_groups calls= hops=1 scip=true",
			"write main/users:144 inferred repo=shop-lib via=MainDb.save_user calls= hops=1 scip=true")
	})
	t.Run("the walk follows the symbol's own calls; the library function is named", func(t *testing.T) {
		check(t, all, "orders-svc", "profile_for",
			"read main/users:59 inferred repo=shop-lib via=MainDb.find_user calls=MainDb.load_profile hops=2 scip=true")
		check(t, all, "orders-svc", "profile_page",
			"read main/users:63 inferred repo=shop-lib via=MainDb.find_user calls=MainDb.load_profile hops=3 scip=true")
	})
	t.Run("past three hops nothing is attributed", func(t *testing.T) {
		check(t, all, "orders-svc", "profile_route")
	})
	t.Run("a container the symbol names itself keeps its direct hit (FR-011)", func(t *testing.T) {
		check(t, all, "orders-svc", "user_with_direct_read", "read main/users:125 extracted")
	})
	t.Run("an unresolved call attributes nothing", func(t *testing.T) {
		check(t, all, "orders-svc", "group_total")
	})
	t.Run("a helper's own answer is unchanged (no via_repo)", func(t *testing.T) {
		hits, _ := symbolData(t, all, "shop-lib", "save_user")
		for _, h := range hits {
			if h.ViaRepo != "" || h.Calls != "" {
				t.Errorf("helper hit %+v is linked", h)
			}
		}
	})
	t.Run("text names the helper, its repo and the hops", func(t *testing.T) {
		_, text := symbolData(t, all, "orders-svc", "archive_and_store")
		for _, w := range []string{
			"line 143  via MainDb.list_archived_groups (shop-lib), 1 hop\n",
			"line 144  via MainDb.save_user (shop-lib), 1 hop\n",
		} {
			if !strings.Contains(text, w) {
				t.Errorf("text lacks %q:\n%s", w, text)
			}
		}
	})
	t.Run("without the library nothing is linked", func(t *testing.T) {
		check(t, dataWorkspace(dbs, "billing-svc", "orders-svc", "records-lib"), "orders-svc", "archive_and_store")
	})
}

// I-2 (spec edge case "two projects in one repository", FR-012 to FR-014):
// a library project and a service project in one member are linked the
// same way as two members, in all three tools, including a one-member
// workspace.
func TestIntegration_SameRepoProjects_Links(t *testing.T) {
	src := t.TempDir()
	for _, p := range []string{"shop-lib", "orders-svc"} {
		dst := filepath.Join(src, p)
		if err := os.CopyFS(dst, os.DirFS(filepath.Join(dataFixture, p))); err != nil {
			t.Fatalf("copy %s: %v", p, err)
		}
	}
	opts, _ := dataIndexOptions(t, nil)
	db := testdb.Scratch(t, "dc_mono")
	indexDataRepo(t, db, copyFixtureRepo(t, src), opts)
	mono := dataWorkspace(map[string]*storage.DB{"mono": db}, "mono")

	hits, _ := symbolData(t, mono, "mono", "archive_and_store")
	want := []string{
		"read archive/groups:143 inferred repo=mono via=MainDb.list_archived_groups calls= hops=1 scip=true",
		"write main/users:144 inferred repo=mono via=MainDb.save_user calls= hops=1 scip=true",
	}
	if got := linkedHitRows(hits); !reflect.DeepEqual(got, want) {
		t.Errorf("get_symbol_context archive_and_store data_access:\n  got:  %v\n  want: %v", got, want)
	}

	p, _ := wsCall[DataContextPayload](t, mono, "", "get_data_context", map[string]any{"name": "users", "database": "main"})
	found := false
	for _, r := range p.Repos {
		for _, l := range r.Lines {
			if l.Symbol == "archive_and_store" && l.Line == 144 && l.ViaRepo == "mono" && l.Via == "MainDb.save_user" {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("get_data_context users/main lacks the linked archive_and_store line: %+v", p.Repos)
	}

	list, _ := wsCall[DataListPayload](t, mono, "", "list_data_containers", map[string]any{})
	for _, row := range listRows(list) {
		if row.kind != "cosmos" || row.name != "users" || row.database != "main" {
			continue
		}
		if want := contextRow(p); row != want {
			t.Errorf("list_data_containers users/main = %+v, get_data_context %+v", row, want)
		}
	}

	// Review M-7: the other members are checked only once the symbol has
	// outbound calls. A symbol that has none (shop-lib's own helper) never
	// asks them; one that has (archive_and_store) does.
	asked := 0
	mono.members["probe"] = &member{slug: "probe", indexed: func(context.Context) (bool, error) { asked++; return false, nil }}
	mono.order = append(mono.order, "probe")
	for _, c := range []struct {
		name  string
		asked int
	}{{"find_user_by_email", 0}, {"archive_and_store", 1}} {
		var id int64
		var line int
		if err := db.Pool.QueryRow(context.Background(),
			`SELECT id, line_start FROM symbols WHERE name = $1 AND NOT data_excluded`, c.name).Scan(&id, &line); err != nil {
			t.Fatalf("symbol %s: %v", c.name, err)
		}
		asked = 0
		join := &symbolJoin{w: mono, ctx: context.Background(), m: mono.members["mono"]}
		if _, err := join.links(id, line); err != nil {
			t.Fatalf("links %s: %v", c.name, err)
		}
		if asked != c.asked {
			t.Errorf("links %s asked the other members %d times, want %d", c.name, asked, c.asked)
		}
	}
}
