//go:build integration

package indexer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/testdb"
)

const djangoFixture = "../../testdata/django-workspace"

// djangoRepo copies one Django fixture member into a temp git repo.
func djangoRepo(t *testing.T, member string) string {
	t.Helper()
	dst := t.TempDir()
	copyTree(t, filepath.Join(djangoFixture, member), dst)
	runGit(t, dst, "init", "-q", "-b", "main")
	commitAll(t, dst, "fixture")
	return dst
}

func djangoDeclaration(t *testing.T) *dataaccess.Compiled {
	t.Helper()
	cfg, err := config.Load(filepath.Join(djangoFixture, "index.yaml"))
	if err != nil {
		t.Fatalf("load fixture config: %v", err)
	}
	decl, err := dataaccess.Compile(cfg.Datastore.Data, cfg.Resolution.AmbiguityCap)
	if err != nil {
		t.Fatalf("compile declaration: %v", err)
	}
	return decl
}

// ormEdgeRows renders every orm edge as
// "source|edge_type|class|confidence|table|line", source being the function's
// name or "file:<path>".
func ormEdgeRows(t *testing.T, db *storage.DB) []string {
	t.Helper()
	rows := queryStrings(t, db, `
		SELECT concat_ws('|',
		       CASE e.source_type WHEN 'symbol' THEN s.name ELSE 'file:' || f.path END,
		       e.edge_type, e.confidence_class, round(e.confidence::numeric, 2)::text,
		       n.name, e.properties->>'line', e.properties->>'for_classes')
		FROM edges e
		JOIN datastore_tables n ON n.id = e.target_id AND n.origin = 'model'
		LEFT JOIN symbols s ON e.source_type = 'symbol' AND s.id = e.source_id
		LEFT JOIN files f ON e.source_type = 'file' AND f.id = e.source_id
		WHERE e.provenance = 'orm'`)
	slices.Sort(rows)
	return rows
}

func modelRows(t *testing.T, db *storage.DB) []string {
	t.Helper()
	rows := queryStrings(t, db, `
		SELECT concat_ws('|', m.model, COALESCE(t.name, '-'), m.name_source, m.file_path, m.line::text)
		FROM mapped_models m LEFT JOIN datastore_tables t ON t.id = m.table_id`)
	slices.Sort(rows)
	return rows
}

var shopEdges = []string{
	"add_order|writes_table|inferred|0.80|shop_orders|19",
	"close_orders|writes_table|extracted|1.00|shop_orders|14",
	"customers|reads_table|inferred|0.80|shop_customer|29",
	"file:shop/orders.py|reads_table|extracted|1.00|shop_orders|6",
	"legacy_orders|reads_table|extracted|1.00|shop_orders|5",
	"open_orders|reads_table|extracted|1.00|shop_orders|10",
	"pending_jobs|reads_table|extracted|1.00|tasks|40",
	// The extracted create outranks the earlier inferred save.
	"replace_order|writes_table|extracted|1.00|shop_orders|25",
	"reset|writes_table|ambiguous|0.50|shop_customer|36",
	"reset|writes_table|ambiguous|0.50|shop_orders|36",
	"users|reads_table|extracted|1.00|auth_user|44",
}

var shopModels = []string{
	"django.contrib.auth.models.User|auth_user|builtin||0",
	"shop.models.Archive|-|unreadable|shop/models.py|28",
	"shop.models.Customer|shop_customer|default|shop/models.py|15",
	"shop.models.Job|tasks|explicit|shop/models.py|19",
	"shop.models.Order|shop_orders|explicit|shop/models.py|8",
	"shop.models.Tag|shop_tag|default|shop/models.py|24",
}

func checkRows(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n  got:  %s\n  want: %s", what, strings.Join(got, "\n        "), strings.Join(want, "\n        "))
	}
}

// TestIndexer_ModelTables: a code run stores the member's mapped tables,
// models, orm edges and counts, the same with a data declaration, whose
// exclusions do not apply.
func TestIndexer_ModelTables(t *testing.T) {
	for name, opts := range map[string]Options{
		"without a declaration": {},
		"with a declaration":    {Data: djangoDeclaration(t)},
	} {
		t.Run(name, func(t *testing.T) {
			db := testdb.Scratch(t, "ix_models")
			runIndexerWith(t, db, djangoRepo(t, "shop-svc"), true, opts)
			checkRows(t, "edges", ormEdgeRows(t, db), shopEdges)
			checkRows(t, "models", modelRows(t, db), shopModels)
			checkCounts(t, db, map[string]any{"tables": 5.0, "models_without_table": 1.0, "accesses": 11.0,
				"unattached": map[string]any{"no_table_name": 1.0}})
		})
	}
}

