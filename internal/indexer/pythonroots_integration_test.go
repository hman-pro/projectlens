//go:build integration

package indexer

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// rootsRepo is a service that runs with PYTHONPATH=./:./app and has no
// packaging file, beside another one whose modules have the same names.
func rootsRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range map[string]string{
		"services/api/app/__init__.py": "",
		"services/api/app/db.py":       "def load():\n    return 1\n\n\ndef store():\n    return 2\n",
		"services/api/app/views.py":    "from db import load\nimport db\n\n\ndef show():\n    return load()\n\n\ndef keep():\n    return db.store()\n",
		"services/api/run.py":          "from app.views import show\n\n\ndef main():\n    return show()\n",
		"services/other/db.py":         "def load():\n    return 3\n",
	} {
		writeFile(t, filepath.Join(dir, rel), body)
	}
	runGit(t, dir, "init", "-q")
	commitAll(t, dir, "init")
	return dir
}

func rootsOptions(roots ...string) Options {
	return Options{Python: []config.PythonProject{{Path: "services/api", ImportRoots: roots}}}
}

// importEdges lists the call edges an import decided, as "caller -> callee".
func importEdges(t *testing.T, db *storage.DB) []string {
	t.Helper()
	return queryStrings(t, db, `
		SELECT s.package_name || '.' || s.name || ' -> ' || d.package_name || '.' || d.name
		FROM edges e JOIN symbols s ON s.id = e.source_id JOIN symbols d ON d.id = e.target_id
		WHERE e.edge_type = 'calls' AND e.source_type = 'symbol' AND e.target_type = 'symbol'
		  AND e.properties->>'narrowed_by' = 'import' AND e.confidence_class = 'inferred' ORDER BY 1`)
}

// TestIndexer_PythonRoots: both import styles of the service resolve, to its
// own modules only.
func TestIndexer_PythonRoots(t *testing.T) {
	repo := rootsRepo(t)
	db := testdb.Scratch(t, "ix_pyroots")
	runIndexerWith(t, db, repo, true, rootsOptions(".", "app"))
	want := []string{
		"app.views.keep -> app.db.store",
		"app.views.show -> app.db.load",
		"run.main -> app.views.show",
	}
	if got := importEdges(t, db); !reflect.DeepEqual(got, want) {
		t.Errorf("import edges = %q, want %q", got, want)
	}
}

