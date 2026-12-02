package mcpserver

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/datalink"
	"github.com/hman-pro/projectlens/internal/storage"
)

// Spec 004: get_data_context folds the lines consumers get through helpers
// in other projects into the answer (FR-011, FR-012, FR-015, FR-016).

// linkedLine is a consumer line in repo reaching users/main through
// shop-lib's MainDb.find_user.
func linkedLine(repo string, src int64, dir, file string, line, hops int) datalink.Linked {
	return datalink.Linked{
		Repo: repo, SourceType: "symbol", SourceID: src,
		SymbolName: fmt.Sprintf("c%d", src), SymbolKind: "function", Scip: fmt.Sprintf("python . c . c%d().", src),
		Language: "python", FilePath: file, Line: line, NodeID: 41,
		Node:      storage.DataNode{Kind: "cosmos", Database: "main", Catalog: "shop_lib.catalog.Containers", Member: "users"},
		Direction: dir, Hops: hops, Via: "MainDb.find_user", ViaScip: "python . shop_lib.db/MainDb#find_user().", ViaRepo: "shop-lib",
	}
}

func TestBuildDataContext_LinkedLines(t *testing.T) {
	stored := accessLine(1, "reads_table", 1, "a.py", 10)
	alpha := memberDataAccess{repo: "alpha", nodes: []dataMatch{usersMain(1)}, lines: []storage.DataAccessLine{stored}}
	gamma := memberDataAccess{repo: "gamma"} // answers, but only through links

	calls := linkedLine("gamma", 7, "read", "g.py", 4, 2)
	calls.Calls = "MainDb.load_profile"
	asF1 := func(l datalink.Linked) datalink.Linked {
		l.SymbolName, l.Scip = "f1", "python . m . f1()."
		return l
	}
	links := dataLinks{lines: []datalink.Linked{
		asF1(linkedLine("alpha", 1, "read", "a.py", 5, 1)),   // the stored extracted read of f1 wins (FR-011)
		asF1(linkedLine("alpha", 1, "write", "a.py", 12, 1)), // f1 also writes: one "both" line
		linkedLine("alpha", 2, "read", "b.py", 3, 1),
		calls,
	}}
	p, counts := buildDataContext(dataQuery{name: "users", database: "main"}, []memberDataAccess{gamma, alpha}, links)
	if p.NotFound || p.Ambiguous || len(p.Repos) != 2 || p.Repos[0].Repo != "alpha" || p.Repos[1].Repo != "gamma" {
		t.Fatalf("payload = %+v", p)
	}
	a, g := p.Repos[0], p.Repos[1]
	if a.Readers != 2 || a.Writers != 1 || g.Readers != 1 || g.Writers != 0 {
		t.Errorf("counts alpha %d/%d gamma %d/%d, want 2/1 and 1/0", a.Readers, a.Writers, g.Readers, g.Writers)
	}
	if counts["alpha"] != 2 || counts["gamma"] != 1 {
		t.Errorf("scope counts = %v", counts)
	}
	viaScip := "python . shop_lib.db/MainDb#find_user()."
	wantA := []DataLine{
		{Direction: "both", Symbol: "f1", Kind: "function", ScipSymbol: "python . m . f1().", FilePath: "a.py", Line: 10,
			ConfidenceClass: "inferred", Provenance: "data_access", Via: "MainDb.find_user", ViaScip: viaScip, ViaRepo: "shop-lib", Hops: 1},
		{Direction: "read", Symbol: "c2", Kind: "function", ScipSymbol: "python . c . c2().", FilePath: "b.py", Line: 3,
			ConfidenceClass: "inferred", Provenance: "data_access", Via: "MainDb.find_user", ViaScip: viaScip, ViaRepo: "shop-lib", Hops: 1},
	}
	if !reflect.DeepEqual(a.Lines, wantA) {
		t.Errorf("alpha lines =\n  %+v\nwant\n  %+v", a.Lines, wantA)
	}
	wantG := []DataLine{{Direction: "read", Symbol: "c7", Kind: "function", ScipSymbol: "python . c . c7().", FilePath: "g.py", Line: 4,
		ConfidenceClass: "inferred", Provenance: "data_access", Via: "MainDb.find_user", ViaScip: viaScip, Calls: "MainDb.load_profile", ViaRepo: "shop-lib", Hops: 2}}
	if !reflect.DeepEqual(g.Lines, wantG) {
		t.Errorf("gamma lines =\n  %+v\nwant\n  %+v", g.Lines, wantG)
	}
	if p.Trust == nil || p.Trust.WorstClass != "inferred" {
		t.Errorf("trust = %+v, want inferred", p.Trust)
	}

	text := renderDataContext(p, []string{"alpha", "gamma"})
	for _, want := range []string{
		"  read  inferred  c7  g.py:4  via MainDb.find_user (shop-lib), calls MainDb.load_profile, 2 hops\n",
		"  read  inferred  c2  b.py:3  via MainDb.find_user (shop-lib), 1 hop\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}

// FR-016: the 200-line cap and truncation apply to linked lines; counts
// stay complete.
func TestBuildDataContext_CapOverLinkedLines(t *testing.T) {
	alpha := memberDataAccess{repo: "alpha", nodes: []dataMatch{usersMain(1)}}
	for i := 0; i < 150; i++ {
		alpha.lines = append(alpha.lines, accessLine(1, "reads_table", int64(i+1), "a.py", i+1))
	}
	var links dataLinks
	for i := 0; i < 100; i++ {
		links.lines = append(links.lines, linkedLine("beta", int64(i+1), "write", "b.py", i+1, 1))
	}
	p, counts := buildDataContext(dataQuery{name: "users", database: "main"}, []memberDataAccess{alpha, {repo: "beta"}}, links)
	if !p.Truncated || len(p.Repos) != 2 {
		t.Fatalf("truncated %v repos %d, want truncated over two repos", p.Truncated, len(p.Repos))
	}
	b := p.Repos[1]
	if b.Repo != "beta" || b.Writers != 100 || len(b.Lines) != 50 || counts["beta"] != 100 {
		t.Errorf("beta = %s writers %d lines %d (scope count %d), want 100 writers, 50 lines, count 100", b.Repo, b.Writers, len(b.Lines), counts["beta"])
	}
	// Under the cap nothing is cut.
	links.lines = links.lines[:10]
	if p, _ := buildDataContext(dataQuery{name: "users", database: "main"}, []memberDataAccess{alpha, {repo: "beta"}}, links); p.Truncated {
		t.Error("160 lines truncated")
	}
}

func unresolvedCall(repo string, line, candidates int) datalink.UnresolvedCall {
	return datalink.UnresolvedCall{
		Repo: repo, SourceType: "symbol", SourceID: int64(line), Symbol: "StoreConsumer.LookupRecord", FilePath: "Users/StoreConsumer.cs",
		Name: "FindRecord", Line: line, Candidates: candidates,
		Nodes: []storage.DataNode{{Kind: "cosmos", Database: "main", Name: "users"}},
	}
}

// FR-015: unresolved calls are listed apart (never readers or writers),
// capped at 20 with the full count, on found and ambiguous answers alike.
func TestBuildDataContext_UnresolvedCalls(t *testing.T) {
	var links dataLinks
	for i := 0; i < 25; i++ {
		links.unresolved = append(links.unresolved, unresolvedCall("billing-svc", i+1, 2))
	}
	m := memberDataAccess{repo: "alpha", nodes: []dataMatch{usersMain(1)}, lines: []storage.DataAccessLine{accessLine(1, "reads_table", 1, "a.py", 1)}}
	p, _ := buildDataContext(dataQuery{name: "users"}, []memberDataAccess{m, {repo: "billing-svc"}}, links)
	if p.UnresolvedCallCount != 25 || len(p.UnresolvedCalls) != 20 {
		t.Fatalf("unresolved calls %d listed of %d, want 20 of 25", len(p.UnresolvedCalls), p.UnresolvedCallCount)
	}
	want := UnresolvedCall{Repo: "billing-svc", Symbol: "StoreConsumer.LookupRecord", FilePath: "Users/StoreConsumer.cs", Line: 1, Name: "FindRecord", Candidates: 2}
	if p.UnresolvedCalls[0] != want {
		t.Errorf("first = %+v, want %+v", p.UnresolvedCalls[0], want)
	}
	if len(p.Repos) != 1 || p.Repos[0].Repo != "alpha" {
		t.Errorf("an unresolved call made billing-svc a reader: %+v", p.Repos)
	}
	text := renderDataContext(p, []string{"alpha", "billing-svc"})
	for _, w := range []string{
		"Unresolved calls (20 of 25): several helpers match; none is attributed\n",
		"  billing-svc  StoreConsumer.LookupRecord  Users/StoreConsumer.cs:1  FindRecord → 2 candidates\n",
	} {
		if !strings.Contains(text, w) {
			t.Errorf("text lacks %q:\n%s", w, text)
		}
	}

	// Ambiguous: listed too.
	archive := usersMain(2)
	archive.row.Database = "archive"
	archiveRead := accessLine(2, "reads_table", 2, "a.py", 2)
	archiveRead.Node.Database = "archive"
	m.nodes, m.lines = append(m.nodes, archive), append(m.lines, archiveRead)
	links.unresolved = links.unresolved[:1]
	p, _ = buildDataContext(dataQuery{name: "users"}, []memberDataAccess{m}, links)
	if !p.Ambiguous || p.UnresolvedCallCount != 1 || len(p.UnresolvedCalls) != 1 {
		t.Errorf("ambiguous = %+v, want the unresolved call", p)
	}
	if text := renderDataContext(p, nil); !strings.Contains(text, "Unresolved calls (1 of 1)") {
		t.Errorf("ambiguous text lacks the unresolved calls:\n%s", text)
	}
}

// Spec 004 US3 (FR-014, FR-015): the overview counts the consumers linked
// through helpers among each container's readers and writers, one line per
// (repo, source, direction) as get_data_context folds them, places a linked
// line by its helper's node (in the helper's member, in scope or not), and
// reports the unresolved calls.
func TestBuildDataList_LinkedLines(t *testing.T) {
	values := catalogValues{{"cat", "users"}: {"users"}}
	node := func(id int64, name, cat, mem string) storage.DataNodeRow {
		return storage.DataNodeRow{ID: id, Origin: "code", DataNode: storage.DataNode{Kind: "cosmos", Database: "main", Name: name, Catalog: cat, Member: mem}}
	}
	read := func(n storage.DataNodeRow, src int64, line int) storage.DataAccessLine {
		return storage.DataAccessLine{NodeID: n.ID, Node: n.DataNode, EdgeType: "reads_table", SourceType: "symbol", SourceID: src,
			ConfidenceClass: "extracted", Provenance: "data_access", Line: line}
	}
	usersCat, groups := node(41, "", "cat", "users"), node(42, "groups", "", "")
	usersOwn := node(7, "users", "", "")
	invoices, gone := node(9, "invoices", "", ""), node(10, "", "cat", "gone")
	shop := memberContainers{repo: "shop-lib", nodes: []storage.DataNodeRow{usersCat, groups},
		lines: []storage.DataAccessLine{read(usersCat, 100, 3), read(groups, 101, 8)}}
	orders := memberContainers{repo: "orders-svc", nodes: []storage.DataNodeRow{usersOwn},
		lines: []storage.DataAccessLine{read(usersOwn, 1, 10)}}
	records := memberContainers{repo: "records-lib", nodes: []storage.DataNodeRow{invoices, gone}} // outside the scope

	link := func(src int64, dir string, line int, viaRepo string, n storage.DataNodeRow) datalink.Linked {
		return datalink.Linked{Repo: "orders-svc", SourceType: "symbol", SourceID: src, SymbolName: fmt.Sprintf("c%d", src),
			FilePath: "c.py", Line: line, NodeID: n.ID, Node: n.DataNode, Direction: dir, Hops: 1, Via: "Db.h", ViaRepo: viaRepo}
	}
	links := listLinks{
		lines: []datalink.Linked{
			link(1, "read", 5, "shop-lib", usersCat),    // the stored extracted read of c1 wins (FR-011)
			link(1, "write", 6, "shop-lib", usersCat),   // c1 also writes users: one "both" line
			link(2, "read", 7, "shop-lib", groups),      // orders-svc names nothing in groups
			link(3, "read", 8, "records-lib", invoices), // the helper's member is outside the scope
			link(4, "read", 9, "records-lib", gone),     // a catalog member with no value: not listed
		},
		others:          []memberContainers{records},
		unresolvedCalls: 4,
	}
	p, counts := buildDataList([]memberContainers{shop, orders}, values, links)
	want := []DataDatabase{{Kind: "cosmos", Database: "main", Containers: []DataContainer{
		{Name: "groups", Readers: 2, Repos: []string{"orders-svc", "shop-lib"}},
		{Name: "invoices", Readers: 1, Repos: []string{"orders-svc"}},
		{Name: "users", Readers: 2, Writers: 1, Repos: []string{"orders-svc", "shop-lib"}},
	}}}
	if !reflect.DeepEqual(p.Databases, want) {
		t.Errorf("databases =\n  %+v\nwant\n  %+v", p.Databases, want)
	}
	if p.UnresolvedCount != 0 || p.UnresolvedCallCount != 4 {
		t.Errorf("unresolved %d, unresolved calls %d; want 0 and 4", p.UnresolvedCount, p.UnresolvedCallCount)
	}
	if !reflect.DeepEqual(counts, map[string]int{"orders-svc": 3, "shop-lib": 2}) {
		t.Errorf("scope counts = %v", counts)
	}
	text := renderDataList(p)
	for _, w := range []string{
		"  groups  readers 2  writers 0  references 0  [orders-svc, shop-lib]\n",
		"\n4 unresolved call(s): several helpers or no definition match; none is attributed.\n",
	} {
		if !strings.Contains(text, w) {
			t.Errorf("text lacks %q:\n%s", w, text)
		}
	}
	if p, _ := buildDataList([]memberContainers{shop}, values, listLinks{}); strings.Contains(renderDataList(p), "unresolved call") {
		t.Errorf("text names unresolved calls when there are none:\n%s", renderDataList(p))
	}
}

// TestBuildDataContext_FoundThroughLinksOnly (T026 d, FR-014): a
// repo-limited answer whose own repo names nothing in the container is
// found through its linked lines (the join reports their groups); without
// linked lines it stays spec 003's not found.
func TestBuildDataContext_FoundThroughLinksOnly(t *testing.T) {
	gamma := memberDataAccess{repo: "gamma"}
	q := dataQuery{name: "users", database: "main"}
	group := DataCandidate{Kind: "cosmos", Database: "main"}
	links := dataLinks{lines: []datalink.Linked{linkedLine("gamma", 7, "read", "g.py", 4, 1)}, groups: []DataCandidate{group}}

	p, counts := buildDataContext(q, []memberDataAccess{gamma}, links)
	if p.NotFound || p.Ambiguous || p.Kind != "cosmos" || p.Database != "main" || len(p.Repos) != 1 {
		t.Fatalf("payload = %+v, want found cosmos/main with gamma's line", p)
	}
	if r := p.Repos[0]; r.Repo != "gamma" || r.Readers != 1 || len(r.Lines) != 1 || r.Lines[0].ViaRepo != "shop-lib" {
		t.Errorf("gamma = %+v", r)
	}
	if counts["gamma"] != 1 {
		t.Errorf("scope counts = %v", counts)
	}

	two := links
	two.groups = []DataCandidate{{Kind: "cosmos", Database: "archive"}, group}
	if p, _ := buildDataContext(dataQuery{name: "users"}, []memberDataAccess{gamma}, two); !p.Ambiguous || !reflect.DeepEqual(p.Candidates, two.groups) {
		t.Errorf("two linked groups: ambiguous %v candidates %+v", p.Ambiguous, p.Candidates)
	}

	none := dataLinks{unresolved: []datalink.UnresolvedCall{unresolvedCall("gamma", 9, 2)}}
	if p, _ := buildDataContext(q, []memberDataAccess{gamma}, none); !p.NotFound || p.UnresolvedCallCount != 1 {
		t.Errorf("no linked lines: not found %v, unresolved calls %d; want not found listing 1", p.NotFound, p.UnresolvedCallCount)
	}
}
