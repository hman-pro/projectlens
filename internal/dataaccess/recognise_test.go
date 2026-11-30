package dataaccess

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

const (
	users    = "cosmos/main/pkg.catalog.C#users"
	invoices = "cosmos/main/pkg.catalog.C#invoices"
	groups   = "cosmos/main/pkg.catalog.C#groups"
)

// svcFile is a consumer module importing the catalog and the access classes.
func svcFile(t *testing.T) *fileBuilder {
	return pyFile(t, "svc/app.py", "svc.app").
		imp("C", "pkg.catalog", "C").
		imp("MainDb", "pkg.db", "MainDb").
		imp("ArchiveDb", "pkg.db", "ArchiveDb")
}

func recognise(t *testing.T, cap int, bs ...*fileBuilder) []string {
	t.Helper()
	fr := files(bs...)
	return rows(fr, Recognise(fr, nil, compileT(t, testDecl(), cap)))
}

func TestAccessMethodByPositionAndKeyword(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("get")
	svc.assign(f, 10, "db", `MainDb(?)`).call(f, 10, `MainDb(?)`)
	svc.call(f, 11, `db.query(C.users, q)`)
	svc.call(f, 12, `db.fetch(limit=3, container=C.groups)`)
	svc.call(f, 13, `db.upsert(item, C.invoices)`)
	wantRows(t, recognise(t, 5, svc),
		"svc/app.py:11 from=get read extracted "+users,
		"svc/app.py:12 from=get read extracted "+groups,
		"svc/app.py:13 from=get write extracted "+invoices,
	)
}

func TestNoneMethodAndReadWrite(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("get")
	svc.assign(f, 10, "db", `MainDb(?)`)
	svc.call(f, 11, `db.partition_key(C.users)`)
	svc.call(f, 12, `db.merge(C.users, item)`)
	wantRows(t, recognise(t, 5, svc),
		"svc/app.py:12 from=get readwrite extracted "+users,
	)
}

func TestContainerObjectSubscriptInsideAccessClass(t *testing.T) {
	db := pyFile(t, "pkg/db.py", "pkg.db").imp("C", "pkg.catalog", "C")
	db.class("MainDb", "")
	m := db.method("MainDb", "list_invoices")
	db.call(m, 20, `list(self.containers[C.invoices].read_all_items())`)
	db.call(m, 20, `self.containers[C.invoices].read_all_items()`)
	wantRows(t, recognise(t, 5, db),
		"pkg/db.py:20 from=MainDb.list_invoices read extracted "+invoices,
	)
}

func TestContainerObjectCallGetterOutsideAccessClass(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("save")
	svc.call(f, 21, `client.get_container_client(C.users).upsert_item(x)`)
	svc.call(f, 21, `client.get_container_client(C.users)`)
	wantRows(t, recognise(t, 5, svc),
		"svc/app.py:21 from=save write ambiguous cosmos/archive/pkg.catalog.C#users cands=archive,main",
		"svc/app.py:21 from=save write ambiguous "+users+" cands=archive,main",
	)
}

func TestContainerObjectCSharpDelegate(t *testing.T) {
	cs := csFile(t, "Data/Records.cs", "Acme.Data")
	cs.class("Records", "")
	m := cs.method("Records", "Save")
	cs.call(m, 30, `containers(Names.Users).UpsertItemAsync(x)`)
	cs.call(m, 30, `containers(Names.Users)`)
	m2 := cs.method("Records", "Delete")
	cs.call(m2, 31, `this.containers(Names.Invoices).DeleteItemAsync(id)`)
	wantRows(t, recognise(t, 5, cs),
		"Data/Records.cs:30 from=Records.Save write extracted cosmos/main/Acme.Data.Names#Users",
		"Data/Records.cs:31 from=Records.Delete write extracted cosmos/main/Acme.Data.Names#Invoices",
	)
}

func TestContainerObjectLocalAlias(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("read")
	svc.assign(f, 39, "db", `MainDb(?)`)
	svc.assign(f, 40, "c", `db.containers[C.users]`)
	svc.call(f, 41, `c.read_item(k, k)`)
	cs := csFile(t, "Data/Records.cs", "Acme.Data")
	cs.class("Records", "")
	m := cs.method("Records", "Read")
	cs.assign(m, 50, "c", `containers(Names.Users)`).call(m, 50, `containers(Names.Users)`)
	cs.call(m, 51, `c.ReadItemAsync(id, pk)`)
	wantRows(t, recognise(t, 5, svc, cs),
		"Data/Records.cs:51 from=Records.Read read extracted cosmos/main/Acme.Data.Names#Users",
		"svc/app.py:41 from=read read extracted "+users,
	)
}