// TestIndexer_ModelTables_NoOp: with no file changed, facts that are missing
// or of another version are stored again, and current ones are left alone.
func TestIndexer_ModelTables_NoOp(t *testing.T) {
	db := testdb.Scratch(t, "ix_models_noop")
	ctx := context.Background()
	repo := djangoRepo(t, "shop-svc")
	runIndexerWith(t, db, repo, true, Options{})
	exec := func(q string) {
		t.Helper()
		if _, err := db.Pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	rerun := func() {
		t.Helper()
		stats, err := New(db, nil, nil, repo, classifier.DefaultConfig(), Options{}).Run(ctx, false)
		if err != nil || stats.FilesProcessed != 0 {
			t.Fatalf("setup: second run = %+v, %v; want the no-op path", stats, err)
		}
	}
	for name, spoil := range map[string]string{
		"missing":     `DELETE FROM model_tables_meta`,
		"old version": `UPDATE model_tables_meta SET version = '0'`,
	} {
		exec(spoil)
		exec(`DELETE FROM edges WHERE provenance = 'orm'`)
		exec(`DELETE FROM mapped_models`)
		rerun()
		checkRows(t, name+": edges", ormEdgeRows(t, db), shopEdges)
		checkRows(t, name+": models", modelRows(t, db), shopModels)
	}

	exec(`DELETE FROM mapped_models`)
	rerun()
	if rows := modelRows(t, db); len(rows) != 0 {
		t.Errorf("current facts were stored again: %v", rows)
	}
}

// TestIndexer_ModelTables_Incremental: an ordinary run after one file changed
// moves the edges of the unchanged files to a renamed table, and drops the rows
// of a removed function and a removed model.
func TestIndexer_ModelTables_Incremental(t *testing.T) {
	db := testdb.Scratch(t, "ix_models_incr")
	repo := djangoRepo(t, "shop-svc")
	runIndexerWith(t, db, repo, true, Options{})
	edit := func(path, old, new string) {
		t.Helper()
		full := filepath.Join(repo, path)
		src, err := os.ReadFile(full)
		if err != nil || !strings.Contains(string(src), old) {
			t.Fatalf("setup: %s lacks %q: %v", path, old, err)
		}
		writeFile(t, full, strings.Replace(string(src), old, new, 1))
		commitAll(t, repo, "edit "+path)
		stats, err := New(db, nil, nil, repo, classifier.DefaultConfig(), Options{}).Run(context.Background(), false)
		if err != nil || stats.FilesProcessed != 1 {
			t.Fatalf("setup: incremental run = %+v, %v; want one file", stats, err)
		}
	}
	renamed := func(rows []string) []string {
		out := make([]string, len(rows))
		for i, r := range rows {
			out[i] = strings.Replace(r, "shop_orders", "sales_orders", 1)
		}
		slices.Sort(out)
		return out
	}

	edit("shop/models.py", `db_table = "shop_orders"`, `db_table = "sales_orders"`)
	// legacy.py and orders.py are unchanged; their edges follow the new name.
	checkRows(t, "renamed: edges", ormEdgeRows(t, db), renamed(shopEdges))
	checkRows(t, "renamed: tables", queryStrings(t, db, `SELECT name FROM datastore_tables WHERE origin = 'model' ORDER BY name COLLATE "C"`),
		[]string{"auth_user", "sales_orders", "shop_customer", "shop_tag", "tasks"})

	edit("shop/orders.py", "def close_orders():\n    Order.objects.filter(total=0).delete()\n", "")
	// Two lines shorter from close_orders on.
	want := []string{
		"add_order|writes_table|inferred|0.80|sales_orders|17",
		"customers|reads_table|inferred|0.80|shop_customer|27",
		"file:shop/orders.py|reads_table|extracted|1.00|sales_orders|6",
		"legacy_orders|reads_table|extracted|1.00|sales_orders|5",
		"open_orders|reads_table|extracted|1.00|sales_orders|10",
		"pending_jobs|reads_table|extracted|1.00|tasks|38",
		"replace_order|writes_table|extracted|1.00|sales_orders|23",
		"reset|writes_table|ambiguous|0.50|sales_orders|34",
		"reset|writes_table|ambiguous|0.50|shop_customer|34",
		"users|reads_table|extracted|1.00|auth_user|42",
	}
	checkRows(t, "removed function: edges", ormEdgeRows(t, db), want)

	// Two models swap their tables: functions of unchanged files survive and
	// stop accessing a table that survives too. Their symbols keep their ids,
	// so only replacing the edges drops the old ones (a changed file's symbols
	// are new, and their old edges go as orphans).
	mapped := func(order, job string) string {
		return "db_table = \"" + order + "\"\n\n\nclass Customer(models.Model):\n    name = models.TextField()\n\n\n" +
			"class Job(models.Model):\n    class Meta:\n        db_table = \"" + job + "\""
	}
	swapped := make([]string, len(want))
	for i, r := range want {
		swapped[i] = strings.NewReplacer("|sales_orders|", "|tasks|", "|tasks|", "|sales_orders|").Replace(r)
	}
	slices.Sort(swapped)
	edit("shop/models.py", mapped("sales_orders", "tasks"), mapped("tasks", "sales_orders"))
	checkRows(t, "swapped tables: edges", ormEdgeRows(t, db), swapped)
	edit("shop/models.py", mapped("tasks", "sales_orders"), mapped("sales_orders", "tasks"))
	checkRows(t, "swapped back: edges", ormEdgeRows(t, db), want)

	edit("shop/models.py", "class Job(models.Model):\n    class Meta:\n        db_table = \"tasks\"\n", "")
	want = slices.DeleteFunc(want, func(r string) bool { return strings.HasPrefix(r, "pending_jobs|") })
	checkRows(t, "removed model: edges", ormEdgeRows(t, db), want)
	if rows := modelRows(t, db); len(rows) != len(shopModels)-1 || slices.ContainsFunc(rows, func(r string) bool { return strings.HasPrefix(r, "shop.models.Job|") }) {
		t.Errorf("removed model: models = %v", rows)
	}
	if n := count(t, db, `SELECT count(*) FROM datastore_tables WHERE origin = 'model' AND name = 'tasks'`); n != 0 {
		t.Errorf("removed model: its table is still stored")
	}
	assertNoOrphanEdges(t, db)
}

// managePy is the part of Django's generated manage.py the project rule reads.
const managePy = "import sys\n\nfrom django.core.management import execute_from_command_line\n\nexecute_from_command_line(sys.argv)\n"

// djangoSubdirRepo is shop-svc's code under backend/, without its packaging
// file, plus the given files.
func djangoSubdirRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	repo := tempRepo(t, files)
	copyTree(t, filepath.Join(djangoFixture, "shop-svc", "shop"), filepath.Join(repo, "backend", "shop"))
	commitAll(t, repo, "backend")
	return repo
}

