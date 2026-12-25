package resolve

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// ---- builders for outbound facts ---------------------------------------------

func (b *fb) callAt(from, line int, qual, name string) *fb {
	return b.ref(syntax.Reference{Kind: syntax.RefCall, FromSymbol: from, Qualifier: qual, Name: name, Line: line})
}

func (b *fb) newAt(from, line int, qual, name string) *fb {
	return b.ref(syntax.Reference{Kind: syntax.RefCall, FromSymbol: from, Qualifier: qual, Name: name, IsConstructor: true, Line: line})
}

func (b *fb) impAt(line int, name, imported, member string) *fb {
	return b.ref(syntax.Reference{Kind: syntax.RefImport, FromSymbol: -1, Name: name, Imported: imported, Member: member, Line: line})
}

func (b *fb) staticImp(imported string) *fb {
	return b.ref(syntax.Reference{Kind: syntax.RefImport, FromSymbol: -1, Imported: imported, Static: true})
}

func (b *fb) globalImp(imported string) *fb {
	return b.ref(syntax.Reference{Kind: syntax.RefImport, FromSymbol: -1, Imported: imported, Global: true})
}

func (b *fb) nestedImp(line int, name, imported, member string) *fb {
	return b.ref(syntax.Reference{Kind: syntax.RefImport, FromSymbol: -1, Name: name, Imported: imported, Member: member, Nested: true, Line: line})
}

// callFact records the Call fact of a call site (the receiver chain the
// extractor keeps even when the reference's Qualifier is "").
func (b *fb) callFact(from, line int, recv *syntax.Expr, name string) *fb {
	b.r.Calls = append(b.r.Calls, syntax.Call{FromSymbol: from, Line: line, Expr: syntax.Expr{Kind: syntax.ExprCall, Text: name, Recv: recv}})
	return b
}

func (b *fb) assign(from, line int, target string, v syntax.Expr) *fb {
	b.r.Assigns = append(b.r.Assigns, syntax.Assign{FromSymbol: from, Line: line, Target: target, Value: v})
	return b
}

// local records a binding that is no `name = expr` assignment: a
// parameter, a loop, with, catch or pattern variable.
func (b *fb) local(from, line int, name string) *fb {
	b.r.Locals = append(b.r.Locals, syntax.Local{FromSymbol: from, Name: name, Line: line})
	return b
}

// declared records a declaration that binds no value of its own (C# `T
// x;` or `var x = v;`, Python `x: T`), with a Python union annotation's
// members.
func (b *fb) declared(from, line int, name string, union ...string) *fb {
	b.r.Locals = append(b.r.Locals, syntax.Local{FromSymbol: from, Name: name, Line: line, Declared: true, Union: union})
	return b
}

// field records a binding of a field of the type that symbol from belongs
// to (or is): a value, a union annotation, or both.
func (b *fb) field(from, line int, name string, v *syntax.Expr, union ...string) *fb {
	b.r.Fields = append(b.r.Fields, syntax.Field{FromSymbol: from, Name: name, Line: line, Value: v, Union: union})
	return b
}

func ptr(e syntax.Expr) *syntax.Expr { return &e }

// bounded sets an expected row's BoundTypes.
func bounded(o Outbound, n int) Outbound {
	o.BoundTypes = n
	return o
}

func (b *fb) typedAssign(from, line int, target, typ string, v syntax.Expr) *fb {
	b.r.Assigns = append(b.r.Assigns, syntax.Assign{FromSymbol: from, Line: line, Target: target, Type: typ, Value: v})
	return b
}

// chainE builds a name/attr receiver chain from "a.b.c".
func chainE(dotted string) *syntax.Expr {
	segs := strings.Split(dotted, ".")
	e := &syntax.Expr{Kind: syntax.ExprName, Text: segs[0]}
	for _, s := range segs[1:] {
		e = &syntax.Expr{Kind: syntax.ExprAttr, Text: s, Recv: e}
	}
	return e
}

// callE is a call value `recv.text(...)` (Python `T(...)` when capitalised).
func callE(recv, text string) syntax.Expr {
	e := syntax.Expr{Kind: syntax.ExprCall, Text: text}
	if recv != "" {
		e.Recv = chainE(recv)
	}
	return e
}

// condE is a conditional value `a if c else b` / `c ? a : b`.
func condE(a, b syntax.Expr) syntax.Expr {
	return syntax.Expr{Kind: syntax.ExprCond, Args: []syntax.Expr{a, b}}
}

var nullE = syntax.Expr{Kind: syntax.ExprNull}

// newE is a C# object creation `new recv.text(...)`; text "" is a
// target-typed `new(...)`.
func newE(recv, text string) syntax.Expr {
	e := callE(recv, text)
	e.New = true
	return e
}

// links runs ResolveLinks, checks its edges against Resolve and returns the
// outbound calls and re-exports.
func links(t *testing.T, bs ...*fb) ([]Edge, []Outbound, []Reexport) {
	t.Helper()
	fs := files(bs...)
	edges, out, re, _ := ResolveLinks(fs, 5)
	if want, _ := Resolve(fs, 5); !reflect.DeepEqual(edges, want) {
		t.Fatalf("ResolveLinks edges differ from Resolve:\n got  %+v\n want %+v", edges, want)
	}
	return edges, out, re
}

func ob(b *fb, src int, name string, line int, mode string, local int, targets ...string) Outbound {
	o := Outbound{Language: b.r.Language, File: b.r.Path, Name: name, Line: line, Mode: mode, Targets: targets, LocalCandidates: local}
	if src >= 0 {
		o.SourceScip = b.scip(src)
	}
	return o
}

func wantOutbound(t *testing.T, got []Outbound, want ...Outbound) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		var g, w strings.Builder
		for _, o := range got {
			g.WriteString("\n  " + fmtOutbound(o))
		}
		for _, o := range want {
			w.WriteString("\n  " + fmtOutbound(o))
		}
		t.Fatalf("outbound calls:\n got:%s\n want:%s", g.String(), w.String())
	}
}

func fmtOutbound(o Outbound) string {
	return strings.Join([]string{o.Language, o.File, itoa(o.Line), o.SourceScip, o.Name, o.Mode,
		"[" + strings.Join(o.Targets, " ") + "]", "local=" + itoa(o.LocalCandidates), "bound=" + itoa(o.BoundTypes), "declared=" + map[bool]string{true: "yes", false: "no"}[o.Declared]}, " | ")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var d []byte
	for ; n > 0; n /= 10 {
		d = append([]byte{byte('0' + n%10)}, d...)
	}
	if neg {
		d = append([]byte{'-'}, d...)
	}
	return string(d)
}

const (
	Q = ModeQualified
	M = ModeMember
)

// ---- Python: names bound by imports -----------------------------------------

func TestOutboundPythonImportBinding(t *testing.T) {
	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("find_user_by_email", "shop_lib.db", "find_user_by_email")
	f.imp("lookup", "shop_lib", "find_user_by_email") // from shop_lib import find_user_by_email as lookup
	f.imp("MainDb", "shop_lib.db", "MainDb")
	f.imp("json", "json", "")
	a := f.def("func", "", "a")
	f.callAt(a, 10, "", "find_user_by_email").
		callAt(a, 11, "", "lookup").
		newAt(a, 12, "", "MainDb"). // a constructor is not a helper call
		callAt(a, 13, "", "len").   // no import binding, no qualifier
		callAt(a, 14, "", "json")   // calling a module binding: nonsense, not outbound

	_, out, _ := links(t, f)
	wantOutbound(t, out,
		ob(f, a, "find_user_by_email", 10, Q, 0, "shop_lib.db:"),
		ob(f, a, "find_user_by_email", 11, Q, 0, "shop_lib:"), // the imported name, not the alias
	)
}

// TestOutboundPythonUnreached: a module no import root reaches is named by its
// path, which says nothing about another member's modules.
func TestOutboundPythonUnreached(t *testing.T) {
	f := py("scripts/run.py", "/.scripts.run", "orders")
	f.imp("h", "/.scripts.gone", "h") // from .gone import h
	a := f.def("func", "", "a")
	f.def("class", "", "Svc")
	m := f.def("method", "Svc", "run")
	f.callAt(a, 10, "", "h").callAt(a, 11, "h", "save_user").
		callAt(m, 14, "self.store", "save").callAt(m, 15, "self.store", "load") // member calls share the file's targets
	_, out, _ := links(t, f)
	wantOutbound(t, out)
}

func TestOutboundPythonQualifiers(t *testing.T) {
	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("shop_db", "shop_lib.db", "")     // import shop_lib.db as shop_db
	f.imp("shop_lib", "shop_lib.db", "")    // import shop_lib.db
	f.imp("db", "shop_lib", "db")           // from shop_lib import db
	f.imp("json", "json", "")               // import json
	f.imp("Store", "shop_lib.db", "MainDb") // from shop_lib.db import MainDb as Store
	a := f.def("func", "", "a")
	f.callAt(a, 20, "shop_db", "find_user_by_email").
		callAt(a, 21, "shop_lib.db.MainDb", "find_user"). // fully qualified through `import shop_lib.db`
		callAt(a, 22, "db", "find_user_by_email").        // db is a submodule or a name of shop_lib
		callAt(a, 23, "json", "dumps").
		callAt(a, 24, "Store", "find_user") // static method of an imported class

	_, out, _ := links(t, f)
	// A name one segment past the bound module may be an object the
	// module binds: a member-mode row over that module goes with the
	// qualified one, used only when the qualified targets name nothing the
	// workspace defines (T026 I-1).
	wantOutbound(t, out,
		ob(f, a, "find_user_by_email", 20, Q, 0, "shop_lib.db:"),
		ob(f, a, "find_user", 21, M, 0, "shop_lib.db.MainDb:*", "shop_lib.db:*"),
		ob(f, a, "find_user", 21, Q, 0, "shop_lib.db.MainDb:", "shop_lib.db:MainDb"),
		ob(f, a, "find_user_by_email", 22, M, 0, "shop_lib.db:*", "shop_lib:*"),
		ob(f, a, "find_user_by_email", 22, Q, 0, "shop_lib.db:", "shop_lib:db"),
		ob(f, a, "dumps", 23, Q, 0, "json:"),
		ob(f, a, "find_user", 24, M, 0, "shop_lib.db.MainDb:*", "shop_lib.db:*"),
		ob(f, a, "find_user", 24, Q, 0, "shop_lib.db.MainDb:", "shop_lib.db:MainDb"),
	)
}