func TestLiteralGetterOutsideAccessClassIsAmbiguous(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("raw")
	svc.call(f, 60, `client.get_container_client("users").read_item(k, k)`)
	svc.call(f, 60, `client.get_container_client("users")`)
	wantRows(t, recognise(t, 5, svc),
		"svc/app.py:60 from=raw read ambiguous cosmos/archive/users cands=archive,main",
		"svc/app.py:60 from=raw read ambiguous cosmos/main/users cands=archive,main",
	)
}

func TestAmbiguityCapGivesUnknownDatabase(t *testing.T) {
	d := testDecl()
	d.Stores[0].Databases = []string{"a", "b", "c", "d", "e", "f"}
	svc := svcFile(t)
	f := svc.fn("raw")
	svc.call(f, 60, `client.get_container_client("users").read_item(k, k)`)
	fr := files(svc)
	wantRows(t, rows(fr, Recognise(fr, nil, compileT(t, d, 5))),
		"svc/app.py:60 from=raw read ambiguous cosmos//users",
	)
	// The same six databases fit under a larger cap.
	if got := rows(fr, Recognise(fr, nil, compileT(t, d, 6))); len(got) != 6 {
		t.Errorf("cap 6: got %d accesses, want 6: %v", len(got), got)
	}
}

func TestCandidateDatabasesFromAccessClassesWhenStoreDeclaresNone(t *testing.T) {
	d := testDecl()
	d.Stores[0].Databases = nil // fall back to the access classes' databases
	svc := svcFile(t)
	f := svc.fn("raw")
	svc.call(f, 60, `client.get_container_client("users").read_item(k, k)`)
	fr := files(svc)
	wantRows(t, rows(fr, Recognise(fr, nil, compileT(t, d, 5))),
		"svc/app.py:60 from=raw read ambiguous cosmos/archive/users cands=archive,main",
		"svc/app.py:60 from=raw read ambiguous cosmos/main/users cands=archive,main",
	)
}

func TestInnerInstanceBindsItsOwnDatabase(t *testing.T) {
	db := pyFile(t, "pkg/db.py", "pkg.db").imp("C", "pkg.catalog", "C")
	db.class("MainDb", "")
	m := db.method("MainDb", "archived")
	db.call(m, 70, `self.archive.query(C.groups, q)`)
	m2 := db.method("MainDb", "archivedRaw")
	db.call(m2, 71, `self.archive.containers[C.groups].read_all_items()`)
	svc := svcFile(t)
	f := svc.fn("viaInstance")
	svc.assign(f, 72, "db", `MainDb(?)`)
	svc.call(f, 73, `db.archive.query(C.users, q)`)
	wantRows(t, recognise(t, 5, db, svc),
		"pkg/db.py:70 from=MainDb.archived read extracted cosmos/archive/pkg.catalog.C#groups",
		"pkg/db.py:71 from=MainDb.archivedRaw read extracted cosmos/archive/pkg.catalog.C#groups",
		"svc/app.py:73 from=viaInstance read extracted cosmos/archive/pkg.catalog.C#users",
	)
}

func TestSameMethodOnTwoClassesUnresolvedReceiverIsAmbiguous(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("search")
	svc.call(f, 80, `db.query(C.users, q)`)  // db is a parameter
	svc.call(f, 81, `db.upsert(x, C.users)`) // only MainDb declares upsert
	svc.call(f, 82, `db.containers[C.groups].read_all_items()`)
	wantRows(t, recognise(t, 5, svc),
		"svc/app.py:80 from=search read ambiguous cosmos/archive/pkg.catalog.C#users cands=archive,main",
		"svc/app.py:80 from=search read ambiguous "+users+" cands=archive,main",
		"svc/app.py:81 from=search write extracted "+users,
		"svc/app.py:82 from=search read ambiguous cosmos/archive/pkg.catalog.C#groups cands=archive,main",
		"svc/app.py:82 from=search read ambiguous "+groups+" cands=archive,main",
	)
}

func TestSelfInsideNonAccessClassDoesNotBindByName(t *testing.T) {
	svc := svcFile(t)
	svc.class("Report", "")
	m := svc.method("Report", "run")
	svc.call(m, 85, `self.query(C.users, q)`) // Report.query, not an access method
	wantRows(t, recognise(t, 5, svc),
		"svc/app.py:85 from=Report.run reference ambiguous cosmos/archive/pkg.catalog.C#users cands=archive,main",
		"svc/app.py:85 from=Report.run reference ambiguous "+users+" cands=archive,main",
	)
}

