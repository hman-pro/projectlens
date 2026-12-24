package dataaccess

import (
	"fmt"
	"strings"
	"testing"
)

// reexportLib is a library project whose access helpers import the catalog
// and the access class through modules that only imported them (research R3,
// in-project too): pkg.db defines MainDb and imports C; pkg re-exports MainDb
// from pkg.db; pkg.api republishes pkg.db with a wildcard.
func reexportLib(t *testing.T) []*fileBuilder {
	cat := pyFile(t, "pkg/catalog.py", "pkg.catalog")
	c := cat.class("C", "")
	cat.fr.Symbols[c].Exported = true
	db := pyFile(t, "pkg/db.py", "pkg.db").imp("C", "pkg.catalog", "C")
	md := db.class("MainDb", "")
	db.fr.Symbols[md].Exported = true
	pkg := pyFile(t, "pkg/__init__.py", "pkg").imp("MainDb", "pkg.db", "MainDb")
	api := pyFile(t, "pkg/api/__init__.py", "pkg.api").imp("*", "pkg.db", "")
	return []*fileBuilder{cat, db, pkg, api}
}

func TestReexportChainsResolveCatalogAndAccessClass(t *testing.T) {
	rep := pyFile(t, "pkg/reports.py", "pkg.reports").
		imp("C", "pkg.db", "C").         // from pkg.db import C (a plain module that imported it)
		imp("MainDb", "pkg", "MainDb").  // from pkg import MainDb (a package re-export)
		imp("K", "pkg.api", "C").        // from pkg.api import C as K (wildcard, then plain module)
		imp("access", "pkg", "db").      // from pkg import db as access
		imp("Wide", "pkg.api", "MainDb") // from pkg.api import MainDb as Wide (wildcard to the definition)
	f := rep.fn("report")
	rep.assign(f, 10, "db", `MainDb(?)`)
	rep.call(f, 11, `db.query(C.users, q)`)
	rep.call(f, 12, `db.upsert(item, K.groups)`)
	rep.call(f, 13, `db.merge(access.C.invoices, item)`)
	g := rep.fn("wide")
	rep.assign(g, 20, "w", `Wide(?)`)
	rep.call(g, 21, `w.query(C.groups, q)`)
	wantRows(t, recognise(t, 5, append(reexportLib(t), rep)...),
		"pkg/reports.py:11 from=report read extracted "+users,
		"pkg/reports.py:12 from=report write extracted "+groups,
		"pkg/reports.py:13 from=report readwrite extracted "+invoices,
		"pkg/reports.py:21 from=wide read extracted "+groups,
	)
}

func TestReexportCycleResolvesNothing(t *testing.T) {
	a := pyFile(t, "pkg/a.py", "pkg.a").imp("C", "pkg.b", "C")
	b := pyFile(t, "pkg/b.py", "pkg.b").imp("C", "pkg.a", "C")
	rep := pyFile(t, "pkg/reports.py", "pkg.reports").imp("C", "pkg.a", "C")
	f := rep.fn("report")
	rep.call(f, 10, `log(C.users)`)
	wantRows(t, recognise(t, 5, a, b, rep))
}

// reexportChain is a consumer importing C from pkg.m0, where each pkg.mi
// imports C from pkg.m(i+1) and the last one from pkg.catalog: n modules,
// n re-exports to follow.
func reexportChain(t *testing.T, n int) []string {
	var bs []*fileBuilder
	for i := range n {
		next := fmt.Sprintf("pkg.m%d", i+1)
		if i == n-1 {
			next = "pkg.catalog"
		}
		bs = append(bs, pyFile(t, fmt.Sprintf("pkg/m%d.py", i), fmt.Sprintf("pkg.m%d", i)).imp("C", next, "C"))
	}
	rep := pyFile(t, "pkg/reports.py", "pkg.reports").imp("C", "pkg.m0", "C")
	f := rep.fn("report")
	rep.call(f, 10, `log(C.users)`)
	return recognise(t, 5, append(bs, rep)...)
}

func TestReexportDepthCap(t *testing.T) {
	ref := []string{
		"pkg/reports.py:10 from=report reference ambiguous cosmos/archive/pkg.catalog.C#users cands=archive,main",
		"pkg/reports.py:10 from=report reference ambiguous " + users + " cands=archive,main",
	}
	wantRows(t, reexportChain(t, 8), ref...) // eight re-exports: followed
	wantRows(t, reexportChain(t, 9))         // nine: beyond the cap
}