// (T026 I-1) A name imported from another project (`from shop_lib import
// main_db`) may be an object: its call is recorded qualified and, as the
// fallback, in member mode over the module that binds the name, counting
// the project's same-named methods (FR-003). An attribute of it is no way in.
func TestOutboundPythonImportedObject(t *testing.T) {
	cache := py("orders_svc/cache.py", "orders_svc.cache", "orders")
	cache.def("class", "", "InvoiceCache")
	cache.def("method", "InvoiceCache", "list_invoices")
	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("main_db", "shop_lib", "main_db")
	fn := f.def("func", "", "a")
	f.callAt(fn, 10, "main_db", "find_user").
		callAt(fn, 11, "main_db", "list_invoices").
		callAt(fn, 12, "main_db.inner", "find_user")

	_, out, _ := links(t, cache, f)
	wantOutbound(t, out,
		ob(f, fn, "find_user", 10, M, 0, "shop_lib.main_db:*", "shop_lib:*"),
		ob(f, fn, "find_user", 10, Q, 0, "shop_lib.main_db:", "shop_lib:main_db"),
		ob(f, fn, "list_invoices", 11, M, 1, "shop_lib.main_db:*", "shop_lib:*"),
		ob(f, fn, "list_invoices", 11, Q, 0, "shop_lib.main_db:", "shop_lib:main_db"),
		ob(f, fn, "find_user", 12, Q, 0, "shop_lib.main_db.inner:", "shop_lib.main_db:inner", "shop_lib:main_db.inner"),
	)
}

// (T026 I-2) A parameter, loop, with or catch variable is the function's
// own name: it shadows a module-level name, a field or an import, so the
// call is no way in (spec 005 types it).
func TestOutboundLocalBindingsShadow(t *testing.T) {
	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("MainDb", "shop_lib.db", "MainDb")
	f.imp("shop_db", "shop_lib.db", "")
	f.assign(-1, 2, "shared", callE("", "connect"))
	fn := f.def("func", "", "a")
	f.local(fn, 9, "shared"). // def a(shared): ...
					local(fn, 9, "shop_db").
					callAt(fn, 10, "shared", "find_user").
					callAt(fn, 11, "shop_db", "find_user_by_email").
					callAt(fn, 12, "shared.inner", "find_user")
	g := f.def("func", "", "b")
	f.local(g, 20, "shared"). // for shared in stores: ...
					callAt(g, 21, "shared", "find_user").
					callAt(g, 22, "MainDb", "find_user") // still the import

	c := cs("Svc.cs", "Billing", "billing")
	c.imp("", "Records.Users", "")
	c.def("class", "", "Svc")
	c.def("field", "Svc", "users")
	m := c.def("method", "Svc", "Set")
	c.local(m, 5, "users"). // Set(UserStore users)
				callAt(m, 6, "users", "SaveUser")
	n := c.def("method", "Svc", "Each")
	c.local(n, 9, "users"). // foreach (var users in all)
				callAt(n, 10, "users", "SaveUser")
	o := c.def("method", "Svc", "Field")
	c.callAt(o, 13, "users", "SaveUser") // the field
	r := c.def("method", "Svc", "Reset")
	c.callAt(r, 16, "users", "SaveUser"). // the field, which the method then sets:
						assign(r, 17, "users", callE("", "Make")) // `users = Make();` is no declaration

	_, out, _ := links(t, f, c)
	wantOutbound(t, out,
		ob(c, o, "SaveUser", 13, M, 0, "Records.Users:*"),
		ob(c, r, "SaveUser", 16, M, 0, "Records.Users:*"),
		ob(f, g, "find_user", 22, M, 0, "shop_lib.db.MainDb:*", "shop_lib.db:*"),
		ob(f, g, "find_user", 22, Q, 0, "shop_lib.db.MainDb:", "shop_lib.db:MainDb"),
	)
}

func TestOutboundPythonInProjectNeverOutbound(t *testing.T) {
	util := py("orders_svc/util.py", "orders_svc.util", "orders")
	helper := util.def("func", "", "helper")

	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("helper", "orders_svc.util", "helper")
	f.imp("missing", "orders_svc.util", "missing")
	f.imp("u", "orders_svc.util", "")
	f.imp("pkg", "orders_svc", "") // a package of the project with no symbols of its own
	a := f.def("func", "", "a")
	f.callAt(a, 5, "", "helper"). // resolved in the project
					callAt(a, 6, "", "missing"). // module of the project: a miss, not external
					callAt(a, 7, "u", "gone").   // same
					callAt(a, 8, "pkg", "gone"). // a package prefix of the project's modules
					callAt(a, 9, "", "compute")  // unbound bare name

	edges, out, _ := links(t, util, f)
	wantInferred(t, edges, f.scip(a), "calls", util.scip(helper), "import")
	wantOutbound(t, out)
}

// ---- C#: usings, aliases, using static, global using ---------------------------

func billingConsumer() (*fb, *fb, int) {
	g := cs("GlobalUsings.cs", "", "billing")
	g.globalImp("Records.Invoices")

	f := cs("Users/StoreConsumer.cs", "Billing.Users", "billing")
	f.imp("", "Records.Users", "")
	f.imp("", "System", "")
	f.imp("Ledger", "Records.Invoices.InvoiceLedger", "")
	f.staticImp("Records.Users.UserStore")
	f.def("class", "", "StoreConsumer")
	f.def("field", "StoreConsumer", "users")
	f.def("property", "StoreConsumer", "Store")
	run := f.def("method", "StoreConsumer", "Run")
	return g, f, run
}

func TestOutboundCSharpQualified(t *testing.T) {
	g, f, run := billingConsumer()
	f.callAt(run, 10, "UserStore", "FindByEmail"). // Type.Method: one target per using, global included
							callAt(run, 11, "", "FindByEmail"). // bare call: using static
							callAt(run, 12, "Ledger", "ArchiveInvoice").
							callAt(run, 13, "string", "Join"). // builtin type: never outbound
							callAt(run, 14, "", "FindInvoice").
							callFact(run, 14, chainE("Records.Invoices.InvoiceLedger"), "FindInvoice"). // fully qualified
							callAt(run, 15, "this", "Missing")                                          // this: the class's own business

	_, out, _ := links(t, g, f)
	wantOutbound(t, out,
		ob(f, run, "FindByEmail", 10, Q, 0, "Records.Invoices:UserStore", "Records.Users:UserStore", "System:UserStore"),
		ob(f, run, "FindByEmail", 11, Q, 0, "Records.Users:UserStore", "Records:Users.UserStore"),
		ob(f, run, "ArchiveInvoice", 12, Q, 0, "Records.Invoices:InvoiceLedger", "Records:Invoices.InvoiceLedger"),
		ob(f, run, "FindInvoice", 14, Q, 0, "Records.Invoices:InvoiceLedger", "Records:Invoices.InvoiceLedger"),
	)
}

func TestOutboundCSharpBareCallNeedsUsingStatic(t *testing.T) {
	f := cs("Svc.cs", "Billing", "billing")
	f.imp("", "Records.Users", "")
	f.def("class", "", "Svc")
	run := f.def("method", "Svc", "Run")
	own := f.def("method", "Svc", "Own")
	f.callAt(run, 5, "", "FindByEmail").callAt(run, 6, "", "Own")

	edges, out, _ := links(t, f)
	wantInferred(t, edges, f.scip(run), "calls", f.scip(own), "class")
	wantOutbound(t, out)
}

func TestOutboundCSharpMemberMode(t *testing.T) {
	g, f, run := billingConsumer()
	data := cs("Data/Cache.cs", "Billing.Data", "billing")
	data.def("class", "", "Cache")
	f.imp("", "Billing.Data", "")           // a namespace of the project: open, so a member target too (M-1)
	f.callAt(run, 20, "users", "SaveUser"). // a field (this.users)
						callAt(run, 21, "Store", "SaveUser"). // a capitalised property is still a variable
						callAt(run, 22, "", "SaveUser").
						callFact(run, 22, chainE("this.users"), "SaveUser").
						callAt(run, 23, "store", "SaveCopy").          // a parameter: spec 005 types it
						assign(run, 24, "found", callE("", "Lookup")). // a local without a constructor ...
						callAt(run, 25, "found", "SaveUser").          // ... is spec 005's too
						callAt(run, 26, "users.Inner", "SaveUser").    // an attribute of a field
						callAt(run, 27, "this.users.Inner", "SaveUser")

	_, out, _ := links(t, g, f, data)
	targets := []string{"Billing.Data:*", "Records.Invoices:*", "Records.Users:*", "System:*"}
	wantOutbound(t, out,
		ob(f, run, "SaveUser", 20, M, 0, targets...),
		ob(f, run, "SaveUser", 21, M, 0, targets...),
		ob(f, run, "SaveUser", 22, M, 0, targets...),
	)
}

func TestOutboundCSharpInProjectType(t *testing.T) {
	repo := cs("Repo.cs", "Billing.Data", "billing")
	repo.def("class", "", "Repo")
	create := repo.def("method", "Repo", "Create")

	f := cs("Svc.cs", "Billing.Web", "billing")
	f.imp("", "Billing.Data", "")
	f.imp("", "Records.Users", "")
	f.def("class", "", "Svc")
	run := f.def("method", "Svc", "Run")
	f.callAt(run, 5, "Repo", "Create").
		callAt(run, 6, "Repo", "Destroy"). // known type without the member
		callAt(run, 7, "", "Create").
		callFact(run, 7, chainE("Billing.Data.Repo"), "Create")

	edges, out, _ := links(t, repo, f)
	wantInferred(t, edges, f.scip(run), "calls", repo.scip(create), "import")
	wantOutbound(t, out)
}

func TestOutboundGlobalUsingFromFileWithoutProjectKeyOnCaller(t *testing.T) {
	// The caller file carries no FileResult.Project: its symbols give it.
	g, f, run := billingConsumer()
	f.r.Project = ""
	f.callAt(run, 30, "InvoiceLedger", "FindInvoice")
	_, out, _ := links(t, g, f)
	wantOutbound(t, out,
		ob(f, run, "FindInvoice", 30, Q, 0, "Records.Invoices:InvoiceLedger", "Records.Users:InvoiceLedger", "System:InvoiceLedger"))
}

// ---- constructor locals (way 3) ------------------------------------------------

func TestOutboundPythonConstructorLocals(t *testing.T) {
	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("MainDb", "shop_lib.db", "MainDb")
	f.imp("shop_db", "shop_lib.db", "")
	f.def("class", "", "Local")
	f.def("method", "Local", "run")
	f.assign(-1, 2, "DB", callE("", "MainDb")) // module level
	fn := f.def("func", "", "store_user")
	f.assign(fn, 30, "db", callE("", "MainDb")).callAt(fn, 31, "db", "save_user").
		assign(fn, 32, "q", callE("shop_db", "MainDb")).callAt(fn, 33, "q", "find_user").
		assign(fn, 34, "r", callE("", "make_db")).callAt(fn, 35, "r", "find_user").      // a factory: a local without a type (spec 005)
		assign(fn, 36, "l", callE("", "Local")).callAt(fn, 37, "l", "flush").            // an in-project class
		callAt(fn, 38, "DB", "find_user").                                               // file scope
		callAt(fn, 39, "late", "find_user").assign(fn, 40, "late", callE("", "MainDb")). // assigned after the call (a loop): its one type (T027)
		callAt(fn, 41, "SHARED", "find_user").                                           // a module-level name: way 5
		callAt(fn, 42, "OTHER", "find_user").assign(fn, 43, "OTHER", callE("", "x"))     // a local shadows the module-level name
	f.assign(-1, 3, "SHARED", callE("", "connect")).assign(-1, 4, "OTHER", callE("", "connect"))

	_, out, _ := links(t, f)
	member := []string{"shop_lib.db.MainDb:*", "shop_lib.db:*"}
	wantOutbound(t, out,
		ob(f, fn, "save_user", 31, Q, 0, "shop_lib.db:MainDb"),
		ob(f, fn, "find_user", 33, Q, 0, "shop_lib.db:MainDb"),
		ob(f, fn, "find_user", 38, Q, 0, "shop_lib.db:MainDb"),
		ob(f, fn, "find_user", 39, Q, 0, "shop_lib.db:MainDb"),
		ob(f, fn, "find_user", 41, M, 0, member...),
	)
}