// TestIndexer_PythonRootsStyles: each import reaches the module Python reaches,
// by file and line of the callee.
func TestIndexer_PythonRootsStyles(t *testing.T) {
	const login = "class %s:\n    def login(self):\n        return 1\n"
	tests := []struct {
		name  string
		roots []string
		files map[string]string
		want  []string
	}{
		{"a submodule's methods, not its package's", []string{".", "app"}, map[string]string{
			"app/core/__init__.py": strings.Replace(login, "%s", "Base", 1),
			"app/core/auth.py":     strings.Replace(login, "%s", "Auth", 1),
			"app/v.py":             "import core.auth\n\n\ndef go(x):\n    return x.login()\n",
		}, []string{"app/v.py go -> app/core/auth.py login"}},
		{"an alias named like the folder", []string{".", "config"}, map[string]string{
			"config/__init__.py": "def load():\n    return 1\n",
			"config/settings.py": "def load():\n    return 2\n",
			"run.py":             "import settings as config\n\n\ndef go():\n    return config.load()\n",
		}, []string{"run.py go -> config/settings.py load"}},
		{"a module named like its folder", []string{"app", "."}, map[string]string{
			"app/__init__.py": "def create():\n    return 1\n",
			"app/app.py":      "def create():\n    return 2\n",
			"run.py":          "import app\n\n\ndef go():\n    return app.create()\n",
		}, []string{"run.py go -> app/app.py create"}},
		{"the same names inside and outside the root", []string{"app"}, map[string]string{
			"main.py":     "def main():\n    return 1\n",
			"app/main.py": "from db import load\n\n\ndef main():\n    return load()\n",
			"app/cli.py":  "from main import main\n\n\ndef go():\n    return main()\n",
			"app/db.py":   "def load():\n    return 1\n",
		}, []string{"app/cli.py go -> app/main.py main", "app/main.py main -> app/db.py load"}},
		{"the same module in two roots", []string{"one", "two"}, map[string]string{
			"one/util.py": "def f():\n    return 1\n",
			"two/util.py": "def f():\n    return 2\n",
			"two/use.py":  "from util import f\n\n\ndef go():\n    return f()\n",
		}, []string{"two/use.py go -> one/util.py f"}},
		{"a vendored module hides the project's", []string{"app", "."}, map[string]string{
			"app/util/setup.py":    "",
			"app/util/__init__.py": "def f():\n    return 1\n",
			"app/a.py":             "from util import f\n\n\ndef go():\n    return f()\n",
			"util.py":              "def f():\n    return 2\n",
		}, []string{}},
		{"an alias named like its package", []string{".", "app"}, map[string]string{
			"app/__init__.py": "",
			"lib/__init__.py": "def f():\n    return 1\n",
			"lib/b.py":        "def f():\n    return 2\n",
			"app/a.py":        "import lib.b as lib\n\n\ndef go():\n    return lib.f()\n",
		}, []string{"app/a.py go -> lib/b.py f"}},
		{"a relative import outside every root", []string{"app"}, map[string]string{
			"__init__.py":   "",
			"config.py":     "def f():\n    return 1\n",
			"run.py":        "from .config import f\n\n\ndef go():\n    return f()\n",
			"app/config.py": "def f():\n    return 2\n",
		}, []string{"run.py go -> config.py f"}},
		{"a package in a folder two roots share", []string{"one", "two"}, map[string]string{
			"one/ns/util/text.py":     "def f():\n    return 1\n",
			"two/ns/util/__init__.py": "",
			"two/ns/util/text.py":     "def f():\n    return 2\n",
			"use.py":                  "from ns.util.text import f\n\n\ndef go():\n    return f()\n",
		}, []string{"use.py go -> two/ns/util/text.py f"}},
		{"another project's folder comes first", []string{"one", "two"}, map[string]string{
			"one/common/setup.py": "",
			"one/common/x.py":     "def f():\n    return 1\n",
			"one/a.py":            "",
			"two/common/x.py":     "def f():\n    return 2\n",
			"two/use.py":          "from common.x import f\n\n\ndef go():\n    return f()\n",
		}, []string{}},
		{"a relative import in a folder shared with another project", []string{"one", "two"}, map[string]string{
			"one/common/setup.py": "",
			"one/common/x.py":     "def f():\n    return 1\n",
			"one/a.py":            "",
			"two/common/x.py":     "def f():\n    return 2\n",
			"two/common/use.py":   "from .x import f\n\n\ndef go():\n    return f()\n",
		}, []string{}},
		{"a built-in module", []string{"app"}, map[string]string{
			"app/time.py": "def sleep(n):\n    return n\n",
			"app/a.py":    "import time\n\n\ndef go():\n    return time.sleep(1)\n",
		}, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, body := range tt.files {
				writeFile(t, filepath.Join(dir, "services/api", rel), body)
			}
			runGit(t, dir, "init", "-q")
			commitAll(t, dir, "init")
			db := testdb.Scratch(t, "ix_pyroots_styles")
			runIndexerWith(t, db, dir, true, rootsOptions(tt.roots...))
			got := queryStrings(t, db, `
				SELECT replace(f.path, 'services/api/', '') || ' ' || s.name || ' -> ' || replace(g.path, 'services/api/', '') || ' ' || d.name
				FROM edges e JOIN symbols s ON s.id = e.source_id JOIN files f ON f.id = s.file_id
				JOIN symbols d ON d.id = e.target_id JOIN files g ON g.id = d.file_id
				WHERE e.edge_type = 'calls' AND e.source_type = 'symbol' AND e.target_type = 'symbol'
				  AND e.properties->>'narrowed_by' IN ('import', 'scope') AND e.confidence_class = 'inferred' ORDER BY 1`)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("edges = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestIndexer_PythonRootsChanged: a declaration that changes no module name
// still takes effect on a plain run; an unchanged one stays a no-op.
func TestIndexer_PythonRootsChanged(t *testing.T) {
	repo := rootsRepo(t)
	db := testdb.Scratch(t, "ix_pyroots_changed")
	runs := func() []string {
		return queryStrings(t, db, `SELECT id::text FROM index_runs WHERE stage = 'code' AND metrics->>'edges' <> '0'`)
	}
	same := func(opts Options) {
		t.Helper()
		fresh := testdb.Scratch(t, "ix_pyroots_fresh")
		runIndexerWith(t, fresh, repo, true, opts)
		if a, b := edgeRows(t, fresh, "true"), edgeRows(t, db, "true"); !reflect.DeepEqual(a, b) {
			t.Errorf("edges differ from a full run:\n%s", diffLines(a, b))
		}
	}
	steps := []struct {
		name string
		opts Options
	}{
		{"nothing declared", Options{}},
		{"one root", rootsOptions(".")},
		{"a nested root added", rootsOptions(".", "app")},
		{"the nested root removed", rootsOptions(".")},
		{"declaration removed", Options{}},
	}
	for i, s := range steps {
		runIndexerWith(t, db, repo, i == 0, s.opts)
		t.Run(s.name, func(t *testing.T) { same(s.opts) })
	}
	runIndexerWith(t, db, repo, false, rootsOptions(".", "app"))
	before := runs()
	runIndexerWith(t, db, repo, false, rootsOptions(".", "app"))
	if after := runs(); !reflect.DeepEqual(after, before) {
		t.Errorf("an unchanged declaration ran the pipeline again: runs %v, then %v", before, after)
	}
}

// TestIndexer_PythonRootsHidden: a file that is not indexed but hides a module
// from the imports takes effect on a plain run.
func TestIndexer_PythonRootsHidden(t *testing.T) {
	repo := rootsRepo(t)
	db := testdb.Scratch(t, "ix_pyroots_hidden")
	opts := rootsOptions(".", "app")
	runIndexerWith(t, db, repo, true, opts)
	writeFile(t, filepath.Join(repo, "services/api/db.py"), "# Code generated by x. DO NOT EDIT.\n\n\ndef load():\n    return 9\n")
	commitAll(t, repo, "generated db")
	runIndexerWith(t, db, repo, false, opts)
	want := []string{"run.main -> app.views.show"}
	if got := importEdges(t, db); !reflect.DeepEqual(got, want) {
		t.Errorf("import edges = %q, want %q", got, want)
	}
}

// TestIndexer_PythonRootsDjango: an app no import root reaches keeps the table
// names its label gives.
func TestIndexer_PythonRootsDjango(t *testing.T) {
	dir := t.TempDir()
	for rel, body := range map[string]string{
		"services/api/lib/util.py":      "def f():\n    return 1\n",
		"services/api/shop/__init__.py": "",
		"services/api/shop/apps.py":     "from django.apps import AppConfig\n\n\nclass ShopConfig(AppConfig):\n    name = 'shop'\n    label = 'store'\n",
		"services/api/shop/models.py":   "from django.db import models\n\n\nclass Order(models.Model):\n    n = models.IntegerField()\n",
		"services/api/models.py":        "from django.db import models\n\n\nclass Top(models.Model):\n    n = models.IntegerField()\n",
		"services/api/gift.py":          "",
		"services/api/gift/models.py":   "from django.db import models\n\n\nclass Card(models.Model):\n    n = models.IntegerField()\n",
		"services/api/cart/__init__.py": "",
		"services/api/cart/models.py":   "from django.db import models\n\n\nclass Line(models.Model):\n    n = models.IntegerField()\n",
	} {
		writeFile(t, filepath.Join(dir, rel), body)
	}
	runGit(t, dir, "init", "-q")
	commitAll(t, dir, "init")
	tables := func(opts Options) []string {
		db := testdb.Scratch(t, "ix_pyroots_django")
		runIndexerWith(t, db, dir, true, opts)
		return modelRows(t, db)
	}
	got := strings.Join(tables(rootsOptions("lib")), "\n")
	for _, want := range []string{"|store_order|", "|cart_line|"} {
		if !strings.Contains(got, want) {
			t.Errorf("model tables = %s\nwant one with %s", got, want)
		}
	}
	// Top lies in no app, and nothing imports Card, which gift.py hides.
	for _, m := range strings.Split(got, "\n") {
		if strings.Contains(m, "|/") || (strings.Contains(m, "Top|") || strings.Contains(m, "Card|")) && !strings.Contains(m, "|-|unreadable|") {
			t.Errorf("model %s, want no table read", m)
		}
	}
	if n := strings.Count(got, "|unreadable|"); n != 2 {
		t.Errorf("%d unreadable models, want Top and Card:\n%s", n, got)
	}
}

// TestIndexer_PythonRootsMissing: a declared directory the repository does not
// have stops the run before anything is stored, and is named.
func TestIndexer_PythonRootsMissing(t *testing.T) {
	repo := rootsRepo(t)
	db := testdb.Scratch(t, "ix_pyroots_missing")
	for want, p := range map[string]config.PythonProject{
		`"services/nope"`:     {Path: "services/nope", ImportRoots: []string{"."}},
		`"services/api/nope"`: {Path: "services/api", ImportRoots: []string{".", "nope"}},
	} {
		_, err := New(db, nil, nil, repo, classifier.DefaultConfig(), Options{Python: []config.PythonProject{p}}).Run(context.Background(), true)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "python.projects") {
			t.Errorf("error = %v, want it to name %s", err, want)
		}
	}
	if got := queryStrings(t, db, `SELECT path FROM files`); len(got) != 0 {
		t.Errorf("files stored by a refused run: %q", got)
	}
}
