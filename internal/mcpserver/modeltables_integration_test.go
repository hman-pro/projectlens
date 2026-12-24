//go:build integration

package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/indexer"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// Mapped tables through get_data_context and list_data_containers (spec 013
// US1). The Django fixture's members are indexed through the real indexer.

const djangoFixture = "../../testdata/django-workspace"

// djangoMembers indexes both fixture members, with the fixture's data
// declaration when declared.
func djangoMembers(t *testing.T, declared bool) map[string]*storage.DB {
	t.Helper()
	var opts indexer.Options
	if declared {
		cfg, err := config.Load(filepath.Join(djangoFixture, "index.yaml"))
		if err != nil {
			t.Fatalf("load fixture config: %v", err)
		}
		compiled, err := dataaccess.Compile(cfg.Datastore.Data, cfg.Resolution.AmbiguityCap)
		if err != nil {
			t.Fatalf("compile declaration: %v", err)
		}
		opts = indexer.Options{Data: compiled, AmbiguityCap: cfg.Resolution.AmbiguityCap}
	}
	dbs := map[string]*storage.DB{}
	for _, slug := range []string{"billing-svc", "shop-svc"} {
		dbs[slug] = testdb.Scratch(t, "mt_"+strings.ReplaceAll(slug, "-", "_"))
		indexDataRepo(t, dbs[slug], copyFixtureRepo(t, filepath.Join(djangoFixture, slug)), opts)
	}
	return dbs
}

func dataContext(t *testing.T, w *Workspace, args map[string]any) (DataContextPayload, string) {
	t.Helper()
	return wsCall[DataContextPayload](t, w, "", "get_data_context", args)
}

// checkShopOrders checks the answer for shop_orders, the same with and
// without a declaration.
func checkShopOrders(t *testing.T, w *Workspace) {
	t.Helper()
	p, text := dataContext(t, w, map[string]any{"name": "shop_orders"})
	if p.NotFound || p.Ambiguous || p.Name != "shop_orders" || p.Kind != "sql" || p.Database != "" {
		t.Fatalf("payload head = %+v", p)
	}
	checkRepos(t, p.Repos, []repoWant{{repo: "shop-svc", readers: 3, writers: 4, lines: []string{
		"read extracted legacy_orders shop/legacy.py:5", // excluded from declared data, not from models
		"read extracted  shop/orders.py:6",
		"read extracted open_orders shop/orders.py:10",
		"write extracted close_orders shop/orders.py:14", // filter().delete() is no read
		"write inferred add_order shop/orders.py:19",     // order.save()
		"write extracted replace_order shop/orders.py:25",
		"write ambiguous reset shop/orders.py:36",
	}}})
	for _, l := range p.Repos[0].Lines {
		if l.Provenance != "orm" || l.Hops != 0 {
			t.Errorf("line = %+v, want provenance orm and no hops", l)
		}
	}
	want := []MappedModelRef{{Repo: "shop-svc", Model: "shop.models.Order", FilePath: "shop/models.py", Line: 8, NameSource: "explicit"}}
	if !reflect.DeepEqual(p.Models, want) {
		t.Errorf("models = %+v, want %+v", p.Models, want)
	}
	if len(p.UnresolvedCalls) != 0 || p.UnresolvedCallCount != 0 || len(p.ModelTablesMissing) != 0 {
		t.Errorf("unresolved calls %v, model tables missing %v; want none", p.UnresolvedCalls, p.ModelTablesMissing)
	}
	for _, s := range []string{"shop_orders (sql)", "Models:", "shop.models.Order  shop/models.py:8"} {
		if !strings.Contains(text, s) {
			t.Errorf("text lacks %q:\n%s", s, text)
		}
	}
}

