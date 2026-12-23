//go:build integration

package indexer

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// dispatchRepo is one member with an interface and its implementation in two
// C# projects, a caller in each, and a wrapper called only through its
// interface.
func dispatchRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for path, code := range map[string]string{
		"core/Core.csproj":   "<Project/>",
		"core/IStore.cs":     "namespace Shop.Core;\npublic interface IStore { void Save(); }\npublic class Checkout {\n  private readonly IStore _store;\n  public void Pay() { _store.Save(); }\n}\n",
		"sql/Sql.csproj":     "<Project/>",
		"sql/Sql.cs":         "using Shop.Core;\nnamespace Shop.Sql;\npublic class SqlStore : IStore {\n  void IStore.Save() { }\n  public void Load() { }\n}\npublic class Job {\n  public void Run(IStore store) { store.Save(); }\n}\n",
		"py/pyproject.toml":  "[project]\nname = \"py\"\n",
		"py/pkg/__init__.py": "from .impl import Impl\n",
		"py/pkg/impl.py":     "class Impl:\n    def go(self):\n        pass\n",
	} {
		writeFile(t, filepath.Join(dir, path), code)
	}
	runGit(t, dir, "init", "-q", "-b", "main")
	commitAll(t, dir, "fixture")
	return dir
}

func dispatchToken(t *testing.T, db *storage.DB) (storage.DispatchMeta, bool) {
	t.Helper()
	m, ok, err := db.DispatchMeta(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return m, ok
}

func TestDispatchFactsStoredByCodeRun(t *testing.T) {
	db := testdb.Scratch(t, "ix_dispatch")
	repo := dispatchRepo(t)
	runIndexer(t, db, repo, true)

	if m, ok := dispatchToken(t, db); !ok || m.Version != storage.DispatchFactsVersion {
		t.Fatalf("meta = %+v %v", m, ok)
	}
	// Checkout.Pay has an edge to the interface method only; Job.Run, whose
	// interface is another project's, has a row and no edge.
	if n := count(t, db, `SELECT count(*) FROM edges e JOIN symbols s ON s.id = e.source_id JOIN symbols d ON d.id = e.target_id
		WHERE e.edge_type = 'calls' AND s.name = 'Pay' AND d.name = 'Save' AND d.receiver = 'IStore'
		  AND e.confidence_class = 'inferred' AND e.properties->>'narrowed_by' = 'declared'`); n != 1 {
		t.Errorf("Pay -> IStore.Save edges = %d, want 1", n)
	}
	if n := count(t, db, `SELECT count(*) FROM edges e JOIN symbols s ON s.id = e.source_id WHERE e.edge_type = 'calls' AND s.name = 'Run'`); n != 0 {
		t.Errorf("Run has %d call edges, want none", n)
	}
	ctx := context.Background()
	calls, err := db.DispatchCallsByNames(ctx, "csharp", []string{"Save"})
	if err != nil || len(calls) != 2 {
		t.Fatalf("dispatch calls = %+v, %v", calls, err)
	}
	if c := calls[0]; c.Caller.Name != "Pay" || len(c.TypeIDs) != 1 {
		t.Errorf("Pay = %+v", c)
	}
	if c := calls[1]; c.Caller.Name != "Run" || len(c.TypeIDs) != 0 || len(c.NameCandidates) != 1 {
		t.Errorf("Run = %+v", c)
	}
	ms, err := db.MethodsByNames(ctx, "csharp", []string{"Save"})
	if err != nil || len(ms) != 2 || ms[1].Explicit != "IStore" {
		t.Errorf("methods = %+v, %v", ms, err)
	}
	// Without a data declaration the re-exports are stored too.
	if n := count(t, db, `SELECT count(*) FROM python_reexports WHERE module = 'pkg' AND name = 'Impl'`); n != 1 {
		t.Errorf("re-exports = %d, want 1", n)
	}

	// An up-to-date run leaves the facts alone.
	first, _ := dispatchToken(t, db)
	runIndexer(t, db, repo, false)
	if again, _ := dispatchToken(t, db); again != first {
		t.Errorf("no-op run rewrote the facts: %+v, was %+v", again, first)
	}
}

// A member indexed before spec 012 has no facts and edges to name-matched
// methods; a plain run repairs both although no file changed.
func TestDispatchFactsUpgradeWithoutChanges(t *testing.T) {
	ctx := context.Background()
	db := testdb.Scratch(t, "ix_dispatch_up")
	repo := dispatchRepo(t)
	runIndexer(t, db, repo, true)
	for _, q := range []string{
		`DELETE FROM dispatch_meta`, `DELETE FROM type_bases`, `DELETE FROM dispatch_calls`,
		`UPDATE symbols SET explicit_interface = NULL`,
		`UPDATE edges SET confidence_class = 'ambiguous' WHERE properties->>'narrowed_by' = 'declared'`,
	} {
		if _, err := db.Pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	runIndexer(t, db, repo, false)
	if m, ok := dispatchToken(t, db); !ok || m.Version != storage.DispatchFactsVersion {
		t.Errorf("meta = %+v %v", m, ok)
	}
	for q, want := range map[string]int{
		`SELECT count(*) FROM dispatch_calls`:                                                                        2,
		`SELECT count(*) FROM type_bases`:                                                                            1,
		`SELECT count(*) FROM symbols WHERE explicit_interface = 'IStore'`:                                           1,
		`SELECT count(*) FROM edges WHERE properties->>'narrowed_by' = 'declared' AND confidence_class = 'inferred'`: 1,
	} {
		if n := count(t, db, q); n != want {
			t.Errorf("%s = %d, want %d", q, n, want)
		}
	}
}

// A member with no C# or Python source gets empty facts, so no answer asks
// for its re-index.
func TestDispatchFactsWithoutSyntaxSources(t *testing.T) {
	db := testdb.Scratch(t, "ix_dispatch_none")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "README.md"), "nothing\n")
	runGit(t, dir, "init", "-q", "-b", "main")
	commitAll(t, dir, "fixture")
	runIndexer(t, db, dir, true)
	if m, ok := dispatchToken(t, db); !ok || m.Version != storage.DispatchFactsVersion {
		t.Errorf("meta = %+v %v", m, ok)
	}
}
