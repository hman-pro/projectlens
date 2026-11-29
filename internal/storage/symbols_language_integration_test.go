//go:build integration

package storage_test

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// seedLanguageSymbols creates one file per language in a scratch schema and
// inserts the given symbols into it. FileID is filled in per Language.
func seedLanguageSymbols(t *testing.T, db *storage.DB, syms []storage.SymbolRecord) {
	t.Helper()
	ctx := context.Background()
	fileIDs := map[string]int64{}
	for i := range syms {
		lang := syms[i].Language
		if _, ok := fileIDs[lang]; !ok {
			id, err := db.UpsertFile(ctx, &storage.FileRecord{
				Path: "src/" + lang + ".file", PackageName: "p", Checksum: "x",
				Language: lang, CommitSHA: "c",
			})
			if err != nil {
				t.Fatalf("upsert file %s: %v", lang, err)
			}
			fileIDs[lang] = id
		}
		syms[i].FileID = fileIDs[lang]
		if syms[i].Kind == "" {
			syms[i].Kind = "func"
		}
		syms[i].LineStart, syms[i].LineEnd, syms[i].Checksum = i+1, i+1, "x"
	}
	if err := db.InsertSymbols(ctx, syms); err != nil {
		t.Fatalf("insert symbols: %v", err)
	}
}

func symbolNames(recs []storage.SymbolRecord) []string {
	out := make([]string, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.Language+":"+r.Name)
	}
	sort.Strings(out)
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestInsertSymbolsPersistsLanguageExportedRoles(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ml_sym", findMigrationsDirForTest(t))
	ctx := context.Background()
	seedLanguageSymbols(t, db, []storage.SymbolRecord{
		{Name: "Run", PackageName: "app", Language: "go", Exported: true, Roles: 1},
		{Name: "make_report", PackageName: "reports.service", Language: "python", Exported: true, Roles: 1},
		{Name: "Ledger", PackageName: "Acme.Billing", Language: "csharp", Exported: false, Roles: 0},
	})

	rows, err := db.Pool.Query(ctx, `SELECT name, language, exported, roles FROM symbols ORDER BY name`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	type row struct {
		lang     string
		exported bool
		roles    int
	}
	got := map[string]row{}
	for rows.Next() {
		var name string
		var r row
		if err := rows.Scan(&name, &r.lang, &r.exported, &r.roles); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got[name] = r
	}
	want := map[string]row{
		"Run":         {"go", true, 1},
		"make_report": {"python", true, 1},
		"Ledger":      {"csharp", false, 0},
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s: got %+v, want %+v", name, got[name], w)
		}
	}

	// The read path carries the new fields too.
	recs, err := db.GetSymbolsByFileID(ctx, recsFileID(t, db, "python"))
	if err != nil {
		t.Fatalf("GetSymbolsByFileID: %v", err)
	}
	if len(recs) != 1 || recs[0].Language != "python" || !recs[0].Exported || recs[0].Roles != 1 {
		t.Fatalf("GetSymbolsByFileID python: got %+v", recs)
	}
}

func recsFileID(t *testing.T, db *storage.DB, lang string) int64 {
	t.Helper()
	f, err := db.GetFileByPath(context.Background(), "src/"+lang+".file")
	if err != nil || f == nil {
		t.Fatalf("file for %s: %v", lang, err)
	}
	return f.ID
}

func TestGetSymbolByNameScopesLanguageAndRoles(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ml_byname", findMigrationsDirForTest(t))
	ctx := context.Background()
	seedLanguageSymbols(t, db, []storage.SymbolRecord{
		{Name: "Save", PackageName: "store", Language: "go", Exported: true, Roles: 1},
		{Name: "Save", PackageName: "Acme.Billing", Language: "csharp", Exported: true, Roles: 1},
		{Name: "Save", PackageName: "Acme.Billing", Language: "csharp", Exported: true, Roles: 0},
		{Name: "Save", PackageName: "reports.util", Language: "python", Exported: true, Roles: 1},
	})

	cases := []struct {
		lang string
		want []string
	}{
		{"go", []string{"go:Save"}},
		{"csharp", []string{"csharp:Save"}}, // the roles = 0 partial part is excluded
		{"python", []string{"python:Save"}},
		{"", []string{"csharp:Save", "go:Save", "python:Save"}},
	}
	for _, c := range cases {
		recs, err := db.GetSymbolByName(ctx, c.lang, "Save")
		if err != nil {
			t.Fatalf("GetSymbolByName(%q): %v", c.lang, err)
		}
		if got := symbolNames(recs); !equalStrings(got, c.want) {
			t.Errorf("GetSymbolByName(%q): got %v, want %v", c.lang, got, c.want)
		}
		for _, r := range recs {
			if r.Roles == 0 {
				t.Errorf("GetSymbolByName(%q) returned a roles = 0 row", c.lang)
			}
		}
	}
}