func TestOutboundCSharpConstructorLocals(t *testing.T) {
	f := cs("Svc.cs", "Billing", "billing")
	f.imp("", "Records.Users", "")
	f.def("class", "", "Local")
	f.def("class", "", "Svc")
	m := f.def("method", "Svc", "M")
	// Each `var x = ...;` is a declaration (a declared Local) and its Assign.
	for _, d := range []struct {
		line int
		name string
	}{{20, "store"}, {22, "s2"}, {24, "s3"}, {26, "s4"}, {28, "l"}} {
		f.declared(m, d.line, d.name)
	}
	f.assign(m, 20, "store", newE("", "UserStore")).callAt(m, 21, "store", "SaveUser").
		typedAssign(m, 22, "s2", "UserStore", newE("", "")).callAt(m, 23, "s2", "FindUser"). // UserStore s2 = new();
		assign(m, 24, "s3", newE("Records.Users", "UserStore")).callAt(m, 25, "s3", "FindUser").
		assign(m, 26, "s4", callE("", "GetStore")).callAt(m, 27, "s4", "SaveUser"). // not a constructor: spec 005
		assign(m, 28, "l", newE("", "Local")).callAt(m, 29, "l", "Run")             // in-project type

	_, out, _ := links(t, f)
	wantOutbound(t, out,
		ob(f, m, "SaveUser", 21, Q, 0, "Records.Users:UserStore"),
		ob(f, m, "FindUser", 23, Q, 0, "Records.Users:UserStore"),
		ob(f, m, "FindUser", 25, Q, 0, "Records.Users:UserStore", "Records:Users.UserStore"),
	)
}

// (T027) A receiver bound to more than one type gets one target per type:
// every binding of the name in the function (or, for a module-level name,
// at module level) counts, wherever it sits, and None binds no type. Any
// binding without a constructor type (a parameter, a factory call), a type
// that names no library type, or an annotation alone leaves the receiver
// without a type (spec 005): never a link on part of its types (FR-002).
func TestOutboundPythonBindingTypes(t *testing.T) {
	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("GroupStore", "shop_lib.groups", "GroupStore")
	f.imp("ArchivedGroupStore", "shop_lib.groups", "ArchivedGroupStore")
	f.imp("MainDb", "shop_lib.db", "MainDb")
	f.def("class", "", "Local")
	group, archived, main := callE("", "GroupStore"), callE("", "ArchivedGroupStore"), callE("", "MainDb")
	f.assign(-1, 2, "DB", condE(group, archived)).
		assign(-1, 3, "ONE", group).declared(-1, 3, "ONE", "GroupStore", "ArchivedGroupStore").
		assign(-1, 4, "MIXED", group).assign(-1, 5, "MIXED", callE("", "connect"))
	fn := f.def("func", "", "totals")
	f.local(fn, 9, "p").
		assign(fn, 10, "a", condE(group, archived)).callAt(fn, 11, "a", "group_count").                                          // a conditional constructor
		assign(fn, 12, "b", group).assign(fn, 13, "b", archived).callAt(fn, 14, "b", "group_count").                             // reassigned
		assign(fn, 15, "c", group).callAt(fn, 16, "c", "group_count").assign(fn, 17, "c", archived).                             // reassigned after the call (a loop)
		declared(fn, 18, "d", "GroupStore", "ArchivedGroupStore").assign(fn, 18, "d", group).callAt(fn, 19, "d", "group_count"). // a union annotation
		assign(fn, 20, "e", nullE).assign(fn, 21, "e", main).callAt(fn, 22, "e", "find_user").                                   // None binds no type
		assign(fn, 23, "p", main).callAt(fn, 24, "p", "find_user").                                                              // a parameter keeps its unknown value
		assign(fn, 25, "g", main).assign(fn, 26, "g", callE("", "make")).callAt(fn, 27, "g", "find_user").                       // a factory
		assign(fn, 28, "h", condE(main, callE("", "Local"))).callAt(fn, 29, "h", "find_user").                                   // the project's own type
		declared(fn, 30, "u", "GroupStore", "list[GroupStore]").assign(fn, 30, "u", group).callAt(fn, 31, "u", "group_count").   // no type name
		declared(fn, 32, "v", "GroupStore", "ArchivedGroupStore").callAt(fn, 33, "v", "group_count").                            // an annotation alone bounds it
		assign(fn, 34, "w", condE(main, condE(main, nullE))).callAt(fn, 35, "w", "find_user").                                   // one type
		callAt(fn, 36, "DB", "group_count").
		callAt(fn, 37, "ONE", "group_count").
		callAt(fn, 38, "MIXED", "group_count") // way 5: a module-level name without a type

	_, out, _ := links(t, f)
	both := []string{"shop_lib.groups:ArchivedGroupStore", "shop_lib.groups:GroupStore"}
	member := []string{"shop_lib.db.MainDb:*", "shop_lib.db:*", "shop_lib.groups.ArchivedGroupStore:*", "shop_lib.groups.GroupStore:*", "shop_lib.groups:*"}
	wantOutbound(t, out,
		bounded(ob(f, fn, "group_count", 11, Q, 0, both...), 2),
		bounded(ob(f, fn, "group_count", 14, Q, 0, both...), 2),
		bounded(ob(f, fn, "group_count", 16, Q, 0, both...), 2),
		bounded(ob(f, fn, "group_count", 19, Q, 0, both...), 2),
		ob(f, fn, "find_user", 22, Q, 0, "shop_lib.db:MainDb"),
		bounded(ob(f, fn, "find_user", 29, Q, 0, "shop_lib.db:MainDb"), 2), // the project's own type is a candidate too
		bounded(ob(f, fn, "group_count", 33, Q, 0, both...), 2),
		ob(f, fn, "find_user", 35, Q, 0, "shop_lib.db:MainDb"),
		bounded(ob(f, fn, "group_count", 36, Q, 0, both...), 2),
		bounded(ob(f, fn, "group_count", 37, Q, 0, both...), 2),
		bounded(ob(f, fn, "group_count", 38, M, 0, member...), 2), // GroupStore or an unknown value
	)
}

// (T027) C#: a conditional `c ? new A() : new B()` and a reassignment give
// one target per type; null binds no type; the declared type of `IX x = new
// A()` is not what x holds. A parameter keeps its unknown value; a field
// whose every binding across the type is a constructor is pinned to it as
// a local is (I-1).
func TestOutboundCSharpBindingTypes(t *testing.T) {
	f := cs("Svc.cs", "Billing", "billing")
	f.imp("", "Records.Users", "")
	f.def("class", "", "Svc")
	f.def("field", "Svc", "cache")
	m := f.def("method", "Svc", "M")
	f.local(m, 9, "p").
		declared(m, 10, "a").assign(m, 10, "a", condE(newE("", "UserStore"), newE("", "InvoiceArchive"))).callAt(m, 11, "a", "CountAll").
		declared(m, 12, "b").typedAssign(m, 12, "b", "IRecordCounter", newE("", "UserStore")).assign(m, 13, "b", newE("", "InvoiceArchive")).callAt(m, 14, "b", "CountAll").
		declared(m, 15, "c").typedAssign(m, 15, "c", "UserStore", condE(newE("", ""), nullE)).callAt(m, 16, "c", "SaveUser").
		assign(m, 17, "p", newE("", "UserStore")).callAt(m, 18, "p", "SaveUser").
		declared(m, 19, "d").assign(m, 20, "d", newE("", "UserStore")).callAt(m, 21, "d", "SaveUser").
		assign(m, 22, "cache", newE("", "UserStore")).callAt(m, 23, "cache", "SaveUser")

	_, out, _ := links(t, f)
	wantOutbound(t, out,
		bounded(ob(f, m, "CountAll", 11, Q, 0, "Records.Users:InvoiceArchive", "Records.Users:UserStore"), 2),
		bounded(ob(f, m, "CountAll", 14, Q, 0, "Records.Users:InvoiceArchive", "Records.Users:UserStore"), 2),
		ob(f, m, "SaveUser", 16, Q, 0, "Records.Users:UserStore"),
		ob(f, m, "SaveUser", 21, Q, 0, "Records.Users:UserStore"),
		ob(f, m, "SaveUser", 23, Q, 0, "Records.Users:UserStore"),
	)
}

