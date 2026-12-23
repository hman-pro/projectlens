//go:build integration

package storage_test

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

type linksFixture struct {
	db           *storage.DB
	ctx          context.Context
	fileA, fileB int64
	load, save   int64 // svc.repo: load, Repo.save
	helper       int64 // lib.util: helper
}

func ptr(s string) *string { return &s }

func newLinksFixture(t *testing.T) *linksFixture {
	t.Helper()
	db := testdb.Scratch(t, "dl006")
	ctx := context.Background()
	f := &linksFixture{db: db, ctx: ctx}
	var err error
	f.fileA, err = db.UpsertFile(ctx, &storage.FileRecord{Path: "svc/repo.py", PackageName: "svc.repo", Checksum: "a", Language: "python", CommitSHA: "s"})
	if err != nil {
		t.Fatal(err)
	}
	f.fileB, err = db.UpsertFile(ctx, &storage.FileRecord{Path: "lib/util.py", PackageName: "lib.util", Checksum: "b", Language: "python", CommitSHA: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.InsertSymbols(ctx, []storage.SymbolRecord{
		{FileID: f.fileA, Name: "load", Kind: "func", PackageName: "svc.repo", Signature: "def load()", LineStart: 1, LineEnd: 2, Checksum: "1", Roles: 1, Language: "python", ScipSymbol: ptr("scip load")},
		{FileID: f.fileA, Name: "save", Kind: "method", PackageName: "svc.repo", Receiver: ptr("Repo"), Signature: "def save()", LineStart: 4, LineEnd: 5, Checksum: "2", Roles: 1, Language: "python", ScipSymbol: ptr("scip save")},
		{FileID: f.fileB, Name: "helper", Kind: "func", PackageName: "lib.util", Signature: "def helper()", LineStart: 1, LineEnd: 2, Checksum: "3", Roles: 1, Language: "python", ScipSymbol: ptr("scip helper"), Exported: true},
		{FileID: f.fileB, Name: "helper", Kind: "func", PackageName: "", Signature: "func helper()", LineStart: 9, LineEnd: 10, Checksum: "4", Roles: 1, Language: "go"},
	}); err != nil {
		t.Fatal(err)
	}
	for name, dst := range map[string]*int64{"load": &f.load, "save": &f.save} {
		if err := db.Pool.QueryRow(ctx, `SELECT id FROM symbols WHERE name = $1`, name).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Pool.QueryRow(ctx, `SELECT id FROM symbols WHERE name = 'helper' AND language = 'python'`).Scan(&f.helper); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestReplaceDataLinksRoundTripAndClear(t *testing.T) {
	f := newLinksFixture(t)
	outbound := []storage.OutboundCall{
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "helper", Line: 2, Mode: "qualified", Targets: []string{"lib.util"}, LocalCandidates: 0},
		{SourceType: "file", SourceID: f.fileA, Language: "python", Name: "helper", Line: 7, Mode: "member", Targets: []string{"a", "b"}, LocalCandidates: 2},
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "other", Line: 5, Mode: "member", Targets: []string{}},
	}
	re := []storage.PythonReexport{
		{Module: "lib", Name: "helper", TargetModule: "lib.util", TargetName: "helper", FilePath: "lib/__init__.py", Line: 1},
		{Module: "lib", Name: "helper", TargetModule: "lib.util", TargetName: "helper", FilePath: "lib/__init__.py", Line: 1}, // duplicate
	}
	if err := f.db.ReplaceDataLinks(f.ctx, outbound, re, []int64{f.helper}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.db, `SELECT count(*) FROM outbound_calls`); n != 3 {
		t.Fatalf("outbound rows = %d", n)
	}
	if n := count(t, f.db, `SELECT count(*) FROM python_reexports`); n != 1 {
		t.Fatalf("reexport rows = %d", n)
	}
	got, err := f.db.PythonReexports(f.ctx)
	if err != nil || len(got) != 1 || got[0] != re[0] {
		t.Fatalf("PythonReexports = %+v, %v", got, err)
	}

	// Replace: previous rows and flags are reset, not appended.
	if err := f.db.ReplaceDataLinks(f.ctx, outbound[:1], nil, []int64{f.load}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.db, `SELECT count(*) FROM outbound_calls`); n != 1 {
		t.Fatalf("outbound rows after replace = %d", n)
	}
	if n := count(t, f.db, `SELECT count(*) FROM python_reexports`); n != 0 {
		t.Fatalf("reexports after replace = %d", n)
	}
	if n := count(t, f.db, `SELECT count(*) FROM symbols WHERE data_excluded`); n != 1 {
		t.Fatalf("excluded = %d", n)
	}
	if n := count(t, f.db, `SELECT count(*) FROM symbols WHERE data_excluded AND id = $1`, f.load); n != 1 {
		t.Fatal("load should be excluded, helper reset")
	}

	// Empty replace resets everything.
	if err := f.db.ReplaceDataLinks(f.ctx, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.db, `SELECT count(*) FROM outbound_calls`) + count(t, f.db, `SELECT count(*) FROM symbols WHERE data_excluded`); n != 0 {
		t.Fatalf("empty replace left %d rows", n)
	}

	// Clear reports whether anything existed.
	had, err := f.db.ClearDataLinks(f.ctx)
	if err != nil || had {
		t.Fatalf("clear on empty = %v, %v", had, err)
	}
	if err := f.db.ReplaceDataLinks(f.ctx, outbound, re, []int64{f.helper}); err != nil {
		t.Fatal(err)
	}
	had, err = f.db.ClearDataLinks(f.ctx)
	if err != nil || !had {
		t.Fatalf("clear = %v, %v", had, err)
	}
	if n := count(t, f.db, `SELECT count(*) FROM outbound_calls`) + count(t, f.db, `SELECT count(*) FROM symbols WHERE data_excluded`); n != 0 {
		t.Fatalf("clear left %d rows", n)
	}
	if n := count(t, f.db, `SELECT count(*) FROM python_reexports`); n != 1 {
		t.Fatalf("clear left %d re-exports, want them kept for dispatch (spec 012)", n)
	}
	// Excluded flags alone count as something to clear.
	if err := f.db.ReplaceDataLinks(f.ctx, nil, nil, []int64{f.helper}); err != nil {
		t.Fatal(err)
	}
	if had, err = f.db.ClearDataLinks(f.ctx); err != nil || !had {
		t.Fatalf("clear flags-only = %v, %v", had, err)
	}
}

func TestOutboundCallsByNames(t *testing.T) {
	f := newLinksFixture(t)
	outbound := []storage.OutboundCall{
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "helper", Line: 5, Mode: "qualified", Targets: []string{"lib.util"}},
		{SourceType: "file", SourceID: f.fileA, Language: "python", Name: "helper", Line: 9, Mode: "member", Targets: []string{"x"}, LocalCandidates: 1, BoundTypes: 2},
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "unrelated", Line: 2, Mode: "member", Targets: []string{}},
		{SourceType: "symbol", SourceID: f.load, Language: "csharp", Name: "helper", Line: 2, Mode: "member", Targets: []string{}},
	}
	if err := f.db.ReplaceDataLinks(f.ctx, outbound, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := f.db.OutboundCallsByNames(f.ctx, "python", []string{"helper"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	// Ordered by file path, line.
	r := rows[0]
	if r.SourceType != "symbol" || r.SourceID != f.save || r.SymbolName != "save" || r.Receiver != "Repo" ||
		r.Scip != "scip save" || r.SymbolKind != "method" || r.FilePath != "svc/repo.py" || r.Package != "svc.repo" ||
		r.Mode != "qualified" || !reflect.DeepEqual(r.Targets, []string{"lib.util"}) || r.Line != 5 {
		t.Fatalf("symbol row = %+v", r)
	}
	r = rows[1]
	if r.SourceType != "file" || r.FilePath != "svc/repo.py" || r.SymbolName != "" || r.LocalCandidates != 1 || r.BoundTypes != 2 || r.Line != 9 {
		t.Fatalf("file row = %+v", r)
	}
	if rows, err := f.db.OutboundCallsByNames(f.ctx, "python", nil); err != nil || len(rows) != 0 {
		t.Fatalf("empty names = %+v, %v", rows, err)
	}
	if rows, err := f.db.OutboundCallsByNames(f.ctx, "python", []string{"nope"}); err != nil || len(rows) != 0 {
		t.Fatalf("no match = %+v, %v", rows, err)
	}
}

// The workspace overview counts qualified calls that match no definition
// over every qualified call, not only those named like helpers (spec 004
// research R7).
func TestQualifiedOutboundCalls(t *testing.T) {
	f := newLinksFixture(t)
	outbound := []storage.OutboundCall{
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "helper", Line: 5, Mode: "qualified", Targets: []string{"lib.util:"}},
		{SourceType: "file", SourceID: f.fileA, Language: "python", Name: "flush", Line: 9, Mode: "qualified", Targets: []string{"lib.util:Db"}, LocalCandidates: 1},
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "unrelated", Line: 2, Mode: "member", Targets: []string{"lib.util:*"}},
		{SourceType: "symbol", SourceID: f.load, Language: "csharp", Name: "Find", Line: 2, Mode: "qualified", Targets: []string{"Lib:Store"}},
	}
	if err := f.db.ReplaceDataLinks(f.ctx, outbound, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := f.db.QualifiedOutboundCalls(f.ctx, "python")
	if err != nil {
		t.Fatal(err)
	}
	// Qualified calls of the language only, whatever their name, ordered by
	// file path and line, with the caller's display data.
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	r := rows[0]
	if r.SourceType != "symbol" || r.SourceID != f.save || r.Name != "helper" || r.SymbolName != "save" || r.Receiver != "Repo" ||
		r.Scip != "scip save" || r.FilePath != "svc/repo.py" || r.Package != "svc.repo" || r.Line != 5 ||
		r.Mode != "qualified" || !reflect.DeepEqual(r.Targets, []string{"lib.util:"}) {
		t.Fatalf("symbol row = %+v", r)
	}
	r = rows[1]
	if r.SourceType != "file" || r.Name != "flush" || r.FilePath != "svc/repo.py" || r.SymbolName != "" || r.LocalCandidates != 1 || r.Line != 9 {
		t.Fatalf("file row = %+v", r)
	}
	if rows, err := f.db.QualifiedOutboundCalls(f.ctx, "go"); err != nil || len(rows) != 0 {
		t.Fatalf("other language = %+v, %v", rows, err)
	}
}

func TestOutboundCallsBySources(t *testing.T) {
	f := newLinksFixture(t)
	outbound := []storage.OutboundCall{
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "helper", Line: 5, Mode: "qualified", Targets: []string{"lib.util"}},
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "other", Line: 6, Mode: "member", Targets: []string{}},
		{SourceType: "file", SourceID: f.fileA, Language: "python", Name: "helper", Line: 9, Mode: "member", Targets: []string{"x"}},
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "unrelated", Line: 2, Mode: "member", Targets: []string{}},
	}
	if err := f.db.ReplaceDataLinks(f.ctx, outbound, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := f.db.OutboundCallsBySources(f.ctx, []int64{f.save})
	if err != nil {
		t.Fatal(err)
	}
	// Symbol sources only (a file's id space is separate), ordered by line.
	if len(rows) != 2 || rows[0].Name != "helper" || rows[1].Name != "other" || rows[0].SourceID != f.save ||
		rows[0].SymbolName != "save" || rows[0].Scip != "scip save" || rows[0].FilePath != "svc/repo.py" ||
		!reflect.DeepEqual(rows[0].Targets, []string{"lib.util"}) {
		t.Fatalf("rows = %+v", rows)
	}
	if rows, err := f.db.OutboundCallsBySources(f.ctx, nil); err != nil || len(rows) != 0 {
		t.Fatalf("empty ids = %+v, %v", rows, err)
	}
}

