package datalink

import (
	"fmt"
	"reflect"
	"sort"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// dcall is a dispatched call of the symbol (repo, id) into the target.
func dcall(repo string, id int64, name string, line int, target Node, through string, candidates int) DispatchStep {
	return DispatchStep{
		Repo: repo, SourceType: "symbol", SourceID: id, Language: target.Language, Name: "called", Line: line,
		Caller: def(id, "svc", "", name), Target: target, Through: through, Certain: candidates == 1, Candidates: candidates,
	}
}

// dispatchOf serves the steps into (or, forward, out of) the asked nodes.
func dispatchOf(forward bool, steps ...DispatchStep) Dispatch {
	return func(nodes []Node) ([]DispatchStep, error) {
		var out []DispatchStep
		for _, n := range nodes {
			for _, s := range steps {
				k := s.Target.key()
				if forward {
					k = symKey{s.Repo, s.SourceID}
				}
				if k == n.key() {
					out = append(out, s)
				}
			}
		}
		return out, nil
	}
}

func throughString(l Linked) string { return linkedString(l) + " through=" + l.Through }

// TestCallersDispatch (spec 012 R9): SqlStore.Save (1, member sql) writes
// users. service (10, member core) calls it through IStore.Save, controller
// (11, core) calls service by an edge, page (12, member web) calls
// controller through IController.Go. A direct caller of Save by an edge has
// its stored line already, so the walk from the helper ignores that edge.
func TestCallersDispatch(t *testing.T) {
	save := helper("sql", "csharp", 1, "Sql", "SqlStore", "Save", users, "write")
	n := func(repo string, id int64) Node { return Node{Repo: repo, ID: id, Language: "csharp"} }
	f := &fakeCalls{edges: map[string]map[int64][]storage.CallEdgeRow{
		"sql":  {1: {edge(2, 1, 5, "stored_already")}},
		"core": {10: {edge(11, 10, 21, "controller")}},
	}}
	file := dcall("core", 77, "", 3, n("sql", 1), "IStore.Save", 1)
	file.SourceType, file.Caller = "file", storage.DefinitionRow{FilePath: "src/top.cs"}
	vendored := dcall("core", 78, "vendored", 4, n("sql", 1), "IStore.Save", 1)
	vendored.Caller.Excluded = true
	steps := dispatchOf(false,
		dcall("core", 10, "service", 9, n("sql", 1), "IStore.Save", 1), file, vendored,
		dcall("web", 12, "page", 31, n("core", 11), "IController.Go", 1),
		dcall("web", 13, "too_far", 41, n("web", 12), "IPage.Show", 1),
	)
	got, open, err := Callers(nil, []Helper{save}, f.fetch, steps)
	if err != nil || len(open) != 0 {
		t.Fatalf("err %v, unresolved %+v", err, open)
	}
	var s []string
	for _, l := range got {
		s = append(s, throughString(l))
	}
	want := []string{
		"core @3 write users hops=1 via=SqlStore.Save repo=sql through=IStore.Save",
		"core controller@21 write users hops=2 via=SqlStore.Save repo=sql through=IStore.Save",
		"core service@9 write users hops=1 via=SqlStore.Save repo=sql through=IStore.Save",
		"web page@31 write users hops=3 via=SqlStore.Save repo=sql through=IController.Go",
	}
	sort.Strings(s)
	if !reflect.DeepEqual(s, want) {
		t.Errorf("got  %q\nwant %q", s, want)
	}
}

// An uncertain dispatch ends its path as one unresolved call naming every
// container it may reach; the hop budget holds for it too.
func TestCallersUncertainDispatch(t *testing.T) {
	a := helper("sql", "csharp", 1, "Sql", "SqlStore", "Save", users, "write")
	b := helper("sql", "csharp", 2, "Sql", "MemStore", "Save", invoices, "write")
	deep := inferredHelper(helper("sql", "csharp", 3, "Sql", "Deep", "Run", groups, "read"), 2, "X.Y", "scip x")
	na, nb := Node{Repo: "sql", ID: 1, Language: "csharp"}, Node{Repo: "sql", ID: 2, Language: "csharp"}
	steps := dispatchOf(false,
		dcall("core", 10, "service", 9, na, "IStore.Save", 2), dcall("core", 10, "service", 9, nb, "IStore.Save", 2),
		dcall("core", 11, "job", 4, Node{Repo: "sql", ID: 3}, "IDeep.Run", 1),
		dcall("core", 12, "beyond", 5, Node{Repo: "core", ID: 11}, "IJob.Go", 3),
	)
	f := &fakeCalls{}
	got, open, err := Callers(nil, []Helper{a, b, deep}, f.fetch, steps)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || throughString(got[0]) != "core job@4 read groups hops=3 via=X.Y calls=Deep.Run repo=sql through=IDeep.Run" {
		t.Errorf("lines = %+v", got)
	}
	if len(open) != 1 || open[0].Symbol != "service" || open[0].Line != 9 || open[0].Candidates != 2 || open[0].Through != "IStore.Save" ||
		!reflect.DeepEqual(open[0].Nodes, []storage.DataNode{invoices, users}) {
		t.Errorf("unresolved = %+v", open)
	}
}

// Mutually calling implementations end.
func TestCallersDispatchCycle(t *testing.T) {
	h := helper("r", "python", 1, "m", "A", "go", users, "read")
	n := func(id int64) Node { return Node{Repo: "r", ID: id, Language: "python"} }
	got, _, err := Callers(nil, []Helper{h}, (&fakeCalls{}).fetch, dispatchOf(false,
		dcall("r", 2, "b", 5, n(1), "I.go", 1), dcall("r", 1, "a", 6, n(2), "J.go", 1), dcall("r", 1, "a", 7, n(1), "I.go", 1)))
	if err != nil || len(got) != 1 || got[0].SourceID != 2 {
		t.Errorf("got %+v, %v", got, err)
	}
}

// TestForwardDispatch: start(1) calls local(2) and, through IStore.Save, the
// implementation (5) of member sql, which calls (6) there.
func TestForwardDispatch(t *testing.T) {
	f := &fakeCalls{edges: map[string]map[int64][]storage.CallEdgeRow{
		"core": {1: {callee(1, 2, 7, "local")}},
		"sql":  {5: {callee(5, 6, 3, "inner")}},
	}}
	steps := dispatchOf(true,
		dcall("core", 1, "start", 8, Node{Repo: "sql", ID: 5}, "IStore.Save", 1),
		dcall("core", 2, "local", 9, Node{Repo: "sql", ID: 9}, "IOther.Do", 2), // not certain
	)
	reached, err := Forward("core", 1, 1, f.fetch, steps)
	if err != nil {
		t.Fatal(err)
	}
	want := []Reached{
		{Repo: "core", ID: 1},
		{Repo: "core", ID: 2, Depth: 1, Line: 7},
		{Repo: "sql", ID: 5, Depth: 1, Line: 8, Through: "IStore.Save", Dispatched: true},
		{Repo: "sql", ID: 6, Depth: 2, Line: 8, Through: "IStore.Save", Dispatched: true},
	}
	if !reflect.DeepEqual(reached, want) {
		t.Fatalf("Forward = %+v", reached)
	}
	own := OwnLines([]Helper{helper("sql", "csharp", 5, "Sql", "SqlStore", "Save", users, "write")})
	got := Attribute("core", 1, reached, own)
	if s := fmt.Sprint(len(got)); s != "1" || got[0].Repo != "core" || throughString(got[0]) != "core @8 write users hops=1 via=SqlStore.Save repo=sql through=IStore.Save" {
		t.Errorf("Attribute = %+v", got)
	}
}

// TestLinkDispatchPinsDeclaredSite: the call on an interface another project
// declares has a declared row (abstract, never linked) and a name-only
// fallback that would match an unrelated type. Once dispatch answers for the
// call, the fallback no longer does.
func TestLinkDispatchPinsDeclaredSite(t *testing.T) {
	abstract := def(20, "shop_lib.db", "Store", "find_user")
	abstract.Abstract = true
	declared := call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib.db:Store")
	declared.Declared = true
	in := Input{
		Helpers: shopHelpers(),
		Members: map[string]Member{
			"shop-lib":   {Definitions: py(def(1, "shop_lib.db", "MainDb", "find_user")), Packages: pkgs("python", "shop_lib.db")},
			"iface-lib":  {Definitions: py(abstract), Packages: pkgs("python", "shop_lib.db")},
			"orders-svc": orders(declared, call(50, "load", 12, "python", "find_user", "member", 0, "shop_lib.db:*")),
		},
	}
	if got := Link(in); len(got.Lines)+len(got.Unresolved) == 0 {
		t.Fatal("setup: the fallback decides without dispatch")
	}
	in.Dispatches = func(repo string, c storage.OutboundCallRow) bool { return repo == "orders-svc" && c.Line == 12 }
	if got := Link(in); len(got.Lines)+len(got.Unresolved)+got.Unmatched != 0 {
		t.Errorf("with dispatch = %+v, want nothing from the fallback", got)
	}
}