func TestModuleLevelAssignmentBindsAndAccessIsFileLevel(t *testing.T) {
	svc := svcFile(t)
	svc.assign(-1, 90, "seed", `MainDb(?)`)
	svc.call(-1, 91, `seed.upsert(x, C.users)`)
	f := svc.fn("later")
	svc.call(f, 95, `seed.query(C.groups, q)`)
	fr := files(svc)
	res := Recognise(fr, nil, compileT(t, testDecl(), 5))
	wantRows(t, rows(fr, res),
		"svc/app.py:91 from=- write extracted "+users,
		"svc/app.py:95 from=later read extracted "+groups,
	)
	if len(res.Accesses) == 0 || res.Accesses[0].FromSymbol != -1 {
		t.Errorf("module-level access missing or not at file level: %+v", res.Accesses)
	}
}

func TestReferences(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("refs")
	svc.call(f, 100, `log(C.users)`)
	svc.assign(f, 101, "n", `C.groups`)
	svc.call(f, 102, `helper(container)`) // a container passed in: nothing
	db := pyFile(t, "pkg/db.py", "pkg.db").imp("C", "pkg.catalog", "C")
	db.class("MainDb", "")
	m := db.method("MainDb", "describe")
	db.call(m, 103, `self.client.describe(C.invoices, name)`)
	wantRows(t, recognise(t, 5, db, svc),
		"pkg/db.py:103 from=MainDb.describe reference extracted "+invoices,
		"svc/app.py:100 from=refs reference ambiguous cosmos/archive/pkg.catalog.C#users cands=archive,main",
		"svc/app.py:100 from=refs reference ambiguous "+users+" cands=archive,main",
		"svc/app.py:101 from=refs reference ambiguous cosmos/archive/pkg.catalog.C#groups cands=archive,main",
		"svc/app.py:101 from=refs reference ambiguous "+groups+" cands=archive,main",
	)
}

func TestReferenceDroppedWhenSourceAccessesTheNode(t *testing.T) {
	db := pyFile(t, "pkg/db.py", "pkg.db").imp("C", "pkg.catalog", "C")
	db.class("MainDb", "")
	m := db.method("MainDb", "both")
	db.call(m, 110, `self.log(C.users)`)
	db.call(m, 111, `self.query(C.users, q)`)
	wantRows(t, recognise(t, 5, db),
		"pkg/db.py:111 from=MainDb.both read extracted "+users,
	)
}

func TestExclusions(t *testing.T) {
	cat := pyFile(t, "pkg/catalog.py", "pkg.catalog")
	cat.class("C", "")
	cm := cat.method("C", "all")
	cat.call(cm, 5, `register(C.users)`)
	cat.call(cm, 6, `list(cls)`)
	cat.call(-1, 7, `register_keys(C.users, "/id")`) // module level beside the catalog
	kf := cat.fn("keys")
	cat.assign(kf, 8, "k", `C.groups`)
	cat.constant("pkg.catalog.C", "users", "users", 2)

	local := pyFile(t, "pkg/local.py", "pkg.local").imp("C", "pkg.catalog", "C").imp("MainDb", "pkg.db", "MainDb")
	local.class("LocalCache", "")
	lm := local.method("LocalCache", "get")
	local.call(lm, 10, `self.store.setdefault(C.users, ?)`)
	local.assign(lm, 11, "db", `MainDb(?)`)
	local.call(lm, 12, `db.query(C.users, q)`)
	inner := local.sym("inner", "func", "LocalCache")
	local.call(inner, 13, `log(C.users)`)

	vend := pyFile(t, "svc/vendored/pkg/db.py", "pkg.db").imp("C", "pkg.catalog", "C")
	vend.class("MainDb", "")
	vm := vend.method("MainDb", "find")
	vend.call(vm, 20, `self.query(C.users, q)`)
	vend.constant("pkg.catalog.C", "users", "users-copy", 3)

	mig := pyFile(t, "pkg/migrations/seed.py", "pkg.migrations.seed").imp("C", "pkg.catalog", "C").imp("MainDb", "pkg.db", "MainDb")
	mf := mig.fn("backfill")
	mig.assign(mf, 30, "db", `MainDb(?)`)
	mig.call(mf, 31, `db.upsert(x, C.users)`)

	fr := files(cat, local, vend, mig)
	res := Recognise(fr, nil, compileT(t, testDecl(), 5))
	wantRows(t, rows(fr, res))
	want := []CatalogValue{{Catalog: "pkg.catalog.C", Member: "users", Value: "users", File: "pkg/catalog.py", Line: 2}}
	if !reflect.DeepEqual(res.CatalogValues, want) {
		t.Errorf("CatalogValues = %+v, want %+v", res.CatalogValues, want)
	}
}

