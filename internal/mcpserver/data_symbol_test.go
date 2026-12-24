package mcpserver

import (
	"encoding/json"
	"strings"

	"github.com/hman-pro/projectlens/internal/datalink"
	"reflect"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func nodeLine(node storage.DataNode, edge, class string, line int, props map[string]any) storage.DataAccessLine {
	return storage.DataAccessLine{Node: node, EdgeType: edge, ConfidenceClass: class, Line: line, Properties: props, Provenance: "data_access"}
}

func TestBuildDataAccessHits(t *testing.T) {
	users := storage.DataNode{Kind: "cosmos", Database: "main", Catalog: "cat", Member: "users"}
	groupsMain := storage.DataNode{Kind: "cosmos", Database: "main", Name: "groups"}
	groupsArch := storage.DataNode{Kind: "cosmos", Database: "archive", Name: "groups"}
	lost := storage.DataNode{Kind: "cosmos", Database: "main", Catalog: "cat", Member: "gone"}
	values := catalogValues{{"cat", "users"}: {"users"}}

	lines := []storage.DataAccessLine{
		nodeLine(users, "reads_table", "extracted", 9, nil),
		nodeLine(users, "writes_table", "inferred", 5, map[string]any{"via": "Db.save"}),
		nodeLine(users, "references_table", "extracted", 3, nil), // dropped: also read/written
		nodeLine(groupsMain, "reads_table", "ambiguous", 12, map[string]any{"candidate_databases": []any{"archive", "main"}}),
		nodeLine(groupsArch, "reads_table", "ambiguous", 12, map[string]any{"candidate_databases": []any{"archive", "main"}}),
		nodeLine(lost, "references_table", "extracted", 20, nil),
	}
	got := buildDataAccessHits(lines, values)
	want := []DataAccessHit{
		{Direction: "both", Kind: "cosmos", Database: "main", Name: "users", Line: 5, ConfidenceClass: "inferred", Via: "Db.save", Provenance: "data_access"},
		{Direction: "read", Kind: "cosmos", Name: "groups", Line: 12, ConfidenceClass: "ambiguous", Provenance: "data_access", CandidateDatabases: []string{"archive", "main"}},
		{Direction: "reference", Kind: "cosmos", Database: "main", Catalog: "cat", Member: "gone", Line: 20, ConfidenceClass: "extracted", Provenance: "data_access"},
	}
	// Sorted by kind, database, name: database "" (ambiguous) comes first, then the unresolved name "".
	want = []DataAccessHit{want[1], want[2], want[0]}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("hits =\n%+v\nwant\n%+v", got, want)
	}
}

func TestBuildDataList(t *testing.T) {
	values := catalogValues{{"cat", "users"}: {"users"}}
	node := func(id int64, db, name, cat, mem string) storage.DataNodeRow {
		return storage.DataNodeRow{ID: id, DataNode: storage.DataNode{Kind: "cosmos", Database: db, Name: name, Catalog: cat, Member: mem}}
	}
	line := func(nodeID int64, n storage.DataNodeRow, edge string, srcID int64) storage.DataAccessLine {
		return storage.DataAccessLine{NodeID: nodeID, Node: n.DataNode, EdgeType: edge, SourceType: "symbol", SourceID: srcID, ConfidenceClass: "extracted", Line: 1}
	}
	u, g, lost := node(1, "main", "", "cat", "users"), node(2, "main", "groups", "", ""), node(3, "main", "", "cat", "gone")
	members := []memberContainers{
		{repo: "b", nodes: []storage.DataNodeRow{u, g, lost}, lines: []storage.DataAccessLine{
			line(1, u, "reads_table", 1), line(1, u, "writes_table", 1), line(1, u, "reads_table", 2), line(2, g, "references_table", 3),
		}},
		{repo: "a", nodes: []storage.DataNodeRow{u, lost}, lines: []storage.DataAccessLine{line(1, u, "writes_table", 7)}},
	}
	p, counts := buildDataList(members, values, listLinks{})
	want := []DataDatabase{{Kind: "cosmos", Database: "main", Containers: []DataContainer{
		{Name: "groups", References: 1, Repos: []string{"b"}},
		{Name: "users", Readers: 2, Writers: 2, Repos: []string{"a", "b"}},
	}}}
	if !reflect.DeepEqual(p.Databases, want) || p.UnresolvedCount != 1 {
		t.Errorf("payload = %+v, want %+v with 1 unresolved", p, want)
	}
	if counts["a"] != 1 || counts["b"] != 2 {
		t.Errorf("counts = %v", counts)
	}
}