// (T027 fix round 1) The types a receiver's bindings give it block a link
// (BoundTypes): a module-level name bound in branches, a `self.x` field
// with a union annotation or assigned different types across the class
// (its bases included), a name imported from the project's own module that
// binds two types. Bindings that all have a known type make a qualified
// row over every type (I-1); one known type plus an unknown value keeps
// member mode and counts two; an unknown value alone counts nothing.
func TestOutboundWay5BoundTypes(t *testing.T) {
	deps := py("orders_svc/deps.py", "orders_svc.deps", "orders")
	deps.imp("GroupStore", "shop_lib.groups", "GroupStore")
	deps.imp("ArchivedGroupStore", "shop_lib.groups", "ArchivedGroupStore")
	group, archived, store := callE("", "GroupStore"), callE("", "ArchivedGroupStore"), *chainE("store")
	deps.def("func", "", "unused")
	deps.assign(-1, 3, "either", group).assign(-1, 5, "either", archived). // if c: ... else: ...
										assign(-1, 6, "single", connectE())

	f := py("orders_svc/svc.py", "orders_svc.svc", "orders")
	f.imp("GroupStore", "shop_lib.groups", "GroupStore")
	f.imp("ArchivedGroupStore", "shop_lib.groups", "ArchivedGroupStore")
	f.imp("either", "orders_svc.deps", "either")
	f.imp("single", "orders_svc.deps", "single")
	f.assign(-1, 2, "DB", group).assign(-1, 4, "DB", archived). // branches at module level
									assign(-1, 5, "MIXED", group).assign(-1, 6, "MIXED", connectE())
	base := f.def("class", "", "Base")
	initB := f.def("method", "Base", "__init__")
	f.field(initB, 9, "inherited", ptr(group))
	svc := f.def("class", "", "Svc")
	f.base(svc, "", "Base")
	f.field(svc, 11, "annotated", nil, "GroupStore", "ArchivedGroupStore") // annotated: GroupStore | ArchivedGroupStore
	initS := f.def("method", "Svc", "__init__")
	f.local(initS, 12, "store").
		field(initS, 13, "annotated", ptr(store)). // bounded by the annotation
		field(initS, 14, "reassigned", ptr(group)).
		field(initS, 15, "given", ptr(store)).
		field(initS, 16, "inherited", ptr(archived)).
		field(initS, 17, "partly", ptr(store))
	reset := f.def("method", "Svc", "reset")
	f.field(reset, 20, "reassigned", ptr(archived)).
		field(reset, 21, "partly", ptr(group))
	run := f.def("method", "Svc", "run")
	f.callAt(run, 30, "DB", "group_count").
		callAt(run, 31, "MIXED", "group_count").
		callAt(run, 32, "self.annotated", "group_count").
		callAt(run, 33, "self.reassigned", "group_count").
		callAt(run, 34, "self.given", "group_count").
		callAt(run, 35, "self.inherited", "group_count").
		callAt(run, 36, "self.partly", "group_count").
		callAt(run, 37, "either", "group_count").
		callAt(run, 38, "single", "group_count")
	_ = base

	_, out, _ := links(t, deps, f)
	both := []string{"shop_lib.groups:ArchivedGroupStore", "shop_lib.groups:GroupStore"}
	member := []string{"shop_lib.groups.ArchivedGroupStore:*", "shop_lib.groups.GroupStore:*", "shop_lib.groups:*"}
	wantOutbound(t, out,
		bounded(ob(f, run, "group_count", 30, Q, 0, both...), 2),
		bounded(ob(f, run, "group_count", 31, M, 0, member...), 2),
		bounded(ob(f, run, "group_count", 32, Q, 0, both...), 2),
		bounded(ob(f, run, "group_count", 33, Q, 0, both...), 2),
		ob(f, run, "group_count", 34, M, 0, member...),
		bounded(ob(f, run, "group_count", 35, Q, 0, both...), 2),
		bounded(ob(f, run, "group_count", 36, M, 0, member...), 2),
		bounded(ob(f, run, "group_count", 37, Q, 0, both...), 2),
		ob(f, run, "group_count", 38, M, 0, member...),
	)
}

func connectE() syntax.Expr { return callE("", "connect") }

// (T027 fix round 1) C#: a field initialised with one type and set to
// another in a member, through this.x or its bare name, blocks a link; a
// name that is neither a local nor a field but is assigned in the method
// has no type at all.
func TestOutboundCSharpFieldBoundTypes(t *testing.T) {
	f := cs("Svc.cs", "Billing", "billing")
	f.imp("", "Records.Users", "")
	f.def("class", "", "Svc")
	counter := f.def("field", "Svc", "counter")
	f.field(counter, 3, "counter", ptr(newE("", "UserStore")))
	f.def("field", "Svc", "users")
	m := f.def("method", "Svc", "Reset")
	f.field(m, 5, "counter", ptr(newE("", "InvoiceArchive"))).
		callAt(m, 6, "this.counter", "CountAll").
		callAt(m, 7, "counter", "CountAll").
		callAt(m, 8, "users", "SaveUser").
		callAt(m, 9, "stray", "SaveUser").assign(m, 10, "stray", newE("", "UserStore")) // neither a local nor a field

	_, out, _ := links(t, f)
	both := []string{"Records.Users:InvoiceArchive", "Records.Users:UserStore"}
	wantOutbound(t, out,
		bounded(ob(f, m, "CountAll", 6, Q, 0, both...), 2),
		bounded(ob(f, m, "CountAll", 7, Q, 0, both...), 2),
		ob(f, m, "SaveUser", 8, M, 0, "Records.Users:*"),
	)
}

// ---- member mode (way 5) -------------------------------------------------------

func TestOutboundPythonMemberMode(t *testing.T) {
	cache := py("orders_svc/cache.py", "orders_svc.cache", "orders")
	cache.def("class", "", "InvoiceCache")
	listInv := cache.def("method", "InvoiceCache", "list_invoices")

	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("MainDb", "shop_lib.db", "MainDb")
	f.imp("json", "json", "")
	f.imp("*", "shop_lib.api", "")
	f.assign(-1, 2, "source", callE("", "open_source")) // a module-level name
	fn := f.def("func", "", "store_user_with")
	f.callAt(fn, 60, "repo", "save_user"). // a parameter: spec 005 types it
						callAt(fn, 61, "source", "list_invoices"). // also the project's own method: local candidate
						callAt(fn, 62, "self.repo", "save_user").
						callAt(fn, 63, "self.repo.inner", "save_user"). // an attribute of an attribute
						callAt(fn, 64, "repo.inner", "save_user").      // an attribute of a parameter
						assign(fn, 65, "form", callE("", "make_form")).
						callAt(fn, 66, "form", "save_user") // a function-local name without a type

	// The import step finds the project's method: never outbound.
	g := py("orders_svc/report.py", "orders_svc.report", "orders")
	g.imp("InvoiceCache", "orders_svc.cache", "InvoiceCache")
	g.imp("json", "json", "")
	gf := g.def("func", "", "report")
	g.callAt(gf, 5, "source", "list_invoices")

	// Only in-project imports: no external module to look in.
	h := py("orders_svc/inner.py", "orders_svc.inner", "orders")
	h.imp("InvoiceCache", "orders_svc.cache", "InvoiceCache")
	hf := h.def("func", "", "inner")
	h.callAt(hf, 5, "x", "save_user")

	edges, out, _ := links(t, cache, f, g, h)
	// Known limitation (research R2): the project-step edge stays.
	wantInferred(t, edges, f.scip(fn), "calls", cache.scip(listInv), "project")
	wantInferred(t, edges, g.scip(gf), "calls", cache.scip(listInv), "import")
	targets := []string{"json:*", "shop_lib.api:*", "shop_lib.db.MainDb:*", "shop_lib.db:*"}
	wantOutbound(t, out,
		ob(f, fn, "list_invoices", 61, M, 1, targets...),
		ob(f, fn, "save_user", 62, M, 0, targets...),
	)
}

// (T026 a) A name imported from one of the project's own modules that is
// no module of the project (`from orders_svc.deps import db`) is a
// module-level name without a type: member mode, counting the project's
// same-named methods (FR-003), never a call into a submodule `deps.db`.
func TestOutboundPythonOwnModuleName(t *testing.T) {
	deps := py("orders_svc/deps.py", "orders_svc.deps", "orders")
	deps.imp("MainDb", "shop_lib.db", "MainDb")
	deps.def("func", "", "connect")
	deps.assign(-1, 3, "db", callE("", "connect"))

	cache := py("orders_svc/cache.py", "orders_svc.cache", "orders")
	cache.def("class", "", "InvoiceCache")
	cache.def("method", "InvoiceCache", "list_invoices")

	pkg := py("orders_svc/__init__.py", "orders_svc", "orders") // a module file of the project: no member target (M-1)

	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("db", "orders_svc.deps", "db") // from orders_svc.deps import db
	f.imp("deps", "orders_svc", "deps")  // from orders_svc import deps (a module)
	f.imp("d", "orders_svc.deps", "")    // import orders_svc.deps as d
	f.imp("InvoiceCache", "orders_svc.cache", "InvoiceCache")
	f.imp("MainDb", "shop_lib.db", "MainDb")
	fn := f.def("func", "", "a")
	f.callAt(fn, 10, "db", "find_user").
		callAt(fn, 11, "db", "list_invoices"). // also InvoiceCache's: a local candidate
		callAt(fn, 12, "deps.db", "find_user").
		callAt(fn, 13, "d.db", "find_user").
		callAt(fn, 14, "db.inner", "find_user").   // an attribute of a module-level name
		callAt(fn, 15, "InvoiceCache", "missing"). // a class of the project: not outbound
		callAt(fn, 16, "deps", "connect_all")      // a missing function of a project module

	_, out, _ := links(t, pkg, deps, cache, f)
	member := []string{"shop_lib.db.MainDb:*", "shop_lib.db:*"}
	wantOutbound(t, out,
		ob(f, fn, "find_user", 10, M, 0, member...),
		ob(f, fn, "list_invoices", 11, M, 1, member...),
		ob(f, fn, "find_user", 12, M, 0, member...),
		ob(f, fn, "find_user", 13, M, 0, member...),
	)
}

// (T026 b) A qualified call names its module or type: the project's own
// same-named methods, which only the project-wide step finds, are no
// candidates of it (local_candidates is member mode's alone).
func TestOutboundQualifiedNeverCountsLocalCandidates(t *testing.T) {
	cache := py("orders_svc/cache.py", "orders_svc.cache", "orders")
	cache.def("class", "", "InvoiceCache")
	cache.def("method", "InvoiceCache", "list_invoices")
	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("MainDb", "shop_lib.db", "MainDb")
	fn := f.def("func", "", "a")
	f.assign(fn, 30, "db", callE("", "MainDb")).callAt(fn, 31, "db", "list_invoices")

	api := cs("Api/Uptime.cs", "Billing.Api", "billing")
	api.def("class", "", "Uptime")
	api.def("method", "Uptime", "FindByEmail")
	c := cs("Users/Svc.cs", "Billing.Users", "billing")
	c.imp("", "Records.Users", "")
	c.def("class", "", "Svc")
	run := c.def("method", "Svc", "Run")
	c.callAt(run, 5, "UserStore", "FindByEmail")

	_, out, _ := links(t, cache, f, api, c)
	wantOutbound(t, out,
		ob(c, run, "FindByEmail", 5, Q, 0, "Records.Users:UserStore"),
		ob(f, fn, "list_invoices", 31, Q, 0, "shop_lib.db:MainDb"),
	)
}

func TestOutboundModuleLevelCall(t *testing.T) {
	f := py("orders_svc/script.py", "orders_svc.script", "orders")
	f.imp("find_user_by_email", "shop_lib.db", "find_user_by_email")
	f.def("func", "", "unused")
	f.callAt(-1, 9, "", "find_user_by_email")

	edges, out, _ := links(t, f)
	if len(edges) != 0 {
		t.Fatalf("module-level call made edges: %v", edges)
	}
	wantOutbound(t, out, ob(f, -1, "find_user_by_email", 9, Q, 0, "shop_lib.db:"))
}

func TestOutboundOrderIndependent(t *testing.T) {
	g, f, run := billingConsumer()
	f.callAt(run, 10, "UserStore", "FindByEmail").callAt(run, 11, "users", "SaveUser")
	p := py("orders_svc/c.py", "orders_svc.c", "orders")
	p.imp("find", "shop_lib.db", "find")
	pf := p.def("func", "", "a")
	p.callAt(pf, 3, "", "find")

	_, first, _ := links(t, g, f, p)
	_, second, _ := links(t, p, f, g)
	if !reflect.DeepEqual(first, second) || len(first) != 3 {
		t.Fatalf("outbound depends on file order or is incomplete:\n%+v\n%+v", first, second)
	}
}