func TestCatalogResolution(t *testing.T) {
	py := pyFile(t, "svc/imports.py", "svc.imports").
		imp("K", "pkg.catalog", "C").    // from pkg.catalog import C as K
		imp("cat", "pkg.catalog", "").   // import pkg.catalog as cat
		imp("pkg", "pkg.catalog", "").   // import pkg.catalog
		imp("catalog", "pkg", "catalog") // from pkg import catalog
	f := py.fn("f")
	py.call(f, 1, `log(K.users)`)
	py.call(f, 2, `log(cat.C.invoices)`)
	py.call(f, 3, `log(pkg.catalog.C.groups)`)
	f4 := py.fn("f4")
	py.call(f4, 4, `log(catalog.C.users)`)
	py.call(f, 5, `log(C.users)`) // C is not bound in this file

	same := pyFile(t, "pkg/catalog.py", "pkg.catalog")
	same.class("C", "")
	sf := same.fn("g")
	same.call(sf, 6, `log(C.users)`) // the catalog's own file contributes nothing

	cs := csFile(t, "Svc/Reader.cs", "Acme.Svc").imp("", "Acme.Data", "")
	cs.class("Reader", "")
	cm := cs.method("Reader", "Read")
	cs.call(cm, 7, `Log(Names.Users)`)
	cs.call(cm, 8, `Log(Outer.Names.Users)`)
	cs.call(cm, 9, `Log(Acme.Data.Names.Invoices)`)

	sub := csFile(t, "Data/Sub/Writer.cs", "Acme.Data.Sub")
	sub.class("Writer", "")
	wm := sub.method("Writer", "Write")
	sub.call(wm, 10, `Log(Names.Users)`) // enclosing namespace Acme.Data

	fr := files(py, same, cs, sub)
	var got []string
	for _, a := range Recognise(fr, nil, compileT(t, testDecl(), 5)).Accesses {
		if a.Node.Database == "main" {
			got = append(got, strings.Join([]string{a.File, a.Node.Catalog, a.Node.Member}, " "))
		}
	}
	wantRows(t, got,
		"Data/Sub/Writer.cs Acme.Data.Names Users",
		"Svc/Reader.cs Acme.Data.Names Users",
		"Svc/Reader.cs Acme.Data.Outer.Names Users",
		"Svc/Reader.cs Acme.Data.Names Invoices",
		"svc/imports.py pkg.catalog.C users",
		"svc/imports.py pkg.catalog.C invoices",
		"svc/imports.py pkg.catalog.C groups",
		"svc/imports.py pkg.catalog.C users",
	)
}

func TestAmbiguousCatalogResolutionIsSkipped(t *testing.T) {
	d := testDecl()
	d.Catalogs = append(d.Catalogs, config.DataCatalog{Language: "csharp", Class: "Acme.Other.Names", Kind: "cosmos"})
	cs := csFile(t, "Svc/Reader.cs", "Acme.Svc").imp("", "Acme.Data", "").imp("", "Acme.Other", "")
	cs.class("Reader", "")
	m := cs.method("Reader", "Read")
	cs.call(m, 7, `Log(Names.Users)`)
	fr := files(cs)
	wantRows(t, rows(fr, Recognise(fr, nil, compileT(t, d, 5))))
}

func TestCSharpConstructionAndMethodNameBinding(t *testing.T) {
	cs := csFile(t, "Svc/Reader.cs", "Acme.Svc").imp("", "Acme.Data", "")
	cs.class("Reader", "")
	m := cs.method("Reader", "All")
	cs.call(m, 1, `records.QueryAsync(Names.Users, sql)`) // a field: bound by method name
	m2 := cs.method("Reader", "Fresh")
	cs.assign(m2, 2, "local", `Records(?)`) // new Records(null)
	cs.call(m2, 3, `local.QueryAsync(Names.Users, sql)`)
	wantRows(t, recognise(t, 5, cs),
		"Svc/Reader.cs:1 from=Reader.All read extracted cosmos/main/Acme.Data.Names#Users",
		"Svc/Reader.cs:3 from=Reader.Fresh read extracted cosmos/main/Acme.Data.Names#Users",
	)

	// With a second class declaring QueryAsync, only the constructed local binds.
	d := testDecl()
	d.AccessClasses = append(d.AccessClasses, config.DataAccessClass{
		Language: "csharp", Class: "Acme.Data.ArchiveRecords", Kind: "cosmos", Database: "archive",
		Methods: []config.DataMethod{{Name: "QueryAsync", ContainerArg: config.DataArg{Pos: 0}, Direction: "read"}},
	})
	fr := files(cs)
	wantRows(t, rows(fr, Recognise(fr, nil, compileT(t, d, 5))),
		"Svc/Reader.cs:1 from=Reader.All read ambiguous cosmos/archive/Acme.Data.Names#Users cands=archive,main",
		"Svc/Reader.cs:1 from=Reader.All read ambiguous cosmos/main/Acme.Data.Names#Users cands=archive,main",
		"Svc/Reader.cs:3 from=Reader.Fresh read extracted cosmos/main/Acme.Data.Names#Users",
	)
}

