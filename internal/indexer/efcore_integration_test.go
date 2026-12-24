//go:build integration

package indexer

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// EF Core tables through a code run (spec 014 US1 to US5).

const efcoreFixture = "../../testdata/efcore-workspace"

func efcoreRepo(t *testing.T, member string) string {
	t.Helper()
	dst := t.TempDir()
	copyTree(t, filepath.Join(efcoreFixture, member), dst)
	runGit(t, dst, "init", "-q", "-b", "main")
	commitAll(t, dst, "fixture")
	return dst
}

var storeEdges = []string{
	"AddOrder|writes_table|extracted|1.00|shop_orders|15",
	"CancelAll|reads_table|extracted|1.00|shop_orders|37",
	"CancelAll|writes_table|inferred|0.80|shop_orders|39",
	"CloseOrder|reads_table|extracted|1.00|shop_orders|30",
	"CloseOrder|writes_table|inferred|0.80|shop_orders|31",
	"DeleteClosed|writes_table|extracted|1.00|shop_orders|17",
	"OpenOrders|reads_table|extracted|1.00|shop_orders|13",
	"OrderNames|reads_table|extracted|1.00|crm.customers|23",
	"OrderNames|reads_table|extracted|1.00|shop_orders|22",
	"Peek|reads_table|extracted|1.00|shop_orders|45",
	"PurgeAll|writes_table|inferred|0.80|shop_orders|19",
	"RemoveOrder|writes_table|inferred|0.80|shop_orders|26",
	"Rename|reads_table|extracted|1.00|crm.customers|52",
	"Rename|writes_table|inferred|0.80|shop_orders|54",
}

var storeModels = []string{
	"Store.Data.Coupon|coupons|explicit|Store/Data/Entities.cs|21",
	"Store.Data.Customer|crm.customers|explicit|Store/Data/Entities.cs|15",
	"Store.Data.Order|shop_orders|explicit|Store/Data/Entities.cs|3",
}

// checkCounts checks the stored counts, the snapshot digest left out.
func checkCounts(t *testing.T, db *storage.DB, want map[string]any) {
	t.Helper()
	m, ok, err := db.ModelTablesMeta(context.Background())
	if err != nil || !ok || !m.Current() {
		t.Fatalf("meta = %+v, %v, %v", m, ok, err)
	}
	delete(m.Metrics, "snapshots")
	if !reflect.DeepEqual(m.Metrics, want) {
		t.Errorf("metrics = %v, want %v", m.Metrics, want)
	}
}

func TestIndexer_EFCore(t *testing.T) {
	db := testdb.Scratch(t, "ix_ef")
	runIndexerWith(t, db, efcoreRepo(t, "store-svc"), true, Options{})
	checkRows(t, "edges", ormEdgeRows(t, db), storeEdges)
	checkRows(t, "models", modelRows(t, db), storeModels)
	checkCounts(t, db, map[string]any{"tables": 3.0, "models_without_table": 0.0, "accesses": 14.0, "unattached": map[string]any{}})
	// FR-022: the snapshot stays out of every other answer.
	if n := count(t, db, `SELECT count(*) FROM files WHERE path LIKE '%ModelSnapshot.cs'`); n != 0 {
		t.Errorf("the snapshot is stored as a file")
	}
	assertNoOrphanEdges(t, db)
}

// TestIndexer_EFCore_MappingCode: without a snapshot the names come from the
// mapping code, and what cannot be attached is counted by reason.
func TestIndexer_EFCore_MappingCode(t *testing.T) {
	db := testdb.Scratch(t, "ix_ef_code")
	repo := efcoreRepo(t, "desk-svc")
	// A test's subclass closes no generic base (spec 015 FR-010).
	writeFile(t, filepath.Join(repo, "Desk.Tests/Desk.Tests.csproj"), "<Project Sdk=\"Microsoft.NET.Sdk\" />\n")
	writeFile(t, filepath.Join(repo, "Desk.Tests/FakeRepository.cs"),
		"namespace Desk.Tests;\n\npublic class FakeRepository(DeskContext db) : EditableRepository<Agent>(db);\n")
	commitAll(t, repo, "tests")
	runIndexerWith(t, db, repo, true, Options{})
	checkRows(t, "edges", ormEdgeRows(t, db), []string{
		`Add|writes_table|inferred|0.80|Agents|12|["AgentRepository"]`,
		`Add|writes_table|inferred|0.80|desk_tickets|12|["TicketArchive"]`,
		"Agents|reads_table|inferred|0.80|Agents|20",
		`All|reads_table|inferred|0.80|Agents|9|["AgentRepository"]`,
		`All|reads_table|inferred|0.80|desk_tickets|9|["TicketArchive", "TicketRepository"]`,
		// Uses of a generic repository without a subclass (spec 016).
		"Close|reads_table|inferred|0.80|desk_tickets|31",
		"Close|writes_table|inferred|0.80|desk_tickets|32",
		"Dismiss|writes_table|inferred|0.80|Agents|35",
		"Edit|writes_table|inferred|0.80|desk_tickets|28",
		"Every|references_table|inferred|0.80|desk_tickets|37",
		"Open|reads_table|inferred|0.80|desk_tickets|27",
		`Remove|writes_table|inferred|0.80|Agents|14|["AgentRepository"]`,
		"Titled|reads_table|extracted|1.00|desk_tickets|14",
		"Urgent|reads_table|extracted|1.00|desk_tickets|16",
	})
	checkRows(t, "models", modelRows(t, db), []string{
		"Desk.Agent|Agents|default|Desk/DeskContext.cs|10",
		"Desk.Audit|-|unreadable|Desk/DeskContext.cs|12",
		"Desk.Ticket|desk_tickets|explicit|Desk/DeskContext.cs|6",
		"Desk.UrgentTicket|desk_tickets|explicit|Desk/DeskContext.cs|8",
	})
	checkCounts(t, db, map[string]any{"tables": 2.0, "models_without_table": 1.0, "accesses": 14.0,
		"unattached": map[string]any{"no_table_name": 1.0, "raw_sql": 1.0}})
}

