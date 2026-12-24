//go:build integration

package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/datastore"
	"github.com/hman-pro/projectlens/internal/indexer"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// EF Core tables through the tools (spec 014 US1, US2, US4).

const efcoreFixture = "../../testdata/efcore-workspace"

func efcoreMembers(t *testing.T) map[string]*storage.DB {
	t.Helper()
	dbs := map[string]*storage.DB{}
	for _, slug := range []string{"desk-svc", "store-svc"} {
		dbs[slug] = testdb.Scratch(t, "ef_"+strings.ReplaceAll(slug, "-", "_"))
		indexDataRepo(t, dbs[slug], copyFixtureRepo(t, filepath.Join(efcoreFixture, slug)), indexer.Options{})
	}
	return dbs
}

const orderService = "Store/Services/OrderService.cs"

func TestIntegration_EFCore(t *testing.T) {
	dbs := efcoreMembers(t)
	all := dataWorkspace(dbs, "desk-svc", "store-svc")

	t.Run("readers and writers", func(t *testing.T) {
		p, text := dataContext(t, all, map[string]any{"name": "shop_orders"})
		if p.NotFound || p.Ambiguous || p.Kind != "sql" || p.Database != "" {
			t.Fatalf("payload head = %+v", p)
		}
		checkRepos(t, p.Repos, []repoWant{{repo: "store-svc", readers: 5, writers: 7, lines: []string{
			"read extracted OrderService.OpenOrders " + orderService + ":13",
			"write extracted OrderService.AddOrder " + orderService + ":15",
			"write extracted OrderService.DeleteClosed " + orderService + ":17",
			"write inferred OrderService.PurgeAll " + orderService + ":19 via=OrderQueries.PurgeAsync hops=0",
			"read extracted OrderService.OrderNames " + orderService + ":22",
			"write inferred OrderService.RemoveOrder " + orderService + ":26",
			"both inferred OrderService.CloseOrder " + orderService + ":30",
			"both inferred OrderService.CancelAll " + orderService + ":37 via=Order.Cancel hops=0",
			"read extracted OrderService.Peek " + orderService + ":45",
			"write inferred OrderService.Rename " + orderService + ":54",
		}}})
		want := []MappedModelRef{{Repo: "store-svc", Model: "Store.Data.Order", FilePath: "Store/Data/Entities.cs", Line: 3, NameSource: "explicit"}}
		if !reflect.DeepEqual(p.Models, want) {
			t.Errorf("models = %+v, want %+v", p.Models, want)
		}
		if !strings.Contains(text, "Store.Data.Order  Store/Data/Entities.cs:3") {
			t.Errorf("text:\n%s", text)
		}
	})

	t.Run("a table nothing accesses is listed", func(t *testing.T) {
		got := tableContainers(t, all, map[string]any{"kind": "sql"})
		row := func(name, repo string, readers, writers int, repos ...string) DataContainer {
			return DataContainer{Name: "sql " + name, Repo: repo, Readers: readers, Writers: writers, Repos: append([]string{}, repos...)}
		}
		tickets := row("desk_tickets", "desk-svc", 5, 3, "desk-svc")
		tickets.References = 1
		want := []DataContainer{
			row("Agents", "desk-svc", 2, 3, "desk-svc"),
			row("coupons", "store-svc", 0, 0),
			row("crm.customers", "store-svc", 2, 0, "store-svc"),
			tickets,
			row("shop_orders", "store-svc", 5, 7, "store-svc"),
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("containers = %+v\nwant %+v", got, want)
		}
	})

	t.Run("a function's tables", func(t *testing.T) {
		s, _ := wsCall[SymbolContextPayload](t, all, "", "get_symbol_context", map[string]any{"name": "Rename", "repo": "store-svc"})
		var got []string
		for _, h := range s.DataAccess {
			got = append(got, h.Direction+" "+h.Name+" "+h.Provenance)
		}
		if !reflect.DeepEqual(got, []string{"read crm.customers orm", "write shop_orders orm"}) {
			t.Errorf("data access = %v", got)
		}
	})

	t.Run("functions of a generic base", func(t *testing.T) {
		p, text := dataContext(t, all, map[string]any{"name": "desk_tickets"})
		// ArchiveService.Archive calls Add through a subclass and is no writer;
		// Edit names the entity, so it is one (spec 016).
		checkRepos(t, p.Repos, []repoWant{{repo: "desk-svc", readers: 5, writers: 3, lines: []string{
			"write inferred EditableRepository.Add Desk/EditableRepository.cs:12 for=TicketArchive",
			"write inferred ArchiveService.Edit Desk/EditableRepository.cs:28 via=EditableRepository.Add hops=0",
			"read inferred Repository.All Desk/Repositories.cs:9 for=TicketArchive,TicketRepository",
			"read extracted TicketRepository.Titled Desk/Repositories.cs:14",
			"read extracted TicketRepository.Urgent Desk/Repositories.cs:16",
			"read inferred TicketDesk.Open Desk/Stores.cs:27 via=Store.Query hops=0",
			"both inferred TicketDesk.Close Desk/Stores.cs:31 via=Store.Query hops=0",
		}, refs: 1, refLines: []string{"reference inferred TicketDesk.Every Desk/Stores.cs:37 via=Store.Query hops=0"}}})
		if !strings.Contains(text, "Desk/Repositories.cs:9  for TicketArchive, TicketRepository\n") {
			t.Errorf("text:\n%s", text)
		}

		s, text := wsCall[SymbolContextPayload](t, all, "", "get_symbol_context", map[string]any{"name": "All", "repo": "desk-svc"})
		var got []string
		for _, h := range s.DataAccess {
			got = append(got, h.Direction+" "+h.Name+" for "+strings.Join(h.ForClasses, ","))
		}
		if !reflect.DeepEqual(got, []string{"read Agents for AgentRepository", "read desk_tickets for TicketArchive,TicketRepository"}) || s.DataAccessCount != 0 {
			t.Errorf("data access = %v, count %d", got, s.DataAccessCount)
		}
		if !strings.Contains(text, "line 9  for AgentRepository\n") {
			t.Errorf("text:\n%s", text)
		}
	})

	t.Run("uses of a generic repository", func(t *testing.T) {
		access := func(name string) (got []string) {
			s, _ := wsCall[SymbolContextPayload](t, all, "", "get_symbol_context", map[string]any{"name": name, "repo": "desk-svc"})
			for _, h := range s.DataAccess {
				got = append(got, h.Direction+" "+h.Name+" via "+h.Via)
			}
			return got
		}
		if got := access("Dismiss"); !reflect.DeepEqual(got, []string{"write Agents via Store.Remove"}) {
			t.Errorf("Dismiss = %v", got)
		}
		// The repository's own functions list no table of an entity a use names.
		if got := access("Store.Remove"); got != nil {
			t.Errorf("Store.Remove = %v", got)
		}
	})

	t.Run("old facts", func(t *testing.T) {
		if _, err := dbs["store-svc"].Pool.Exec(context.Background(), `UPDATE model_tables_meta SET version = '3'`); err != nil {
			t.Fatal(err)
		}
		p, text := dataContext(t, all, map[string]any{"name": "nope"})
		if !p.NotFound || !reflect.DeepEqual(p.ModelTablesMissing, []string{"store-svc"}) {
			t.Errorf("payload = %+v", p)
		}
		if !strings.Contains(text, "EF Core entities") {
			t.Errorf("text does not name EF Core:\n%s", text)
		}
	})
}