// hopChain builds MainDb.find (direct read of users) <- p1 <- p2 <- p3 <- p4.
func hopChain(t *testing.T) (*fileBuilder, []resolve.Edge) {
	db := pyFile(t, "pkg/db.py", "pkg.db").imp("C", "pkg.catalog", "C")
	db.class("MainDb", "")
	find := db.method("MainDb", "find")
	db.call(find, 10, `self.query(C.users, q)`)
	prev := find
	var edges []resolve.Edge
	for i, name := range []string{"p1", "p2", "p3", "p4"} {
		m := db.method("MainDb", name)
		db.call(m, 20+i, `self.`+db.fr.Symbols[prev].Name+`(x)`)
		edges = append(edges, callEdge(db.scip(m), db.scip(prev)))
		prev = m
	}
	return db, edges
}

func TestHelperHops(t *testing.T) {
	db, edges := hopChain(t)
	fr := files(db)
	res := Recognise(fr, edges, compileT(t, testDecl(), 5))
	wantRows(t, rows(fr, res),
		"pkg/db.py:10 from=MainDb.find read extracted "+users,
		"pkg/db.py:20 from=MainDb.p1 read inferred "+users+" via=MainDb.find hops=1",
		"pkg/db.py:21 from=MainDb.p2 read inferred "+users+" via=MainDb.find hops=2",
		"pkg/db.py:22 from=MainDb.p3 read inferred "+users+" via=MainDb.find hops=3",
	)
	for _, a := range res.Accesses[1:] {
		if a.ViaScip != db.scip(1) {
			t.Errorf("ViaScip = %q, want %q", a.ViaScip, db.scip(1))
		}
		if a.File != "pkg/db.py" {
			t.Errorf("File = %q", a.File)
		}
	}
}

func TestHelperHopsCrossFile(t *testing.T) {
	db, edges := hopChain(t)
	svc := svcFile(t)
	f := svc.fn("handler")
	svc.call(f, 7, `db.find(x)`)
	e := callEdge(svc.scip(f), db.scip(1))
	fr := files(db, svc)
	got := rows(fr, Recognise(fr, append(edges[:1], e), compileT(t, testDecl(), 5)))
	wantRows(t, got,
		"pkg/db.py:10 from=MainDb.find read extracted "+users,
		"pkg/db.py:20 from=MainDb.p1 read inferred "+users+" via=MainDb.find hops=1",
		"svc/app.py:7 from=handler read inferred "+users+" via=MainDb.find hops=1",
	)
}

func TestAmbiguousCallEdgesAndAccessesDoNotPropagate(t *testing.T) {
	db, edges := hopChain(t)
	edges[0].ConfidenceClass = resolve.ClassAmbiguous // p1 -> find
	svc := svcFile(t)
	search := svc.fn("search")
	svc.call(search, 30, `db.query(C.users, q)`) // ambiguous access
	caller := svc.fn("caller")
	svc.call(caller, 31, `search(db)`)
	refs := svc.fn("refs")
	svc.call(refs, 32, `log(C.groups)`)
	refCaller := svc.fn("refCaller")
	svc.call(refCaller, 33, `refs()`)
	edges = append(edges[:1], callEdge(svc.scip(caller), svc.scip(search)), callEdge(svc.scip(refCaller), svc.scip(refs)))
	fr := files(db, svc)
	for _, r := range rows(fr, Recognise(fr, edges, compileT(t, testDecl(), 5))) {
		if strings.Contains(r, "inferred") {
			t.Errorf("unexpected inferred access %s", r)
		}
	}
}

func TestCallerWithOwnDirectAccessKeepsOnlyDirect(t *testing.T) {
	db, edges := hopChain(t)
	db.call(2, 5, `self.query(C.users, q)`) // p1 also reads users directly, earlier line
	fr := files(db)
	got := rows(fr, Recognise(fr, edges[:1], compileT(t, testDecl(), 5)))
	wantRows(t, got,
		"pkg/db.py:5 from=MainDb.p1 read extracted "+users,
		"pkg/db.py:10 from=MainDb.find read extracted "+users,
	)
}