func TestDefinitionsByNamesAndPackages(t *testing.T) {
	f := newLinksFixture(t)
	if err := f.db.ReplaceDataLinks(f.ctx, nil, nil, []int64{f.helper}); err != nil {
		t.Fatal(err)
	}
	defs, err := f.db.DefinitionsByNames(f.ctx, "python", []string{"helper", "save"})
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 2 {
		t.Fatalf("defs = %+v", defs)
	}
	var h, s storage.DefinitionRow
	for _, d := range defs {
		if d.Name == "helper" {
			h = d
		} else {
			s = d
		}
	}
	if h.ID != f.helper || h.Scip != "scip helper" || h.Package != "lib.util" || h.Kind != "func" || h.FilePath != "lib/util.py" || !h.Excluded || h.Receiver != "" || !h.Exported || h.LineStart != 1 {
		t.Fatalf("helper = %+v", h)
	}
	if s.ID != f.save || s.Receiver != "Repo" || s.Excluded || s.Exported || s.LineStart != 4 {
		t.Fatalf("save = %+v", s)
	}
	if defs, err := f.db.DefinitionsByNames(f.ctx, "python", nil); err != nil || len(defs) != 0 {
		t.Fatalf("empty = %+v, %v", defs, err)
	}

	pk, err := f.db.DefinedPackages(f.ctx, "python")
	if err != nil || !reflect.DeepEqual(pk, []string{"lib.util", "svc.repo"}) {
		t.Fatalf("python packages = %v, %v", pk, err)
	}
	if pk, err = f.db.DefinedPackages(f.ctx, "go"); err != nil || len(pk) != 0 {
		t.Fatalf("go packages (empty only) = %v, %v", pk, err)
	}
}