// A table with a .sql migration and an entity is one table, whichever stage
// runs first (US4 scenario 3).
func TestIntegration_EFCore_JoinedWithMigration(t *testing.T) {
	for name, stages := range map[string][]string{"code first": {"code", "datastore"}, "datastore first": {"datastore", "code"}} {
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			if err := os.CopyFS(src, os.DirFS(filepath.Join(efcoreFixture, "store-svc"))); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(src, "db"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(src, "db/001_orders.up.sql"),
				[]byte("CREATE TABLE shop_orders (id INT PRIMARY KEY, status TEXT NOT NULL);\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			db, repo := testdb.Scratch(t, "ef_join"), copyFixtureRepo(t, src)
			for _, s := range stages {
				if s == "code" {
					indexDataRepo(t, db, repo, indexer.Options{})
				} else if _, err := datastore.IndexDatastore(context.Background(), db, repo, datastore.Config{
					Engines: []datastore.EngineConfig{{Name: "postgres", MigrationPaths: []string{"db/*.sql"}}}}); err != nil {
					t.Fatal(err)
				}
			}
			w := dataWorkspace(map[string]*storage.DB{"store-svc": db}, "store-svc")
			p, _ := dataContext(t, w, map[string]any{"name": "shop_orders"})
			if p.NotFound || p.Ambiguous || p.Kind != "postgres" || len(p.Columns) != 2 || len(p.Models) != 1 ||
				len(p.Repos) != 1 || p.Repos[0].Readers != 5 || p.Repos[0].Writers != 7 {
				t.Errorf("payload = %+v", p)
			}
		})
	}
}
