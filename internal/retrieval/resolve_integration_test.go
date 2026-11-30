//go:build integration

package retrieval

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func TestResolveSymbol(t *testing.T) {
	db := scratchDB(t, "rt_resolve")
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
	}{
		{"internal/storage/knowledge.go", "storage", "Validate", "*KnowledgeEntry", entry, 10},
		{"internal/storage/knowledge.go", "storage", "Validate", "*KnowledgeListFilters", filters, 50},
		{"internal/agentsetup/manifest.go", "agentsetup", "validate", "*Manifest", manif, 5},
		{"internal/widget/widget.go", "widget", "NewWidget", "", widget, 1},
	}
	fileIDs := map[string]int64{}
	for _, s := range seed {
		fid, ok := fileIDs[s.path]
		if !ok {
			var err error
			fid, err = db.UpsertFile(ctx, &storage.FileRecord{Path: s.path, PackageName: s.pkg, Checksum: "x", Language: "go", CommitSHA: "c"})
			if err != nil {
				t.Fatalf("upsert file: %v", err)
			}
			fileIDs[s.path] = fid
		}
		scip := s.scip
		rec := storage.SymbolRecord{
			FileID: fid, Name: s.name, Kind: "method", PackageName: s.pkg, LineStart: s.line, LineEnd: s.line + 1,
			Checksum: "x", Roles: 1, Language: "go", Exported: true, ScipSymbol: &scip,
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
		{"scip", SymbolRef{Scip: filters}, want(filters)},
		{"scip miss", SymbolRef{Scip: "go . nope . X"}, want()},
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
