package resolve_test

// Spec 012 T004 to T006: base facts, calls to declared abstract methods and
// the name-matched candidates kept beside them (research R3 to R5).

import (
	"reflect"
	"slices"
	"sort"
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// dispatchFacts resolves srcs and checks that the facts do not depend on the
// file order.
func dispatchFacts(t *testing.T, lang string, srcs []typedSrc) resolve.Resolution {
	t.Helper()
	fs := extractTyped(t, lang, srcs)
	res := resolve.ResolveAll(fs, resolve.DefaultCap, false)
	rev := slices.Clone(fs)
	slices.Reverse(rev)
	r2 := resolve.ResolveAll(rev, resolve.DefaultCap, false)
	if !reflect.DeepEqual(res.Bases, r2.Bases) || !reflect.DeepEqual(res.AbstractCalls, r2.AbstractCalls) {
		t.Fatalf("file order changes the facts:\n%+v\n%+v", res, r2)
	}
	return res
}

func descs(scips []string) []string {
	var out []string
	for _, s := range scips {
		out = append(out, desc(s))
	}
	sort.Strings(out)
	return out
}

func baseOf(t *testing.T, res resolve.Resolution, src, name string) resolve.BaseFact {
	t.Helper()
	for _, b := range res.Bases {
		if desc(b.SourceScip) == src && b.Name == name {
			return b
		}
	}
	t.Fatalf("no base %s of %s in %+v", name, src, res.Bases)
	return resolve.BaseFact{}
}

func wantBase(t *testing.T, b resolve.BaseFact, bases, targets []string, guessed bool) {
	t.Helper()
	if !slices.Equal(descs(b.Bases), bases) || !slices.Equal(b.Targets, targets) || b.Guessed != guessed {
		t.Errorf("%s : %s = bases %v targets %v guessed %v, want %v %v %v",
			desc(b.SourceScip), b.Name, descs(b.Bases), b.Targets, b.Guessed, bases, targets, guessed)
	}
}

func TestBaseFactsCSharp(t *testing.T) {
	many := "namespace Far;\n"
	for _, n := range []string{"A", "B", "C", "D", "E", "F"} {
		many += "public class " + n + " { public interface IMany {} }\n"
	}
	res := dispatchFacts(t, "csharp", []typedSrc{
		{rel: "app/A.cs", code: `
using Lib.Data;
namespace Acme.Web;
public interface IOwn {}
public class S1 : IOwn {}
public class S2 : IStore {}
public class S3 : IElse {}
public class S4 : IMany {}
public class S5 : Data.IPath {}
`},
		{rel: "app/B.cs", code: "namespace Other;\npublic interface IElse {}\n"},
		{rel: "app/C.cs", code: many},
	})
	wantBase(t, baseOf(t, res, "S1#", "IOwn"), []string{"IOwn#"}, nil, false)
	wantBase(t, baseOf(t, res, "S2#", "IStore"), nil,
		[]string{":IStore", "Acme.Web:IStore", "Acme:IStore", "Lib.Data:IStore"}, false)
	// Found only by its name in a namespace the file does not import.
	wantBase(t, baseOf(t, res, "S3#", "IElse"), []string{"IElse#"},
		[]string{":IElse", "Acme.Web:IElse", "Acme:IElse", "Lib.Data:IElse"}, true)
	// Above the ambiguity cap: no edge, still a fact.
	if b := baseOf(t, res, "S4#", "IMany"); len(b.Bases) != 6 || !b.Guessed {
		t.Errorf("over-cap base = %+v, want six guessed candidates", b)
	}
	if b := baseOf(t, res, "S5#", "IPath"); !slices.Contains(b.Targets, "Acme.Data:IPath") || !slices.Contains(b.Targets, "Data:IPath") {
		t.Errorf("qualified base targets = %v", b.Targets)
	}
}

func TestBaseFactsPython(t *testing.T) {
	res := dispatchFacts(t, "python", []typedSrc{
		{rel: "app/svc.py", module: "app.svc", code: `
from lib.repo import IRepo as R
from app.pkg import Base
import lib.other

class A(R): pass
class B(Base): pass
class C(lib.other.X): pass
class D(Nowhere): pass
`},
		{rel: "app/pkg/__init__.py", module: "app.pkg", code: "from lib.base import Base\n"},
	})
	wantBase(t, baseOf(t, res, "A#", "R"), nil, []string{"lib.repo:IRepo"}, false)
	wantBase(t, baseOf(t, res, "D#", "Nowhere"), nil, nil, false)
	if b := baseOf(t, res, "B#", "Base"); !slices.Contains(b.Targets, "app.pkg:Base") {
		t.Errorf("re-exported base targets = %v, want the project's module kept for the re-export", b.Targets)
	}
	if b := baseOf(t, res, "C#", "X"); !slices.Contains(b.Targets, "lib.other:X") {
		t.Errorf("dotted base targets = %v", b.Targets)
	}
}

// abstractCase expects the edges of a caller and its dispatch rows.
type abstractCase struct {
	name, lang string
	files      []typedSrc
	caller     string
	call       string
	edges      []string // targets
	inferred   bool
	step       string
	types      []string // declared project types of the row; no row when nil and targets nil
	targets    []string // one of the row's targets, each
	count      int
	cands      []string // today's candidates
}

func TestAbstractCalls(t *testing.T) {
	cs := func(code string) []typedSrc { return []typedSrc{{rel: "app/Svc.cs", code: code}} }
	py := func(code string) []typedSrc { return []typedSrc{{rel: "app/svc.py", module: "app.svc", code: code}} }
	for _, tc := range []abstractCase{
		{name: "interface, two implementations", lang: "csharp", caller: "Svc#Run(IRepo).", call: "Save", files: cs(`
namespace Acme;
public interface IRepo { void Save(); }
public class SqlRepo : IRepo { public void Save() {} }
public class MemRepo : IRepo { public void Save() {} }
public class Svc { public void Run(IRepo r) { r.Save(); } }
`), edges: []string{"IRepo#Save()."}, inferred: true, step: resolve.StepDeclared, types: []string{"IRepo#"}, count: 1,
			cands: []string{"IRepo#Save().", "MemRepo#Save().", "SqlRepo#Save()."}},
		{name: "overloads of inherited interfaces are one target", lang: "csharp", caller: "Svc#Run(IRepo).", call: "Save", files: cs(`
namespace Acme;
public interface IBase { void Save(int a); }
public interface IRepo : IBase { void Save(); }
public class Svc { public void Run(IRepo r) { r.Save(); } }
`), edges: []string{"IBase#Save(int).", "IRepo#Save()."}, inferred: true, step: resolve.StepDeclared, types: []string{"IRepo#"}, count: 1,
			cands: []string{"IBase#Save(int).", "IRepo#Save()."}},
		{name: "abstract class", lang: "csharp", caller: "Svc#Run(Repo).", call: "Save", files: cs(`
namespace Acme;
public abstract class Repo { public abstract void Save(); }
public class SqlRepo : Repo { public override void Save() {} }
public class Svc { public void Run(Repo r) { r.Save(); } }
`), edges: []string{"Repo#Save()."}, inferred: true, step: resolve.StepDeclared, types: []string{"Repo#"}, count: 1,
			cands: []string{"Repo#Save().", "SqlRepo#Save()."}},
		{name: "unqualified template method", lang: "csharp", caller: "Repo#Go().", call: "Step", files: cs(`
namespace Acme;
public abstract class Repo { public abstract void Step(); public void Go() { Step(); } }
public class SqlRepo : Repo { public override void Step() {} }
`), edges: []string{"Repo#Step()."}, inferred: true, step: resolve.StepDeclared, types: []string{"Repo#"}, count: 1,
			cands: []string{"Repo#Step()."}},
		{name: "concrete call on this has no row", lang: "csharp", caller: "Repo#Go().", call: "Step", files: cs(`
namespace Acme;
public class Repo { public void Step() {} public void Go() { this.Step(); } }
`), edges: []string{"Repo#Step()."}, inferred: true, step: resolve.StepClass},
		{name: "extension method on an interface", lang: "csharp", caller: "Svc#Run(IRepo).", call: "Dump", files: cs(`
namespace Acme;
public interface IRepo { void Save(); }
public static class Ext { public static void Dump(this IRepo r) {} }
public class Svc { public void Run(IRepo r) { r.Dump(); } }
`), edges: []string{"Ext#Dump(IRepo)."}, inferred: true, step: resolve.StepFile},
		{name: "outside interface implemented here", lang: "csharp", caller: "Svc#Run(IRepo).", call: "Save", files: cs(`
using Lib;
namespace Acme;
public class SqlRepo : IRepo { public void Save() {} }
public class Svc { public void Run(IRepo r) { r.Save(); } }
`), targets: []string{"Lib:IRepo", "Acme:IRepo"}, count: 1, cands: []string{"SqlRepo#Save()."}},
		{name: "outside type nothing derives from", lang: "csharp", caller: "Svc#Run(IRepo).", call: "Save", files: cs(`
using Lib;
namespace Acme;
public class Other { public void Save() {} }
public class Svc { public void Run(IRepo r) { r.Save(); } }
`), targets: []string{"Lib:IRepo"}, count: 1},
		{name: "method of a base interface outside the project", lang: "csharp", caller: "Svc#Run(IUserRepo).", call: "Replace", files: cs(`
using Lib;
namespace Acme;
public interface IUserRepo : IRepo<string> { void Find(); }
public interface IGroupRepo { void Replace(object o); }
public class Svc { public void Run(IUserRepo r) { r.Replace(null); } }
`), types: []string{"IUserRepo#"}, count: 1, cands: []string{"IGroupRepo#Replace(object)."}},
		{name: "extension method on an interface with an outside base", lang: "csharp", caller: "Svc#Run(IUserRepo).", call: "Dump", files: cs(`
using Lib;
namespace Acme;
public interface IUserRepo : IRepo<string> { void Find(); }
public static class Ext { public static void Dump(this IUserRepo r) {} }
public class Svc { public void Run(IUserRepo r) { r.Dump(); } }
`), edges: []string{"Ext#Dump(IUserRepo)."}, inferred: true, step: resolve.StepFile},
		{name: "method of an abstract base class outside the project", lang: "python", caller: "run().", call: "save", files: py(`
from lib.base import Repo

class UserRepo(Repo):
    def find(self): pass

class Log:
    def save(self): pass

def run(r: UserRepo):
    r.save()
`), types: []string{"UserRepo#"}, count: 1},
		{name: "missing method, no outside base", lang: "python", caller: "run().", call: "save", files: py(`
from abc import ABC

class UserRepo(ABC):
    def find(self): pass

def run(r: UserRepo):
    r.save()
`)},
		{name: "keyword type has no row", lang: "csharp", caller: "Svc#Run(string).", call: "Trim", files: cs(`
using Lib;
namespace Acme;
public class Svc { public void Run(string s) { s.Trim(); } }
`)},
		{name: "protocol", lang: "python", caller: "run().", call: "read", files: py(`
from typing import Protocol

class Reader(Protocol):
    def read(self) -> bytes: ...

class FileReader:
    def read(self) -> bytes: pass

def run(r: Reader):
    r.read()
`), edges: []string{"Reader#read()."}, inferred: true, step: resolve.StepDeclared, types: []string{"Reader#"}, count: 1,
			cands: []string{"FileReader#read().", "Reader#read()."}},
		{name: "self template method", lang: "python", caller: "Repo#go().", call: "step", files: py(`
from abc import ABC, abstractmethod

class Repo(ABC):
    @abstractmethod
    def step(self): ...
    def go(self):
        self.step()
`), edges: []string{"Repo#step()."}, inferred: true, step: resolve.StepDeclared, types: []string{"Repo#"}, count: 1, cands: []string{"Repo#step()."}},
		{name: "super never dispatches", lang: "python", caller: "Sql#step().", call: "step", files: py(`
from abc import ABC, abstractmethod

class Repo(ABC):
    @abstractmethod
    def step(self): ...

class Sql(Repo):
    def step(self):
        super().step()
`), edges: []string{"Repo#step()."}, inferred: true, step: resolve.StepClass},
		{name: "union of an abstract and a concrete type", lang: "python", caller: "run().", call: "save", files: py(`
from abc import ABC, abstractmethod

class Repo(ABC):
    @abstractmethod
    def save(self): ...

class Log:
    def save(self): pass

def run(r: Repo | Log):
    r.save()
`), edges: []string{"Log#save().", "Repo#save()."}, step: resolve.StepDeclared, types: []string{"Repo#"}, count: 2,
			cands: []string{"Log#save().", "Repo#save()."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := dispatchFacts(t, tc.lang, tc.files)
			var got []string
			for _, e := range callsFrom(res.Edges, tc.caller) {
				if methodName(desc(e.TargetScip)) != tc.call {
					continue
				}
				got = append(got, desc(e.TargetScip))
				if (e.ConfidenceClass == resolve.ClassInferred) != tc.inferred || e.NarrowedBy != tc.step {
					t.Errorf("edge to %s is %s by %q, want inferred=%v by %q", desc(e.TargetScip), e.ConfidenceClass, e.NarrowedBy, tc.inferred, tc.step)
				}
			}
			sort.Strings(got)
			if !slices.Equal(got, tc.edges) {
				t.Errorf("edges = %v, want %v", got, tc.edges)
			}
			var rows []resolve.AbstractCall
			for _, a := range res.AbstractCalls {
				if desc(a.SourceScip) == tc.caller && a.Name == tc.call {
					rows = append(rows, a)
				}
			}
			if tc.count == 0 {
				if len(rows) != 0 {
					t.Fatalf("rows = %+v, want none", rows)
				}
				return
			}
			if len(rows) != 1 {
				t.Fatalf("rows = %+v, want one", rows)
			}
			a := rows[0]
			if !slices.Equal(descs(a.Types), tc.types) || a.TypeCount != tc.count || !slices.Equal(descs(a.Candidates), tc.cands) {
				t.Errorf("row = types %v count %d candidates %v, want %v %d %v", descs(a.Types), a.TypeCount, descs(a.Candidates), tc.types, tc.count, tc.cands)
			}
			for _, w := range tc.targets {
				if !slices.Contains(a.Targets, w) {
					t.Errorf("targets = %v, want %s among them", a.Targets, w)
				}
			}
			if len(tc.targets) == 0 && len(a.Targets) != 0 {
				t.Errorf("targets = %v, want none", a.Targets)
			}
		})
	}
}

// The exact edge wins over an earlier name match to the same method.
func TestDeclaredEdgeReplacesNameMatch(t *testing.T) {
	res := dispatchFacts(t, "csharp", []typedSrc{{rel: "app/Svc.cs", code: `
namespace Acme;
public interface IRepo { void Save(); }
public class SqlRepo : IRepo { public void Save() {} }
public class Svc { public void Run(IRepo r, object x) { x.Inner.Save(); r.Save(); } }
`}})
	for _, e := range callsFrom(res.Edges, "Svc#Run(IRepo,object).") {
		if desc(e.TargetScip) == "IRepo#Save()." {
			if e.NarrowedBy != resolve.StepDeclared || e.ConfidenceClass != resolve.ClassInferred || e.Candidates != 1 {
				t.Errorf("edge = %+v, want inferred by declared", e)
			}
			return
		}
	}
	t.Errorf("no edge to IRepo.Save in %+v", res.Edges)
}

// A union call never hides the certain call of the same method beside it.
func TestUnionCallKeepsCertainEdge(t *testing.T) {
	for _, body := range []string{"    a.save()\n    b.save()\n", "    b.save()\n    a.save()\n"} {
		res := dispatchFacts(t, "python", []typedSrc{{rel: "app/svc.py", module: "app.svc", code: `
from abc import ABC, abstractmethod

class IStore(ABC):
    @abstractmethod
    def save(self): ...

class SqlStore:
    def save(self): pass

def run(a: SqlStore, b: IStore | SqlStore):
` + body}})
		found := false
		for _, e := range callsFrom(res.Edges, "run().") {
			if desc(e.TargetScip) == "SqlStore#save()." {
				found = true
				if e.ConfidenceClass != resolve.ClassInferred || e.NarrowedBy != resolve.StepClass || e.Line != 12 {
					t.Errorf("%q: edge = %+v, want inferred by class", body, e)
				}
			}
		}
		if !found {
			t.Errorf("%q: no edge to SqlStore.save", body)
		}
	}
}

// A module-level call has the file as its source.
func TestAbstractCallModuleLevel(t *testing.T) {
	res := dispatchFacts(t, "python", []typedSrc{{rel: "app/main.py", module: "app.main", code: `
from lib.repo import IRepo

repo: IRepo = make()
repo.save()
`}})
	if len(res.AbstractCalls) != 1 || res.AbstractCalls[0].SourceScip != "" || res.AbstractCalls[0].File != "app/main.py" ||
		!slices.Equal(res.AbstractCalls[0].Targets, []string{"lib.repo:IRepo"}) {
		t.Errorf("rows = %+v", res.AbstractCalls)
	}
}

const dispatchHTTPIfaceCs = `namespace Shop.Core
{
    public interface IApi { void Get(string path); }
    public class Near { private readonly IApi api; public void Go() { api.Get("/near"); } }
}
`

const dispatchHTTPImplCs = `using System.Net.Http;
using Shop.Core;
namespace Shop.Http
{
    public class ApiBase
    {
        private readonly HttpClient http;
        public void Get(string path) { http.GetAsync(path); } // q:inherited
    }
    public class Api : ApiBase, IApi { }
    public class Own : IOwn
    {
        private readonly HttpClient http;
        public void Fetch(string path) { http.GetAsync(path); } // q:own
    }
    public interface IOwn { void Fetch(string path); }
    public class Here { private readonly IOwn own; public void Go() { own.Fetch("/here"); } }
}
`

const dispatchHTTPFarCs = `using Shop.Http;
namespace Shop.Web
{
    public class Far { private readonly IOwn own; public void Go() { own.Fetch("/far"); } }
}
`

const dispatchHTTPDirectCs = `namespace Shop.Http
{
    public class Direct { public void Go() { var a = new ApiBase(); a.Get("/direct"); } }
}
`

// Spec 012 FR-017, US4 scenario 2 (research R6): a value set never claims to
// be complete while a call through an interface passes another value: the
// call is one of its sites, or, made in another project, opens the set.
func TestValueSetsThroughInterfaces(t *testing.T) {
	core := srcFile{rel: "core/IApi.cs", project: "core", src: dispatchHTTPIfaceCs}
	impl := srcFile{rel: "http/Api.cs", project: "http", src: dispatchHTTPImplCs}
	far := srcFile{rel: "web/Far.cs", project: "web", src: dispatchHTTPFarCs}
	runValues(t, extractAll(t, []srcFile{impl}), "http/Api.cs", dispatchHTTPImplCs, map[string]string{
		"own": "closed parameter:path '/here'",
	})
	runValues(t, extractAll(t, []srcFile{core, impl, far}), "http/Api.cs", dispatchHTTPImplCs, map[string]string{
		"own":       "open unknown_binding parameter:path",
		"inherited": "open unknown_binding parameter:path",
	})
	// In one project the base's method is what the interface call runs: its
	// value is there or the set is open.
	one := core
	one.rel, one.project = "http/IApi.cs", "http"
	runValues(t, extractAll(t, []srcFile{one, impl}), "http/Api.cs", dispatchHTTPImplCs, map[string]string{
		"inherited": "open unknown_binding parameter:path",
	})
	// A direct call beside it must not close the set over its value alone.
	direct := srcFile{rel: "http/Direct.cs", project: "http", src: dispatchHTTPDirectCs}
	runValues(t, extractAll(t, []srcFile{one, impl, direct}), "http/Api.cs", dispatchHTTPImplCs, map[string]string{
		"inherited": "open unknown_binding parameter:path",
	})
}