// ---- Python re-exports (R3) ----------------------------------------------------

func TestReexports(t *testing.T) {
	initF := py("shop_lib/__init__.py", "shop_lib", "shop")
	initF.impAt(3, "MainDb", "shop_lib.db", "MainDb")              // from .db import MainDb
	initF.impAt(4, "lookup", "shop_lib.api", "find_user_by_email") // from .api import find_user_by_email as lookup
	initF.impAt(5, "MainDb", "shop_lib.db", "MainDb")              // repeated: one row
	initF.impAt(6, "annotations", "__future__", "annotations")     // a compiler directive

	api := py("shop_lib/api/__init__.py", "shop_lib.api", "shop")
	api.impAt(3, "*", "shop_lib.db", "") // from ..db import *

	plain := py("shop_lib/main_db.py", "shop_lib.main_db", "shop")
	plain.impAt(1, "UserStore", "shop_lib.store", "UserStore") // a plain module re-exports too
	plain.impAt(2, "json", "json", "")                         // `import json`: not a from-import
	fn := plain.def("func", "", "f")
	_ = fn
	plain.nestedImp(8, "helper", "shop_lib.util", "helper") // inside a function: not a module name

	c := cs("Data/X.cs", "Records.Data", "records")
	c.imp("", "Records.Users", "")

	_, _, re := links(t, initF, api, plain, c)
	want := []Reexport{
		{Module: "shop_lib", Name: "MainDb", TargetModule: "shop_lib.db", TargetName: "MainDb", File: "shop_lib/__init__.py", Line: 3},
		{Module: "shop_lib", Name: "lookup", TargetModule: "shop_lib.api", TargetName: "find_user_by_email", File: "shop_lib/__init__.py", Line: 4},
		{Module: "shop_lib.api", Name: "*", TargetModule: "shop_lib.db", TargetName: "*", File: "shop_lib/api/__init__.py", Line: 3},
		{Module: "shop_lib.main_db", Name: "UserStore", TargetModule: "shop_lib.store", TargetName: "UserStore", File: "shop_lib/main_db.py", Line: 1},
	}
	if !reflect.DeepEqual(re, want) {
		t.Fatalf("re-exports:\n got  %+v\n want %+v", re, want)
	}
	// The same rows without a resolution (spec 003's recogniser reads them),
	// whatever the order of the files.
	if got := Reexports(files(c, plain, api, initF)); !reflect.DeepEqual(got, want) {
		t.Fatalf("Reexports:\n got  %+v\n want %+v", got, want)
	}
}

// ---- Edge.Line -------------------------------------------------------------------

func TestEdgeLineIsFirstCallSite(t *testing.T) {
	f := py("m.py", "m", "app")
	tgt := f.def("func", "", "helper")
	run := f.def("func", "", "run")
	f.callAt(run, 12, "", "helper").callAt(run, 7, "", "helper")
	base := f.def("class", "", "Base")
	kid := f.def("class", "", "Kid")
	f.ref(syntax.Reference{Kind: syntax.RefBase, FromSymbol: kid, Name: "Base", Line: 20})

	edges, _, _ := links(t, f)
	for _, e := range edges {
		switch {
		case e.SourceScip == f.scip(run) && e.TargetScip == f.scip(tgt):
			if e.Line != 7 {
				t.Errorf("calls edge line = %d, want 7 (first call site)", e.Line)
			}
		case e.SourceScip == f.scip(kid) && e.TargetScip == f.scip(base):
			if e.Line != 0 {
				t.Errorf("inherits edge line = %d, want 0", e.Line)
			}
		default:
			t.Errorf("unexpected edge %+v", e)
		}
	}
	if len(edges) != 2 {
		t.Fatalf("got %d edges, want 2", len(edges))
	}
}

// (T027 fix round 1, A3) The project's own resolver, for a receiver bound
// to two or more types (here a field with a union annotation): the call
// reaches each type's method, its bases searched, never one that the file
// step picks by name. A type that defines no such method and has none in
// its bases, or a type outside the project, leaves the call without an
// edge (it may go anywhere); its outbound row then blocks a link. A
// receiver bound to one type resolves by name, as before.
func TestReceiverBoundToSeveralTypesInProject(t *testing.T) {
	db := py("shop_lib/db.py", "shop_lib.db", "shop")
	db.def("class", "", "Base")
	baseAdd := db.def("method", "Base", "add_grant")
	arch := db.def("class", "", "ArchiveDb")
	db.base(arch, "", "Base")
	db.def("class", "", "Bare")

	grants := py("shop_lib/grants.py", "shop_lib.grants", "shop")
	grants.imp("ArchiveDb", "shop_lib.db", "ArchiveDb").imp("Bare", "shop_lib.db", "Bare").imp("Outside", "other_lib", "Outside")
	grants.def("class", "", "LocalDb")
	localAdd := grants.def("method", "LocalDb", "add_grant")
	keeper := grants.def("class", "", "GrantKeeper")
	grants.field(keeper, 3, "db", nil, "LocalDb", "ArchiveDb").
		field(keeper, 4, "bare", nil, "LocalDb", "Bare").
		field(keeper, 5, "out", nil, "LocalDb", "Outside").
		field(keeper, 6, "one", ptr(callE("", "LocalDb")))
	grant := grants.def("method", "GrantKeeper", "grant")
	bare := grants.def("method", "GrantKeeper", "grant_bare")
	out := grants.def("method", "GrantKeeper", "grant_out")
	one := grants.def("method", "GrantKeeper", "grant_one")
	grants.callAt(grant, 10, "self.db", "add_grant").
		callAt(bare, 11, "self.bare", "add_grant").
		callAt(out, 12, "self.out", "add_grant").
		callAt(one, 13, "self.one", "add_grant")

	edges, rows, _ := links(t, db, grants)
	wantAmbiguous(t, edges, grants.scip(grant), "calls", []string{grants.scip(localAdd), db.scip(baseAdd)}, StepClass)
	wantNone(t, edges, grants.scip(bare), "calls")
	wantNone(t, edges, grants.scip(out), "calls")
	// One constructor-built type: typed through it (spec 005 R3).
	wantInferred(t, edges, grants.scip(one), "calls", grants.scip(localAdd), StepClass)
	// Every binding has a known type (I-1): the project's own types name no
	// target, so grant_bare has no row; grant_out is a qualified call over
	// the outside type, still bound to two.
	wantOutbound(t, rows, bounded(ob(grants, out, "add_grant", 12, Q, 0, "other_lib:Outside"), 2))
}

// paramUnion records a parameter annotated with a union (`def f(x: A |
// B)`): no Declared local, its value bounded by the annotation.
func (b *fb) paramUnion(from, line int, name string, union ...string) *fb {
	b.r.Locals = append(b.r.Locals, syntax.Local{FromSymbol: from, Name: name, Line: line, Union: union})
	return b
}

// ownedField records a C# object initializer's `X = v` in symbol from,
// binding field X of type owner (`new owner { X = v }`).
func (b *fb) ownedField(from, line int, owner, name string, v syntax.Expr) *fb {
	b.r.Fields = append(b.r.Fields, syntax.Field{FromSymbol: from, Name: name, Line: line, Value: &v, Owner: owner})
	return b
}

// outsideField records `x.name = v` through another object.
func (b *fb) outsideField(from, line int, name string) *fb {
	b.r.Fields = append(b.r.Fields, syntax.Field{FromSymbol: from, Name: name, Line: line, Outside: true})
	return b
}

// A field assigned from a parameter takes the parameter's annotation (T027
// fix round 2, A4): every member of a union, so `self.db = db` with `db:
// LocalDb | ArchiveDb` follows both types in the project, and no type
// without an annotation. A single-type annotation does not type the field
// (spec 005): the name-based steps decide, as before. A subclass that
// reassigns an inherited field adds its type to the field's bindings.
func TestFieldFromParameterAndSubclassBindings(t *testing.T) {
	db := py("shop_lib/db.py", "shop_lib.db", "shop")
	db.def("class", "", "Base")
	baseAdd := db.def("method", "Base", "add_grant")
	arch := db.def("class", "", "ArchiveDb")
	db.base(arch, "", "Base")

	grants := py("shop_lib/grants.py", "shop_lib.grants", "shop")
	grants.imp("ArchiveDb", "shop_lib.db", "ArchiveDb").imp("Outside", "other_lib", "Outside")
	grants.def("class", "", "LocalDb")
	localAdd := grants.def("method", "LocalDb", "add_grant")
	keeper := grants.def("class", "", "GrantKeeper")
	initM := grants.def("method", "GrantKeeper", "__init__")
	grants.paramUnion(initM, 3, "db", "LocalDb", "ArchiveDb").
		paramUnion(initM, 3, "out", "LocalDb", "Outside").
		local(initM, 3, "single"). // single: LocalDb, as written: no union
		local(initM, 3, "plain").
		field(initM, 4, "db", chainE("db")).
		field(initM, 5, "out", chainE("out")).
		field(initM, 6, "single", chainE("single")).
		field(initM, 7, "plain", chainE("plain"))
	grant := grants.def("method", "GrantKeeper", "grant")
	out := grants.def("method", "GrantKeeper", "grant_out")
	single := grants.def("method", "GrantKeeper", "grant_single")
	plain := grants.def("method", "GrantKeeper", "grant_plain")
	grants.callAt(grant, 10, "self.db", "add_grant").
		callAt(out, 11, "self.out", "add_grant").
		callAt(single, 12, "self.single", "add_grant").
		callAt(plain, 13, "self.plain", "add_grant").
		callAt(initM, 8, "db", "add_grant") // the parameter itself: one of the union's types

	// A subclass reassigning the base's field.
	holder := grants.def("class", "", "Holder")
	initH := grants.def("method", "Holder", "__init__")
	grants.field(initH, 20, "kept", ptr(callE("", "LocalDb")))
	useH := grants.def("method", "Holder", "use")
	grants.callAt(useH, 21, "self.kept", "add_grant")
	sub := grants.def("class", "", "ArchiveHolder")
	grants.base(sub, "", "Holder")
	initS := grants.def("method", "ArchiveHolder", "__init__")
	grants.field(initS, 23, "kept", ptr(callE("", "ArchiveDb")))
	_ = keeper
	_ = holder

	edges, rows, _ := links(t, db, grants)
	wantAmbiguous(t, edges, grants.scip(grant), "calls", []string{grants.scip(localAdd), db.scip(baseAdd)}, StepClass)
	wantNone(t, edges, grants.scip(out), "calls")
	wantInferred(t, edges, grants.scip(single), "calls", grants.scip(localAdd), StepFile)
	wantInferred(t, edges, grants.scip(plain), "calls", grants.scip(localAdd), StepFile)
	wantAmbiguous(t, edges, grants.scip(useH), "calls", []string{grants.scip(localAdd), db.scip(baseAdd)}, StepClass)
	wantAmbiguous(t, edges, grants.scip(initM), "calls", []string{grants.scip(localAdd), db.scip(baseAdd)}, StepClass)
	wantOutbound(t, rows, bounded(ob(grants, out, "add_grant", 11, Q, 0, "other_lib:Outside"), 2))
}