func TestBuiltinCosmosDirectionsAndOverrides(t *testing.T) {
	cs := csFile(t, "Svc/Raw.cs", "Acme.Svc")
	cs.class("Raw", "")
	m := cs.method("Raw", "Get")
	cs.call(m, 1, `client.GetContainer("main", "users").ReadItemAsync(id, pk)`)
	cs.call(m, 2, `client.GetContainer("invoices").GetItemQueryIterator(sql)`)
	cs.call(m, 3, `client.GetContainer("groups").CreateTransactionalBatch(pk)`)
	got := recognise(t, 5, cs)
	wantRows(t, got,
		"Svc/Raw.cs:1 from=Raw.Get read ambiguous cosmos/archive/users cands=archive,main",
		"Svc/Raw.cs:1 from=Raw.Get read ambiguous cosmos/main/users cands=archive,main",
		"Svc/Raw.cs:2 from=Raw.Get read ambiguous cosmos/archive/invoices cands=archive,main",
		"Svc/Raw.cs:2 from=Raw.Get read ambiguous cosmos/main/invoices cands=archive,main",
		"Svc/Raw.cs:3 from=Raw.Get write ambiguous cosmos/archive/groups cands=archive,main",
		"Svc/Raw.cs:3 from=Raw.Get write ambiguous cosmos/main/groups cands=archive,main",
	)

	d := testDecl()
	d.Stores[0].Databases = []string{"main"}
	d.Stores[0].SDKMethods = config.DataSDKMethods{
		Read:   []string{"upsert_item", "patch_item"},
		Write:  []string{"patch_item"},
		Ignore: []string{"query_items"},
	}
	py := svcFile(t)
	f := py.fn("raw")
	py.call(f, 1, `c.get_container_client("users").upsert_item(x)`)
	py.call(f, 2, `c.get_container_client("users").patch_item(x)`)
	py.call(f, 3, `c.get_container_client("users").query_items(q)`)
	py.call(f, 4, `c.get_container_client("users").delete_item(x)`)
	fr := files(py)
	wantRows(t, rows(fr, Recognise(fr, nil, compileT(t, d, 5))),
		"svc/app.py:1 from=raw read ambiguous cosmos/main/users cands=main",
		"svc/app.py:2 from=raw readwrite ambiguous cosmos/main/users cands=main",
		"svc/app.py:4 from=raw write ambiguous cosmos/main/users cands=main",
	)
}

func TestDeclaredOnlyKind(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("orders")
	svc.call(f, 1, `docs.collection("orders").find_one(q)`)
	svc.assign(f, 2, "o", `docs.collection("orders")`)
	svc.call(f, 3, `o.insert_one(x)`)
	svc.call(f, 4, `docs.collection("orders").query_items(q)`) // a cosmos name on a docstore getter
	wantRows(t, recognise(t, 5, svc),
		"svc/app.py:1 from=orders read ambiguous docstore//orders",
		"svc/app.py:3 from=orders write ambiguous docstore//orders",
	)
}

func TestCatalogValues(t *testing.T) {
	cat := pyFile(t, "pkg/catalog.py", "pkg.catalog").
		constant("pkg.catalog.C", "users", "users", 3).
		constant("pkg.catalog.C", "groups", "groups", 5).
		constant("pkg.catalog.Other", "x", "x", 9)
	cs := csFile(t, "Data/Names.cs", "Acme.Data").
		constant("Acme.Data.Names", "Users", "users", 4).
		constant("pkg.catalog.C", "users", "wrong-language", 4) // a Python catalog's name in C#
	fr := files(cat, cs)
	res := Recognise(fr, nil, compileT(t, testDecl(), 5))
	want := []CatalogValue{
		{Catalog: "Acme.Data.Names", Member: "Users", Value: "users", File: "Data/Names.cs", Line: 4},
		{Catalog: "pkg.catalog.C", Member: "groups", Value: "groups", File: "pkg/catalog.py", Line: 5},
		{Catalog: "pkg.catalog.C", Member: "users", Value: "users", File: "pkg/catalog.py", Line: 3},
	}
	if !reflect.DeepEqual(res.CatalogValues, want) {
		t.Errorf("CatalogValues =\n %+v\nwant\n %+v", res.CatalogValues, want)
	}
}

func TestMatchedDecls(t *testing.T) {
	cat := pyFile(t, "pkg/catalog.py", "pkg.catalog").constant("pkg.catalog.C", "users", "users", 3)
	svc := svcFile(t)
	f := svc.fn("get")
	svc.assign(f, 10, "db", `MainDb(?)`)
	svc.call(f, 11, `db.partition_key(C.users)`) // none: still a match
	svc.call(f, 12, `db.archive.query(C.users, q)`)
	local := pyFile(t, "pkg/local.py", "pkg.local")
	local.class("LocalCache", "")
	fr := files(cat, svc, local)
	got := Recognise(fr, nil, compileT(t, testDecl(), 5)).MatchedDecls
	want := []string{
		"access_classes[0] pkg.db.MainDb",
		"access_classes[0].methods[3] partition_key",
		"access_classes[1] pkg.db.ArchiveDb",
		"access_classes[1].methods[0] query",
		"catalogs[0] pkg.catalog.C",
		"exclude.classes[0] pkg.local.LocalCache",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MatchedDecls =\n %q\nwant\n %q", got, want)
	}
}

