package mcpserver

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// The join of a mapped table with a migration table of one member (spec 013
// research R8), and the three tools' builders over it.

func migrationRow(id int64, name string) storage.DataNodeRow {
	return storage.DataNodeRow{ID: id, Origin: originMigration, DataNode: storage.DataNode{Kind: "postgres", Name: name},
		Columns: json.RawMessage(`[{"name":"id","type":"int"}]`)}
}

func modelRow(id int64, name string) storage.DataNodeRow {
	return storage.DataNodeRow{ID: id, Origin: originModel, DataNode: storage.DataNode{Kind: "sql", Name: name}}
}

func declaredRow(id int64, kind, name string) storage.DataNodeRow {
	return storage.DataNodeRow{ID: id, Origin: "code", DataNode: storage.DataNode{Kind: kind, Name: name}}
}

func tableLine(n storage.DataNodeRow, edge, provenance, class string, src int64, line int) storage.DataAccessLine {
	l := accessLine(n.ID, edge, src, "a.py", line)
	l.Node, l.Provenance, l.ConfidenceClass = n.DataNode, provenance, class
	return l
}

func TestJoinModelTables(t *testing.T) {
	for _, tc := range []struct {
		name       string
		migrations []string
		models     []string
		want       []string // the models' tables after the join, as "kind name"
	}{
		{"equal names", []string{"orders", "sales.orders"}, []string{"orders"}, []string{"postgres orders"}},
		{"equal qualified names", []string{"sales.orders"}, []string{"sales.orders"}, []string{"postgres sales.orders"}},
		{"model without a schema", []string{"sales.orders"}, []string{"orders"}, []string{"postgres sales.orders"}},
		{"migration without a schema", []string{"orders"}, []string{"sales.orders"}, []string{"postgres orders"}},
		{"two migration schemas", []string{"hr.orders", "sales.orders"}, []string{"orders"}, []string{"sql orders"}},
		{"two model schemas", []string{"orders"}, []string{"hr.orders", "sales.orders"}, []string{"sql hr.orders", "sql sales.orders"}},
		{"two schemas of one side", []string{"orders", "hr.orders"}, []string{"sales.orders"}, []string{"sql sales.orders"}},
		{"both with a schema", []string{"hr.orders"}, []string{"sales.orders"}, []string{"sql sales.orders"}},
		{"case", []string{"Orders", "sales.Users"}, []string{"orders", "users"}, []string{"sql orders", "sql users"}},
		{"a longer name", []string{"old_orders"}, []string{"orders"}, []string{"sql orders"}},
		// US4 scenario 3: another schema of the member has the name, in a model.
		{"a model's second schema", []string{"sales.orders"}, []string{"hr.orders", "orders"}, []string{"sql hr.orders", "sql orders"}},
		{"one schema on both sides", []string{"sales.orders"}, []string{"orders", "sales.orders"}, []string{"postgres sales.orders", "postgres sales.orders"}},
		{"one schema, from a model", []string{"orders"}, []string{"orders", "hr.orders"}, []string{"postgres orders", "postgres orders"}},
		{"two migration schemas, one named", []string{"hr.orders", "sales.orders"}, []string{"sales.orders"}, []string{"postgres sales.orders"}},
		{"a migration without and one with", []string{"orders", "sales.orders"}, []string{"orders"}, []string{"postgres orders"}},
	} {
		var rows []storage.DataNodeRow
		for i, n := range tc.migrations {
			rows = append(rows, migrationRow(int64(i+1), n))
		}
		for i, n := range tc.models {
			rows = append(rows, modelRow(int64(100+i), n))
		}
		var got []string
		for _, n := range joinModelTables(rows) {
			if n.Origin == originModel {
				got = append(got, n.Kind+" "+n.Name)
			}
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: models = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// answerFor matches q in each member's rows and builds the answer over the
// lines into the matched nodes.
func answerFor(q dataQuery, members map[string][]storage.DataNodeRow, lines map[string][]storage.DataAccessLine) DataContextPayload {
	var answers []memberDataAccess
	for repo, rows := range members {
		nodes, _ := matchDataNodes(q, slices.Clone(rows), catalogValues{})
		a := memberDataAccess{repo: repo, nodes: nodes}
		for _, l := range lines[repo] {
			if slices.ContainsFunc(nodes, func(n dataMatch) bool { return n.row.ID == l.NodeID }) {
				a.lines = append(a.lines, l)
			}
		}
		answers = append(answers, a)
	}
	p, _ := buildDataContext(q, answers, dataLinks{})
	return p
}

func TestBuildDataContext_JoinedTable(t *testing.T) {
	mig, model := migrationRow(1, "sales.orders"), modelRow(2, "orders")
	members := map[string][]storage.DataNodeRow{"shop": {mig, model}}
	lines := map[string][]storage.DataAccessLine{"shop": {
		tableLine(mig, "reads_table", "sql_scanner", "extracted", 1, 3),
		tableLine(model, "writes_table", "orm", "extracted", 2, 9),
	}}
	// Found by either name and by either kind, and always the one table.
	for _, q := range []dataQuery{{name: "orders"}, {name: "sales.orders"}, {name: "orders", kind: "sql"},
		{name: "orders", kind: "postgres"}, {name: "sales.orders", kind: "sql"}} {
		p := answerFor(q, members, lines)
		if p.NotFound || p.Ambiguous || p.Name != "sales.orders" || p.Kind != "postgres" || len(p.Columns) != 1 ||
			len(p.Repos) != 1 || p.Repos[0].Readers != 1 || p.Repos[0].Writers != 1 {
			t.Errorf("%+v: payload = %+v, want the joined table with one reader and one writer", q, p)
		}
	}
	if p := answerFor(dataQuery{name: "orders", kind: "cosmos"}, members, lines); !p.NotFound {
		t.Errorf("kind cosmos = %+v, want not found", p)
	}

	// The model names a schema the migration does not: its own name still
	// finds the table.
	mig, model = migrationRow(1, "orders"), modelRow(2, "sales.orders")
	p := answerFor(dataQuery{name: "sales.orders"}, map[string][]storage.DataNodeRow{"shop": {mig, model}},
		map[string][]storage.DataAccessLine{"shop": {tableLine(mig, "reads_table", "sql_scanner", "extracted", 1, 3)}})
	if p.Name != "orders" || p.Kind != "postgres" || len(p.Repos) != 1 || p.Repos[0].Readers != 1 {
		t.Errorf("by the model's qualified name = %+v, want the joined orders", p)
	}

	// Two tables of one bare name stay apart, the joined one included.
	two := map[string][]storage.DataNodeRow{"shop": {migrationRow(1, "hr.orders"), migrationRow(2, "sales.orders"), modelRow(3, "sales.orders")}}
	twoLines := map[string][]storage.DataAccessLine{"shop": {
		tableLine(two["shop"][0], "reads_table", "sql_scanner", "extracted", 1, 3),
		tableLine(two["shop"][2], "writes_table", "orm", "extracted", 2, 9),
	}}
	if p := answerFor(dataQuery{name: "orders"}, two, twoLines); p.Name != "hr.orders" || p.Repos[0].Writers != 0 {
		t.Errorf("suffix with two schemas = %+v, want hr.orders alone, as without the model", p)
	}
}

func TestBuildDataContext_JoinedTablesPerMember(t *testing.T) {
	members := map[string][]storage.DataNodeRow{
		"billing": {migrationRow(1, "sales.orders")},
		"shop":    {modelRow(1, "orders")},
	}
	p := answerFor(dataQuery{name: "orders"}, members, nil)
	want := []DataCandidate{{Kind: "postgres", Repo: "billing"}, {Kind: "sql", Repo: "shop"}}
	if !p.Ambiguous || !reflect.DeepEqual(p.Candidates, want) {
		t.Errorf("payload = %+v, want ambiguous over %+v", p, want)
	}

	// Another member's exact migration table does not hide a member's joined
	// table that its model names exactly.
	members = map[string][]storage.DataNodeRow{
		"billing": {migrationRow(1, "orders")},
		"shop":    {migrationRow(1, "sales.orders"), modelRow(2, "orders")},
	}
	p = answerFor(dataQuery{name: "orders"}, members, nil)
	want = []DataCandidate{{Kind: "postgres", Repo: "billing"}, {Kind: "postgres", Repo: "shop"}}
	if !p.Ambiguous || !reflect.DeepEqual(p.Candidates, want) {
		t.Errorf("payload = %+v, want ambiguous over %+v", p, want)
	}
}

// A mapped table never merges with a declared container of its name (FR-016):
// kind sql, no database.
func TestMappedTableAndDeclaredContainer(t *testing.T) {
	declared, model := declaredRow(1, "sql", "orders"), modelRow(2, "orders")
	rows := []storage.DataNodeRow{declared, model}
	lines := []storage.DataAccessLine{
		tableLine(declared, "writes_table", "data_access", "extracted", 1, 3),
		tableLine(model, "reads_table", "orm", "extracted", 1, 9),
	}

	p := answerFor(dataQuery{name: "orders"}, map[string][]storage.DataNodeRow{"shop": rows},
		map[string][]storage.DataAccessLine{"shop": lines})
	if !p.Ambiguous || len(p.Candidates) != 2 {
		t.Errorf("get_data_context = %+v, want ambiguous over two", p)
	}

	list, _ := buildDataList([]memberContainers{{repo: "shop", nodes: listNodes(slices.Clone(rows), ""), lines: lines}}, catalogValues{}, listLinks{})
	if len(list.Databases) != 1 || len(list.Databases[0].Containers) != 2 {
		t.Errorf("list_data_containers = %+v, want two containers", list.Databases)
	}

	hits := buildSymbolDataHits(joinedLines(slices.Clone(lines), slices.Clone(rows)), nil, catalogValues{})
	var got []string
	for _, h := range hits {
		got = append(got, h.Direction+" "+h.Provenance)
	}
	if !reflect.DeepEqual(got, []string{"write data_access", "read orm"}) {
		t.Errorf("get_symbol_context hits = %v, want the container and the table apart", got)
	}
}

// A failed or skipped table read never merges a mapped table with a declared
// container: an orm line is a model table's by its provenance.
func TestSymbolTableLines(t *testing.T) {
	declared, model := declaredRow(1, "sql", "orders"), modelRow(2, "orders")
	code := tableLine(declared, "writes_table", "data_access", "extracted", 1, 3)
	orm := tableLine(model, "reads_table", "orm", "extracted", 1, 9)
	reads := 0
	read := func() ([]storage.DataNodeRow, error) {
		reads++
		return nil, errors.New("down")
	}

	lines, err := symbolTableLines([]storage.DataAccessLine{code, orm}, read)
	if err == nil || reads != 1 {
		t.Errorf("err = %v after %d reads, want the read's error", err, reads)
	}
	if hits := buildSymbolDataHits(lines, nil, catalogValues{}); len(hits) != 2 {
		t.Errorf("hits after a failed read = %+v, want the container and the table apart", hits)
	}

	// No line can be into a table of the member's: nothing to read.
	if _, err := symbolTableLines([]storage.DataAccessLine{code}, read); err != nil || reads != 1 {
		t.Errorf("err = %v after %d reads, want no read for a data_access line", err, reads)
	}
	scanner := tableLine(migrationRow(3, "orders"), "reads_table", "sql_scanner", "extracted", 1, 4)
	if _, err := symbolTableLines([]storage.DataAccessLine{scanner}, read); err == nil || reads != 2 {
		t.Errorf("err = %v after %d reads, want a read for a sql_scanner line", err, reads)
	}
}

// The text marks the hits into a model's table, and only those.
func TestDataAccessText_ModelTable(t *testing.T) {
	declared, model := declaredRow(1, "sql", "orders"), modelRow(2, "orders")
	lines := joinedLines([]storage.DataAccessLine{
		tableLine(declared, "writes_table", "data_access", "extracted", 1, 3),
		tableLine(model, "reads_table", "orm", "extracted", 1, 9),
	}, []storage.DataNodeRow{declared, model})
	got := dataAccessText(buildSymbolDataHits(lines, nil, catalogValues{}))
	want := "\nData access:\n  write  extracted  sql orders  line 3\n  read  extracted  sql orders (model table)  line 9\n"
	if got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}

func TestSymbolHits_JoinedTable(t *testing.T) {
	mig, model := migrationRow(1, "sales.orders"), modelRow(2, "orders")
	lines := []storage.DataAccessLine{
		tableLine(mig, "reads_table", "sql_scanner", "extracted", 1, 3),
		tableLine(model, "writes_table", "orm", "ambiguous", 1, 9),
	}
	got := buildSymbolDataHits(joinedLines(lines, []storage.DataNodeRow{mig, model}), nil, catalogValues{})
	// One table, one hit, as get_data_context counts it.
	if len(got) != 1 || got[0].Direction != "both" || got[0].Kind != "postgres" || got[0].Name != "sales.orders" ||
		got[0].ConfidenceClass != "ambiguous" || got[0].Line != 3 || got[0].CandidateDatabases != nil {
		t.Errorf("hits = %+v, want one hit for sales.orders", got)
	}
}

func TestListNodes_Kind(t *testing.T) {
	rows := []storage.DataNodeRow{migrationRow(1, "orders"), migrationRow(2, "users"), modelRow(3, "orders")}
	names := func(kind string) []string {
		var out []string
		for _, n := range listNodes(slices.Clone(rows), kind) {
			out = append(out, n.Kind+" "+n.Name)
		}
		return out
	}
	both := []string{"postgres orders", "postgres orders"}
	for kind, want := range map[string][]string{
		"":         {"postgres orders", "postgres users", "postgres orders"},
		"sql":      both,
		"postgres": {"postgres orders", "postgres users", "postgres orders"},
		"cosmos":   nil,
	} {
		if got := names(kind); !reflect.DeepEqual(got, want) {
			t.Errorf("kind %q = %v, want %v", kind, got, want)
		}
	}
}

// An orm line through a project method has no hops (contracts/mcp-tools.md).
func TestDataLineText_ViaWithoutHops(t *testing.T) {
	got := dataLineText(DataLine{Direction: "write", ConfidenceClass: "inferred", Symbol: "add", FilePath: "a.py", Line: 4,
		Via: "OrderManager.add_order", Provenance: "orm"})
	want := "  write  inferred  add  a.py:4  via OrderManager.add_order\n"
	if got != want || strings.Contains(got, "hop") {
		t.Errorf("text = %q, want %q", got, want)
	}
}