func TestIntegration_ModelTables(t *testing.T) {
	dbs := djangoMembers(t, true)
	all := dataWorkspace(dbs, "billing-svc", "shop-svc")

	t.Run("explicit table name", func(t *testing.T) { checkShopOrders(t, all) })

	t.Run("default table name", func(t *testing.T) {
		p, _ := dataContext(t, all, map[string]any{"name": "billing_invoice"})
		checkRepos(t, p.Repos, []repoWant{{repo: "billing-svc", readers: 1, writers: 1, lines: []string{
			"both inferred record_invoice billing/service.py:11",
		}}})
		if len(p.Models) != 1 || p.Models[0].NameSource != "default" {
			t.Errorf("models = %+v", p.Models)
		}
	})

	t.Run("two members map one name", func(t *testing.T) {
		p, _ := dataContext(t, all, map[string]any{"name": "tasks"})
		want := []DataCandidate{{Kind: "sql", Repo: "billing-svc"}, {Kind: "sql", Repo: "shop-svc"}}
		if !p.Ambiguous || !reflect.DeepEqual(p.Candidates, want) || len(p.Models) != 0 {
			t.Fatalf("payload = %+v, want ambiguous over %+v", p, want)
		}
		p, _ = dataContext(t, all, map[string]any{"name": "tasks", "repo": "shop-svc"})
		checkRepos(t, p.Repos, []repoWant{{repo: "shop-svc", readers: 1, lines: []string{
			"read extracted pending_jobs shop/orders.py:40",
		}}})
		if len(p.Models) != 1 || p.Models[0].Model != "shop.models.Job" {
			t.Errorf("models = %+v, want shop.models.Job alone", p.Models)
		}
	})

	t.Run("a table nothing accesses", func(t *testing.T) {
		p, text := dataContext(t, all, map[string]any{"name": "shop_tag", "kind": "sql"})
		if p.NotFound || p.Ambiguous || p.Repos == nil || len(p.Repos) != 0 || len(p.Models) != 1 {
			t.Fatalf("payload = %+v, want an answer with no repo and one model", p)
		}
		if !strings.Contains(text, "No code reads or writes it.") {
			t.Errorf("text:\n%s", text)
		}
	})

	t.Run("a built-in model", func(t *testing.T) {
		p, text := dataContext(t, all, map[string]any{"name": "auth_user"})
		want := []MappedModelRef{{Repo: "shop-svc", Model: "django.contrib.auth.models.User", NameSource: "builtin"}}
		if !reflect.DeepEqual(p.Models, want) || len(p.Repos) != 1 || p.Repos[0].Readers != 1 {
			t.Fatalf("payload = %+v", p)
		}
		if !strings.Contains(text, "django.contrib.auth.models.User  (builtin)") {
			t.Errorf("text:\n%s", text)
		}
	})

	// FR-013: the declared container is linked to the caller in the other
	// member, the model's table is not.
	t.Run("callers are not readers or writers", func(t *testing.T) {
		p, _ := dataContext(t, all, map[string]any{"name": "order_audit"})
		i := slices.IndexFunc(p.Repos, func(r RepoDataAccess) bool { return r.Repo == "billing-svc" })
		if i < 0 || p.Repos[i].Readers != 1 {
			t.Fatalf("setup: order_audit does not reach billing-svc: %+v", p)
		}
		hits := func(name string) []string {
			s, _ := wsCall[SymbolContextPayload](t, all, "", "get_symbol_context", map[string]any{"name": name, "repo": "billing-svc"})
			var out []string
			for _, h := range s.DataAccess {
				out = append(out, h.Direction+" "+h.Name)
			}
			return out
		}
		if got := hits("bill_open_orders"); !reflect.DeepEqual(got, []string{"read order_audit"}) {
			t.Errorf("bill_open_orders data_access = %v, want only the declared container", got)
		}
		// checkShopOrders above pins that shop_orders lists no billing-svc line.
	})

	t.Run("listing", func(t *testing.T) {
		p, _ := wsCall[DataListPayload](t, all, "", "list_data_containers", map[string]any{"kind": "sql"})
		var got []DataContainer
		for _, d := range p.Databases {
			got = append(got, d.Containers...)
		}
		row := func(name, repo string, readers, writers int, repos ...string) DataContainer {
			return DataContainer{Name: name, Repo: repo, Readers: readers, Writers: writers, Repos: append([]string{}, repos...)}
		}
		want := []DataContainer{
			row("auth_user", "shop-svc", 1, 0, "shop-svc"),
			row("billing_invoice", "billing-svc", 1, 1, "billing-svc"),
			row("shop_customer", "shop-svc", 1, 1, "shop-svc"),
			row("shop_orders", "shop-svc", 3, 4, "shop-svc"),
			row("shop_tag", "shop-svc", 0, 0),
			row("tasks", "billing-svc", 1, 0, "billing-svc"),
			row("tasks", "shop-svc", 1, 0, "shop-svc"),
		}
		if !reflect.DeepEqual(got, want) || p.UnresolvedCallCount != 0 || len(p.ModelTablesMissing) != 0 {
			t.Errorf("containers = %+v\nwant %+v\n(payload %+v)", got, want, p)
		}
	})
}

// managerFiles add a model whose manager has a reading, a writing and an
// unclear method, one method that returns a row, and a caller of each.
var managerFiles = map[string]string{
	"shop/stock.py": `from django.db import models


class StockQuery(models.QuerySet):
    def low(self):
        return self.filter(count__lt=5)


class StockManager(models.Manager.from_queryset(StockQuery)):
    def restock(self):
        self.low().update(count=5)

    def sync(self):
        return push(self)

    def newest(self):
        return self.order_by("-id").first()


class Stock(models.Model):
    count = models.IntegerField()
    objects = StockManager()

    class Meta:
        db_table = "shop_stock"
`,
	"shop/shelves.py": `from shop.stock import Stock


def low_stock():
    return Stock.objects.low()


def refill():
    Stock.objects.restock()


def sync_stock():
    Stock.objects.sync()


def empty_newest():
    stock = Stock.objects.newest()
    stock.save()
`,
}