func TestReexportsStayInsideTheProject(t *testing.T) {
	lib := pyFile(t, "lib/pkg/db.py", "pkg.db").imp("C", "pkg.catalog", "C")
	lib.fr.Project = "lib"
	rep := pyFile(t, "svc/reports.py", "svc.reports").imp("C", "pkg.db", "C")
	rep.fr.Project = "svc"
	f := rep.fn("report")
	rep.call(f, 10, `log(C.users)`)
	wantRows(t, recognise(t, 5, lib, rep))
}

// Two projects with one re-export in modules of one name each keep theirs.
func TestReexportOfTwoProjects(t *testing.T) {
	var fs []*fileBuilder
	for _, p := range []string{"a", "b"} {
		db := pyFile(t, p+"/pkg/db.py", "pkg.db").imp("C", "pkg.catalog", "C")
		db.fr.Project = p
		fs = append(fs, db)
	}
	rx := newPyReexports(files(fs...))
	for _, p := range []string{"a", "b"} {
		if got := rx.expand(p, "pkg.db.C"); len(got) != 2 || got[1] != "pkg.catalog.C" {
			t.Errorf("pkg.db.C in %s = %q", p, got)
		}
	}
}

// The accesses behind such re-exports are found in both projects.
func TestReexportOfTwoProjectsAccesses(t *testing.T) {
	var bs []*fileBuilder
	for _, p := range []string{"a", "b"} {
		db := pyFile(t, p+"/pkg/shared.py", "pkg.shared").imp("C", "pkg.catalog", "C").imp("MainDb", "pkg.db", "MainDb")
		db.fr.Project = p
		app := pyFile(t, p+"/app/run.py", "app.run").imp("C", "pkg.shared", "C").imp("MainDb", "pkg.shared", "MainDb")
		app.fr.Project = p
		f := app.fn("run")
		app.assign(f, 10, "db", `MainDb(?)`)
		app.call(f, 11, `db.query(C.users, q)`)
		bs = append(bs, db, app)
	}
	wantRows(t, recognise(t, 5, bs...),
		"a/app/run.py:11 from=run read extracted "+users,
		"b/app/run.py:11 from=run read extracted "+users,
	)
}

func TestWildcardReexportCarriesOnlyExportedNames(t *testing.T) {
	cat := pyFile(t, "pkg/catalog.py", "pkg.catalog")
	cat.class("C", "") // not exported: a literal __all__ leaves it out
	star := pyFile(t, "pkg/star.py", "pkg.star").imp("*", "pkg.catalog", "").imp("_P", "pkg.catalog", "C")
	under := pyFile(t, "pkg/under.py", "pkg.under").imp("*", "pkg.star", "")
	rep := pyFile(t, "pkg/reports.py", "pkg.reports").
		imp("C", "pkg.star", "C").  // through the wildcard: C is not exported
		imp("P", "pkg.under", "_P") // a wildcard never carries a private name
	f := rep.fn("report")
	rep.call(f, 10, `log(C.users)`)
	g := rep.fn("private")
	rep.call(g, 11, `log(P.users)`)
	wantRows(t, recognise(t, 5, cat, star, under, rep))
}

// wildcardLib is a package `pkg` whose __init__ republishes ten modules
// pkg.h00..pkg.h09 with wildcards; each defines StoreKK and imports MainDb
// from pkg.db. pkg.api republishes pkg with a wildcard and pkg.v2 republishes
// pkg.api the same way (chained wildcards).
func wildcardLib(t *testing.T) []*fileBuilder {
	cat := pyFile(t, "pkg/catalog.py", "pkg.catalog")
	cat.fr.Symbols[cat.class("C", "")].Exported = true
	db := pyFile(t, "pkg/db.py", "pkg.db").imp("C", "pkg.catalog", "C")
	db.fr.Symbols[db.class("MainDb", "")].Exported = true
	pk := pyFile(t, "pkg/__init__.py", "pkg")
	bs := []*fileBuilder{cat, db, pk}
	for k := range 10 {
		mod := fmt.Sprintf("pkg.h%02d", k)
		pk.imp("*", mod, "")
		h := pyFile(t, fmt.Sprintf("pkg/h%02d.py", k), mod).imp("MainDb", "pkg.db", "MainDb")
		h.fr.Symbols[h.class(fmt.Sprintf("Store%02d", k), "")].Exported = true
		bs = append(bs, h)
	}
	api := pyFile(t, "pkg/api.py", "pkg.api").imp("*", "pkg", "")
	v2 := pyFile(t, "pkg/v2.py", "pkg.v2").imp("*", "pkg.api", "")
	return append(bs, api, v2)
}