// TestBuildDataListMigrationTablesPerRepo: each member's migration tables
// are listed on their own, with repo; code containers still merge (I2).
func TestBuildDataListMigrationTablesPerRepo(t *testing.T) {
	tbl := storage.DataNodeRow{ID: 4, Origin: "migration", DataNode: storage.DataNode{Kind: "postgres", Name: "public.users"}}
	read := storage.DataAccessLine{NodeID: 4, Node: tbl.DataNode, EdgeType: "reads_table", SourceType: "symbol", SourceID: 1, ConfidenceClass: "extracted", Line: 1}
	members := []memberContainers{
		{repo: "b", nodes: []storage.DataNodeRow{tbl}, lines: []storage.DataAccessLine{read}},
		{repo: "a", nodes: []storage.DataNodeRow{tbl}},
	}
	p, counts := buildDataList(members, catalogValues{}, listLinks{})
	want := []DataDatabase{{Kind: "postgres", Database: "", Containers: []DataContainer{
		{Name: "public.users", Repo: "a", Repos: []string{}},
		{Name: "public.users", Repo: "b", Readers: 1, Repos: []string{"b"}},
	}}}
	if !reflect.DeepEqual(p.Databases, want) {
		t.Errorf("databases = %+v, want %+v", p.Databases, want)
	}
	if counts["a"] != 0 || counts["b"] != 1 {
		t.Errorf("counts = %v", counts)
	}
}

// TestBuildSymbolDataHits_Linked: spec 004 story 2. A container reached
// through a library helper in another project is a hit with hops, via,
// via_scip, calls and via_repo; one the symbol names itself keeps its direct
// hit (FR-011); a linked write beside a direct read is its own hit.
func TestBuildSymbolDataHits_Linked(t *testing.T) {
	users := storage.DataNode{Kind: "cosmos", Database: "main", Name: "users"}
	archive := storage.DataNode{Kind: "cosmos", Database: "archive", Name: "groups"}
	link := func(n storage.DataNode, dir string, line, hops int, via, calls string) datalink.Linked {
		return datalink.Linked{Node: n, Direction: dir, Line: line, Hops: hops, Via: via, ViaScip: "scip " + via, Calls: calls, ViaRepo: "shop-lib"}
	}
	direct := []storage.DataAccessLine{nodeLine(users, "reads_table", "extracted", 9, nil)}
	linked := []datalink.Linked{
		link(users, "read", 5, 1, "MainDb.find_user", ""),         // direct read wins
		link(users, "write", 6, 1, "MainDb.save_user", ""),        // no direct write: kept
		link(archive, "read", 4, 2, "MainDb.list", "MainDb.page"), // new container
	}
	got := buildSymbolDataHits(direct, linked, catalogValues{})
	want := []DataAccessHit{
		{Direction: "read", Kind: "cosmos", Database: "archive", Name: "groups", Line: 4, ConfidenceClass: "inferred", Provenance: "data_access",
			Via: "MainDb.list", ViaScip: "scip MainDb.list", Calls: "MainDb.page", ViaRepo: "shop-lib", Hops: 2},
		{Direction: "read", Kind: "cosmos", Database: "main", Name: "users", Line: 9, ConfidenceClass: "extracted", Provenance: "data_access"},
		{Direction: "write", Kind: "cosmos", Database: "main", Name: "users", Line: 6, ConfidenceClass: "inferred", Provenance: "data_access",
			Via: "MainDb.save_user", ViaScip: "scip MainDb.save_user", ViaRepo: "shop-lib", Hops: 1},
	}
	want = []DataAccessHit{want[0], want[2], want[1]} // sorted by line within a container
	if !reflect.DeepEqual(got, want) {
		t.Errorf("hits =\n%+v\nwant\n%+v", got, want)
	}

	// No direct line at all: linked hits alone, and the text names the helper.
	only := buildSymbolDataHits(nil, linked[2:], catalogValues{})
	if len(only) != 1 || only[0].ViaRepo != "shop-lib" {
		t.Fatalf("linked only = %+v", only)
	}
	text := dataAccessText(only)
	if !strings.Contains(text, "line 4  via MainDb.list (shop-lib), calls MainDb.page, 2 hops\n") {
		t.Errorf("text = %q", text)
	}
	// Hops and via_scip are optional keys.
	if raw, _ := json.Marshal(want[2]); strings.Contains(string(raw), "hops") || strings.Contains(string(raw), "via_repo") {
		t.Errorf("direct hit json = %s", raw)
	}
}