// An access through a method the project defines names that method and takes
// its direction from the method's body (US2).
func TestIntegration_ModelTables_ProjectMethods(t *testing.T) {
	src := t.TempDir()
	if err := os.CopyFS(src, os.DirFS(filepath.Join(djangoFixture, "shop-svc"))); err != nil {
		t.Fatal(err)
	}
	for path, body := range managerFiles {
		if err := os.WriteFile(filepath.Join(src, path), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db := testdb.Scratch(t, "mt_methods")
	indexDataRepo(t, db, copyFixtureRepo(t, src), indexer.Options{})
	w := dataWorkspace(map[string]*storage.DB{"shop-svc": db}, "shop-svc")

	p, text := dataContext(t, w, map[string]any{"name": "shop_stock"})
	if len(p.Repos) != 1 {
		t.Fatalf("payload = %+v, want one repo", p)
	}
	lines := append(slices.Clone(p.Repos[0].Lines), p.Repos[0].ReferenceLines...)
	var got []string
	for _, l := range lines {
		got = append(got, strings.Join([]string{l.Direction, l.ConfidenceClass, l.Symbol, l.Via, l.ViaScip}, " | "))
		if l.Hops != 0 || l.Provenance != "orm" {
			t.Errorf("line = %+v, want provenance orm and no hops", l)
		}
	}
	const pkg = "python . shop.stock . "
	want := []string{
		"read | inferred | low_stock | StockQuery.low | " + pkg + "StockQuery#low().",
		"write | inferred | refill | StockManager.restock | " + pkg + "StockManager#restock().",
		"both | inferred | empty_newest | StockManager.newest | " + pkg + "StockManager#newest().",
		"reference | inferred | sync_stock | StockManager.sync | " + pkg + "StockManager#sync().",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, method := range []string{"StockQuery.low", "StockManager.restock", "StockManager.sync"} {
		if !strings.Contains(text, "via "+method) {
			t.Errorf("text lacks via %s:\n%s", method, text)
		}
	}
	if regexp.MustCompile(`\d+ hops?\b`).MatchString(text) {
		t.Errorf("text counts hops:\n%s", text)
	}
}

// Without a declaration the answers are the same (US1 scenario 5).
func TestIntegration_ModelTables_NoDeclaration(t *testing.T) {
	dbs := djangoMembers(t, false)
	checkShopOrders(t, dataWorkspace(dbs, "billing-svc", "shop-svc"))
}

// A member with Python files and no current model facts is named, on an
// answer and on a not-found one; a member without Python is not.
func TestIntegration_ModelTables_Missing(t *testing.T) {
	dbs := djangoMembers(t, false)
	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, "README.md"), []byte("# docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dbs["docs"] = testdb.Scratch(t, "mt_docs")
	indexDataRepo(t, dbs["docs"], copyFixtureRepo(t, plain), indexer.Options{})
	all := dataWorkspace(dbs, "billing-svc", "docs", "shop-svc")
	exec := func(slug, q string) {
		t.Helper()
		if _, err := dbs[slug].Pool.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec("docs", `DELETE FROM model_tables_meta`)
	exec("billing-svc", `DELETE FROM model_tables_meta`)
	missing := []string{"billing-svc"}

	p, text := dataContext(t, all, map[string]any{"name": "shop_orders"})
	if !reflect.DeepEqual(p.ModelTablesMissing, missing) || !strings.Contains(text, "Model tables unknown for: billing-svc") {
		t.Errorf("answer: missing = %v, text:\n%s", p.ModelTablesMissing, text)
	}

	exec("billing-svc", `INSERT INTO model_tables_meta (id, version, metrics) VALUES (1, '0', '{}')`)
	p, text = dataContext(t, all, map[string]any{"name": "nope"})
	if !p.NotFound || !reflect.DeepEqual(p.ModelTablesMissing, missing) {
		t.Errorf("not found: %+v", p)
	}
	for _, s := range []string{"model classes", "lens reindex", "Model tables unknown for: billing-svc"} {
		if !strings.Contains(text, s) {
			t.Errorf("text lacks %q:\n%s", s, text)
		}
	}
	// The scope is the answer's: a member outside it is not named.
	if p, _ = dataContext(t, all, map[string]any{"name": "shop_orders", "repo": "shop-svc"}); len(p.ModelTablesMissing) != 0 {
		t.Errorf("repo=shop-svc: missing = %v", p.ModelTablesMissing)
	}

	l, text := wsCall[DataListPayload](t, all, "", "list_data_containers", nil)
	if !reflect.DeepEqual(l.ModelTablesMissing, missing) || !strings.Contains(text, "Model tables unknown for: billing-svc") {
		t.Errorf("list: missing = %v, text:\n%s", l.ModelTablesMissing, text)
	}
}