// TestIndexer_EFCore_SnapshotChange: a run that finds only the snapshot
// changed stores the tables again; one that finds nothing changed does not.
func TestIndexer_EFCore_SnapshotChange(t *testing.T) {
	db := testdb.Scratch(t, "ix_ef_snapshot")
	ctx := context.Background()
	repo := efcoreRepo(t, "store-svc")
	runIndexerWith(t, db, repo, true, Options{})
	rerun := func() {
		t.Helper()
		stats, err := New(db, nil, nil, repo, classifier.DefaultConfig(), Options{}).Run(ctx, false)
		if err != nil || stats.FilesProcessed != 0 {
			t.Fatalf("setup: run = %+v, %v; want the no-op path", stats, err)
		}
	}
	snapshot := filepath.Join(repo, "Store/Migrations/StoreContextModelSnapshot.cs")
	src, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, snapshot, strings.Replace(string(src), `"shop_orders"`, `"sales_orders"`, 1))
	commitAll(t, repo, "rename")
	rerun()
	want := make([]string, len(storeEdges))
	for i, r := range storeEdges {
		want[i] = strings.Replace(r, "shop_orders", "sales_orders", 1)
	}
	slices.Sort(want)
	checkRows(t, "renamed: edges", ormEdgeRows(t, db), want)

	if _, err := db.Pool.Exec(ctx, `DELETE FROM mapped_models`); err != nil {
		t.Fatal(err)
	}
	rerun()
	if rows := modelRows(t, db); len(rows) != 0 {
		t.Errorf("current facts were stored again: %v", rows)
	}

	// Facts of an earlier version are stored again.
	for _, v := range []string{"1", "2", "3"} {
		if _, err := db.Pool.Exec(ctx, `UPDATE model_tables_meta SET version = $1`, v); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Pool.Exec(ctx, `DELETE FROM mapped_models`); err != nil {
			t.Fatal(err)
		}
		rerun()
		if rows := modelRows(t, db); len(rows) != len(storeModels) {
			t.Errorf("version %s: models = %v", v, rows)
		}
	}

	// Without the snapshot the mapping code names the tables.
	if err := os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "drop snapshot")
	rerun()
	checkRows(t, "no snapshot: tables", queryStrings(t, db, `SELECT name FROM datastore_tables WHERE origin = 'model' ORDER BY name COLLATE "C"`),
		[]string{"Coupons", "Customers", "Orders"})
}

// TestIndexer_EFCore_BesideDjango: a member with both frameworks has both
// frameworks' tables.
func TestIndexer_EFCore_BesideDjango(t *testing.T) {
	db := testdb.Scratch(t, "ix_ef_django")
	repo := djangoRepo(t, "shop-svc")
	copyTree(t, filepath.Join(efcoreFixture, "desk-svc"), repo)
	commitAll(t, repo, "desk")
	runIndexerWith(t, db, repo, true, Options{})
	got := queryStrings(t, db, `SELECT framework || ' ' || count(*) FROM mapped_models GROUP BY framework ORDER BY framework`)
	if !reflect.DeepEqual(got, []string{"django 6", "efcore 4"}) {
		t.Errorf("models = %v", got)
	}
	rows := ormEdgeRows(t, db)
	for _, e := range shopEdges {
		if !slices.Contains(rows, e) {
			t.Errorf("missing Django edge %s", e)
		}
	}
	if len(rows) != len(shopEdges)+14 {
		t.Errorf("edges = %v", rows)
	}
}