// underBackend moves the file paths of expected rows under backend/.
func underBackend(rows []string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = strings.NewReplacer("file:shop/", "file:backend/shop/", "|shop/", "|backend/shop/").Replace(r)
	}
	slices.Sort(out)
	return out
}

// TestIndexer_ModelTables_ManagePySubdirectory: a Django project in a
// subdirectory with only manage.py lists the same tables and accesses as one
// at the repository root, also below a packaging file.
func TestIndexer_ModelTables_ManagePySubdirectory(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no other marker":      {"backend/manage.py": managePy},
		"packaging file above": {"backend/manage.py": managePy, "pyproject.toml": "[tool.ruff]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			db := testdb.Scratch(t, "ix_models_managepy")
			runIndexerWith(t, db, djangoSubdirRepo(t, files), true, Options{})
			checkRows(t, "edges", ormEdgeRows(t, db), underBackend(shopEdges))
			checkRows(t, "models", modelRows(t, db), underBackend(shopModels))
		})
	}
}

// TestIndexer_ModelTables_ManagePyAdded: an ordinary run after manage.py
// appears re-stores the unchanged files under their new names.
func TestIndexer_ModelTables_ManagePyAdded(t *testing.T) {
	db := testdb.Scratch(t, "ix_models_managepy_add")
	repo := djangoSubdirRepo(t, map[string]string{"README.md": "shop\n"})
	checkPackage := func(want string) {
		t.Helper()
		got := queryStrings(t, db, `SELECT package_name FROM files WHERE path = 'backend/shop/models.py'`)
		if !reflect.DeepEqual(got, []string{want}) {
			t.Errorf("package = %v, want %s", got, want)
		}
	}
	runIndexerWith(t, db, repo, true, Options{})
	checkPackage("backend.shop.models")

	writeFile(t, filepath.Join(repo, "backend/manage.py"), managePy)
	commitAll(t, repo, "add manage.py")
	runIndexerWith(t, db, repo, false, Options{})
	checkPackage("shop.models")
	checkRows(t, "edges", ormEdgeRows(t, db), underBackend(shopEdges))
	checkRows(t, "models", modelRows(t, db), underBackend(shopModels))
	assertNoOrphanEdges(t, db)
	assertMatchesFullRun(t, db, repo)
}

