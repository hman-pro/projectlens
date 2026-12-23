//go:build integration

package storage_test

import (
	"reflect"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func TestDispatchFactsRoundTrip(t *testing.T) {
	f := newLinksFixture(t)
	if _, ok, err := f.db.DispatchMeta(f.ctx); err != nil || ok {
		t.Fatalf("meta before any run = %v %v", ok, err)
	}
	bases := []storage.TypeBase{
		{SourceID: f.save, Language: "python", Name: "IRepo", BaseIDs: []int64{f.load, f.helper}, Targets: []string{"lib:IRepo"}, Guessed: true},
		{SourceID: f.load, Language: "python", Name: "Nothing", BaseIDs: []int64{}, Targets: []string{}},
	}
	calls := []storage.DispatchCall{
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "save", Line: 7, TypeIDs: []int64{f.helper}, Targets: []string{"lib:IRepo"}, Types: 2, NameCandidates: []int64{f.save, f.helper}},
		{SourceType: "file", SourceID: f.fileB, Language: "python", Name: "save", Line: 3, TypeIDs: []int64{}, Targets: []string{"lib:IRepo"}, Types: 1, NameCandidates: []int64{}},
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "other", Line: 9, Types: 1},
	}
	re := []storage.PythonReexport{{Module: "lib", Name: "helper", TargetModule: "lib.util", TargetName: "helper", FilePath: "lib/__init__.py", Line: 1}}
	if err := f.db.ReplaceDispatchFacts(f.ctx, storage.DispatchFacts{Version: "1", Bases: bases, Calls: calls, Reexports: re, Explicit: map[int64]string{f.save: "IRepo"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.db.TypeBases(f.ctx); err != nil || !reflect.DeepEqual(got, bases) {
		t.Errorf("bases = %+v, %v", got, err)
	}
	if got, err := f.db.PythonReexports(f.ctx); err != nil || !reflect.DeepEqual(got, re) {
		t.Errorf("re-exports = %+v, %v", got, err)
	}
	rows, err := f.db.DispatchCallsByNames(f.ctx, "python", []string{"save"})
	if err != nil || len(rows) != 2 {
		t.Fatalf("calls by name = %+v, %v", rows, err)
	}
	if r := rows[0]; r.SourceType != "file" || r.Caller.FilePath != "lib/util.py" || r.Caller.ID != 0 {
		t.Errorf("file call = %+v", r)
	}
	if r := rows[1]; !reflect.DeepEqual(r.DispatchCall, calls[0]) || r.Caller.Name != "load" || r.Caller.FilePath != "svc/repo.py" {
		t.Errorf("symbol call = %+v", r)
	}
	if rows, err := f.db.DispatchCallsBySources(f.ctx, []int64{f.save, f.fileB}); err != nil || len(rows) != 1 || rows[0].Name != "other" {
		t.Errorf("calls by source = %+v, %v", rows, err)
	}
	if ms, err := f.db.MethodsByNames(f.ctx, "python", []string{"save", "load"}); err != nil || len(ms) != 1 || ms[0].Explicit != "IRepo" || ms[0].Signature != "def save()" {
		t.Errorf("methods = %+v, %v", ms, err)
	}
	m1, ok, err := f.db.DispatchMeta(f.ctx)
	if err != nil || !ok || m1.Version != "1" {
		t.Fatalf("meta = %+v %v %v", m1, ok, err)
	}

	// A second write replaces everything, changes the token and keeps the
	// re-exports when the data step owns them.
	if err := f.db.ReplaceDispatchFacts(f.ctx, storage.DispatchFacts{Version: "2", KeepReexports: true}); err != nil {
		t.Fatal(err)
	}
	m2, _, err := f.db.DispatchMeta(f.ctx)
	if err != nil || m2.Version != "2" || m2.Token <= m1.Token {
		t.Errorf("meta after a second write = %+v, want a token above %d", m2, m1.Token)
	}
	if n := count(t, f.db, `SELECT (SELECT count(*) FROM type_bases) + (SELECT count(*) FROM dispatch_calls)`); n != 0 {
		t.Errorf("%d rows left", n)
	}
	if n := count(t, f.db, `SELECT count(*) FROM python_reexports`); n != 1 {
		t.Errorf("re-exports = %d, want them kept", n)
	}
}

// Re-exports are part of what readers cache under the token.
func TestDataLinksChangeDispatchToken(t *testing.T) {
	f := newLinksFixture(t)
	if err := f.db.ReplaceDispatchFacts(f.ctx, storage.DispatchFacts{Version: "1", KeepReexports: true}); err != nil {
		t.Fatal(err)
	}
	before, _, err := f.db.DispatchMeta(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.ReplaceDataLinks(f.ctx, nil, []storage.PythonReexport{{Module: "lib", Name: "x", TargetModule: "lib.util", TargetName: "x", FilePath: "lib/__init__.py", Line: 1}}, nil); err != nil {
		t.Fatal(err)
	}
	if after, _, err := f.db.DispatchMeta(f.ctx); err != nil || after.Token <= before.Token {
		t.Errorf("token %d then %d, %v; want a new one", before.Token, after.Token, err)
	}
}

// A call through an interface has no edge to the method its name matches,
// but is still a call site of it (research R5): HTTP wrappers keep their
// callers. A stored edge of the same pair wins.
func TestCallSitesIntoNameCandidates(t *testing.T) {
	f := newLinksFixture(t)
	half := float32(0.5)
	if err := f.db.InsertEdges(f.ctx, []storage.EdgeRecord{{SourceType: "symbol", SourceID: f.save, TargetType: "symbol", TargetID: f.helper,
		EdgeType: "calls", Confidence: &half, Provenance: "syntax", ConfidenceClass: "inferred"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.ReplaceDispatchFacts(f.ctx, storage.DispatchFacts{Version: "1", Calls: []storage.DispatchCall{
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "helper", Line: 8, Types: 1, NameCandidates: []int64{f.helper}},
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "helper", Line: 6, Types: 1, NameCandidates: []int64{f.helper}},
		{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "save", Line: 9, Types: 1, NameCandidates: []int64{f.save, f.helper}},
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "helper", Line: 2, Types: 1, NameCandidates: []int64{f.helper}},
	}}); err != nil {
		t.Fatal(err)
	}
	rows, err := f.db.CallSitesInto(f.ctx, []int64{f.helper})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].SourceID != f.save || rows[1].SourceID != f.load || rows[1].Line != 6 ||
		rows[1].TargetID != f.helper || rows[1].ConfidenceClass != "inferred" || rows[1].Other.Name != "load" {
		t.Errorf("rows = %+v", rows)
	}
	rows, err = f.db.CallSitesInto(f.ctx, []int64{f.save})
	if err != nil || len(rows) != 1 || rows[0].ConfidenceClass != "ambiguous" {
		t.Errorf("one of two candidates = %+v, %v", rows, err)
	}
}

// One level of a walk: the stored edges beside the dispatch calls that may
// add to them, callers by name and callees by source.
func TestCallLevel(t *testing.T) {
	f := newLinksFixture(t)
	half := float32(0.5)
	if err := f.db.InsertEdges(f.ctx, []storage.EdgeRecord{
		{SourceType: "symbol", SourceID: f.save, TargetType: "symbol", TargetID: f.helper, EdgeType: "calls", Confidence: &half, Provenance: "syntax", ConfidenceClass: "inferred"},
		{SourceType: "symbol", SourceID: f.load, TargetType: "symbol", TargetID: f.helper, EdgeType: "calls", Confidence: &half, Provenance: "syntax", ConfidenceClass: "ambiguous"},
		{SourceType: "symbol", SourceID: f.load, TargetType: "symbol", TargetID: f.save, EdgeType: "references", Confidence: &half, Provenance: "syntax", ConfidenceClass: "inferred"},
	}); err != nil {
		t.Fatal(err)
	}
	call := storage.DispatchCall{SourceType: "symbol", SourceID: f.load, Language: "python", Name: "save", Line: 7, TypeIDs: []int64{f.helper}, Targets: []string{"lib:IRepo"}, Types: 1, NameCandidates: []int64{f.save}}
	facts := storage.DispatchFacts{Version: storage.DispatchFactsVersion, Calls: []storage.DispatchCall{
		call,
		{SourceType: "file", SourceID: f.fileB, Language: "python", Name: "save", Line: 3, Types: 1}, // a file is no caller
		{SourceType: "symbol", SourceID: f.save, Language: "python", Name: "other", Line: 9, Types: 1},
	}}
	if err := f.db.ReplaceDispatchFacts(f.ctx, facts); err != nil {
		t.Fatal(err)
	}
	near := func(l storage.CallLevel, id int64) []int64 {
		var out []int64
		for _, e := range l.Near[id] {
			out = append(out, e.SymbolID)
		}
		return out
	}
	names := map[string][]string{"python": {"helper", "save"}}
	up, err := f.db.CallLevel(f.ctx, []int64{f.helper, f.save}, names, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := near(up, f.helper); !reflect.DeepEqual(got, []int64{f.load, f.save}) || len(up.Near[f.save]) != 0 {
		t.Errorf("callers of helper = %v, of save = %v", got, up.Near[f.save])
	}
	if !up.Current || len(up.Dispatch) != 1 || !reflect.DeepEqual(up.Dispatch[0].DispatchCall, call) {
		t.Errorf("callers' dispatch calls = %+v, current %v", up.Dispatch, up.Current)
	}
	down, err := f.db.CallLevel(f.ctx, []int64{f.load}, names, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := near(down, f.load); !reflect.DeepEqual(got, []int64{f.helper}) || len(down.Dispatch) != 1 || down.Dispatch[0].Name != "save" {
		t.Errorf("callees of load = %v, dispatch %+v", got, down.Dispatch)
	}
	// Go symbols ask for no dispatch.
	if l, err := f.db.CallLevel(f.ctx, []int64{f.load}, nil, false); err != nil || len(l.Dispatch) != 0 || len(l.Near[f.load]) != 1 {
		t.Errorf("without names = %+v, %v", l, err)
	}
	facts.Version = "0"
	if err := f.db.ReplaceDispatchFacts(f.ctx, facts); err != nil {
		t.Fatal(err)
	}
	if l, err := f.db.CallLevel(f.ctx, []int64{f.load}, names, false); err != nil || l.Current {
		t.Errorf("old facts are current: %+v, %v", l, err)
	}
}