// The consumer side of A4 and the other field bindings (way 5 c): a field
// from a union-annotated parameter, a subclass's reassignment, a C# object
// initializer's binding and an assignment through another object all count
// as bindings of the field.
func TestOutboundFieldBindingsRound2(t *testing.T) {
	f := py("orders_svc/svc.py", "orders_svc.svc", "orders")
	f.imp("GroupStore", "shop_lib.groups", "GroupStore")
	f.imp("ArchivedGroupStore", "shop_lib.groups", "ArchivedGroupStore")
	group, archived := callE("", "GroupStore"), callE("", "ArchivedGroupStore")
	f.def("class", "", "Repo")
	initR := f.def("method", "Repo", "__init__")
	f.paramUnion(initR, 2, "store", "GroupStore", "ArchivedGroupStore").
		local(initR, 2, "single").
		field(initR, 3, "store", chainE("store")).
		field(initR, 4, "single", chainE("single"))
	cur := f.def("method", "Repo", "current")
	f.callAt(cur, 5, "self.store", "group_count").
		callAt(cur, 6, "self.single", "group_count")
	base := f.def("class", "", "BaseTotals")
	initB := f.def("method", "BaseTotals", "__init__")
	f.field(initB, 10, "kept", ptr(group))
	tot := f.def("method", "BaseTotals", "total")
	f.callAt(tot, 11, "self.kept", "group_count")
	sub := f.def("class", "", "ArchivedTotals")
	f.base(sub, "", "BaseTotals")
	initS := f.def("method", "ArchivedTotals", "__init__")
	f.field(initS, 13, "kept", ptr(archived))
	held := f.def("class", "", "Held")
	initH := f.def("method", "Held", "__init__")
	f.field(initH, 20, "held_store", ptr(group))
	useH := f.def("method", "Held", "use")
	f.callAt(useH, 21, "self.held_store", "group_count")
	swap := f.def("func", "", "swap")
	f.outsideField(swap, 23, "held_store") // holder.held_store = ArchivedGroupStore()
	_, _ = base, held

	c := cs("Svc.cs", "Billing", "billing")
	c.imp("", "Records.Users", "")
	c.def("class", "", "RecordHolder")
	st := c.def("field", "RecordHolder", "Store")
	c.field(st, 3, "Store", ptr(newE("", "UserStore")))
	save := c.def("method", "RecordHolder", "Save")
	c.callAt(save, 4, "Store", "SaveUser")
	c.def("class", "", "Maker")
	mk := c.def("method", "Maker", "Make")
	c.ownedField(mk, 8, "RecordHolder", "Store", newE("", "InvoiceArchive"))

	_, out, _ := links(t, f, c)
	member := []string{"shop_lib.groups.ArchivedGroupStore:*", "shop_lib.groups.GroupStore:*", "shop_lib.groups:*"}
	both := []string{"shop_lib.groups:ArchivedGroupStore", "shop_lib.groups:GroupStore"}
	wantOutbound(t, out,
		bounded(ob(c, save, "SaveUser", 4, Q, 0, "Records.Users:InvoiceArchive", "Records.Users:UserStore"), 2),
		bounded(ob(f, cur, "group_count", 5, Q, 0, both...), 2),
		ob(f, cur, "group_count", 6, M, 0, member...),
		bounded(ob(f, tot, "group_count", 11, Q, 0, both...), 2),
		bounded(ob(f, useH, "group_count", 21, M, 0, member...), 2),
	)
}

// (I-4, FR-003) A parameter named like an imported function, or like a
// method a C# `using static` brings in, shadows it on a bare call too: the
// callee is the parameter, so the call is no way in.
func TestOutboundBareCallShadowedByParameter(t *testing.T) {
	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("find_user", "shop_lib.db", "find_user") // from shop_lib.db import find_user
	run := f.def("func", "", "run")
	f.local(run, 4, "find_user"). // def run(find_user): ...
					callAt(run, 5, "", "find_user")
	other := f.def("func", "", "other")
	f.callAt(other, 8, "", "find_user") // the import

	c := cs("Svc.cs", "Billing", "billing")
	c.staticImp("Records.Users.UserStore") // using static Records.Users.UserStore;
	c.def("class", "", "Svc")
	m := c.def("method", "Svc", "Lookup")
	c.local(m, 5, "FindByEmail"). // Lookup(Func<string, object> FindByEmail)
					callAt(m, 6, "", "FindByEmail")
	n := c.def("method", "Svc", "Plain")
	c.callAt(n, 9, "", "FindByEmail") // the static import

	_, out, _ := links(t, f, c)
	wantOutbound(t, out,
		ob(c, n, "FindByEmail", 9, Q, 0, "Records.Users:UserStore", "Records:Users.UserStore"),
		ob(f, other, "find_user", 8, Q, 0, "shop_lib.db:"),
	)
}

var litE = syntax.Expr{Kind: syntax.ExprLiteral}

// typedField records a C# field declarator `T name = v;` (Field.Type T).
func (b *fb) typedField(from, line int, name, typ string, v syntax.Expr) *fb {
	b.r.Fields = append(b.r.Fields, syntax.Field{FromSymbol: from, Name: name, Line: line, Value: &v, Type: typ})
	return b
}

// (I-1 shape 1) A field whose every binding is a known constructor is
// pinned to that type, as the same binding on a local or a module-level
// name is: the library's type is a qualified (way 3) call, a third-party or
// the project's own type is never matched by method name.
func TestOutboundTypedFieldIsPinned(t *testing.T) {
	own := py("orders_svc/cache.py", "orders_svc.cache", "orders")
	own.def("class", "", "LocalCache")
	f := py("orders_svc/svc.py", "orders_svc.svc", "orders")
	f.imp("MainDb", "shop_lib.db", "MainDb").imp("requests", "requests", "").imp("LocalCache", "orders_svc.cache", "LocalCache")
	f.def("class", "", "Svc")
	initS := f.def("method", "Svc", "__init__")
	f.field(initS, 3, "own", ptr(callE("", "LocalCache"))).
		field(initS, 4, "http", ptr(callE("requests", "Session"))).
		field(initS, 5, "store", ptr(callE("", "MainDb")))
	run := f.def("method", "Svc", "run")
	f.callAt(run, 7, "self.own", "save_user").
		callAt(run, 8, "self.http", "save_user").
		callAt(run, 9, "self.store", "save_user")

	c := cs("Svc.cs", "Billing", "billing")
	c.imp("", "Records.Users", "").imp("", "System.Net.Http", "")
	c.def("class", "", "InvoiceDrafts")
	c.def("class", "", "Svc")
	http := c.def("field", "Svc", "http")
	c.typedField(http, 3, "http", "HttpClient", newE("", "HttpClient"))
	drafts := c.def("field", "Svc", "drafts")
	c.typedField(drafts, 4, "drafts", "InvoiceDrafts", newE("", "InvoiceDrafts"))
	store := c.def("field", "Svc", "store")
	c.typedField(store, 5, "store", "UserStore", newE("", "UserStore"))
	save := c.def("method", "Svc", "Save")
	c.callAt(save, 7, "http", "SaveUser").
		callAt(save, 8, "drafts", "SaveUser").
		callAt(save, 9, "this.store", "SaveUser")

	_, out, _ := links(t, own, f, c)
	wantOutbound(t, out,
		ob(c, save, "SaveUser", 7, Q, 0, "Records.Users:HttpClient", "System.Net.Http:HttpClient"),
		ob(c, save, "SaveUser", 9, Q, 0, "Records.Users:UserStore", "System.Net.Http:UserStore"),
		ob(f, run, "save_user", 8, Q, 0, "requests:Session"),
		ob(f, run, "save_user", 9, Q, 0, "shop_lib.db:MainDb"),
	)
}

// (I-1 shape 3) A name imported from the project's own module that the
// module builds with a constructor takes its type from that module's
// imports, not from the calling file's: a library type is a qualified call,
// a literal is no library's type. A name the module binds without a type
// stays way 5 over the calling file's imports.
func TestOutboundOwnModuleNameTypedInItsModule(t *testing.T) {
	deps := py("orders_svc/deps.py", "orders_svc.deps", "orders")
	deps.imp("MainDb", "shop_lib.db", "MainDb")
	deps.assign(-1, 3, "db", callE("", "MainDb")).
		assign(-1, 4, "settings", litE).
		assign(-1, 5, "conn", callE("", "connect"))
	f := py("orders_svc/svc.py", "orders_svc.svc", "orders")
	f.imp("GroupStore", "shop_lib.groups", "GroupStore").
		imp("db", "orders_svc.deps", "db").
		imp("settings", "orders_svc.deps", "settings").
		imp("conn", "orders_svc.deps", "conn")
	run := f.def("func", "", "run")
	f.callAt(run, 7, "db", "group_count").
		callAt(run, 8, "settings", "group_count").
		callAt(run, 9, "conn", "group_count")

	_, out, _ := links(t, deps, f)
	wantOutbound(t, out,
		ob(f, run, "group_count", 7, Q, 0, "shop_lib.db:MainDb"),
		ob(f, run, "group_count", 9, M, 0, "shop_lib.groups.GroupStore:*", "shop_lib.groups:*"),
	)
}

// (I-1 shape 2) A field or module-level name bound to a literal or a
// builtin collection (a dict, list or set display, dict(), a number; C#
// `new Dictionary<K, V>()`, `List<T> x = new()`, an array) holds a builtin
// type: no library method is matched by name. Beside a constructor it is
// one more bound type.
func TestOutboundLiteralBoundReceiverIsNoWayIn(t *testing.T) {
	f := py("orders_svc/svc.py", "orders_svc.svc", "orders")
	f.imp("MainDb", "shop_lib.db", "MainDb")
	f.assign(-1, 2, "SETTINGS", litE).
		assign(-1, 3, "COUNTS", callE("", "dict"))
	f.def("class", "", "Svc")
	initS := f.def("method", "Svc", "__init__")
	f.field(initS, 5, "cache", ptr(litE)).
		field(initS, 6, "names", ptr(callE("", "list"))).
		field(initS, 7, "pending", ptr(litE))
	reset := f.def("method", "Svc", "reset")
	f.field(reset, 8, "pending", ptr(callE("", "MainDb")))
	run := f.def("method", "Svc", "run")
	f.callAt(run, 10, "self.cache", "get").
		callAt(run, 11, "self.names", "append").
		callAt(run, 12, "SETTINGS", "get").
		callAt(run, 13, "COUNTS", "get").
		callAt(run, 14, "self.pending", "save_user")

	c := cs("Svc.cs", "Billing", "billing")
	c.imp("", "Records.Users", "").imp("", "System.Collections.Generic", "")
	c.def("class", "", "Svc")
	cache := c.def("field", "Svc", "cache")
	c.typedField(cache, 3, "cache", "Dictionary", newE("", "Dictionary"))
	items := c.def("field", "Svc", "items")
	c.typedField(items, 4, "items", "List", newE("", ""))
	ids := c.def("field", "Svc", "ids")
	c.typedField(ids, 5, "ids", "", litE)
	save := c.def("method", "Svc", "Save")
	c.callAt(save, 7, "cache", "Remove").
		callAt(save, 8, "items", "Add").
		callAt(save, 9, "ids", "Contains")

	_, out, _ := links(t, f, c)
	wantOutbound(t, out,
		ob(c, save, "Remove", 7, Q, 0, "Records.Users:Dictionary", "System.Collections.Generic:Dictionary"),
		ob(c, save, "Add", 8, Q, 0, "Records.Users:List", "System.Collections.Generic:List"),
		bounded(ob(f, run, "save_user", 14, Q, 0, "shop_lib.db:MainDb"), 2),
	)
}