// TestIndexer_ModelTables_ManagePyBoundary: what docs/operations.md says about
// code on both sides of a manage.py project. Table accesses follow a package's
// own name across it and calls do not; accesses through a name that starts with
// the directory need an __init__.py that keeps the directory a package.
func TestIndexer_ModelTables_ManagePyBoundary(t *testing.T) {
	const model = "from django.db import models\n\n\nclass Order(models.Model):\n    pass\n\n\ndef helper():\n    return 1\n"
	view := func(module string) string {
		return "from " + module + " import Order, helper\n\n\ndef listing():\n    helper()\n    return Order.objects.all()\n"
	}
	for name, tt := range map[string]struct {
		files           map[string]string
		accesses, calls int
	}{
		"package beside the directory": {map[string]string{
			"common/models.py": model, "backend/shop/views.py": view("common.models")}, 1, 0},
		// The call is still found: helper is the only one of that name in the project.
		"named through the directory": {map[string]string{
			"backend/shop/models.py": model, "backend/shop/views.py": view("backend.shop.models")}, 0, 1},
		"named through the directory, kept a package": {map[string]string{
			"backend/__init__.py": "", "backend/shop/models.py": model, "backend/shop/views.py": view("backend.shop.models")}, 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			tt.files["backend/manage.py"] = managePy
			db := testdb.Scratch(t, "ix_models_managepy_edge")
			runIndexerWith(t, db, tempRepo(t, tt.files), true, Options{})
			if rows := ormEdgeRows(t, db); len(rows) != tt.accesses {
				t.Errorf("table accesses = %v, want %d", rows, tt.accesses)
			}
			calls := count(t, db, `SELECT count(*) FROM edges e JOIN symbols s ON s.id = e.source_id JOIN symbols g ON g.id = e.target_id
				WHERE e.edge_type = 'calls' AND e.source_type = 'symbol' AND e.target_type = 'symbol' AND s.name = 'listing' AND g.name = 'helper'`)
			if calls != tt.calls {
				t.Errorf("listing -> helper calls = %d, want %d", calls, tt.calls)
			}
		})
	}
}

// TestIndexer_ModelTables_SharedScip: shop/reports.py and
// shop/reports/__init__.py both declare python . shop.reports . report(); its
// orm accesses are skipped, as data accesses are, and the others are stored.
func TestIndexer_ModelTables_SharedScip(t *testing.T) {
	db := testdb.Scratch(t, "ix_models_shared")
	source := "from shop.models import Order\n\n\ndef report():\n    return Order.objects.all()\n"
	repo := tempRepo(t, map[string]string{
		"shop/__init__.py":         "",
		"shop/models.py":           "from django.db import models\n\n\nclass Order(models.Model):\n    pass\n",
		"shop/reports.py":          source,
		"shop/reports/__init__.py": source,
		"shop/single.py":           "from shop.models import Order\n\n\ndef single():\n    Order.objects.create()\n",
	})
	runIndexer(t, db, repo, true)
	checkRows(t, "edges", ormEdgeRows(t, db), []string{"single|writes_table|inferred|0.80|shop_order|5"})
	if n := count(t, db, `SELECT count(*) FROM symbols WHERE name = 'report'`); n == 0 {
		t.Fatal("setup: report() is not stored, so the skip is not the shared id's")
	}
}

