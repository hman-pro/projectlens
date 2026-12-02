package dataaccess

import (
	"fmt"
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