func TestCallersAndCalleesOf(t *testing.T) {
	f := newLinksFixture(t)
	one := float32(0.5)
	prop := func(s string) *[]byte { b := []byte(s); return &b }
	mk := func(src, dst int64, prov, class, props string) storage.EdgeRecord {
		e := storage.EdgeRecord{SourceType: "symbol", SourceID: src, TargetType: "symbol", TargetID: dst, EdgeType: "calls",
			Confidence: &one, Provenance: prov, ConfidenceClass: class}
		if props != "" {
			e.Properties = prop(props)
		}
		return e
	}
	if err := f.db.InsertEdges(f.ctx, []storage.EdgeRecord{
		mk(f.load, f.helper, "syntax", "inferred", `{"line": 3}`),
		mk(f.save, f.helper, "syntax", "inferred", ""),
		mk(f.helper, f.load, "syntax", "ambiguous", `{"line": 1}`), // wrong class
		mk(f.helper, f.save, "callgraph", "inferred", ""),          // wrong provenance
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.ReplaceDataLinks(f.ctx, nil, nil, []int64{f.load}); err != nil {
		t.Fatal(err)
	}

	callers, err := f.db.CallersOf(f.ctx, []int64{f.helper})
	if err != nil {
		t.Fatal(err)
	}
	if len(callers) != 2 {
		t.Fatalf("callers = %+v", callers)
	}
	byID := map[int64]storage.CallEdgeRow{}
	for _, c := range callers {
		byID[c.SourceID] = c
	}
	c := byID[f.load]
	if c.TargetID != f.helper || c.Line != 3 || c.Other.Name != "load" || !c.Other.Excluded || c.Other.FilePath != "svc/repo.py" {
		t.Fatalf("load caller = %+v", c)
	}
	if c = byID[f.save]; c.Line != 0 || c.Other.Receiver != "Repo" || c.Other.Excluded || c.Other.LineStart != 4 {
		t.Fatalf("save caller = %+v", c)
	}

	callees, err := f.db.CalleesOf(f.ctx, []int64{f.load, f.save})
	if err != nil {
		t.Fatal(err)
	}
	if len(callees) != 2 {
		t.Fatalf("callees = %+v", callees)
	}
	for _, e := range callees {
		if e.TargetID != f.helper || e.Other.ID != f.helper || e.Other.Package != "lib.util" {
			t.Fatalf("callee = %+v", e)
		}
	}
	if got, err := f.db.CallersOf(f.ctx, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty callers = %+v, %v", got, err)
	}
	if got, err := f.db.CalleesOf(f.ctx, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty callees = %+v, %v", got, err)
	}
}

func TestDataAccessLineCarriesSourcePackageAndLanguage(t *testing.T) {
	f := newLinksFixture(t)
	node := storage.DataNode{Kind: "docstore", Database: "main", Name: "groups"}
	edges := []storage.DataEdge{
		{SourceType: "symbol", SourceID: f.load, Node: node, EdgeType: "reads_table", ConfidenceClass: "inferred", Confidence: 0.5},
		{SourceType: "file", SourceID: f.fileA, Node: node, EdgeType: "references_table", ConfidenceClass: "inferred", Confidence: 0.5},
	}
	if err := f.db.ReplaceDataAccess(f.ctx, []storage.DataNode{node}, nil, edges); err != nil {
		t.Fatal(err)
	}
	ids := nodeIDs(t, f.db)
	var nodeID int64
	for _, id := range ids {
		nodeID = id
	}
	lines, err := f.db.DataAccessLines(f.ctx, []int64{nodeID})
	if err != nil || len(lines) != 2 {
		t.Fatalf("lines = %+v, %v", lines, err)
	}
	for _, l := range lines {
		switch l.SourceType {
		case "symbol":
			if l.Package != "svc.repo" || l.Language != "python" {
				t.Fatalf("symbol line = %+v", l)
			}
		case "file":
			if l.Package != "" || l.Language != "" {
				t.Fatalf("file line = %+v", l)
			}
		}
	}
}

// symbols.abstract is written by InsertSymbols and read back by the
// definition queries (spec 005 T004).
func TestDefinitionRowAbstractRoundTrip(t *testing.T) {
	f := newLinksFixture(t)
	if err := f.db.InsertSymbols(f.ctx, []storage.SymbolRecord{
		{FileID: f.fileB, Name: "Find", Kind: "method", PackageName: "lib.util", Receiver: ptr("IRepo"), Signature: "Find()", LineStart: 20, LineEnd: 20, Checksum: "5", Roles: 1, Language: "python", ScipSymbol: ptr("scip find abstract"), Abstract: true},
		{FileID: f.fileB, Name: "Find", Kind: "method", PackageName: "lib.util", Receiver: ptr("SqlRepo"), Signature: "Find()", LineStart: 30, LineEnd: 31, Checksum: "6", Roles: 1, Language: "python", ScipSymbol: ptr("scip find concrete")},
	}); err != nil {
		t.Fatal(err)
	}
	defs, err := f.db.DefinitionsByNames(f.ctx, "python", []string{"Find"})
	if err != nil || len(defs) != 2 {
		t.Fatalf("definitions = %+v, %v", defs, err)
	}
	got := map[string]bool{}
	for _, d := range defs {
		got[d.Receiver] = d.Abstract
	}
	if !got["IRepo"] || got["SqlRepo"] {
		t.Fatalf("abstract by receiver = %v, want IRepo only", got)
	}
}

// outbound_calls.declared round-trips through the replace and every read
// (spec 005 T005).
func TestOutboundCallDeclaredRoundTrip(t *testing.T) {
	f := newLinksFixture(t)
	if err := f.db.ReplaceDataLinks(f.ctx, []storage.OutboundCall{
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "helper", Line: 5, Mode: "qualified", Targets: []string{"lib.util:Repo"}, Declared: true},
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "helper", Line: 2, Mode: "member", Targets: []string{}},
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	check := func(what string, rows []storage.OutboundCallRow, err error) {
		t.Helper()
		if err != nil || len(rows) == 0 {
			t.Fatalf("%s: %+v, %v", what, rows, err)
		}
		for _, r := range rows {
			if want := r.SourceID == f.save; r.Declared != want {
				t.Fatalf("%s: row %+v declared = %v, want %v", what, r, r.Declared, want)
			}
		}
	}
	rows, err := f.db.OutboundCallsByNames(f.ctx, "python", []string{"helper"})
	check("by names", rows, err)
	rows, err = f.db.QualifiedOutboundCalls(f.ctx, "python")
	check("qualified", rows, err)
	rows, err = f.db.OutboundCallsBySources(f.ctx, []int64{f.save, f.load})
	check("by sources", rows, err)
}

// QualifiedOutboundCalls also returns the member-mode row sharing a site
// (source, line, name) with a declared qualified row, and no other member row
// (spec 005 R7): not one of the same name at another line of the same
// source, on another symbol at the same line, or on a file whose id is the
// declared row's symbol id.
func TestQualifiedOutboundCallsDeclaredSite(t *testing.T) {
	f := newLinksFixture(t)
	// A file whose id equals the save symbol's: only source_type tells the
	// two sources apart.
	if count(t, f.db, `SELECT count(*) FROM files WHERE id = $1`, f.save) == 0 {
		if _, err := f.db.Pool.Exec(f.ctx, `SELECT setval(pg_get_serial_sequence('files', 'id'), $1, false)`, f.save); err != nil {
			t.Fatal(err)
		}
		id, err := f.db.UpsertFile(f.ctx, &storage.FileRecord{Path: "svc/other.py", PackageName: "svc.other", Checksum: "c", Language: "python", CommitSHA: "s"})
		if err != nil || id != f.save {
			t.Fatalf("file id = %d, %v, want %d", id, err, f.save)
		}
	}
	if err := f.db.ReplaceDataLinks(f.ctx, []storage.OutboundCall{
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "helper", Line: 5, Mode: "qualified", Targets: []string{"lib.util:Repo"}, Declared: true},
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "helper", Line: 5, Mode: "member", Targets: []string{"lib.util:*"}},
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "other", Line: 5, Mode: "member", Targets: []string{"lib.util:*"}},
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "helper", Line: 6, Mode: "member", Targets: []string{"lib.util:*"}}, // another line
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "helper", Line: 5, Mode: "member", Targets: []string{"lib.util:*"}}, // another source
		{SourceType: "file", SourceID: f.save, Language: "python", Name: "helper", Line: 5, Mode: "member", Targets: []string{"lib.util:*"}},   // another source type
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "plain", Line: 2, Mode: "qualified", Targets: []string{"lib.util:Repo"}},
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "plain", Line: 2, Mode: "member", Targets: []string{"lib.util:*"}},
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := f.db.QualifiedOutboundCalls(f.ctx, "python")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%s/%s@%d", r.Mode, r.Name, r.Line))
	}
	sort.Strings(got)
	want := []string{"member/helper@5", "qualified/helper@5", "qualified/plain@2"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
}