// TestIndexer_ModelEdges_NoSourceRow: an access whose file or symbol is not
// stored is skipped, not an error.
func TestIndexer_ModelEdges_NoSourceRow(t *testing.T) {
	db := testdb.Scratch(t, "ix_models_norow")
	idx := New(db, nil, nil, t.TempDir(), classifier.DefaultConfig(), Options{})
	files := []syntax.FileResult{{Path: "a.py", Language: "python", Symbols: []parser.Symbol{{Scip: "python . a . f()."}}}}
	edges, err := idx.modelEdges(context.Background(), files, []dataaccess.TableAccess{
		{File: "a.py", FromSymbol: 0, Table: "t", Direction: dataaccess.DirRead, Class: dataaccess.ClassExtracted, Line: 1},
		{File: "a.py", FromSymbol: -1, Table: "t", Direction: dataaccess.DirWrite, Class: dataaccess.ClassExtracted, Line: 2},
		{File: "gone.py", FromSymbol: 0, Table: "t", Direction: dataaccess.DirRead, Class: dataaccess.ClassExtracted, Line: 3},
	})
	if err != nil || len(edges) != 0 {
		t.Errorf("edges = %v, %v; want none", edges, err)
	}
}

// TestIndexer_ModelEdges_ForClasses: every edge of a function to a table names
// the same classes, or none when it also touches the table for itself (spec 015
// FR-013).
func TestIndexer_ModelEdges_ForClasses(t *testing.T) {
	db := testdb.Scratch(t, "ix_models_for")
	idx := New(db, nil, nil, tempRepo(t, map[string]string{"A.cs": "class A { void F() { } void G() { } }\n"}), classifier.DefaultConfig(), Options{})
	if _, err := idx.Run(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	var files []syntax.FileResult
	var scips []parser.Symbol
	for _, s := range queryStrings(t, db, `SELECT scip_symbol FROM symbols WHERE name IN ('F', 'G') ORDER BY name`) {
		scips = append(scips, parser.Symbol{Scip: s})
	}
	files = append(files, syntax.FileResult{Path: "A.cs", Language: "csharp", Symbols: scips})
	access := func(sym int, table, dir string, line int, classes ...string) dataaccess.TableAccess {
		return dataaccess.TableAccess{File: "A.cs", FromSymbol: sym, Table: table, Direction: dir, Class: dataaccess.ClassInferred, Line: line, For: classes}
	}
	edges, err := idx.modelEdges(context.Background(), files, []dataaccess.TableAccess{
		access(0, "a", dataaccess.DirRead, 1, "X", "Y"), access(0, "a", dataaccess.DirWrite, 2, "X", "Z"),
		access(0, "b", dataaccess.DirRead, 3, "X"), access(0, "b", dataaccess.DirWrite, 4),
		access(1, "a", dataaccess.DirWrite, 5, "Y"),
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range edges {
		got = append(got, fmt.Sprintf("%s %s %v", e.Table, e.EdgeType, e.Properties))
	}
	slices.Sort(got)
	checkRows(t, "edges", got, []string{
		"a reads_table map[for_classes:[X Y Z] line:1]",
		"a writes_table map[for_classes:[X Y Z] line:2]",
		"a writes_table map[for_classes:[Y] line:5]",
		"b reads_table map[line:3]",
		"b writes_table map[line:4]",
	})
}

// TestIndexer_ModelTables_NoSource: a member left with no Python file, or no
// source at all, has current, empty facts and no model table.
func TestIndexer_ModelTables_NoSource(t *testing.T) {
	for name, keepGo := range map[string]bool{"go only": true, "no source": false} {
		t.Run(name, func(t *testing.T) {
			db := testdb.Scratch(t, "ix_models_empty")
			repo := djangoRepo(t, "shop-svc")
			runIndexerWith(t, db, repo, true, Options{})
			if err := os.RemoveAll(filepath.Join(repo, "shop")); err != nil {
				t.Fatal(err)
			}
			if keepGo {
				for path, body := range map[string]string{"go.mod": "module example.com/shop\n\ngo 1.22\n", "main.go": "package main\n\nfunc main() {}\n"} {
					if err := os.WriteFile(filepath.Join(repo, path), []byte(body), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			commitAll(t, repo, "python gone")
			runIndexerWith(t, db, repo, false, Options{})
			if n := count(t, db, `SELECT (SELECT count(*) FROM mapped_models) +
				(SELECT count(*) FROM datastore_tables WHERE origin = 'model') +
				(SELECT count(*) FROM edges WHERE provenance = 'orm')`); n != 0 {
				t.Errorf("%d model table rows left", n)
			}
			m, ok, err := db.ModelTablesMeta(context.Background())
			if err != nil || !ok || m.Metrics["tables"] != 0.0 {
				t.Errorf("meta = %+v, %v, %v; want current empty facts", m, ok, err)
			}
		})
	}
}