func TestCompileErrors(t *testing.T) {
	if _, err := Compile(nil, 5); err == nil {
		t.Error("Compile(nil) succeeded")
	}
	d := testDecl()
	d.Exclude.Paths = []string{"[unclosed"}
	if _, err := Compile(d, 5); err == nil || !strings.Contains(err.Error(), "exclude.paths[0]") {
		t.Errorf("Compile(bad glob) err = %v", err)
	}
}

func TestNoFactsNoResult(t *testing.T) {
	res := Recognise([]syntax.FileResult{{Path: "a.py", Language: "python"}}, nil, compileT(t, testDecl(), 5))
	if len(res.Accesses)+len(res.CatalogValues)+len(res.MatchedDecls) != 0 {
		t.Errorf("Recognise on an empty file = %+v", res)
	}
}

// Binding by method or getter name never mixes store kinds (research R7
// step 4: classes "of the store kind").
func TestNameBindingKeepsStoreKindsApart(t *testing.T) {
	d := testDecl()
	d.AccessClasses = append(d.AccessClasses, config.DataAccessClass{
		Language: "python", Class: "pkg.docs.DocDb", Kind: "docstore", Database: "docsdb",
		Methods:          []config.DataMethod{{Name: "query", ContainerArg: config.DataArg{Pos: 0}, Direction: "read"}},
		ContainerGetters: []config.DataGetter{{Subscript: "containers"}},
	})
	svc := svcFile(t)
	f := svc.fn("search") // db is a parameter throughout
	svc.call(f, 1, `db.query(C.users, q)`)
	svc.call(f, 2, `db.query("orders", q)`) // a literal on an unbound receiver: nothing
	svc.call(f, 3, `db.containers[C.groups].read_all_items()`)
	f4 := svc.fn("find")
	svc.call(f4, 4, `db.containers["orders"].find_one(q)`)
	fr := files(svc)
	wantRows(t, rows(fr, Recognise(fr, nil, compileT(t, d, 5))),
		"svc/app.py:1 from=search read ambiguous cosmos/archive/pkg.catalog.C#users cands=archive,main",
		"svc/app.py:1 from=search read ambiguous "+users+" cands=archive,main",
		"svc/app.py:3 from=search read ambiguous cosmos/archive/pkg.catalog.C#groups cands=archive,main",
		"svc/app.py:3 from=search read ambiguous "+groups+" cands=archive,main",
		"svc/app.py:4 from=find read ambiguous docstore/docsdb/orders cands=docsdb",
	)
}

// An ambiguous reference is dropped as a whole when the source reads or
// writes one of its candidate nodes.
func TestAmbiguousReferenceGroupDroppedWithAccess(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("both")
	svc.assign(f, 1, "db", `MainDb(?)`)
	svc.call(f, 2, `db.query(C.users, q)`)
	svc.call(f, 3, `log(C.users)`)
	wantRows(t, recognise(t, 5, svc),
		"svc/app.py:2 from=both read extracted "+users,
	)
}

// Hops do not pass through an excluded class.
func TestHopsStopAtExcludedCallers(t *testing.T) {
	db, edges := hopChain(t)
	local := pyFile(t, "pkg/local.py", "pkg.local")
	local.class("LocalCache", "")
	lm := local.method("LocalCache", "warm")
	local.call(lm, 5, `db.find(x)`)
	svc := svcFile(t)
	f := svc.fn("handler")
	svc.call(f, 7, `cache.warm()`)
	edges = []resolve.Edge{callEdge(local.scip(lm), db.scip(1)), callEdge(svc.scip(f), local.scip(lm))}
	fr := files(db, local, svc)
	wantRows(t, rows(fr, Recognise(fr, edges, compileT(t, testDecl(), 5))),
		"pkg/db.py:10 from=MainDb.find read extracted "+users,
	)
}

// A call cycle neither loops nor gives the helper an inferred copy of its own access.
func TestHopsCycle(t *testing.T) {
	db, edges := hopChain(t)
	db.call(1, 11, `self.p1(x)`)
	edges = []resolve.Edge{edges[0], callEdge(db.scip(1), db.scip(2))} // find <-> p1
	fr := files(db)
	wantRows(t, rows(fr, Recognise(fr, edges, compileT(t, testDecl(), 5))),
		"pkg/db.py:10 from=MainDb.find read extracted "+users,
		"pkg/db.py:20 from=MainDb.p1 read inferred "+users+" via=MainDb.find hops=1",
	)
}

