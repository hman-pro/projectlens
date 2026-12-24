//go:build integration

package mcpserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/datastore"
	"github.com/hman-pro/projectlens/internal/indexer"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// One table known from a .sql migration and from a model (spec 013 US4), and
// the tables of a function and of a re-indexed member (US3). The Django
// fixture gets the migrations, the Go code and one more Python function here.

// joinedFiles are added to each member's copy of the fixture.
var joinedFiles = map[string]map[string]string{
	"shop-svc": {
		"db/migrations/001_init.sql": "CREATE TABLE shop_orders (\n    id serial PRIMARY KEY,\n    total int NOT NULL\n);\n\n" +
			"CREATE TABLE sales.shop_customer (\n    id serial PRIMARY KEY,\n    name text\n);\n",
		"go.mod": "module example.com/shop\n\ngo 1.22\n",
		"store/orders.go": `package store

func ListOrders() string { return "SELECT id FROM shop_orders" }

func AddCustomer() string { return "INSERT INTO sales.shop_customer (name) VALUES ($1)" }
`,
		"shop/reports.py": `from shop.models import Customer, Order


def sync_customers():
    for order in Order.objects.all():
        Customer.objects.create(name=str(order.total))
`,
	},
	"billing-svc": {
		"db/migrations/001_init.sql": "CREATE TABLE sales.tasks (\n    id serial PRIMARY KEY\n);\n",
	},
}

