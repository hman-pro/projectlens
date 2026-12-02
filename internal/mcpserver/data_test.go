package mcpserver

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func usersMain(id int64) dataMatch {
	return dataMatch{row: storage.DataNodeRow{
		DataNode: storage.DataNode{Kind: "cosmos", Database: "main", Name: "users"}, ID: id, Origin: "code",
	}, name: "users"}
}

func accessLine(node int64, edge string, src int64, file string, line int) storage.DataAccessLine {
	return storage.DataAccessLine{
		NodeID: node, Node: storage.DataNode{Kind: "cosmos", Database: "main", Name: "users"},
		EdgeType: edge, Provenance: "data_access", ConfidenceClass: "extracted", Confidence: 1,
		SourceType: "symbol", SourceID: src, SymbolName: fmt.Sprintf("f%d", src), SymbolKind: "function",
		Scip: fmt.Sprintf("python . m . f%d().", src), FilePath: file, LineStart: line, Line: line,
	}
}

// TestBuildDataContext_Cap: 200 lines across every group, readers and
// writers before references, per-repo counts always complete.
func TestBuildDataContext_Cap(t *testing.T) {
	alpha := memberDataAccess{repo: "alpha", nodes: []dataMatch{usersMain(1)}}
	for i := 0; i < 150; i++ {
		alpha.lines = append(alpha.lines, accessLine(1, "reads_table", int64(i+1), "a.py", i+1))
	}
	for i := 0; i < 10; i++ {
		alpha.lines = append(alpha.lines, accessLine(1, "references_table", int64(1000+i), "r.py", i+1))
	}
	beta := memberDataAccess{repo: "beta", nodes: []dataMatch{usersMain(7)}}
	for i := 0; i < 100; i++ {
		beta.lines = append(beta.lines, accessLine(7, "writes_table", int64(i+1), "b.py", i+1))
	}

	p, counts := buildDataContext(dataQuery{name: "users", database: "main"}, []memberDataAccess{beta, alpha}, dataLinks{})
	if counts["alpha"] != 160 || counts["beta"] != 100 {
		t.Errorf("counts = %v, want lines before the cap: alpha 160, beta 100", counts)
	}
	if p.NotFound || p.Ambiguous || p.Kind != "cosmos" || p.Database != "main" || p.Name != "users" {
		t.Fatalf("payload head = %+v", p)
	}
	if !p.Truncated {
		t.Error("truncated = false, want true")
	}
	if len(p.Repos) != 2 || p.Repos[0].Repo != "alpha" || p.Repos[1].Repo != "beta" {
		t.Fatalf("repos = %+v, want alpha then beta", p.Repos)
	}
	a, b := p.Repos[0], p.Repos[1]
	if a.Readers != 150 || a.Writers != 0 || a.References != 10 || b.Readers != 0 || b.Writers != 100 || b.References != 0 {
		t.Errorf("counts alpha %d/%d/%d beta %d/%d/%d, want full counts 150/0/10 and 0/100/0",
			a.Readers, a.Writers, a.References, b.Readers, b.Writers, b.References)
	}
	if len(a.Lines) != 150 || len(b.Lines) != 50 || len(a.ReferenceLines) != 0 {
		t.Errorf("lines alpha %d (+%d refs) beta %d, want 150, 0 refs, 50", len(a.Lines), len(a.ReferenceLines), len(b.Lines))
	}
	if b.Lines[49].Line != 50 || b.Lines[0].Direction != "write" {
		t.Errorf("beta lines not in file/line order: first %+v last %+v", b.Lines[0], b.Lines[49])
	}
	if p.Scope != nil {
		t.Errorf("builder sets no scope; got %+v", p.Scope)
	}

	// Under the cap, references fit and truncated stays false.
	small := memberDataAccess{repo: "alpha", nodes: []dataMatch{usersMain(1)}, lines: alpha.lines[140:]}
	p, _ = buildDataContext(dataQuery{name: "users"}, []memberDataAccess{small}, dataLinks{})
	if p.Truncated || len(p.Repos) != 1 || len(p.Repos[0].Lines) != 10 || len(p.Repos[0].ReferenceLines) != 10 {
		t.Errorf("small payload = %+v", p)
	}
}

