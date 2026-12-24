//go:build integration

package storage_test

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func modelEdge(sourceType string, sourceID int64, table, edgeType string) storage.TableEdge {
	return storage.TableEdge{
		SourceType: sourceType, SourceID: sourceID, Table: table, EdgeType: edgeType,
		ConfidenceClass: "extracted", Confidence: 1, Properties: map[string]any{"line": float64(3)},
	}
}

func mapped(model, table string) storage.MappedModel {
	return storage.MappedModel{Framework: "django", Model: model, Table: table, NameSource: "explicit", FilePath: "a/models.py", Line: 4}
}

func tableIDs(t *testing.T, db *storage.DB) map[string]int64 {
	t.Helper()
	rows, err := db.DataNodes(context.Background(), storage.DataNodeFilter{Kind: "sql"})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, r := range rows {
		if r.Origin == "model" {
			out[r.Name] = r.ID
		}
	}
	return out
}

func TestModelTablesMetaAbsent(t *testing.T) {
	db, _, _ := dataAccessFixture(t)
	if m, ok, err := db.ModelTablesMeta(context.Background()); err != nil || ok {
		t.Fatalf("meta before any run = %+v %v %v", m, ok, err)
	}
}

func TestReplaceModelTables(t *testing.T) {
	db, symID, fileID := dataAccessFixture(t)
	ctx := context.Background()

	unreadable := storage.MappedModel{Framework: "django", Model: "a.Dyn", NameSource: "unreadable", FilePath: "a/models.py", Line: 20}
	builtin := storage.MappedModel{Framework: "django", Model: "auth.Group", Table: "auth_group", NameSource: "builtin"}
	facts := storage.ModelTablesFacts{
		Version: storage.ModelTablesVersion,
		Models:  []storage.MappedModel{mapped("b.User", "app_user"), mapped("a.User", "app_user"), mapped("a.Order", "shop.order"), unreadable, builtin},
		Edges: []storage.TableEdge{
			modelEdge("symbol", symID, "app_user", "reads_table"),
			modelEdge("file", fileID, "shop.order", "writes_table"),
		},
		Metrics: map[string]any{"tables": float64(3), "unattached": map[string]any{"unknown_model": float64(2)}},
	}
	if err := db.ReplaceModelTables(ctx, facts); err != nil {
		t.Fatal(err)
	}
	first := tableIDs(t, db)
	if len(first) != 3 || first["app_user"] == 0 || first["shop.order"] == 0 || first["auth_group"] == 0 {
		t.Fatalf("tables = %v", first)
	}
	if n := count(t, db, `SELECT count(*) FROM datastore_tables WHERE origin = 'model' AND engine = 'sql' AND database = '' AND catalog = '' AND catalog_member = '' AND columns IS NULL`); n != 3 {
		t.Errorf("model rows of the documented shape = %d", n)
	}
	meta, ok, err := db.ModelTablesMeta(ctx)
	if err != nil || !ok || meta.Version != facts.Version || !reflect.DeepEqual(meta.Metrics, facts.Metrics) {
		t.Fatalf("meta = %+v %v %v", meta, ok, err)
	}
	lines, err := db.DataAccessLines(ctx, []int64{first["app_user"]})
	if err != nil || len(lines) != 1 {
		t.Fatalf("lines = %+v, %v", lines, err)
	}
	if l := lines[0]; l.Provenance != "orm" || l.ConfidenceClass != "extracted" || l.Confidence != 1 || l.Line != 3 || l.SourceID != symID {
		t.Errorf("line = %+v", l)
	}

	got, err := db.MappedModels(ctx, []int64{first["shop.order"], first["app_user"], first["auth_group"]})
	if err != nil {
		t.Fatal(err)
	}
	want := []storage.MappedModelRow{}
	for _, m := range []storage.MappedModel{mapped("b.User", "app_user"), mapped("a.User", "app_user"), mapped("a.Order", "shop.order"), builtin} {
		want = append(want, storage.MappedModelRow{MappedModel: m, TableID: first[m.Table]})
	}
	// By table id, then model: a.User before b.User.
	slices.SortFunc(want, func(a, b storage.MappedModelRow) int {
		return cmp.Or(cmp.Compare(a.TableID, b.TableID), cmp.Compare(a.Model, b.Model))
	})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("models = %+v\nwant %+v", got, want)
	}
	if got, err := db.MappedModels(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("models of no table = %+v, %v", got, err)
	}
	if n := count(t, db, `SELECT count(*) FROM mapped_models WHERE table_id IS NULL AND name_source = 'unreadable'`); n != 1 {
		t.Errorf("unreadable models = %d", n)
	}

	// The same facts again: same ids, nothing doubled.
	if err := db.ReplaceModelTables(ctx, facts); err != nil {
		t.Fatal(err)
	}
	if second := tableIDs(t, db); !reflect.DeepEqual(second, first) {
		t.Errorf("ids after a second run = %v, want %v", second, first)
	}
	if m, e := count(t, db, `SELECT count(*) FROM mapped_models`), count(t, db, `SELECT count(*) FROM edges WHERE provenance = 'orm'`); m != 5 || e != 2 {
		t.Errorf("models, edges = %d, %d", m, e)
	}

	// A table no model maps goes, with its edges of any producer.
	if err := db.InsertEdges(ctx, []storage.EdgeRecord{{SourceType: "symbol", SourceID: symID, TargetType: "datastore_table",
		TargetID: first["shop.order"], EdgeType: "references_table", Provenance: "sql_scanner", ConfidenceClass: "inferred"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceModelTables(ctx, storage.ModelTablesFacts{Version: "2",
		Models: []storage.MappedModel{mapped("a.User", "app_user")},
		Edges:  []storage.TableEdge{modelEdge("symbol", symID, "app_user", "writes_table")},
	}); err != nil {
		t.Fatal(err)
	}
	if third := tableIDs(t, db); !reflect.DeepEqual(third, map[string]int64{"app_user": first["app_user"]}) {
		t.Errorf("tables = %v, want only app_user with its id", third)
	}
	if n := count(t, db, `SELECT count(*) FROM edges WHERE target_type = 'datastore_table'`); n != 1 {
		t.Errorf("table edges = %d, want the new one", n)
	}
	if meta, _, err := db.ModelTablesMeta(ctx); err != nil || meta.Version != "2" || len(meta.Metrics) != 0 {
		t.Errorf("meta = %+v, %v", meta, err)
	}

	// Empty facts (no source): everything goes, the meta row stays.
	if err := db.ReplaceModelTables(ctx, storage.ModelTablesFacts{Version: "1"}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT (SELECT count(*) FROM datastore_tables) + (SELECT count(*) FROM mapped_models) + (SELECT count(*) FROM edges)`); n != 0 {
		t.Errorf("%d rows left", n)
	}
	if _, ok, err := db.ModelTablesMeta(ctx); err != nil || !ok {
		t.Errorf("meta after empty facts: %v %v", ok, err)
	}
}

func TestReplaceModelTablesUnmappedEdge(t *testing.T) {
	db, symID, _ := dataAccessFixture(t)
	ctx := context.Background()
	err := db.ReplaceModelTables(ctx, storage.ModelTablesFacts{
		Version: "1",
		Models:  []storage.MappedModel{mapped("a.User", "app_user")},
		Edges:   []storage.TableEdge{modelEdge("symbol", symID, "other", "reads_table")},
	})
	if err == nil {
		t.Fatal("accepted an edge to a table no model maps")
	}
	if n := count(t, db, `SELECT (SELECT count(*) FROM datastore_tables) + (SELECT count(*) FROM mapped_models) + (SELECT count(*) FROM model_tables_meta)`); n != 0 {
		t.Errorf("%d rows left by a failed replace", n)
	}
}

// Migration rows, declared containers and their edges belong to other steps,
// and the data step leaves mapped tables alone.
func TestModelTablesAndDataAccessDoNotTouchEachOther(t *testing.T) {
	db, symID, _ := dataAccessFixture(t)
	ctx := context.Background()
	if err := db.UpsertDatastoreTable(ctx, &storage.DatastoreTableRecord{Name: "app_user", Engine: "sql"}); err != nil {
		t.Fatal(err)
	}
	node := storage.DataNode{Kind: "sql", Name: "app_user"}
	dataEdge := storage.DataEdge{SourceType: "symbol", SourceID: symID, Node: node, EdgeType: "references_table", ConfidenceClass: "inferred", Confidence: 0.8}
	values := []storage.CatalogValue{{Catalog: "lib.C", Member: "USERS", Value: "app_user", FilePath: "lib/c.py", Line: 1}}
	if err := db.ReplaceDataAccess(ctx, []storage.DataNode{node}, values, []storage.DataEdge{dataEdge}); err != nil {
		t.Fatal(err)
	}
	others := func() map[string]int64 {
		m := nodeIDs(t, db)
		delete(m, "sql//app_user///model")
		return m
	}
	facts := storage.ModelTablesFacts{Version: "1",
		Models: []storage.MappedModel{mapped("a.User", "app_user")},
		Edges:  []storage.TableEdge{modelEdge("symbol", symID, "app_user", "reads_table")},
	}
	if err := db.ReplaceModelTables(ctx, facts); err != nil {
		t.Fatal(err)
	}
	ids := tableIDs(t, db)
	check := func(step string) {
		t.Helper()
		if got := tableIDs(t, db); !reflect.DeepEqual(got, ids) {
			t.Errorf("%s: model tables = %v, want %v", step, got, ids)
		}
		if n := count(t, db, `SELECT count(*) FROM edges WHERE provenance = 'orm'`); n != 1 {
			t.Errorf("%s: orm edges = %d", step, n)
		}
		if n := count(t, db, `SELECT count(*) FROM mapped_models`); n != 1 {
			t.Errorf("%s: mapped models = %d", step, n)
		}
	}
	if err := db.ReplaceDataAccess(ctx, []storage.DataNode{node}, values, []storage.DataEdge{dataEdge}); err != nil {
		t.Fatal(err)
	}
	check("replace data access")
	if err := db.ReplaceDataAccess(ctx, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	check("replace with no data access")
	if err := db.ReplaceDataAccess(ctx, []storage.DataNode{node}, values, []storage.DataEdge{dataEdge}); err != nil {
		t.Fatal(err)
	}
	// The declared container has a new id once its last edge went.
	before := others()
	if err := db.ReplaceModelTables(ctx, storage.ModelTablesFacts{Version: "1"}); err != nil {
		t.Fatal(err)
	}
	if got := others(); !reflect.DeepEqual(got, before) || len(got) != 2 {
		t.Errorf("other tables = %v, want %v", got, before)
	}
	if n := count(t, db, `SELECT (SELECT count(*) FROM edges WHERE provenance = 'data_access') + (SELECT count(*) FROM data_catalog_values)`); n != 2 {
		t.Errorf("data access edges and values = %d", n)
	}
	if err := db.ReplaceModelTables(ctx, facts); err != nil {
		t.Fatal(err)
	}
	ids = tableIDs(t, db)
	if _, err := db.ClearDataAccess(ctx); err != nil {
		t.Fatal(err)
	}
	check("clear data access")
}

// Models and edges above the 65535 parameter limit of one statement.
func TestReplaceModelTablesLarge(t *testing.T) {
	db, _, _ := dataAccessFixture(t)
	ctx := context.Background()
	const n = 11000
	facts := storage.ModelTablesFacts{Version: "1"}
	for i := range n {
		table := fmt.Sprintf("t%05d", i)
		facts.Models = append(facts.Models, mapped("a.M"+table, table))
		facts.Edges = append(facts.Edges, modelEdge("symbol", int64(i+1), table, "reads_table"))
	}
	if err := db.ReplaceModelTables(ctx, facts); err != nil {
		t.Fatal(err)
	}
	if got := count(t, db, `SELECT count(*) FROM edges e JOIN datastore_tables t ON t.id = e.target_id JOIN mapped_models m ON m.table_id = t.id`); got != n {
		t.Errorf("joined rows = %d, want %d", got, n)
	}
}