// A wildcard rewrites only a name its target module binds, and never a
// submodule of the importing package, so ten wildcards and chained ones stay
// linear instead of growing names one segment per re-export.
func TestManyWildcardReexportsStayLinear(t *testing.T) {
	rx := newPyReexports(files(wildcardLib(t)...))
	var hs []string
	for k := range 10 {
		hs = append(hs, fmt.Sprintf("pkg.h%02d.MainDb", k))
	}
	cases := []struct {
		q    string
		want []string
	}{
		// A submodule of pkg is not something pkg.hKK binds.
		{"pkg.h03.Store03.m", []string{"pkg.h03.Store03.m"}},
		{"pkg.h03.MainDb", []string{"pkg.h03.MainDb", "pkg.db.MainDb"}},
		{"pkg.v2.h03.Store03", []string{"pkg.v2.h03.Store03"}},
		// Only the module that defines StoreKK takes it.
		{"pkg.Store03", []string{"pkg.Store03", "pkg.h03.Store03"}},
		{"pkg.v2.Store07", []string{"pkg.v2.Store07", "pkg.api.Store07", "pkg.Store07", "pkg.h07.Store07"}},
		// Every pkg.hKK re-exports MainDb in turn.
		{"pkg.v2.MainDb", append(append([]string{"pkg.v2.MainDb", "pkg.api.MainDb", "pkg.MainDb"}, hs...), "pkg.db.MainDb")},
		{"pkg.v2.Missing", []string{"pkg.v2.Missing"}},
	}
	for _, c := range cases {
		if got := rx.expand("", c.q); strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("expand(%s):\n got  %v\n want %v", c.q, got, c.want)
		}
	}
	// One rewrite per name expanded: the work is the answers' size.
	if rx.steps > 25 {
		t.Errorf("rewrites = %d, want at most 25", rx.steps)
	}
}

func TestManyWildcardReexportsResolveAccessClass(t *testing.T) {
	rep := pyFile(t, "pkg/reports.py", "pkg.reports").
		imp("MainDb", "pkg.v2", "MainDb"). // from pkg.v2 import MainDb: three wildcards deep
		imp("C", "pkg.catalog", "C").
		imp("pkg", "pkg", "") // import pkg
	f := rep.fn("report")
	rep.assign(f, 10, "db", `MainDb(?)`)
	rep.call(f, 11, `db.query(C.users, q)`)
	g := rep.fn("direct")
	rep.assign(g, 20, "d", `pkg.h03.MainDb(?)`)
	rep.call(g, 21, `d.upsert(item, C.groups)`)
	wantRows(t, recognise(t, 5, append(wildcardLib(t), rep)...),
		"pkg/reports.py:11 from=report read extracted "+users,
		"pkg/reports.py:21 from=direct write extracted "+groups,
	)
}

// A wildcard import of a module outside the project's files (another
// member's catalog module) carries any public name: the project cannot see
// what that module binds (T028). A module of the project carries only the
// names it binds.
func TestWildcardOfAModuleOutsideTheProject(t *testing.T) {
	data := pyFile(t, "svc/data.py", "svc.data").imp("*", "pkg.catalog", "") // pkg.catalog: no file of this project
	inner := pyFile(t, "svc/inner.py", "svc.inner")                          // binds nothing
	local := pyFile(t, "svc/local.py", "svc.local").imp("*", "svc.inner", "")
	rep := pyFile(t, "svc/reports.py", "svc.reports").
		imp("C", "svc.data", "C").
		imp("L", "svc.local", "C")
	f := rep.fn("report")
	rep.call(f, 10, `log(C.users)`)
	g := rep.fn("local")
	rep.call(g, 11, `log(L.users)`)
	wantRows(t, recognise(t, 5, data, inner, local, rep),
		"svc/reports.py:10 from=report reference ambiguous cosmos/archive/pkg.catalog.C#users cands=archive,main",
		"svc/reports.py:10 from=report reference ambiguous "+users+" cands=archive,main",
	)
}