// TestBuildDataContext_Merge: a read and a write of one source are one
// "both" line at the smaller line; a reference from a source that also
// reads is dropped; ambiguous and inferred lines carry their properties.
func TestBuildDataContext_Merge(t *testing.T) {
	read := accessLine(1, "reads_table", 1, "a.py", 12)
	write := accessLine(1, "writes_table", 1, "a.py", 10)
	ref := accessLine(1, "references_table", 1, "a.py", 14)
	inferred := accessLine(1, "reads_table", 2, "a.py", 20)
	inferred.ConfidenceClass, inferred.Receiver = "inferred", "Db"
	inferred.Properties = map[string]any{"line": float64(20), "via": "Db.find", "via_scip": "x", "hops": float64(2)}
	amb := accessLine(1, "reads_table", 3, "b.py", 5)
	amb.ConfidenceClass = "ambiguous"
	amb.Properties = map[string]any{"line": float64(5), "candidate_databases": []any{"archive", "main"}}
	file := accessLine(1, "writes_table", 9, "c.py", 3)
	file.SourceType, file.SymbolName, file.SymbolKind, file.Scip = "file", "", "", ""

	m := memberDataAccess{repo: "alpha", nodes: []dataMatch{usersMain(1)}, lines: []storage.DataAccessLine{read, write, ref, inferred, amb, file}}
	p, _ := buildDataContext(dataQuery{name: "users"}, []memberDataAccess{m}, dataLinks{})
	got := p.Repos[0]
	want := RepoDataAccess{
		Repo: "alpha", Readers: 3, Writers: 2, References: 0,
		Lines: []DataLine{
			{Direction: "both", Symbol: "f1", Kind: "function", ScipSymbol: "python . m . f1().", FilePath: "a.py", Line: 10, ConfidenceClass: "extracted", Provenance: "data_access"},
			{Direction: "read", Symbol: "Db.f2", Kind: "function", ScipSymbol: "python . m . f2().", FilePath: "a.py", Line: 20, ConfidenceClass: "inferred", Provenance: "data_access", Via: "Db.find", ViaScip: "x", Hops: 2},
			{Direction: "read", Symbol: "f3", Kind: "function", ScipSymbol: "python . m . f3().", FilePath: "b.py", Line: 5, ConfidenceClass: "ambiguous", Provenance: "data_access", CandidateDatabases: []string{"archive", "main"}},
			{Direction: "write", Symbol: "", Kind: "", ScipSymbol: "", FilePath: "c.py", Line: 3, ConfidenceClass: "extracted", Provenance: "data_access"},
		},
		ReferenceLines: []DataLine{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("repo =\n  %+v\nwant\n  %+v", got, want)
	}
	if p.Trust == nil || p.Trust.WorstClass != "ambiguous" {
		t.Errorf("trust = %+v, want ambiguous", p.Trust)
	}
}

// TestBuildDataContext_AmbiguousAndNotFound: matches over two databases
// answer ambiguous with sorted candidates and nothing else; no match is
// not_found.
func TestBuildDataContext_AmbiguousAndNotFound(t *testing.T) {
	archive := usersMain(2)
	archive.row.Database = "archive"
	archiveRead := accessLine(2, "reads_table", 2, "a.py", 2)
	archiveRead.Node.Database = "archive"
	m := memberDataAccess{repo: "alpha", nodes: []dataMatch{usersMain(1), archive},
		lines: []storage.DataAccessLine{accessLine(1, "reads_table", 1, "a.py", 1), archiveRead}}
	p, _ := buildDataContext(dataQuery{name: "users"}, []memberDataAccess{m}, dataLinks{})
	want := []DataCandidate{{Kind: "cosmos", Database: "archive"}, {Kind: "cosmos", Database: "main"}}
	if !p.Ambiguous || !reflect.DeepEqual(p.Candidates, want) || p.Repos != nil || p.Kind != "" || p.Trust != nil {
		t.Errorf("ambiguous payload = %+v", p)
	}

	p, _ = buildDataContext(dataQuery{name: "nope", kind: "cosmos"}, []memberDataAccess{{repo: "alpha"}}, dataLinks{})
	if !p.NotFound || p.Ambiguous || p.Repos != nil || p.Candidates != nil || p.Kind != "cosmos" || p.Name != "nope" {
		t.Errorf("not-found payload = %+v", p)
	}
}

// TestBuildDataContext_Unresolved: unresolved catalog accesses of the
// answer's kind are listed once per (repo, catalog, member, file, line),
// capped at 20 with the full count.
func TestBuildDataContext_Unresolved(t *testing.T) {
	m := memberDataAccess{repo: "beta", nodes: []dataMatch{usersMain(1)}}
	for i := 0; i < 25; i++ {
		l := accessLine(5, "reads_table", int64(i+1), "u.py", i+1)
		l.Node = storage.DataNode{Kind: "cosmos", Database: "main", Catalog: "lib.Containers", Member: "users"}
		m.unresolved = append(m.unresolved, l)
		if i == 0 { // the same access into the archive node: listed once
			l.Node.Database = "archive"
			m.unresolved = append(m.unresolved, l)
		}
	}
	other := accessLine(6, "reads_table", 99, "d.py", 1)
	other.Node = storage.DataNode{Kind: "docstore", Catalog: "lib.Names", Member: "orders"}
	m.unresolved = append(m.unresolved, other)

	p, _ := buildDataContext(dataQuery{name: "users"}, []memberDataAccess{m}, dataLinks{})
	if p.UnresolvedCount != 25 || len(p.Unresolved) != 20 {
		t.Fatalf("unresolved %d listed, count %d; want 20 of 25", len(p.Unresolved), p.UnresolvedCount)
	}
	if got := p.Unresolved[0]; got != (UnresolvedAccess{Repo: "beta", Catalog: "lib.Containers", Member: "users", FilePath: "u.py", Line: 1}) {
		t.Errorf("first unresolved = %+v", got)
	}
}

// TestBuildDataContext_MergedLineKeepsWorstClass: a merged line keeps the
// smaller line but the least trusted edge's class and properties.
func TestBuildDataContext_MergedLineKeepsWorstClass(t *testing.T) {
	read := accessLine(1, "reads_table", 1, "a.py", 10)
	write := accessLine(1, "writes_table", 1, "a.py", 30)
	write.ConfidenceClass = "inferred"
	write.Properties = map[string]any{"line": float64(30), "via": "Db.save", "hops": float64(1)}
	again := accessLine(1, "reads_table", 2, "a.py", 40)
	amb := accessLine(1, "reads_table", 2, "a.py", 50)
	amb.ConfidenceClass = "ambiguous"
	amb.Properties = map[string]any{"line": float64(50), "candidate_databases": []any{"archive", "main"}}

	// Two read edges of one source (into two nodes of the group).
	amb.NodeID = 3
	main3 := usersMain(3)
	m := memberDataAccess{repo: "alpha", nodes: []dataMatch{usersMain(1), main3}, lines: []storage.DataAccessLine{read, write, again, amb}}
	p, _ := buildDataContext(dataQuery{name: "users"}, []memberDataAccess{m}, dataLinks{})
	got := lineRowsOf(p.Repos[0].Lines)
	want := []string{
		"both inferred f1 a.py:10 via=Db.save hops=1",
		"read ambiguous f2 a.py:40 candidates=archive,main",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lines = %v, want %v", got, want)
	}
}

// TestBuildDataContext_DefiniteDatabases: without a database, ambiguity
// comes from databases with a non-ambiguous line or a migration table; a
// database reached only by ambiguous lines does not make the name
// ambiguous, unless every line is ambiguous.
func TestBuildDataContext_DefiniteDatabases(t *testing.T) {
	archive := usersMain(2)
	archive.row.Database = "archive"
	direct := accessLine(1, "reads_table", 1, "a.py", 1)
	ambMain := accessLine(1, "reads_table", 2, "a.py", 5)
	ambMain.ConfidenceClass = "ambiguous"
	ambMain.Properties = map[string]any{"candidate_databases": []any{"archive", "main"}}
	ambArchive := ambMain
	ambArchive.NodeID, ambArchive.Node.Database = 2, "archive"

	m := memberDataAccess{repo: "alpha", nodes: []dataMatch{usersMain(1), archive},
		lines: []storage.DataAccessLine{direct, ambMain, ambArchive}}
	p, counts := buildDataContext(dataQuery{name: "users"}, []memberDataAccess{m}, dataLinks{})
	if p.Ambiguous || p.Database != "main" {
		t.Fatalf("payload = %+v, want an answer for main", p)
	}
	if got := lineRowsOf(p.Repos[0].Lines); !reflect.DeepEqual(got, []string{
		"read extracted f1 a.py:1", "read ambiguous f2 a.py:5 candidates=archive,main"}) {
		t.Errorf("lines = %v", got)
	}
	if counts["alpha"] != 2 {
		t.Errorf("counts = %v, want alpha 2", counts)
	}

	// Only ambiguous lines: every database they name is a candidate.
	m.lines = []storage.DataAccessLine{ambMain, ambArchive}
	p, _ = buildDataContext(dataQuery{name: "users"}, []memberDataAccess{m}, dataLinks{})
	if !p.Ambiguous || len(p.Candidates) != 2 {
		t.Errorf("all-ambiguous payload = %+v, want ambiguous over archive and main", p)
	}

	// A migration table is definite on its own.
	table := dataMatch{row: storage.DataNodeRow{DataNode: storage.DataNode{Kind: "postgres", Name: "users"}, ID: 9, Origin: "migration"}, name: "users"}
	m.nodes = append(m.nodes, table)
	m.lines = []storage.DataAccessLine{direct, ambMain, ambArchive}
	p, _ = buildDataContext(dataQuery{name: "users"}, []memberDataAccess{m}, dataLinks{})
	want := []DataCandidate{{Kind: "cosmos", Database: "main"}, {Kind: "postgres", Database: "", Repo: "alpha"}}
	if !p.Ambiguous || !reflect.DeepEqual(p.Candidates, want) {
		t.Errorf("payload = %+v, want ambiguous over %v", p, want)
	}

	// A found answer without accesses still has repos: [].
	p, _ = buildDataContext(dataQuery{name: "users", kind: "postgres"}, []memberDataAccess{{repo: "alpha", nodes: []dataMatch{table}}}, dataLinks{})
	if p.NotFound || p.Ambiguous || p.Repos == nil || len(p.Repos) != 0 {
		t.Errorf("table without accesses = %+v, want repos []", p)
	}
	if raw, _ := json.Marshal(p); !strings.Contains(string(raw), `"repos":[]`) {
		t.Errorf("table without accesses marshals as %s, want repos []", raw)
	}
}

func lineRowsOf(lines []DataLine) []string {
	var out []string
	for _, l := range lines {
		s := fmt.Sprintf("%s %s %s %s:%d", l.Direction, l.ConfidenceClass, l.Symbol, l.FilePath, l.Line)
		if l.Via != "" {
			s += fmt.Sprintf(" via=%s hops=%d", l.Via, l.Hops)
		}
		if len(l.CandidateDatabases) > 0 {
			s += " candidates=" + strings.Join(l.CandidateDatabases, ",")
		}
		out = append(out, s)
	}
	return out
}

// table is a migration table match (a member's own database).
func table(id int64, name, col string) dataMatch {
	return dataMatch{row: storage.DataNodeRow{
		DataNode: storage.DataNode{Kind: "postgres", Name: name}, ID: id, Origin: "migration",
		Columns: json.RawMessage(fmt.Sprintf(`[{"name":%q,"type":"text"}]`, col)),
	}, name: name}
}

func sqlLine(node int64, name string, src int64, file string) storage.DataAccessLine {
	l := accessLine(node, "reads_table", src, file, 1)
	l.Node = storage.DataNode{Kind: "postgres", Name: name}
	l.Provenance = "sql_scanner"
	return l
}

// TestBuildDataContext_MigrationTablesPerMember: migration tables of
// different members are different databases: a name found in several
// members is ambiguous over candidates carrying repo; one member answers
// with its own columns and lines (I2).
func TestBuildDataContext_MigrationTablesPerMember(t *testing.T) {
	alpha := memberDataAccess{repo: "alpha", nodes: []dataMatch{table(4, "public.users", "id")},
		lines: []storage.DataAccessLine{sqlLine(4, "public.users", 1, "a.go")}}
	beta := memberDataAccess{repo: "beta", nodes: []dataMatch{table(4, "public.users", "email")},
		lines: []storage.DataAccessLine{sqlLine(4, "public.users", 2, "b.go")}}

	p, _ := buildDataContext(dataQuery{name: "public.users"}, []memberDataAccess{beta, alpha}, dataLinks{})
	want := []DataCandidate{{Kind: "postgres", Repo: "alpha"}, {Kind: "postgres", Repo: "beta"}}
	if !p.Ambiguous || !reflect.DeepEqual(p.Candidates, want) || p.Repos != nil || p.Columns != nil {
		t.Fatalf("two members' tables = %+v, want ambiguous over %+v", p, want)
	}
	if text := renderDataContext(p, []string{"alpha", "beta"}); !strings.Contains(text, "repo beta") {
		t.Errorf("ambiguous text does not name the repo:\n%s", text)
	}

	// With repo given, only that member is asked: its table, columns and lines.
	p, _ = buildDataContext(dataQuery{name: "public.users"}, []memberDataAccess{beta}, dataLinks{})
	if p.Ambiguous || p.NotFound || len(p.Columns) != 1 || p.Columns[0].Name != "email" ||
		len(p.Repos) != 1 || p.Repos[0].Repo != "beta" {
		t.Errorf("repo beta = %+v, want beta's table only", p)
	}

	// An exact table name anywhere wins over suffix matches elsewhere.
	gamma := memberDataAccess{repo: "gamma", nodes: []dataMatch{table(2, "users", "name")},
		lines: []storage.DataAccessLine{sqlLine(2, "users", 3, "g.go")}}
	suffixA, suffixB := alpha, beta
	suffixA.nodes = []dataMatch{{row: alpha.nodes[0].row, name: "public.users", suffix: true}}
	suffixB.nodes = []dataMatch{{row: beta.nodes[0].row, name: "public.users", suffix: true}}
	p, _ = buildDataContext(dataQuery{name: "users"}, []memberDataAccess{suffixA, suffixB, gamma}, dataLinks{})
	if p.Ambiguous || p.Name != "users" || len(p.Repos) != 1 || p.Repos[0].Repo != "gamma" || p.Columns[0].Name != "name" {
		t.Errorf("exact over suffix = %+v, want gamma's users only", p)
	}
	// Suffix matches only: each member's table is a candidate.
	p, _ = buildDataContext(dataQuery{name: "users"}, []memberDataAccess{suffixA, suffixB}, dataLinks{})
	if !p.Ambiguous || !reflect.DeepEqual(p.Candidates, want) {
		t.Errorf("suffix matches in two members = %+v, want ambiguous over %+v", p, want)
	}
}

// TestBuildDataContext_UnresolvedOnNotFoundAndAmbiguous: unresolved catalog
// accesses are listed when nothing matches, or the match is ambiguous: the
// container may be among them (FR-018, I3). Without kind every kind counts.
func TestBuildDataContext_UnresolvedOnNotFoundAndAmbiguous(t *testing.T) {
	u := accessLine(5, "reads_table", 1, "u.py", 3)
	u.Node = storage.DataNode{Kind: "cosmos", Database: "main", Catalog: "lib.Containers", Member: "users"}
	d := accessLine(6, "reads_table", 2, "d.py", 4)
	d.Node = storage.DataNode{Kind: "docstore", Catalog: "lib.Names", Member: "orders"}
	m := memberDataAccess{repo: "beta", unresolved: []storage.DataAccessLine{u, d}}

	p, _ := buildDataContext(dataQuery{name: "users"}, []memberDataAccess{m}, dataLinks{})
	if !p.NotFound || p.UnresolvedCount != 2 || len(p.Unresolved) != 2 {
		t.Fatalf("not found = %+v, want 2 unresolved", p)
	}
	if text := renderDataContext(p, []string{"beta"}); !strings.Contains(text, "lib.Containers.users") {
		t.Errorf("not-found text lists no unresolved access:\n%s", text)
	}
	p, _ = buildDataContext(dataQuery{name: "users", kind: "cosmos"}, []memberDataAccess{m}, dataLinks{})
	if !p.NotFound || p.UnresolvedCount != 1 || p.Unresolved[0].Member != "users" {
		t.Errorf("not found, kind cosmos = %+v, want the cosmos access only", p)
	}

	archive := usersMain(2)
	archive.row.Database = "archive"
	archiveRead := accessLine(2, "reads_table", 2, "a.py", 2)
	archiveRead.Node.Database = "archive"
	m.nodes = []dataMatch{usersMain(1), archive}
	m.lines = []storage.DataAccessLine{accessLine(1, "reads_table", 1, "a.py", 1), archiveRead}
	p, _ = buildDataContext(dataQuery{name: "users"}, []memberDataAccess{m}, dataLinks{})
	if !p.Ambiguous || p.UnresolvedCount != 2 {
		t.Errorf("ambiguous = %+v, want 2 unresolved", p)
	}
}