// TestGetSymbolByNameReturnsLowestIDFirst pins the candidate order Go edge
// matching depends on (SC-005): rows come back in id order even when the
// physical and index order differ (giving C the lowest id writes its tuple
// last, so a plain scan would return A, B, C).
func TestGetSymbolByNameReturnsLowestIDFirst(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ml_byname_order", findMigrationsDirForTest(t))
	ctx := context.Background()
	recv := func(s string) *string { return &s }
	seedLanguageSymbols(t, db, []storage.SymbolRecord{
		{Name: "Validate", PackageName: "storage", Receiver: recv("A"), Language: "go", Exported: true, Roles: 1},
		{Name: "Validate", PackageName: "storage", Receiver: recv("B"), Language: "go", Exported: true, Roles: 1},
		{Name: "Validate", PackageName: "storage", Receiver: recv("C"), Language: "go", Exported: true, Roles: 1},
	})
	if _, err := db.Pool.Exec(ctx, `UPDATE symbols SET id = id - 1000000 WHERE receiver = 'C'`); err != nil {
		t.Fatalf("update: %v", err)
	}
	recs, err := db.GetSymbolByName(ctx, "go", "Validate")
	if err != nil {
		t.Fatalf("GetSymbolByName: %v", err)
	}
	if len(recs) != 3 {
		t.Fatalf("got %d rows, want 3", len(recs))
	}
	for i := 1; i < len(recs); i++ {
		if recs[i-1].ID >= recs[i].ID {
			t.Fatalf("rows not in id order: id %d before id %d", recs[i-1].ID, recs[i].ID)
		}
	}
	if recs[0].Receiver == nil || *recs[0].Receiver != "C" {
		t.Errorf("first row is not the lowest-id symbol (receiver C)")
	}
}

func TestPackageListingsUseExportedAndSkipRoleZero(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ml_pkg", findMigrationsDirForTest(t))
	ctx := context.Background()
	seedLanguageSymbols(t, db, []storage.SymbolRecord{
		// Lowercase but exported (Python rule), and capitalised but not exported.
		{Name: "make_report", PackageName: "reports", Language: "python", Exported: true, Roles: 1},
		{Name: "Helper", PackageName: "reports", Language: "python", Exported: false, Roles: 1},
		// A non-canonical partial part: never listed.
		{Name: "Ledger", PackageName: "reports", Language: "csharp", Exported: true, Roles: 0},
	})

	all, err := db.GetSymbolsByPackage(ctx, "", "reports")
	if err != nil {
		t.Fatalf("GetSymbolsByPackage: %v", err)
	}
	if got, want := symbolNames(all), []string{"python:Helper", "python:make_report"}; !equalStrings(got, want) {
		t.Errorf("GetSymbolsByPackage: got %v, want %v", got, want)
	}

	exp, err := db.GetExportedSymbolsByPackageLimited(ctx, "", "reports", 10)
	if err != nil {
		t.Fatalf("GetExportedSymbolsByPackageLimited: %v", err)
	}
	if got, want := symbolNames(exp), []string{"python:make_report"}; !equalStrings(got, want) {
		t.Errorf("GetExportedSymbolsByPackageLimited: got %v, want %v", got, want)
	}

	n, err := db.CountSymbolsByPackage(ctx, "", "reports")
	if err != nil {
		t.Fatalf("CountSymbolsByPackage: %v", err)
	}
	if n != 1 {
		t.Errorf("CountSymbolsByPackage: got %d, want 1", n)
	}
}