// (M-1) Member mode keeps a namespace the project shares with other
// projects: a C# namespace is open, so a library type there is a candidate
// beside the project's own (which the call then also counts), and a Python
// namespace package the project has no file for may hold another member's
// modules. A module file of the project is the project's own.
func TestOutboundMemberTargetsKeepSharedNamespaces(t *testing.T) {
	c := cs("Svc.cs", "Shared.Common", "billing")
	c.imp("", "Shared.Common", "").imp("", "Records.Users", "")
	c.def("class", "", "Svc")
	c.def("field", "Svc", "users")
	initS := c.def("constructor", "Svc", ".ctor")
	c.local(initS, 3, "users").assign(initS, 4, "users", *chainE("users")) // this.users = users
	save := c.def("method", "Svc", "Save")
	c.callAt(save, 6, "users", "SaveUser")

	own := py("acme/orders.py", "acme.orders", "orders")
	own.def("class", "", "Thing")
	f := py("acme/svc.py", "acme.svc", "orders")
	f.imp("shop", "acme", "shop"). // from acme import shop: acme is a namespace the project shares
					imp("Thing", "acme.orders", "Thing") // the project's own module file
	f.def("class", "", "Holder")
	initH := f.def("method", "Holder", "__init__")
	f.local(initH, 3, "store").field(initH, 4, "store", chainE("store"))
	use := f.def("method", "Holder", "use")
	f.callAt(use, 6, "self.store", "save_user")

	_, out, _ := links(t, c, own, f)
	wantOutbound(t, out,
		ob(c, save, "SaveUser", 6, M, 0, "Records.Users:*", "Shared.Common:*"),
		ob(f, use, "save_user", 6, M, 0, "acme.shop:*", "acme:*"),
	)
}

// declaredField records a field declared with type typ and no value (C#
// `T name;`, Python class-body `name: T`).
func (b *fb) declaredField(from, line int, name, typ string) *fb {
	b.r.Fields = append(b.r.Fields, syntax.Field{FromSymbol: from, Name: name, Line: line, Type: typ})
	return b
}

// A declared field whose project type lacks the method, inherited from an
// outside base: no edge, and the way-5 row over the file's imports.
func TestOutboundTypedFieldMethodFromOutsideBase(t *testing.T) {
	f := py("app/svc.py", "app.svc", "app")
	f.impAt(1, "Base", "lib.store", "Base")
	store := f.def("class", "", "UserStore")
	f.base(store, "", "Base")
	f.def("method", "UserStore", "save")
	f.def("class", "", "AuditLog")
	f.def("method", "AuditLog", "purge")
	svc := f.def("class", "", "Svc")
	f.declaredField(svc, 10, "store", "UserStore")
	gof := f.def("method", "Svc", "go")
	f.callAt(gof, 13, "self.store", "purge")

	edges, out, _ := links(t, f)
	// Kept under R7: the declared type is a project type, so no Declared
	// row; today's way-5 row for a field stays.
	wantNone(t, edges, f.scip(gof), "calls")
	wantOutbound(t, out, ob(f, gof, "purge", 13, M, 0, "lib.store.Base:*", "lib.store:*"))
}

// A C# field holding an outside-typed parameter and a project constructor:
// two types, one outside, so no edge; its row counts both types.
func TestOutboundTypedFieldOutsideAndProjectType(t *testing.T) {
	f := cs("Svc.cs", "Acme", "app")
	f.imp("", "Lib", "")
	f.def("class", "", "SqlRepo")
	f.def("method", "SqlRepo", "Get")
	f.def("class", "", "MemRepo")
	f.def("method", "MemRepo", "Get")
	f.def("class", "", "Svc")
	x := f.def("field", "Svc", "_x")
	f.declaredField(x, 5, "_x", "SqlRepo")
	ctor := f.def("constructor", "Svc", "Svc", "Foo")
	f.localFact(syntax.Local{FromSymbol: ctor, Name: "p", Line: 6, Type: "Foo"})
	f.assign(ctor, 6, "_x", *nameExpr("p"))
	reset := f.def("method", "Svc", "Reset")
	f.assign(reset, 7, "_x", newE("", "SqlRepo"))
	gof := f.def("method", "Svc", "Go")
	f.callAt(gof, 8, "_x", "Get")

	edges, out, _ := links(t, f)
	// Kept under R7: the field's values (a constructor beside a typed
	// parameter) are R2 case 1 with a constructor, so today's row stands and
	// no Declared row is added.
	wantNone(t, edges, f.scip(gof), "calls")
	wantOutbound(t, out, bounded(ob(f, gof, "Get", 8, M, 0, "Lib:*"), 2))
}

// A typed hit (step class) leaves no row, where the same call matched by
// name only project-wide had one.
func TestOutboundTypedHitSuppressesProjectStepRow(t *testing.T) {
	build := func(typ string) (*fb, *fb, *fb, int, int) {
		core := cs("Core/BaseStore.cs", "Acme.Core", "app")
		core.def("class", "", "BaseStore")
		save := core.def("method", "BaseStore", "Save")
		st := cs("Store.cs", "Acme", "app")
		st.imp("", "Acme.Core", "")
		us := st.def("class", "", "UserStore")
		st.base(us, "", "BaseStore")
		f := cs("Web/Svc.cs", "Acme.Web", "app")
		f.imp("", "Lib", "")
		f.def("class", "", "Svc")
		fs := f.def("field", "Svc", "_store")
		f.declaredField(fs, 4, "_store", typ)
		run := f.def("method", "Svc", "Run")
		f.callAt(run, 5, "_store", "Save")
		return core, st, f, run, save
	}
	// Untyped (no declared type): matched project-wide, with a way-5 row.
	core, st, f, run, save := build("")
	edges, out, _ := links(t, core, st, f)
	wantInferred(t, edges, f.scip(run), "calls", core.scip(save), StepProject)
	wantOutbound(t, out, ob(f, run, "Save", 5, M, 1, "Lib:*"))

	// Declared UserStore: the inherited Save through the class step, no row.
	core, st, f, run, save = build("UserStore")
	edges, out, _ = links(t, core, st, f)
	// Kept under R7: a project type whose hierarchy has the method is an
	// in-project call; no row of either kind.
	wantInferred(t, edges, f.scip(run), "calls", core.scip(save), StepClass)
	wantOutbound(t, out)
}

// ---- spec 005: declared receiver types (research R7) ---------------------------

// param records a typed parameter (Local.Type typ; "" for an untyped one):
// its value is the caller's.
func (b *fb) param(from, line int, name, typ string) *fb {
	return b.localFact(syntax.Local{FromSymbol: from, Name: name, Line: line, Type: typ})
}

// declaredAs records a declaration with a declared type that binds no value
// of its own (C# `T x;`, Python `x: T`); its value, if any, is an Assign.
func (b *fb) declaredAs(from, line int, name, typ string) *fb {
	return b.localFact(syntax.Local{FromSymbol: from, Name: name, Line: line, Declared: true, Type: typ})
}

// asDeclared marks an expected row as typed by a declaration.
func asDeclared(o Outbound) Outbound {
	o.Declared = true
	return o
}

// (spec 005 R7, FR-007) Python: a receiver whose effective types are
// declared gets a qualified row over the declared type with Declared set;
// a field, a module-level name and a name imported from the project's own
// module also keep today's way-5 row at the same site, a parameter or
// local nothing more, as a module-level name declared without a value
// (today it has no row). A declared project type is in-project (no row),
// an untyped parameter has no row (FR-009), a constructor-typed local keeps
// its row with Declared unset.
func TestOutboundDeclaredPython(t *testing.T) {
	deps := py("orders_svc/deps.py", "orders_svc.deps", "orders")
	deps.imp("UserStore", "shop_lib.store", "UserStore")
	deps.def("func", "", "make_store")
	deps.declaredAs(-1, 3, "STORE", "UserStore").assign(-1, 3, "STORE", callE("", "make_store")) // STORE: UserStore = make_store()

	own := py("orders_svc/repo.py", "orders_svc.repo", "orders")
	own.def("class", "", "LocalRepo")
	load := own.def("method", "LocalRepo", "load")

	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("UserStore", "shop_lib.store", "UserStore").
		imp("LocalRepo", "orders_svc.repo", "LocalRepo").
		imp("STORE", "orders_svc.deps", "STORE")
	f.def("func", "", "Factory")               // a factory: its capitalised call is no constructor
	f.declaredAs(-1, 2, "CACHE", "UserStore"). // CACHE: UserStore
							declaredAs(-1, 2, "REPO", "LocalRepo").                                               // REPO: LocalRepo (a project class without find_user)
							declaredAs(-1, 2, "ODD", "Unbound").                                                  // ODD: Unbound (no import binds it)
							declaredAs(-1, 3, "MAIN", "UserStore").assign(-1, 3, "MAIN", callE("", "make_store")) // MAIN: UserStore = make_store()
	svc := f.def("class", "", "Svc")
	f.declaredField(svc, 5, "store", "UserStore") // store: UserStore (class body)
	initS := f.def("method", "Svc", "__init__")
	f.param(initS, 6, "given", "UserStore").field(initS, 7, "given", chainE("given")) // self.given = given
	run := f.def("method", "Svc", "run")
	f.callAt(run, 9, "self.store", "find_user").
		callAt(run, 10, "self.given", "find_user")
	fn := f.def("func", "", "sync")
	f.param(fn, 12, "store", "UserStore").callAt(fn, 13, "store", "find_user"). // a typed parameter
											param(fn, 12, "repo", "LocalRepo").callAt(fn, 14, "repo", "load"). // a project type
											param(fn, 12, "loose", "").callAt(fn, 15, "loose", "find_user").   // an untyped parameter
											declaredAs(fn, 16, "s", "UserStore").assign(fn, 16, "s", callE("", "make_store")).callAt(fn, 17, "s", "find_user").
											declaredAs(fn, 18, "k", "UserStore").assign(fn, 18, "k", callE("", "Factory")).callAt(fn, 19, "k", "find_user").
											assign(fn, 20, "n", callE("", "UserStore")).callAt(fn, 21, "n", "find_user"). // a constructor: unchanged
											callAt(fn, 22, "CACHE", "find_user").
											callAt(fn, 23, "MAIN", "find_user").
											callAt(fn, 24, "STORE", "find_user").
											declaredAs(fn, 25, "x", "UserStore").assign(fn, 25, "x", callE("", "make_store")).
											assign(fn, 26, "y", callE("", "UserStore")).
											callAt(fn, 27, "x", "find_user").callAt(fn, 27, "y", "find_user"). // one site, two rows
											callAt(fn, 28, "REPO", "find_user").                               // value-less, a project type: no row
											callAt(fn, 29, "ODD", "find_user")                                 // value-less, no type known: no row

	edges, out, _ := links(t, deps, own, f)
	wantInferred(t, edges, f.scip(fn), "calls", own.scip(load), StepClass)
	lib := "shop_lib.store:UserStore"
	member := []string{"shop_lib.store.UserStore:*", "shop_lib.store:*"}
	wantOutbound(t, out,
		ob(f, run, "find_user", 9, M, 0, member...),
		asDeclared(ob(f, run, "find_user", 9, Q, 0, lib)),
		ob(f, run, "find_user", 10, M, 0, member...),
		asDeclared(ob(f, run, "find_user", 10, Q, 0, lib)),
		asDeclared(ob(f, fn, "find_user", 13, Q, 0, lib)),
		asDeclared(ob(f, fn, "find_user", 17, Q, 0, lib)),
		asDeclared(ob(f, fn, "find_user", 19, Q, 0, lib)),
		ob(f, fn, "find_user", 21, Q, 0, lib),
		asDeclared(ob(f, fn, "find_user", 22, Q, 0, lib)),
		ob(f, fn, "find_user", 23, M, 0, member...),
		asDeclared(ob(f, fn, "find_user", 23, Q, 0, lib)),
		ob(f, fn, "find_user", 24, M, 0, member...),
		asDeclared(ob(f, fn, "find_user", 24, Q, 0, lib)),
		ob(f, fn, "find_user", 27, Q, 0, lib),
		asDeclared(ob(f, fn, "find_user", 27, Q, 0, lib)),
	)
	if _, again, _ := links(t, f, own, deps); !reflect.DeepEqual(again, out) {
		t.Fatalf("outbound depends on file order:\n%+v\n%+v", out, again)
	}
}