// Lines of generic base classes name their closing classes (spec 015 FR-013):
// the union over merged edges, or none when one edge has none.
func TestForClasses(t *testing.T) {
	orders := storage.DataNode{Kind: "sql", Name: "orders"}
	props := func(classes ...any) map[string]any {
		p := map[string]any{"line": 1.0}
		if len(classes) > 0 {
			p["for_classes"] = classes
		}
		return p
	}
	for name, tc := range map[string]struct {
		read, write map[string]any
		want        []string
	}{
		"one list":        {props("B", "A"), nil, []string{"B", "A"}},
		"union":           {props("A", "C"), props("B", "C"), []string{"A", "B", "C"}},
		"the first lacks": {props(), props("B"), nil},
		"the other lacks": {props("B"), props(), nil},
	} {
		t.Run(name, func(t *testing.T) {
			lines := []storage.DataAccessLine{nodeLine(orders, "reads_table", "inferred", 1, tc.read)}
			if tc.write != nil {
				lines = append(lines, nodeLine(orders, "writes_table", "inferred", 2, tc.write))
			}
			before, _ := json.Marshal(lines)
			if hits := buildDataAccessHits(lines, nil); len(hits) != 1 || !reflect.DeepEqual(hits[0].ForClasses, tc.want) {
				t.Errorf("hits = %+v, want for %v", hits, tc.want)
			}
			if r := repoAccess("a", lines); len(r.Lines) != 1 || !reflect.DeepEqual(r.Lines[0].ForClasses, tc.want) {
				t.Errorf("lines = %+v, want for %v", r.Lines, tc.want)
			}
			if after, _ := json.Marshal(lines); string(after) != string(before) {
				t.Errorf("the stored lines changed: %s", after)
			}
		})
	}
	raw, _ := json.Marshal([]any{DataLine{}, DataAccessHit{}, SymbolContextPayload{}})
	if s := string(raw); strings.Contains(s, "for_classes") || strings.Contains(s, "data_access_count") {
		t.Errorf("empty keys are written: %s", s)
	}
}

func TestCapDataAccess(t *testing.T) {
	hits := make([]DataAccessHit, dataLineCap+3)
	for _, tc := range []struct{ n, listed, count int }{{dataLineCap, dataLineCap, 0}, {dataLineCap + 3, dataLineCap, dataLineCap + 3}, {0, 0, 0}} {
		var p SymbolContextPayload
		text := p.setDataAccess(hits[:tc.n])
		if len(p.DataAccess) != tc.listed || p.DataAccessCount != tc.count {
			t.Errorf("%d hits: %d listed, count %d", tc.n, len(p.DataAccess), p.DataAccessCount)
		}
		if strings.Contains(text, "first 200 of 203") != (tc.count > 0) {
			t.Errorf("%d hits: text ends %q", tc.n, text[max(0, len(text)-80):])
		}
	}
}