// TestPackageListingsScopeLanguage checks the language argument of the
// package listings: a Go package and a Python module can share a short
// name ("util"), and a language-scoped listing returns only its rows. ""
// means any language.
func TestPackageListingsScopeLanguage(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ml_pkglang", findMigrationsDirForTest(t))
	ctx := context.Background()
	seedLanguageSymbols(t, db, []storage.SymbolRecord{
		{Name: "Join", PackageName: "util", Language: "go", Exported: true, Roles: 1},
		{Name: "split", PackageName: "util", Language: "go", Exported: false, Roles: 1},
		{Name: "save", PackageName: "util", Language: "python", Exported: true, Roles: 1},
		{Name: "Save", PackageName: "util", Language: "csharp", Exported: true, Roles: 1},
		{Name: "Other", PackageName: "other", Language: "go", Exported: true, Roles: 1},
	})

	cases := []struct {
		lang         string
		all, exp     []string
		exportedSize int
	}{
		{"go", []string{"go:Join", "go:split"}, []string{"go:Join"}, 1},
		{"python", []string{"python:save"}, []string{"python:save"}, 1},
		{"csharp", []string{"csharp:Save"}, []string{"csharp:Save"}, 1},
		{"ruby", []string{}, []string{}, 0},
		{"", []string{"csharp:Save", "go:Join", "go:split", "python:save"},
			[]string{"csharp:Save", "go:Join", "python:save"}, 3},
	}
	for _, c := range cases {
		all, err := db.GetSymbolsByPackage(ctx, c.lang, "util")
		if err != nil {
			t.Fatalf("GetSymbolsByPackage(%q): %v", c.lang, err)
		}
		if got := symbolNames(all); !equalStrings(got, c.all) {
			t.Errorf("GetSymbolsByPackage(%q) = %v, want %v", c.lang, got, c.all)
		}
		exp, err := db.GetExportedSymbolsByPackageLimited(ctx, c.lang, "util", 10)
		if err != nil {
			t.Fatalf("GetExportedSymbolsByPackageLimited(%q): %v", c.lang, err)
		}
		if got := symbolNames(exp); !equalStrings(got, c.exp) {
			t.Errorf("GetExportedSymbolsByPackageLimited(%q) = %v, want %v", c.lang, got, c.exp)
		}
		n, err := db.CountSymbolsByPackage(ctx, c.lang, "util")
		if err != nil {
			t.Fatalf("CountSymbolsByPackage(%q): %v", c.lang, err)
		}
		if n != c.exportedSize {
			t.Errorf("CountSymbolsByPackage(%q) = %d, want %d", c.lang, n, c.exportedSize)
		}
	}

	// With no language, Go rows come first (callers that pass "" keep the
	// pre-feature Go view at the top of a capped list).
	capped, err := db.GetExportedSymbolsByPackageLimited(ctx, "", "util", 1)
	if err != nil {
		t.Fatalf("GetExportedSymbolsByPackageLimited capped: %v", err)
	}
	if got := symbolNames(capped); !equalStrings(got, []string{"go:Join"}) {
		t.Errorf("capped any-language listing = %v, want [go:Join]", got)
	}
}

// TestDistinctPackageKeys checks that the package and summary listings
// return (language, package) pairs, so a Go package and a Python module
// with the same short name are separate summary units. roles = 0 rows do
// not create a package.
func TestDistinctPackageKeys(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ml_pkgkeys", findMigrationsDirForTest(t))
	ctx := context.Background()
	seedLanguageSymbols(t, db, []storage.SymbolRecord{
		{Name: "Join", PackageName: "util", Language: "go", Exported: true, Roles: 1},
		{Name: "Run", PackageName: "app", Language: "go", Exported: true, Roles: 1},
		{Name: "save", PackageName: "util", Language: "python", Exported: true, Roles: 1},
		{Name: "Ledger", PackageName: "Acme.Hidden", Language: "csharp", Exported: true, Roles: 0},
	})
	keys, err := db.GetDistinctPackageNames(ctx)
	if err != nil {
		t.Fatalf("GetDistinctPackageNames: %v", err)
	}
	want := []storage.PackageKey{{Language: "go", Package: "app"}, {Language: "go", Package: "util"}, {Language: "python", Package: "util"}}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("GetDistinctPackageNames = %v, want %v", keys, want)
	}

	for _, s := range []storage.SummaryRecord{
		{Language: "python", PackageName: "util", SummaryText: "py", ModelVersion: "heuristic"},
		{Language: "go", PackageName: "util", SummaryText: "go", ModelVersion: "heuristic"},
	} {
		s := s
		if err := db.UpsertSummary(ctx, &s); err != nil {
			t.Fatalf("UpsertSummary: %v", err)
		}
	}
	sums, err := db.GetAllSummaryPackageNames(ctx)
	if err != nil {
		t.Fatalf("GetAllSummaryPackageNames: %v", err)
	}
	if want := []storage.PackageKey{{Language: "go", Package: "util"}, {Language: "python", Package: "util"}}; !reflect.DeepEqual(sums, want) {
		t.Errorf("GetAllSummaryPackageNames = %v, want %v", sums, want)
	}
}