// (spec 005 R7, FR-007) C#: a declared field (bare or this.x), a field set
// from a typed constructor parameter, a typed parameter, a typed local and
// a typed primary-constructor parameter get a Declared qualified row over
// the declared type; the fields also keep today's way-5 row. A field of a
// project type without the method keeps only today's row, as does a field
// of a builtin type; a project-typed local whose type has the method is an
// in-project call; `var` with a call value and an untyped parameter have
// no row; `var x = new T()` keeps its row with Declared unset.
func TestOutboundDeclaredCSharp(t *testing.T) {
	own := cs("Repo.cs", "Billing", "billing")
	own.def("class", "", "LocalRepo")
	load := own.def("method", "LocalRepo", "Load")

	f := cs("Svc.cs", "Billing", "billing")
	f.imp("", "ShopLib", "")
	f.def("class", "", "Svc")
	st := f.def("field", "Svc", "_store")
	f.declaredField(st, 3, "_store", "UserStore") // UserStore _store;
	rp := f.def("field", "Svc", "_repo")
	f.declaredField(rp, 4, "_repo", "UserStore")
	lr := f.def("field", "Svc", "_local")
	f.declaredField(lr, 5, "_local", "LocalRepo")
	nm := f.def("field", "Svc", "_name")
	f.declaredField(nm, 6, "_name", "string")
	ctor := f.def("constructor", "Svc", "Svc", "UserStore")
	f.param(ctor, 7, "repo", "UserStore").assign(ctor, 8, "_repo", *nameExpr("repo")) // _repo = repo;
	m := f.def("method", "Svc", "Run", "UserStore,object")
	f.param(m, 10, "p", "UserStore").callAt(m, 11, "p", "FindUser").
		param(m, 10, "q", "").callAt(m, 12, "q", "FindUser").
		declaredAs(m, 13, "s", "UserStore").assign(m, 13, "s", callE("", "GetStore")).callAt(m, 14, "s", "FindUser"). // UserStore s = GetStore();
		declared(m, 15, "v").assign(m, 15, "v", callE("", "GetStore")).callAt(m, 16, "v", "FindUser").                // var v = GetStore();
		declared(m, 17, "n").assign(m, 17, "n", newE("", "UserStore")).callAt(m, 18, "n", "FindUser").                // var n = new UserStore();
		callAt(m, 19, "_store", "FindUser").
		callAt(m, 20, "this._store", "FindUser").
		callAt(m, 21, "_repo", "FindUser").
		callAt(m, 22, "_local", "FindUser").
		callAt(m, 23, "_name", "Trim").
		declaredAs(m, 24, "lr", "LocalRepo").assign(m, 24, "lr", callE("", "Make")).callAt(m, 25, "lr", "Load")
	job := f.def("class", "", "Job")
	f.param(job, 27, "store", "UserStore") // class Job(UserStore store)
	jr := f.def("method", "Job", "Go")
	f.callAt(jr, 28, "store", "FindUser")

	edges, out, _ := links(t, own, f)
	wantInferred(t, edges, f.scip(m), "calls", own.scip(load), StepClass)
	lib := "ShopLib:UserStore"
	member := "ShopLib:*"
	wantOutbound(t, out,
		asDeclared(ob(f, m, "FindUser", 11, Q, 0, lib)),
		asDeclared(ob(f, m, "FindUser", 14, Q, 0, lib)),
		ob(f, m, "FindUser", 18, Q, 0, lib),
		ob(f, m, "FindUser", 19, M, 0, member),
		asDeclared(ob(f, m, "FindUser", 19, Q, 0, lib)),
		ob(f, m, "FindUser", 20, M, 0, member),
		asDeclared(ob(f, m, "FindUser", 20, Q, 0, lib)),
		ob(f, m, "FindUser", 21, M, 0, member),
		asDeclared(ob(f, m, "FindUser", 21, Q, 0, lib)),
		ob(f, m, "FindUser", 22, M, 0, member),
		ob(f, m, "Trim", 23, M, 0, member),
		asDeclared(ob(f, jr, "FindUser", 28, Q, 0, lib)),
	)
}

// (spec 005 R7) A receiver declared with two library types (a field
// redeclared in a subtype) counts both in its Declared row's BoundTypes; a
// declared type no import binds gives no Declared row, leaving today's.
func TestOutboundDeclaredBoundTypes(t *testing.T) {
	f := py("orders_svc/svc.py", "orders_svc.svc", "orders")
	f.imp("UserStore", "shop_lib.store", "UserStore").imp("AuditLog", "shop_lib.audit", "AuditLog")
	base := f.def("class", "", "Base")
	f.declaredField(base, 3, "store", "UserStore").declaredField(base, 4, "odd", "Unbound")
	sub := f.def("class", "", "Sub")
	f.base(sub, "", "Base")
	f.declaredField(sub, 6, "store", "AuditLog")
	run := f.def("method", "Base", "run")
	f.callAt(run, 8, "self.store", "find_user").
		callAt(run, 9, "self.odd", "find_user")

	_, out, _ := links(t, f)
	member := []string{"shop_lib.audit.AuditLog:*", "shop_lib.audit:*", "shop_lib.store.UserStore:*", "shop_lib.store:*"}
	wantOutbound(t, out,
		ob(f, run, "find_user", 8, M, 0, member...),
		bounded(asDeclared(ob(f, run, "find_user", 8, Q, 0, "shop_lib.audit:AuditLog", "shop_lib.store:UserStore")), 2),
		ob(f, run, "find_user", 9, M, 0, member...),
	)
}

// (spec 005 R7, FR-008) A field declared with a library interface that a
// project type implements keeps its way-5 row counting the project-wide name
// match (a candidate of the dispatch row, no edge: spec 012 FR-004); the Declared row
// beside it lets the join drop the declared type's bodiless method and fall
// back to the way-5 row.
func TestOutboundDeclaredOutsideBaseKeepsFallback(t *testing.T) {
	impl := cs("Data/SqlRepo.cs", "Billing.Data", "billing")
	impl.imp("", "ShopLib", "")
	sql := impl.def("class", "", "SqlRepo")
	impl.base(sql, "", "IRepo")
	impl.def("method", "SqlRepo", "Find")
	f := cs("Web/Svc.cs", "Billing.Web", "billing")
	f.imp("", "ShopLib", "")
	f.def("class", "", "Svc")
	fr := f.def("field", "Svc", "_repo")
	f.declaredField(fr, 3, "_repo", "IRepo")
	run := f.def("method", "Svc", "Run")
	f.callAt(run, 5, "_repo", "Find")

	edges, out, _ := links(t, impl, f)
	wantNone(t, edges, f.scip(run), "calls")
	wantOutbound(t, out,
		ob(f, run, "Find", 5, M, 1, "ShopLib:*"),
		asDeclared(ob(f, run, "Find", 5, Q, 0, "ShopLib:IRepo")),
	)
}

// (spec 005 R4, FR-006) A declared type imported from a library resolves
// through its import or using, never to a same-named project type in a
// module or namespace the file does not import: no edge, and a Declared
// row with the library's target.
func TestOutboundDeclaredLibraryTypeBeatsSameNamedProjectType(t *testing.T) {
	models := py("orders_svc/models.py", "orders_svc.models", "orders")
	models.def("class", "", "UserStore")
	models.def("method", "UserStore", "find_user")
	f := py("orders_svc/consumers.py", "orders_svc.consumers", "orders")
	f.imp("UserStore", "shop_lib.store", "UserStore")
	fn := f.def("func", "", "sync")
	f.param(fn, 3, "store", "UserStore").callAt(fn, 4, "store", "find_user")

	pm := cs("Models/UserStore.cs", "Billing.Models", "billing")
	pm.def("class", "", "UserStore")
	pm.def("method", "UserStore", "FindUser")
	c := cs("Web/Svc.cs", "Billing.Web", "billing")
	c.imp("", "ShopLib", "")
	c.def("class", "", "Svc")
	run := c.def("method", "Svc", "Run", "UserStore")
	c.param(run, 5, "p", "UserStore").callAt(run, 6, "p", "FindUser")

	edges, out, _ := links(t, models, f, pm, c)
	wantNone(t, edges, f.scip(fn), "calls")
	wantNone(t, edges, c.scip(run), "calls")
	wantOutbound(t, out,
		asDeclared(ob(c, run, "FindUser", 6, Q, 0, "ShopLib:UserStore")),
		asDeclared(ob(f, fn, "find_user", 4, Q, 0, "shop_lib.store:UserStore")),
	)
}