// A literal passed to a declared access-method name counts only when the
// receiver is bound to an access class: on any other object it records
// nothing (I1).
func TestLiteralToAccessMethodNeedsBoundReceiver(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("unrelated")
	svc.call(f, 1, `cache.merge("session-key", value)`) // cache is a parameter
	svc.assign(f, 2, "client", `bigquery.Client()`).call(f, 2, `bigquery.Client()`)
	svc.call(f, 3, `client.upsert(row, "SELECT 1")`) // bound to a non-access class
	g := svc.fn("bound")
	svc.assign(g, 10, "db", `MainDb(?)`)
	svc.call(g, 11, `db.query("orders", q)`)
	db := pyFile(t, "pkg/db.py", "pkg.db")
	db.class("MainDb", "")
	m := db.method("MainDb", "raw")
	db.call(m, 20, `self.upsert(x, "orders")`)
	wantRows(t, recognise(t, 5, db, svc),
		"pkg/db.py:20 from=MainDb.raw write extracted cosmos/main/orders",
		"svc/app.py:11 from=bound read extracted cosmos/main/orders",
	)
}

// A literal given to a getter bound only by its name is ambiguous over the
// kind's databases, even when one declared class has that getter (I1).
func TestLiteralNameBoundGetterIsAmbiguous(t *testing.T) {
	cs := csFile(t, "Svc/Raw.cs", "Acme.Svc").imp("", "Acme.Data", "")
	cs.class("Raw", "")
	m := cs.method("Raw", "Read")
	cs.call(m, 5, `records.containers("Users").ReadItemAsync(id, pk)`) // a field: bound by getter name
	cs.call(m, 5, `records.containers("Users")`)
	m2 := cs.method("Raw", "ReadNamed")
	cs.call(m2, 6, `records.containers(Names.Users).ReadItemAsync(id, pk)`)
	cs.call(m2, 6, `records.containers(Names.Users)`)
	wantRows(t, recognise(t, 5, cs),
		"Svc/Raw.cs:5 from=Raw.Read read ambiguous cosmos/archive/Users cands=archive,main",
		"Svc/Raw.cs:5 from=Raw.Read read ambiguous cosmos/main/Users cands=archive,main",
		"Svc/Raw.cs:6 from=Raw.ReadNamed read extracted cosmos/main/Acme.Data.Names#Users",
	)
}

// One access per (source, node, direction): extracted over ambiguous over
// inferred, then the smallest line (I4).
func TestDedupeRanksExtractedOverAmbiguous(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("both")
	svc.call(f, 11, `other.query(C.users, q)`) // unbound: ambiguous over main and archive
	svc.assign(f, 12, "db", `MainDb(?)`)
	svc.call(f, 13, `db.query(C.users, q)`)
	wantRows(t, recognise(t, 5, svc),
		"svc/app.py:11 from=both read ambiguous cosmos/archive/pkg.catalog.C#users cands=archive,main",
		"svc/app.py:13 from=both read extracted "+users,
	)
	for _, c := range []struct {
		a, b Access
		want bool
	}{
		{Access{Class: ClassExtracted, Line: 9}, Access{Class: ClassAmbiguous, Line: 1}, true},
		{Access{Class: ClassAmbiguous, Line: 9}, Access{Class: ClassInferred, Line: 1, Hops: 1}, true},
		{Access{Class: ClassAmbiguous, Line: 1}, Access{Class: ClassExtracted, Line: 9}, false},
		{Access{Class: ClassExtracted, Line: 1}, Access{Class: ClassExtracted, Line: 2}, true},
		{Access{Class: ClassInferred, Line: 1, Hops: 2}, Access{Class: ClassInferred, Line: 1, Hops: 1}, false},
	} {
		if got := Preferred(c.a, c.b); got != c.want {
			t.Errorf("Preferred(%+v, %+v) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// A Python enum member read through `.value` is that member (I5).
func TestPythonEnumValueIsTheMember(t *testing.T) {
	svc := svcFile(t)
	f := svc.fn("byValue")
	svc.assign(f, 1, "db", `MainDb(?)`)
	svc.call(f, 2, `db.query(C.users.value, q)`)
	svc.call(f, 3, `log(C.groups.value)`)
	svc.call(f, 4, `log(C.groups.name)`) // the member's name, not its stored value
	wantRows(t, recognise(t, 5, svc),
		"svc/app.py:2 from=byValue read extracted "+users,
		"svc/app.py:3 from=byValue reference ambiguous cosmos/archive/pkg.catalog.C#groups cands=archive,main",
		"svc/app.py:3 from=byValue reference ambiguous "+groups+" cands=archive,main",
	)
}