func TestResolvePackageNameLanguageAndLastSegment(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ml_resolve", findMigrationsDirForTest(t))
	ctx := context.Background()
	seedLanguageSymbols(t, db, []storage.SymbolRecord{
		{Name: "Charge", PackageName: "billing", Language: "go", Exported: true, Roles: 1},
		{Name: "save", PackageName: "util", Language: "python", Exported: true, Roles: 1},
		{Name: "Pay", PackageName: "Payments", Language: "csharp", Exported: true, Roles: 1},
	})

	// The last-segment fallback uses each language's own separator: '/' for
	// Go import paths, '.' for C# namespaces and Python modules. It never
	// crosses languages (a dotted name must not resolve to a Go package).
	cases := []struct {
		lang, input, want string
	}{
		{"", "billing", "billing"},
		{"go", "core/billing", "billing"},
		{"", "core/billing", "billing"},
		{"", "github.com/acme/billing", "billing"},
		{"", "acme.billing", ""},   // '.' is not a Go separator
		{"go", "acme.billing", ""}, // ditto with the language given
		{"python", "reports.util", "util"},
		{"", "reports.util", "util"},
		{"", "core/util", ""},       // '/' is not a Python separator
		{"python", "core/util", ""}, // ditto with the language given
		{"", "Acme.Payments", "Payments"},
		{"csharp", "Acme.Payments", "Payments"},
		{"python", "Acme.Payments", ""}, // separator right, language wrong
		{"", "acme/Payments", ""},
		{"python", "billing", ""}, // only Go has it
		{"go", "util", ""},
		{"", "nope", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		got, err := db.ResolvePackageName(ctx, c.lang, c.input)
		if err != nil {
			t.Fatalf("ResolvePackageName(%q, %q): %v", c.lang, c.input, err)
		}
		if got != c.want {
			t.Errorf("ResolvePackageName(%q, %q) = %q, want %q", c.lang, c.input, got, c.want)
		}
	}
}

func TestUpsertSummaryKeysOnLanguageAndPackage(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ml_sum", findMigrationsDirForTest(t))
	ctx := context.Background()

	for _, s := range []storage.SummaryRecord{
		{Language: "go", PackageName: "util", SummaryText: "go v1", ModelVersion: "heuristic"},
		{Language: "python", PackageName: "util", SummaryText: "py v1", ModelVersion: "heuristic"},
		{Language: "go", PackageName: "util", SummaryText: "go v2", ModelVersion: "llm"},
	} {
		s := s
		if err := db.UpsertSummary(ctx, &s); err != nil {
			t.Fatalf("UpsertSummary(%s/%s): %v", s.Language, s.PackageName, err)
		}
	}

	rows, err := db.Pool.Query(ctx, `SELECT language, summary_text FROM summaries WHERE package_name = 'util' ORDER BY language`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var lang, text string
		if err := rows.Scan(&lang, &text); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got = append(got, lang+"="+text)
	}
	if want := []string{"go=go v2", "python=py v1"}; !equalStrings(got, want) {
		t.Fatalf("summaries: got %v, want %v", got, want)
	}
}

// TestGetSummaryByPackagePrefersGo pins GetSummaryByPackage's tie-break: a
// Go package and a Python module can share a short name, and callers that
// pass no language get the Go summary, as before this feature (FR-026). The
// Python row is inserted first so heap order alone would return it.
func TestGetSummaryByPackagePrefersGo(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ml_sumget", findMigrationsDirForTest(t))
	ctx := context.Background()

	for _, s := range []storage.SummaryRecord{
		{Language: "python", PackageName: "util", SummaryText: "py", ModelVersion: "heuristic"},
		{Language: "csharp", PackageName: "util", SummaryText: "cs", ModelVersion: "heuristic"},
		{Language: "go", PackageName: "util", SummaryText: "go", ModelVersion: "heuristic"},
	} {
		s := s
		if err := db.UpsertSummary(ctx, &s); err != nil {
			t.Fatalf("UpsertSummary(%s/%s): %v", s.Language, s.PackageName, err)
		}
	}

	got, err := db.GetSummaryByPackage(ctx, "", "util")
	if err != nil {
		t.Fatalf("GetSummaryByPackage: %v", err)
	}
	if got == nil || got.Language != "go" || got.SummaryText != "go" {
		t.Fatalf("GetSummaryByPackage(util) = %+v, want the Go summary", got)
	}
	// A language picks that language's row.
	for _, lang := range []string{"python", "csharp", "go"} {
		got, err := db.GetSummaryByPackage(ctx, lang, "util")
		if err != nil {
			t.Fatalf("GetSummaryByPackage(%s): %v", lang, err)
		}
		if got == nil || got.Language != lang {
			t.Fatalf("GetSummaryByPackage(%s, util) = %+v", lang, got)
		}
	}
	if got, err := db.GetSummaryByPackage(ctx, "ruby", "util"); err != nil || got != nil {
		t.Fatalf("GetSummaryByPackage(ruby, util) = %+v, %v; want nil, nil", got, err)
	}

	// With no Go row, the result is still deterministic (language order).
	if _, err := db.Pool.Exec(ctx, `DELETE FROM summaries WHERE language = 'go'`); err != nil {
		t.Fatalf("delete go summary: %v", err)
	}
	got, err = db.GetSummaryByPackage(ctx, "", "util")
	if err != nil {
		t.Fatalf("GetSummaryByPackage: %v", err)
	}
	if got == nil || got.Language != "csharp" {
		t.Fatalf("GetSummaryByPackage(util) without Go = %+v, want csharp", got)
	}
}

// TestGetScipsByFilePaths returns, per stored path, its package name and the
// sorted roles = 1 SCIP ids; unknown paths are absent and roles = 0 rows are
// left out. The indexer compares this with a fresh parse to catch identifier
// changes caused by project markers (FR-027).
func TestGetScipsByFilePaths(t *testing.T) {
	_, db, _ := migrateScratchSchema(t, "ml_scips", findMigrationsDirForTest(t))
	ctx := context.Background()
	scip := func(s string) *string { return &s }
	seedLanguageSymbols(t, db, []storage.SymbolRecord{
		{Name: "b", PackageName: "m", Language: "python", Roles: 1, ScipSymbol: scip("python . m . b().")},
		{Name: "a", PackageName: "m", Language: "python", Roles: 1, ScipSymbol: scip("python . m . a().")},
		{Name: "L", PackageName: "N", Language: "csharp", Roles: 0, ScipSymbol: scip("csharp . N . L#")},
	})
	if _, err := db.UpsertFile(ctx, &storage.FileRecord{Path: "empty.py", PackageName: "empty", Checksum: "x", Language: "python", CommitSHA: "c"}); err != nil {
		t.Fatalf("upsert empty file: %v", err)
	}

	got, err := db.GetScipsByFilePaths(ctx, []string{"src/python.file", "src/csharp.file", "empty.py", "missing.py"})
	if err != nil {
		t.Fatalf("GetScipsByFilePaths: %v", err)
	}
	want := map[string]storage.FileScips{
		"src/python.file": {Package: "p", Scips: []string{"python . m . a().", "python . m . b()."}},
		"src/csharp.file": {Package: "p", Scips: []string{}},
		"empty.py":        {Package: "empty", Scips: []string{}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for p, w := range want {
		g, ok := got[p]
		if !ok || g.Package != w.Package || !equalStrings(g.Scips, w.Scips) {
			t.Errorf("%s = %+v, want %+v", p, g, w)
		}
	}
	if got, err := db.GetScipsByFilePaths(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("GetScipsByFilePaths(nil) = %v, %v; want empty", got, err)
	}
}
