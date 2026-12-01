//go:build integration

package retrieval

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

func TestResolveSymbol(t *testing.T) {
	db := testdb.Scratch(t, "rt_resolve")
	ctx := context.Background()

	const (
		entry   = "go . internal/storage . *KnowledgeEntry.Validate()"
		filters = "go . internal/storage . *KnowledgeListFilters.Validate()"
		manif   = "go . internal/agentsetup . *Manifest.validate()"
		widget  = "go . internal/widget . NewWidget()"
	)
	seed := []struct {
		path, pkg, name, recv, scip string
		line                        int
		kind, lang                  string
	}{
		{"internal/storage/knowledge.go", "storage", "Validate", "*KnowledgeEntry", entry, 10, "", ""},
		{"internal/storage/knowledge.go", "storage", "Validate", "*KnowledgeListFilters", filters, 50, "", ""},
		{"internal/agentsetup/manifest.go", "agentsetup", "validate", "*Manifest", manif, 5, "", ""},
		{"internal/widget/widget.go", "widget", "NewWidget", "", widget, 1, "", ""},
	}
	const (
		inv1  = "csharp a.csproj Acme.A . InvoiceService#"
		inv1c = "csharp a.csproj Acme.A . InvoiceService#.ctor(IRepo)."
		inv2  = "csharp b.csproj Acme.B . InvoiceService#"
		inv2c = "csharp b.csproj Acme.B . InvoiceService#.ctor()."
		lone  = "csharp a.csproj Acme.A . Lone#"
		lonec = "csharp a.csproj Acme.A . Lone#.ctor()."
	)
	for _, c := range []struct {
		path, pkg, name, kind, scip string
		line                        int
	}{
		{"a/InvoiceService.cs", "Acme.A", "InvoiceService", "class", inv1, 1},
		{"a/InvoiceService.cs", "Acme.A", "InvoiceService", "constructor", inv1c, 5},
		{"b/InvoiceService.cs", "Acme.B", "InvoiceService", "class", inv2, 1},
		{"b/InvoiceService.cs", "Acme.B", "InvoiceService", "constructor", inv2c, 5},
		{"a/Lone.cs", "Acme.A", "Lone", "class", lone, 1},
		{"a/Lone.cs", "Acme.A", "Lone", "constructor", lonec, 5},
	} {
		seed = append(seed, struct {
			path, pkg, name, recv, scip string
			line                        int
			kind, lang                  string
		}{c.path, c.pkg, c.name, "", c.scip, c.line, c.kind, "csharp"})
	}
	fileIDs := map[string]int64{}
	for _, s := range seed {
		lang, kind := s.lang, s.kind
		if lang == "" {
			lang = "go"
		}
		if kind == "" {
			kind = "method"
		}
		fid, ok := fileIDs[s.path]
		if !ok {
			var err error
			fid, err = db.UpsertFile(ctx, &storage.FileRecord{Path: s.path, PackageName: s.pkg, Checksum: "x", Language: lang, CommitSHA: "c"})
			if err != nil {
				t.Fatalf("upsert file: %v", err)
			}
			fileIDs[s.path] = fid
		}
		scip := s.scip
		rec := storage.SymbolRecord{
			FileID: fid, Name: s.name, Kind: kind, PackageName: s.pkg, LineStart: s.line, LineEnd: s.line + 1,
			Checksum: "x", Roles: 1, Language: lang, Exported: true, ScipSymbol: &scip,
		}
		if s.recv != "" {
			recv := s.recv
			rec.Receiver = &recv
		}
		if err := db.InsertSymbols(ctx, []storage.SymbolRecord{rec}); err != nil {
			t.Fatalf("insert symbol: %v", err)
		}
	}

	ids := func(ref SymbolRef) []string {
		t.Helper()
		rs, err := ResolveSymbol(ctx, db, ref)
		if err != nil {
			t.Fatalf("ResolveSymbol(%+v): %v", ref, err)
		}
		out := []string{}
		for _, r := range rs {
			out = append(out, r.ScipSymbol)
		}
		sort.Strings(out)
		return out
	}
	want := func(s ...string) []string { sort.Strings(s); return append([]string{}, s...) }

	cases := []struct {
		name string
		ref  SymbolRef
		want []string
	}{
		{"exact case", SymbolRef{Name: "Validate"}, want(entry, filters)},
		{"lower case", SymbolRef{Name: "validate"}, want(manif)},
		{"case-insensitive fallback", SymbolRef{Name: "VALIDATE"}, want(entry, filters, manif)},
		{"file filter", SymbolRef{Name: "Validate", FilePath: "internal/storage/knowledge.go"}, want(entry, filters)},
		{"receiver qualified", SymbolRef{Name: "KnowledgeListFilters.Validate"}, want(filters)},
		{"package qualified", SymbolRef{Name: "storage.Validate"}, want(entry, filters)},
		{"pointer receiver with star", SymbolRef{Name: "*KnowledgeListFilters.Validate"}, want(filters)},
		{"parenthesised pointer receiver", SymbolRef{Name: "(*KnowledgeListFilters).Validate"}, want(filters)},
		{"parenthesised value receiver", SymbolRef{Name: "(KnowledgeListFilters).Validate"}, want(filters)},
		{"trailing parens", SymbolRef{Name: "KnowledgeListFilters.Validate()"}, want(filters)},
		{"scip", SymbolRef{Scip: filters}, want(filters)},
		{"scip miss", SymbolRef{Scip: "go . nope . X"}, want()},
		{"type beats its own ctor", SymbolRef{Name: "Lone"}, want(lone)},
		{"two types with ctors stay ambiguous", SymbolRef{Name: "InvoiceService"}, want(inv1, inv1c, inv2, inv2c)},
		{"namespace-qualified type", SymbolRef{Name: "Acme.A.InvoiceService"}, want(inv1)},
		{"file filter narrows to type", SymbolRef{Name: "InvoiceService", FilePath: "b/InvoiceService.cs"}, want(inv2)},
		{"file miss", SymbolRef{Name: "Validate", FilePath: "nope.go"}, want()},
	}
	for _, c := range cases {
		if got := ids(c.ref); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}

	if _, err := ResolveSymbol(ctx, db, SymbolRef{}); err == nil {
		t.Error("empty ref: want error")
	}

	rs, err := LexicalSearch(ctx, db, "NewWidget", "", 5)
	if err != nil || len(rs) == 0 || rs[0].ScipSymbol == "" {
		t.Errorf("LexicalSearch NewWidget: %v %+v, want non-empty ScipSymbol", err, rs)
	}
}