// joinedRepos copies both members with joinedFiles into git repos.
func joinedRepos(t *testing.T) map[string]string {
	t.Helper()
	repos := map[string]string{}
	for slug, files := range joinedFiles {
		src := t.TempDir()
		if err := os.CopyFS(src, os.DirFS(filepath.Join(djangoFixture, slug))); err != nil {
			t.Fatal(err)
		}
		for path, body := range files {
			full := filepath.Join(src, path)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		repos[slug] = copyFixtureRepo(t, src)
	}
	return repos
}

// joinedMembers indexes both members, running the stages in order.
func joinedMembers(t *testing.T, repos map[string]string, stages ...string) map[string]*storage.DB {
	t.Helper()
	dbs := map[string]*storage.DB{}
	for slug, repo := range repos {
		dbs[slug] = testdb.Scratch(t, "mj_"+slug[:4])
		runStages(t, dbs[slug], repo, stages...)
	}
	return dbs
}

func runStages(t *testing.T, db *storage.DB, repo string, stages ...string) {
	t.Helper()
	for _, stage := range stages {
		switch stage {
		case "code":
			indexDataRepo(t, db, repo, indexer.Options{})
		case "code again": // an ordinary, incremental run
			runIncremental(t, db, repo)
		case "datastore":
			cfg := datastore.Config{
				Engines:      []datastore.EngineConfig{{Name: "postgres", MigrationPaths: []string{"db/migrations/*.sql"}}},
				SQLScanPaths: []string{"store/*.go"},
			}
			if _, err := datastore.IndexDatastore(context.Background(), db, repo, cfg); err != nil {
				t.Fatalf("index datastore %s: %v", repo, err)
			}
		}
	}
}

// runIncremental is an ordinary code run.
func runIncremental(t *testing.T, db *storage.DB, repo string) {
	t.Helper()
	if _, err := indexer.New(db, nil, nil, repo, classifier.DefaultConfig(), indexer.Options{}).Run(context.Background(), false); err != nil {
		t.Fatalf("incremental index %s: %v", repo, err)
	}
}

// joinedAnswers is what the three tools answer about the joined tables.
type joinedAnswers struct {
	Orders, Customers, Tasks DataContextPayload
	List                     []DataContainer
	Sync, Go                 []string
}

func tableContainers(t *testing.T, w *Workspace, args map[string]any) []DataContainer {
	t.Helper()
	p, _ := wsCall[DataListPayload](t, w, "", "list_data_containers", args)
	var out []DataContainer
	for _, d := range p.Databases {
		for _, c := range d.Containers {
			c.Name = d.Kind + " " + c.Name
			out = append(out, c)
		}
	}
	return out
}

func symbolHits(t *testing.T, w *Workspace, name string) []string {
	t.Helper()
	s, _ := wsCall[SymbolContextPayload](t, w, "", "get_symbol_context", map[string]any{"name": name, "repo": "shop-svc"})
	var out []string
	for _, h := range s.DataAccess {
		out = append(out, h.Direction+" "+h.Kind+" "+h.Name+" "+h.Provenance)
	}
	return out
}

func answersOf(t *testing.T, dbs map[string]*storage.DB) joinedAnswers {
	t.Helper()
	w := dataWorkspace(dbs, "billing-svc", "shop-svc")
	var a joinedAnswers
	a.Orders, _ = dataContext(t, w, map[string]any{"name": "shop_orders"})
	a.Customers, _ = dataContext(t, w, map[string]any{"name": "shop_customer"})
	a.Tasks, _ = dataContext(t, w, map[string]any{"name": "tasks"})
	a.List = tableContainers(t, w, nil)
	a.Sync, a.Go = symbolHits(t, w, "sync_customers"), symbolHits(t, w, "ListOrders")
	return a
}

var joinedCustomerLines = []string{
	"read inferred customers shop/orders.py:29",
	"write ambiguous reset shop/orders.py:36",
	"write inferred sync_customers shop/reports.py:6",
	"write extracted AddCustomer store/orders.go:5",
}

func TestIntegration_ModelTables_Joined(t *testing.T) {
	repos := joinedRepos(t)
	dbs := joinedMembers(t, repos, "code", "datastore")
	w := dataWorkspace(dbs, "billing-svc", "shop-svc")
	got := answersOf(t, dbs)

	t.Run("one table with columns and both languages", func(t *testing.T) {
		p := got.Orders
		if p.Name != "shop_orders" || p.Kind != "postgres" || p.Ambiguous || len(p.Columns) != 2 || len(p.Models) != 1 || len(p.Repos) != 1 {
			t.Fatalf("payload = %+v", p)
		}
		var provenances []string
		for _, l := range p.Repos[0].Lines {
			if !slices.Contains(provenances, l.Provenance) {
				provenances = append(provenances, l.Provenance)
			}
		}
		slices.Sort(provenances)
		if !reflect.DeepEqual(provenances, []string{"orm", "sql_scanner"}) || p.Repos[0].Readers != 5 || p.Repos[0].Writers != 4 {
			t.Errorf("repo = %+v, provenances %v", p.Repos[0], provenances)
		}
	})

	t.Run("a model without the migration's schema", func(t *testing.T) {
		p := got.Customers
		if p.Name != "sales.shop_customer" || p.Kind != "postgres" || len(p.Columns) != 2 || len(p.Models) != 1 || len(p.Repos) != 1 {
			t.Fatalf("payload = %+v", p)
		}
		if rows := lineRows(p.Repos[0].Lines); !reflect.DeepEqual(rows, joinedCustomerLines) {
			t.Errorf("lines = %q, want %q", rows, joinedCustomerLines)
		}
	})

	t.Run("kind filters after the join", func(t *testing.T) {
		for _, kind := range []string{"sql", "postgres"} {
			p, _ := dataContext(t, w, map[string]any{"name": "shop_orders", "kind": kind})
			if !reflect.DeepEqual(p.Repos, got.Orders.Repos) || p.Kind != "postgres" {
				t.Errorf("kind %s: payload = %+v", kind, p)
			}
		}
		if p, _ := dataContext(t, w, map[string]any{"name": "shop_orders", "kind": "cosmos"}); !p.NotFound {
			t.Errorf("kind cosmos: payload = %+v", p)
		}
		sql := tableContainers(t, w, map[string]any{"kind": "sql"})
		for _, c := range got.List {
			if !slices.ContainsFunc(sql, func(s DataContainer) bool { return reflect.DeepEqual(s, c) }) {
				t.Errorf("kind sql lacks %+v: %+v", c, sql)
			}
		}
	})

	t.Run("each table once, with the counts of get_data_context", func(t *testing.T) {
		row := func(name, repo string, readers, writers int, repos ...string) DataContainer {
			return DataContainer{Name: name, Repo: repo, Readers: readers, Writers: writers, Repos: append([]string{}, repos...)}
		}
		want := []DataContainer{
			row("postgres sales.shop_customer", "shop-svc", 1, 3, "shop-svc"),
			row("postgres sales.tasks", "billing-svc", 1, 0, "billing-svc"),
			row("postgres shop_orders", "shop-svc", 5, 4, "shop-svc"),
			row("sql auth_user", "shop-svc", 1, 0, "shop-svc"),
			row("sql billing_invoice", "billing-svc", 1, 1, "billing-svc"),
			row("sql shop_tag", "shop-svc", 0, 0),
			row("sql tasks", "shop-svc", 1, 0, "shop-svc"),
		}
		if !reflect.DeepEqual(got.List, want) {
			t.Errorf("containers = %+v\nwant %+v", got.List, want)
		}
		for i, p := range []DataContextPayload{got.Customers, got.Orders} {
			c := want[[]int{0, 2}[i]]
			if r := p.Repos[0]; r.Readers != c.Readers || r.Writers != c.Writers {
				t.Errorf("%s: get_data_context counts %d/%d, list %d/%d", p.Name, r.Readers, r.Writers, c.Readers, c.Writers)
			}
		}
	})

	t.Run("tables of two members stay apart", func(t *testing.T) {
		want := []DataCandidate{{Kind: "postgres", Repo: "billing-svc"}, {Kind: "sql", Repo: "shop-svc"}}
		if !got.Tasks.Ambiguous || !reflect.DeepEqual(got.Tasks.Candidates, want) {
			t.Errorf("tasks = %+v, want ambiguous over %+v", got.Tasks, want)
		}
		p, _ := dataContext(t, w, map[string]any{"name": "tasks", "repo": "billing-svc"})
		if p.Name != "sales.tasks" || len(p.Repos) != 1 || p.Repos[0].Readers != 1 {
			t.Errorf("repo billing-svc = %+v", p)
		}
	})

	t.Run("a function's tables and directions", func(t *testing.T) {
		want := []string{"write postgres sales.shop_customer orm", "read postgres shop_orders orm"}
		if !reflect.DeepEqual(got.Sync, want) {
			t.Errorf("sync_customers = %q, want %q", got.Sync, want)
		}
		if want := []string{"read postgres shop_orders sql_scanner"}; !reflect.DeepEqual(got.Go, want) {
			t.Errorf("ListOrders = %q, want %q", got.Go, want)
		}
	})

	// The join runs at answer time, so another stage order, or a re-run of one
	// stage alone, gives the same table, name, kind, columns and Python lines.
	// The Go lines are not the join's: the SQL scanner drops a reference whose
	// Go symbol is not stored yet, so index-datastore has to run after the
	// code stage, and they are asserted above for that order only.
	want := withoutGoLines(got)
	for name, stages := range map[string][]string{
		"datastore first":       {"datastore", "code"},
		"datastore, code, both": {"datastore", "code", "datastore"},
		"code re-run":           {"code", "datastore", "code again"},
		"datastore re-run":      {"code", "datastore", "datastore"},
	} {
		t.Run(name, func(t *testing.T) {
			if other := withoutGoLines(answersOf(t, joinedMembers(t, repos, stages...))); !reflect.DeepEqual(other, want) {
				t.Errorf("answers differ:\n%+v\nwant\n%+v", other, want)
			}
		})
	}
}

// withoutGoLines drops what comes from the SQL scanner: its lines, the counts
// that include them (recounted from the lines left, and dropped from the list
// for the two tables Go code uses) and the Go function's hits.
func withoutGoLines(a joinedAnswers) joinedAnswers {
	for _, p := range []*DataContextPayload{&a.Orders, &a.Customers, &a.Tasks} {
		repos := slices.Clone(p.Repos)
		for i, r := range repos {
			r.Lines = slices.DeleteFunc(slices.Clone(r.Lines), func(l DataLine) bool { return l.Provenance == "sql_scanner" })
			r.Readers, r.Writers = 0, 0
			for _, l := range r.Lines {
				if l.Direction != "write" {
					r.Readers++
				}
				if l.Direction != "read" {
					r.Writers++
				}
			}
			repos[i] = r
		}
		p.Repos = repos
		if p.Scope != nil {
			scope := *p.Scope
			scope.Counts = nil
			p.Scope = &scope
		}
	}
	a.List = slices.Clone(a.List)
	for i, c := range a.List {
		if c.Name == "postgres shop_orders" || c.Name == "postgres sales.shop_customer" {
			a.List[i].Readers, a.List[i].Writers = 0, 0
		}
	}
	a.Go = nil
	return a
}

// A deleted model's table is gone after a re-index (spec 013 US3 scenario 3).
func TestIntegration_ModelTables_DeletedModel(t *testing.T) {
	dbs := map[string]*storage.DB{"shop-svc": testdb.Scratch(t, "mj_deleted")}
	repo := copyFixtureRepo(t, filepath.Join(djangoFixture, "shop-svc"))
	indexDataRepo(t, dbs["shop-svc"], repo, indexer.Options{})
	w := dataWorkspace(dbs, "shop-svc")
	has := func(name string) bool {
		return slices.ContainsFunc(tableContainers(t, w, nil), func(c DataContainer) bool { return c.Name == "sql "+name })
	}
	if !has("shop_tag") || !has("tasks") {
		t.Fatal("setup: shop_tag and tasks are not listed")
	}

	path := filepath.Join(repo, "shop/models.py")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	without := string(src)
	for _, model := range []string{
		"class Job(models.Model):\n    class Meta:\n        db_table = \"tasks\"\n\n\n",
		"class Tag(models.Model):\n    label = models.TextField()\n\n\n",
	} {
		without = strings.Replace(without, model, "", 1)
	}
	if err := os.WriteFile(path, []byte(without), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"-c", "commit.gpgsign=false", "commit", "-q", "-am", "drop models").CombinedOutput(); err != nil {
		t.Fatalf("commit: %v: %s", err, out)
	}
	runIncremental(t, dbs["shop-svc"], repo)
	if has("shop_tag") || has("tasks") {
		t.Errorf("deleted models' tables are still listed: %+v", tableContainers(t, w, nil))
	}
	for _, name := range []string{"shop_tag", "tasks"} {
		if p, _ := dataContext(t, w, map[string]any{"name": name}); !p.NotFound {
			t.Errorf("%s = %+v, want not found", name, p)
		}
	}
}
