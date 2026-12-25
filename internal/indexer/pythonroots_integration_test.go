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
