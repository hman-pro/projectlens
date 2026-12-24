package resolve_test

// Spec 005 T011: a receiver's effective type (declared or constructor-built)
// decides which method a call reaches, for one type as for several. The
// cases parse small sources with the real extractors, so they live in the
// external test package (the resolve package itself imports no cgo).

import (
	"path"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/csharp"
	"github.com/hman-pro/projectlens/internal/syntax/python"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// typedSrc is one source of a case: a Python file names its module. proj,
// when set, is the file's project key (a Python root directory, a C#
// .csproj path) instead of the case's one project.
type typedSrc struct {
	rel, module, code string
	proj              string
}

// typedCase expects the calls edges of one caller (a SCIP descriptor such
// as `run().` or `Svc#Run(int).`): their targets' descriptors, inferred
// for one and ambiguous for several, all narrowed by step. today also
// requires the caller's edges to equal those of the same sources with every
// declared type stripped (Local.Type, Field.Type): the answer before spec
// 005 (FR-008, FR-009).
type typedCase struct {
	name   string
	lang   string
	files  []typedSrc
	caller string
	want   []string
	step   string
	today  bool
	// call is the called method's name, when want names no target; only
	// the caller's edges to methods so named are checked.
	call string
	// never, when set, replaces want: the caller has no edge to any of
	// these targets (whatever else it has; spec 005 T015 decides the rest).
	never []string
}

// methodName is the method name of a member descriptor (`T#name(...).`).
func methodName(d string) string {
	if i := strings.LastIndex(d, "#"); i >= 0 {
		d = d[i+1:]
	}
	name, _, _ := strings.Cut(d, "(")
	return name
}

func withCall(tc typedCase, call string) typedCase {
	tc.call = call
	return tc
}

// extractTyped parses a case's files with the real extractors, one project
// per language unless a file names its own (typedSrc.proj).
func extractTyped(t *testing.T, lang string, srcs []typedSrc) []syntax.FileResult {
	t.Helper()
	var ex syntax.Extractor
	var proj syntax.Project
	switch lang {
	case "python":
		p, err := python.New()
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		ex, proj = p, syntax.Project{Language: "python", Key: "app", Root: "app"}
	default:
		c, err := csharp.New()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		ex, proj = c, syntax.Project{Language: "csharp", Key: "app/App.csproj", Root: "app"}
	}
	var out []syntax.FileResult
	for _, s := range srcs {
		p := proj
		if s.proj != "" {
			p.Key, p.Root = s.proj, s.proj
			if lang != "python" {
				p.Root = path.Dir(s.proj)
			}
		}
		fr, err := ex.Extract(syntax.FileContext{RelPath: s.rel, Project: p, Module: s.module}, []byte(s.code))
		if err != nil {
			t.Fatalf("extract %s: %v", s.rel, err)
		}
		out = append(out, fr)
	}
	return out
}

// desc is a SCIP id's descriptor: the text after its last " . ".
func desc(scip string) string {
	if i := strings.LastIndex(scip, " . "); i >= 0 {
		return scip[i+3:]
	}
	return scip
}

// callsFrom returns the calls edges whose source descriptor is caller.
func callsFrom(edges []resolve.Edge, caller string) []resolve.Edge {
	var out []resolve.Edge
	for _, e := range edges {
		if e.EdgeType == resolve.EdgeCalls && desc(e.SourceScip) == caller {
			out = append(out, e)
		}
	}
	return out
}

// callsTo keeps the edges to methods named in names.
func callsTo(edges []resolve.Edge, names map[string]bool) []resolve.Edge {
	var out []resolve.Edge
	for _, e := range edges {
		if d := desc(e.TargetScip); strings.Contains(d, "#") && names[methodName(d)] {
			out = append(out, e)
		}
	}
	return out
}

// stripDeclared returns a copy of fs without declared types: the facts as
// they were before spec 005.
func stripDeclared(fs []syntax.FileResult) []syntax.FileResult {
	out := make([]syntax.FileResult, len(fs))
	for i, f := range fs {
		f.Locals = slices.Clone(f.Locals)
		for j := range f.Locals {
			f.Locals[j].Type = ""
		}
		f.Fields = slices.Clone(f.Fields)
		for j := range f.Fields {
			f.Fields[j].Type = ""
		}
		out[i] = f
	}
	return out
}

// resolveBoth resolves fs and checks that ResolveLinks gives the same edges
// and that the reversed file order gives the same edges (FR-011).
func resolveBoth(t *testing.T, fs []syntax.FileResult) []resolve.Edge {
	t.Helper()
	edges, _ := resolve.Resolve(fs, resolve.DefaultCap)
	if got, _, _, _ := resolve.ResolveLinks(fs, resolve.DefaultCap); !reflect.DeepEqual(got, edges) {
		t.Fatalf("ResolveLinks edges differ from Resolve:\n got  %+v\n want %+v", got, edges)
	}
	rev := slices.Clone(fs)
	slices.Reverse(rev)
	if got, _ := resolve.Resolve(rev, resolve.DefaultCap); !reflect.DeepEqual(got, edges) {
		t.Fatalf("reversed file order changes the edges:\n got  %+v\n want %+v", got, edges)
	}
	return edges
}

func checkTyped(t *testing.T, cases []typedCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := extractTyped(t, tc.lang, tc.files)
			edges := resolveBoth(t, fs)
			names := map[string]bool{}
			if tc.call != "" {
				names[tc.call] = true
			}
			for _, w := range append(slices.Clone(tc.want), tc.never...) {
				names[methodName(w)] = true
			}
			got := callsTo(callsFrom(edges, tc.caller), names)
			var targets []string
			for _, e := range got {
				targets = append(targets, desc(e.TargetScip))
			}
			sort.Strings(targets)
			if tc.never != nil {
				for _, n := range tc.never {
					if slices.Contains(targets, n) {
						t.Errorf("%s calls %v, want no edge to %s", tc.caller, targets, n)
					}
				}
				return
			}
			want := slices.Clone(tc.want)
			sort.Strings(want)
			if !reflect.DeepEqual(targets, want) {
				t.Fatalf("%s calls %v, want %v", tc.caller, targets, want)
			}
			n := len(want)
			for _, e := range got {
				class, conf := resolve.ClassInferred, float32(0.8)
				if n > 1 {
					class, conf = resolve.ClassAmbiguous, float32(0.8/float64(n))
				}
				if e.ConfidenceClass != class || e.Confidence != conf || e.Candidates != n {
					t.Errorf("edge to %s: class/conf/n = %s/%v/%d, want %s/%v/%d", desc(e.TargetScip), e.ConfidenceClass, e.Confidence, e.Candidates, class, conf, n)
				}
				if e.NarrowedBy != tc.step {
					t.Errorf("edge to %s: narrowed_by = %q, want %q", desc(e.TargetScip), e.NarrowedBy, tc.step)
				}
			}
			if tc.today {
				before := callsTo(callsFrom(resolveBoth(t, stripDeclared(fs)), tc.caller), names)
				if !reflect.DeepEqual(got, before) {
					t.Errorf("not today's answer:\n got    %+v\n before %+v", got, before)
				}
			}
		})
	}
}

// pyStores is a module with two classes defining save, and purge only on
// AuditLog.
const pyStores = `
class UserStore:
    def save(self, u): pass

class AuditLog:
    def save(self, u): pass
    def purge(self): pass
`

func pyCase(name, code, caller string, want []string, step string, today bool) typedCase {
	return typedCase{name: name, lang: "python", caller: caller, want: want, step: step, today: today,
		files: []typedSrc{{rel: "app/svc.py", module: "app.svc", code: pyStores + code}}}
}

const (
	pyUser  = "UserStore#save()."
	pyAudit = "AuditLog#save()."
)

func TestTypedReceiverPython(t *testing.T) {
	both := []string{pyAudit, pyUser}
	checkTyped(t, []typedCase{
		// US1 acceptance 1.
		pyCase("parameter annotation", `
def run(store: UserStore, u):
    store.save(u)
`, "run().", []string{pyUser}, resolve.StepClass, false),
		// US1 acceptance 3.
		{name: "inherited from a project base", lang: "python", caller: "run().", want: []string{"BaseStore#save()."}, step: resolve.StepClass,
			files: []typedSrc{{rel: "app/svc.py", module: "app.svc", code: `
class BaseStore:
    def save(self, u): pass

class UserStore(BaseStore):
    pass

class AuditLog:
    def save(self, u): pass

def run(store: UserStore):
    store.save(1)
`}}},
		// US1 acceptance 4.
		pyCase("constructor-built local", `
def run(u):
    x = UserStore()
    x.save(u)
`, "run().", []string{pyUser}, resolve.StepClass, false),
		pyCase("field from an annotated parameter", `
class Sync:
    def __init__(self, store: UserStore):
        self.store = store

    def go(self, u):
        self.store.save(u)
`, "Sync#go().", []string{pyUser}, resolve.StepClass, false),
		pyCase("class-body annotation", `
class Sync:
    store: UserStore

    def go(self, u):
        self.store.save(u)
`, "Sync#go().", []string{pyUser}, resolve.StepClass, false),
		pyCase("annotated attribute in a method", `
class Sync:
    def __init__(self, make):
        self.store: UserStore = make()

    def go(self, u):
        self.store.save(u)
`, "Sync#go().", []string{pyUser}, resolve.StepClass, false),
		pyCase("annotated module-level name", `
store: UserStore = make_store()

def run(u):
    store.save(u)
`, "run().", []string{pyUser}, resolve.StepClass, false),
		// Edge: a declared name also assigned untyped values.
		pyCase("declaration beats untyped values", `
def make(): pass
def other(): pass

def run(u):
    db: UserStore = make()
    db = other()
    db.save(u)
`, "run().", []string{pyUser}, resolve.StepClass, false),
		// Edge: obj.db = x with the field declared.
		pyCase("declared field with an outside assignment", `
class Svc:
    db: UserStore

    def go(self, u):
        self.db.save(u)

def wire(s, x):
    s.db = x
`, "Svc#go().", []string{pyUser}, resolve.StepClass, false),
		// Edge: not declared, the outside assignment leaves it untyped.
		pyCase("undeclared field with an outside assignment", `
class Svc:
    def __init__(self):
        self.db = UserStore()

    def go(self, u):
        self.db.save(u)

def wire(s, x):
    s.db = x
`, "Svc#go().", both, resolve.StepFile, true),
		// Edge: base/subtype redeclaration binds both types.
		{name: "field redeclared in a subtype", lang: "python", caller: "Base#load().", want: []string{"Repo#get().", "SqlRepo#get()."}, step: resolve.StepClass,
			files: []typedSrc{{rel: "app/repo.py", module: "app.repo", code: `
class Repo:
    def get(self): pass

class SqlRepo(Repo):
    def get(self): pass

class Other:
    def get(self): pass

class Base:
    repo: Repo

    def load(self):
        return self.repo.get()

class Sub(Base):
    repo: SqlRepo
`}}},
		// Edge: Any, object, type[T] and a type parameter leave it untyped.
		pyCase("untyped annotations", `
from typing import Any, TypeVar
T = TypeVar("T")

def run(a: Any, o: object, k: type[UserStore], g: T):
    a.save(1)
    o.save(2)
    k.save(3)
    g.save(4)
`, "run().", both, resolve.StepFile, true),
		// Edge: Optional, `| None` and a forward reference normalise.
		pyCase("optional, none union and forward reference", `
from typing import Optional

def run(a: Optional[UserStore], b: UserStore | None, c: "UserStore"):
    a.save(1)
    b.save(2)
    c.save(3)
`, "run().", []string{pyUser}, resolve.StepClass, false),
		{name: "generic class arguments dropped", lang: "python", caller: "run().", want: []string{"Box#save()."}, step: resolve.StepClass,
			files: []typedSrc{{rel: "app/box.py", module: "app.box", code: pyStores + `
from typing import Generic, TypeVar
T = TypeVar("T")

class Box(Generic[T]):
    def save(self, u): pass

def run(b: Box[int]):
    b.save(1)
`}}},
		// Edge: a union annotation, as today.
		pyCase("union annotation", `
def run(x: UserStore | AuditLog):
    x.save(1)
`, "run().", both, resolve.StepClass, true),
		// Edge: an attribute chain stays untyped (FR-012).
		{name: "attribute chain", lang: "python", caller: "Svc#go().", want: []string{"Engine#query().", "Session#query()."}, step: resolve.StepFile, today: true,
			files: []typedSrc{{rel: "app/chain.py", module: "app.chain", code: `
class Session:
    def query(self): pass

class Engine:
    def query(self): pass

class Repo:
    session: Session

class Svc:
    repo: Repo

    def go(self):
        self.repo.session.query()
`}}},
		// Edge: the type has no such method: no edge, no name fallback.
		withCall(pyCase("method missing in the declared type", `
def run(store: UserStore):
    store.purge()
`, "run().", nil, "", false), "purge"),
		// Edge: an abstract method (ABC) is the target; its implementations are
		// worked out at query time (spec 012, was the name match of FR-008).
		{name: "abstract method", lang: "python", caller: "run().", want: []string{"Repo#get()."}, step: resolve.StepDeclared,
			files: []typedSrc{{rel: "app/abc_repo.py", module: "app.abc_repo", code: `
from abc import ABC, abstractmethod

class Repo(ABC):
    @abstractmethod
    def get(self): ...

class SqlRepo(Repo):
    def get(self): pass

def run(r: Repo):
    r.get()
`}}},
		{name: "protocol method", lang: "python", caller: "run().", want: []string{"Reader#read()."}, step: resolve.StepDeclared,
			files: []typedSrc{{rel: "app/proto.py", module: "app.proto", code: `
from typing import Protocol

class Reader(Protocol):
    def read(self) -> bytes: ...

class FileReader:
    def read(self) -> bytes: pass

def run(r: Reader):
    r.read()
`}}},
		// Edge: a capitalised call naming a project function (a factory):
		// the receiver is untyped.
		pyCase("factory value", `
def MakeStore():
    return UserStore()

def run(u):
    x = MakeStore()
    x.save(u)
`, "run().", both, resolve.StepFile, true),
		// A factory value is an unknown value: the declaration types it.
		pyCase("factory value under a declaration", `
def MakeStore():
    return UserStore()

def run(u):
    x: AuditLog = MakeStore()
    x.save(u)
`, "run().", []string{pyAudit}, resolve.StepClass, false),
		// Edge: the innermost binding wins.
		pyCase("parameter shadows a module-level name", `
store: AuditLog = AuditLog()

def run(store: UserStore):
    store.save(1)
`, "run().", []string{pyUser}, resolve.StepClass, false),
		// FR-009: a literal-only name without a declaration: as today.
		{name: "undeclared literal", lang: "python", caller: "run().", want: []string{"Text#strip()."}, step: resolve.StepFile, today: true,
			files: []typedSrc{{rel: "app/text.py", module: "app.text", code: `
class Text:
    def strip(self): pass

def run():
    s = ""
    s.strip()
`}}},
		// FR-009: no declaration, no constructor: as today.
		pyCase("unannotated parameter", `
def run(store):
    store.save(1)
`, "run().", both, resolve.StepFile, true),
		// A field holding an annotated parameter and a constructor value:
		// both types (several types, T027 rules).
		{name: "field with a parameter and a constructor value", lang: "python", caller: "Svc#go().", want: []string{"Repo#get().", "SqlRepo#get()."}, step: resolve.StepClass,
			files: []typedSrc{{rel: "app/two.py", module: "app.two", code: `
class Repo:
    def get(self): pass

class SqlRepo:
    def get(self): pass

class Other:
    def get(self): pass

class Svc:
    def __init__(self, p: Repo):
        self.x = p

    def reset(self):
        self.x = SqlRepo()

    def go(self):
        self.x.get()
`}}},
		// A capitalised call bound by an import to a project function (a
		// factory), with a same-named class in another module: untyped.
		{name: "imported factory", lang: "python", caller: "run().", want: []string{"Other#save()."}, step: resolve.StepFile, today: true,
			files: []typedSrc{
				{rel: "app/a.py", module: "app.a", code: "class Store:\n    def save(self): pass\n"},
				{rel: "app/b.py", module: "app.b", code: "def Store():\n    return 1\n"},
				{rel: "app/svc.py", module: "app.svc", code: `
from app.b import Store

class Other:
    def save(self): pass

def run():
    x = Store()
    x.save()
`}}},
		// FR-006: a constructor of a library class never types the receiver
		// with a same-named project class (an outside type; T015 rules).
		{name: "library constructor", lang: "python", caller: "run().", call: "query", never: []string{"Session#query()."},
			files: []typedSrc{
				{rel: "app/models.py", module: "app.models", code: "class Session:\n    def query(self): pass\n"},
				{rel: "app/svc.py", module: "app.svc", code: `
from sqlalchemy.orm import Session

class Other:
    def query(self): pass

def run():
    s = Session()
    s.query()
`}}},
		// A declared type imported from another module of the project.
		{name: "imported declared type", lang: "python", caller: "run().", want: []string{pyUser}, step: resolve.StepClass,
			files: []typedSrc{
				{rel: "app/models.py", module: "app.models", code: pyStores},
				{rel: "app/svc.py", module: "app.svc", code: `
from app.models import UserStore

class AuditLog:
    def save(self, u): pass

def run(store: UserStore):
    store.save(1)
`}}},
	})
}

// csStores declares two classes with Save, Purge only on AuditLog.
const csStores = `
namespace Acme;

public class UserStore { public void Save(int u) {} }
public class AuditLog { public void Save(int u) {} public void Purge() {} }
`

func csCase(name, code, caller string, want []string, step string, today bool) typedCase {
	return typedCase{name: name, lang: "csharp", caller: caller, want: want, step: step, today: today,
		files: []typedSrc{{rel: "app/Svc.cs", code: csStores + code}}}
}

const (
	csUser  = "UserStore#Save(int)."
	csAudit = "AuditLog#Save(int)."
)

func TestTypedReceiverCSharp(t *testing.T) {
	both := []string{csAudit, csUser}
	checkTyped(t, []typedCase{
		// US1 acceptance 2.
		csCase("readonly field from a constructor parameter", `
public class Svc {
    private readonly UserStore _store;
    public Svc(UserStore store) { _store = store; }
    public void Run(int u) { _store.Save(u); }
}
`, "Svc#Run(int).", []string{csUser}, resolve.StepClass, false),
		// US1 acceptance 3.
		{name: "inherited from a project base", lang: "csharp", caller: "Svc#Run().", want: []string{"BaseStore#Save(int)."}, step: resolve.StepClass,
			files: []typedSrc{{rel: "app/Svc.cs", code: `
namespace Acme;
public class BaseStore { public void Save(int u) {} }
public class UserStore : BaseStore {}
public class AuditLog { public void Save(int u) {} }
public class Svc { public void Run() { UserStore s = Get(); s.Save(1); } UserStore Get() => null; }
`}}},
		// US1 acceptance 4.
		csCase("constructor-built local", `
public class Svc { public void Run() { var x = new UserStore(); x.Save(1); } }
`, "Svc#Run().", []string{csUser}, resolve.StepClass, false),
		// US1 acceptance 5.
		csCase("primary constructor parameter", `
public class Sync(UserStore store) { public void Go(int u) { store.Save(u); } }
`, "Sync#Go(int).", []string{csUser}, resolve.StepClass, false),
		csCase("method parameter", `
public class Svc { public void Run(UserStore s) { s.Save(1); } }
`, "Svc#Run(UserStore).", []string{csUser}, resolve.StepClass, false),
		csCase("property by its bare name", `
public class Svc { public UserStore Store { get; set; } public void Run() { Store.Save(1); } }
`, "Svc#Run().", []string{csUser}, resolve.StepClass, false),
		// Edge: generic arguments and nullable.
		{name: "generic arguments", lang: "csharp", caller: "Svc#Run(Repo<int>).", want: []string{"Repo`1#Save(int)."}, step: resolve.StepClass,
			files: []typedSrc{{rel: "app/Svc.cs", code: csStores + `
public class Repo<T> { public void Save(int u) {} }
public class Svc { public void Run(Repo<int> r) { r.Save(1); } }
`}}},
		csCase("nullable", `
public class Svc { public void Run(UserStore? s) { s.Save(2); } }
`, "Svc#Run(UserStore?).", []string{csUser}, resolve.StepClass, false),
		// Edge: object, dynamic and a type parameter leave it untyped.
		csCase("untyped declarations", `
public class Svc { public void Run<T>(object o, dynamic d, T g) { o.Save(1); d.Save(2); g.Save(3); } }
`, "Svc#Run`1(object,dynamic,T).", both, resolve.StepFile, true),
		// Edge: every value a constructor: the constructor's type (FR-004).
		{name: "constructor beats declaration", lang: "csharp", caller: "Svc#Run().", want: []string{"SqlStore#Save()."}, step: resolve.StepClass,
			files: []typedSrc{{rel: "app/Svc.cs", code: `
namespace Acme;
public interface IStore { void Save(); }
public class SqlStore : IStore { public void Save() {} }
public class MemStore : IStore { public void Save() {} }
public class Svc { public void Run() { IStore s = new SqlStore(); s.Save(); } }
`}}},
		// Edge: a declared field assigned through another object.
		csCase("declared field with an outside assignment", `
public class Svc { public UserStore Db; public void Run() { Db.Save(1); } }
public class Wire { public void Go(Svc s, dynamic x) { s.Db = x; } }
`, "Svc#Run().", []string{csUser}, resolve.StepClass, false),
		// Edge: the type has no such method: no edge, no name fallback.
		withCall(csCase("method missing in the declared type", `
public class Svc { public void Run(UserStore s) { s.Purge(); } }
`, "Svc#Run(UserStore).", nil, "", false), "Purge"),
		// Edge: a project interface's method is the target (spec 012, was the
		// name match of FR-008).
		{name: "project interface", lang: "csharp", caller: "Svc#Run(IRepo).", want: []string{"IRepo#Save()."}, step: resolve.StepDeclared,
			files: []typedSrc{{rel: "app/Svc.cs", code: `
namespace Acme;
public interface IRepo { void Save(); }
public class SqlRepo : IRepo { public void Save() {} }
public class MemRepo : IRepo { public void Save() {} }
public class Svc { public void Run(IRepo r) { r.Save(); } }
`}}},
		// Edge: an abstract method is the target (spec 012, was the name match
		// of FR-008).
		{name: "abstract method", lang: "csharp", caller: "Svc#Run(Repo).", want: []string{"Repo#Save()."}, step: resolve.StepDeclared,
			files: []typedSrc{{rel: "app/Svc.cs", code: `
namespace Acme;
public abstract class Repo { public abstract void Save(); public void Log() {} }
public class SqlRepo : Repo { public override void Save() {} }
public class Svc { public void Run(Repo r) { r.Save(); } }
`}}},
		// An abstract class's concrete method is a typed target.
		{name: "concrete method of an abstract class", lang: "csharp", caller: "Svc#Run(Repo).", want: []string{"Repo#Log()."}, step: resolve.StepClass,
			files: []typedSrc{{rel: "app/Svc.cs", code: `
namespace Acme;
public abstract class Repo { public abstract void Save(); public void Log() {} }
public class Audit { public void Log() {} }
public class Svc { public void Run(Repo r) { r.Log(); } }
`}}},
		// Edge: the innermost binding wins.
		csCase("parameter shadows a field", `
public class Svc { AuditLog store; public void Run(UserStore store) { store.Save(1); } }
`, "Svc#Run(UserStore).", []string{csUser}, resolve.StepClass, false),
		// Edge: several declared types (base/subtype redeclaration with new).
		{name: "field redeclared in a subtype", lang: "csharp", caller: "Base#Load().", want: []string{"Repo#Get().", "SqlRepo#Get()."}, step: resolve.StepClass,
			files: []typedSrc{{rel: "app/Svc.cs", code: `
namespace Acme;
public class Repo { public void Get() {} }
public class SqlRepo { public void Get() {} }
public class Other { public void Get() {} }
public class Base { protected Repo repo; public void Load() { repo.Get(); } }
public class Sub : Base { protected new SqlRepo repo; }
`}}},
		// A declared type from a `using` namespace in another file.
		{name: "declared type through a using", lang: "csharp", caller: "Svc#Run(UserStore).", want: []string{"UserStore#Save(int)."}, step: resolve.StepClass,
			files: []typedSrc{
				{rel: "app/Stores.cs", code: `
namespace Acme.Data;
public class UserStore { public void Save(int u) {} }
`},
				{rel: "app/Svc.cs", code: `
using Acme.Data;
namespace Acme.Web;
public class AuditLog { public void Save(int u) {} }
public class Svc { public void Run(UserStore s) { s.Save(1); } }
`}}},
		// FR-012: `this.x` is typed like the bare field name.
		csCase("this-qualified field", `
public class Svc { UserStore _s; public void Run() { this._s.Save(1); } }
`, "Svc#Run().", []string{csUser}, resolve.StepClass, false),
		csCase("this-qualified property", `
public class Svc { public UserStore Store { get; set; } public void Run() { this.Store?.Save(1); } }
`, "Svc#Run().", []string{csUser}, resolve.StepClass, false),
		// FR-006: `new Session()` of a library namespace never types the
		// receiver with a same-named project class out of scope (an outside
		// type; T015 rules).
		{name: "library constructor", lang: "csharp", caller: "Svc#Run().", call: "Query", never: []string{"Session#Query()."},
			files: []typedSrc{
				{rel: "app/Data.cs", code: "namespace Acme.Data;\npublic class Session { public void Query() {} }\n"},
				{rel: "app/Svc.cs", code: `using Lib.Orm;
namespace Acme.Web;
public class Other { public void Query() {} }
public class Svc { public void Run() { var s = new Session(); s.Query(); } }
`}}},
		// FR-009: no declaration (var with an unknown value): as today.
		csCase("var with an unknown value", `
public class Svc { public void Run() { var x = Make(); x.Save(1); } object Make() => null; }
`, "Svc#Run().", both, resolve.StepFile, true),
	})
}

// outsideCase is a spec 005 User Story 2 case (T014): its edges as
// typedCase states them, and the diagnostic counts of the caller's project.
type outsideCase struct {
	typedCase
	project string
	stats   counts
}

// checkOutside checks each case's edges (checkTyped) and its project's
// counts, the same from ResolveLinks and in reversed file order (FR-011).
func checkOutside(t *testing.T, cases []outsideCase) {
	t.Helper()
	for _, oc := range cases {
		checkTyped(t, []typedCase{oc.typedCase})
		t.Run(oc.name+"/stats", func(t *testing.T) {
			fs := extractTyped(t, oc.lang, oc.files)
			_, stats := resolve.Resolve(fs, resolve.DefaultCap)
			got, ok := projectStats(stats, oc.lang, oc.project)
			if !ok {
				t.Fatalf("stats = %+v, want an entry for %s %s", stats, oc.lang, oc.project)
			}
			if countsOf(got) != oc.stats {
				t.Errorf("counts = %+v, want %+v", countsOf(got), oc.stats)
			}
			var own []syntax.FileResult
			for _, f := range fs {
				if f.Project == oc.project {
					own = append(own, f)
				}
			}
			s := oc.stats
			if n, total := callRefs(own), s.typed+s.typedOutside+s.kept+s.byName+s.noEdge; n != total {
				t.Errorf("%d call references with a source symbol, buckets sum to %d", n, total)
			}
			if _, _, _, linkStats := resolve.ResolveLinks(fs, resolve.DefaultCap); !reflect.DeepEqual(linkStats, stats) {
				t.Errorf("ResolveLinks stats %+v differ from Resolve's %+v", linkStats, stats)
			}
			rev := slices.Clone(fs)
			slices.Reverse(rev)
			if _, got := resolve.Resolve(rev, resolve.DefaultCap); !reflect.DeepEqual(got, stats) {
				t.Errorf("reversed file order: stats %+v, want %+v", got, stats)
			}
		})
	}
}

func projectStats(stats []resolve.Stats, lang, project string) (resolve.Stats, bool) {
	for _, s := range stats {
		if s.Language == lang && s.Project == project {
			return s, true
		}
	}
	return resolve.Stats{}, false
}

// none is a case whose caller has no edge to a method named call.
func none(name, lang, caller, call string, files []typedSrc, stats counts) outsideCase {
	project := "app"
	if lang == "csharp" {
		project = "app/App.csproj"
	}
	return outsideCase{typedCase: typedCase{name: name, lang: lang, caller: caller, call: call, files: files},
		project: project, stats: stats}
}

func TestOutsideTypePython(t *testing.T) {
	checkOutside(t, []outsideCase{
		// US2 acceptance 1: a library type with a lookalike project method.
		none("library logger", "python", "handle().", "info", []typedSrc{{rel: "app/svc.py", module: "app.svc", code: `
import logging

class Formatter:
    def info(self, m): pass

def handle(log: logging.Logger):
    log.info("x")
`}}, counts{typedOutside: 1}),
		// FR-003: a builtin collection is outside the project.
		none("list receiver", "python", "run().", "append", []typedSrc{{rel: "app/svc.py", module: "app.svc", code: `
class User: pass

class Users:
    def append(self, u): pass

def run(users: list[User]):
    users.append(1)
`}}, counts{typedOutside: 1}),
		// US2 acceptance 3: a declared name imported from a library never
		// lands on the project's Session.
		none("import-bound Session", "python", "run().", "query", []typedSrc{
			{rel: "app/models.py", module: "app.models", code: "class Session:\n    def query(self): pass\n"},
			{rel: "app/svc.py", module: "app.svc", code: `
from lib import Session

def run(s: Session):
    s.query()
`}}, counts{typedOutside: 1}),
		// Several constructor values, one of a library class: no edge.
		none("library and project constructors", "python", "run().", "query", []typedSrc{{rel: "app/svc.py", module: "app.svc", code: `
from lib import Session

class Mine:
    def query(self): pass

class Other:
    def query(self): pass

def run(c):
    x = Session() if c else Mine()
    x.query()
`}}, counts{typedOutside: 1, byName: 1, noEdge: 1}), // Mine() by name; Session() has no project class
		// An outside base of another project's type keeps nothing here.
		none("outside base in another project only", "python", "handle().", "info", []typedSrc{
			{rel: "app/svc.py", module: "app.svc", code: `
import logging

class Formatter:
    def info(self, m): pass

def handle(log: logging.Logger):
    log.info("x")
`},
			{rel: "tools/fmt.py", module: "tools.fmt", proj: "tools", code: `
import logging

class Quiet(logging.Logger):
    def info(self, m): pass
`}}, counts{typedOutside: 1}),
		// US2 acceptance 4: an outside type a project type derives from
		// has no edge: the index run cannot tell it from another member's
		// interface, so the name match is only a candidate (spec 012 FR-004,
		// TestAbstractCalls; was FR-008).
		{typedCase: typedCase{name: "outside base implemented in the project", lang: "python", caller: "run().",
			want: nil, call: "save",
			files: []typedSrc{
				{rel: "lib/repo.py", module: "lib.repo", proj: "lib", code: "class IRepo:\n    def save(self): ...\n"},
				{rel: "app/svc.py", module: "app.svc", code: `
from lib.repo import IRepo

class SqlRepo(IRepo):
    def save(self): pass

def run(repo: IRepo):
    repo.save()
`}}}, project: "app", stats: counts{kept: 1}},
	})
}

func TestOutsideTypeCSharp(t *testing.T) {
	checkOutside(t, []outsideCase{
		// US2 acceptance 2: a builtin type with a lookalike project method.
		none("string Trim", "csharp", "Svc#Run().", "Trim", []typedSrc{{rel: "app/Svc.cs", code: `
namespace Acme;
public class Text { public void Trim() {} }
public class Svc { public void Run() { string s; s.Trim(); } }
`}}, counts{typedOutside: 1}),
		// FR-003: a collection type is outside the project.
		none("List receiver", "csharp", "Svc#Run(List<User>,User).", "Add", []typedSrc{{rel: "app/Svc.cs", code: `
using System.Collections.Generic;
namespace Acme;
public class User {}
public class Users { public void Add(User u) {} }
public class Svc { public void Run(List<User> users, User u) { users.Add(u); } }
`}}, counts{typedOutside: 1}),
		// US2 acceptance 3: a using alias binds Session to a library type.
		none("alias-bound Session", "csharp", "Svc#Run(Session).", "Query", []typedSrc{
			{rel: "app/Data.cs", code: "namespace Acme.Data;\npublic class Session { public void Query() {} }\n"},
			{rel: "app/Svc.cs", code: `using Session = Lib.Orm.Session;
namespace Acme.Web;
public class Svc { public void Run(Session s) { s.Query(); } }
`}}, counts{typedOutside: 1}),
		// A using directive brings a library namespace, not the project's.
		none("using-bound Session", "csharp", "Svc#Run(Session).", "Query", []typedSrc{
			{rel: "app/Data.cs", code: "namespace Acme.Data;\npublic class Session { public void Query() {} }\n"},
			{rel: "app/Svc.cs", code: `using Lib.Orm;
namespace Acme.Web;
public class Svc { public void Run(Session s) { s.Query(); } }
`}}, counts{typedOutside: 1}),
		// Several constructor values, one of a library class: no edge.
		none("library and project constructors", "csharp", "Svc#Run(bool).", "Query", []typedSrc{{rel: "app/Svc.cs", code: `using Lib.Orm;
namespace Acme;
public class Mine { public void Query() {} }
public class Other { public void Query() {} }
public class Svc { public void Run(bool c) { var x = c ? new Session() : new Mine(); x.Query(); } }
`}}, counts{typedOutside: 1, byName: 1, noEdge: 1}), // new Mine() by name; new Session() has no project class
		// US2 acceptance 4: IRepo from another project, implemented here.
		{typedCase: typedCase{name: "outside base implemented in the project", lang: "csharp", caller: "Svc#Run(IRepo).",
			want: nil, call: "Save",
			files: []typedSrc{
				{rel: "lib/Repo.cs", proj: "lib/Lib.csproj", code: "namespace Lib;\npublic interface IRepo { void Save(); }\n"},
				{rel: "app/Svc.cs", code: `using Lib;
namespace Acme;
public class SqlRepo : IRepo { public void Save() {} }
public class Svc { public void Run(IRepo repo) { repo.Save(); } }
`}}}, project: "app/App.csproj", stats: counts{kept: 1}},
	})
}

// csExtStores is a project type without SaveTwice and an extension method
// that adds it.
const csExtStores = `
namespace Acme;
public class UserStore { public void Save(int u) {} }
public static class StoreExt { public static void SaveTwice(this UserStore s) {} }
`

// A C# extension method called on a typed receiver keeps today's answer
// when the type is outside the project or its hierarchy lacks the method,
// and every name-step candidate is an extension method (spec 005 final
// review I-1); any other candidate leaves the call with no edge.
func TestTypedReceiverCSharpExtensionMethods(t *testing.T) {
	const project = "app/App.csproj"
	kept := func(name, caller, target, code string, stats counts) outsideCase {
		return outsideCase{project: project, stats: stats, typedCase: typedCase{
			name: name, lang: "csharp", caller: caller, want: []string{target}, step: resolve.StepFile, today: true,
			files: []typedSrc{{rel: "app/Svc.cs", code: code}}}}
	}
	checkOutside(t, []outsideCase{
		kept("outside type", "Reg#AddAll(IServiceCollection).", "Reg#AddStores(IServiceCollection).", `
using Microsoft.Extensions.DependencyInjection;
namespace Acme;
public static class Reg {
    public static IServiceCollection AddStores(this IServiceCollection s) { return s; }
    public static IServiceCollection AddAll(this IServiceCollection services) { services.AddStores(); return services; }
}
`, counts{kept: 1}),
		kept("project type missing the method, parameter", "Svc#Run(UserStore).", "StoreExt#SaveTwice(UserStore).", csExtStores+`
public class Svc { public void Run(UserStore p) { p.SaveTwice(); } }
`, counts{kept: 1}),
		kept("project type missing the method, typed field", "Svc#Go().", "StoreExt#SaveTwice(UserStore).", csExtStores+`
public class Svc { private UserStore _store; public void Go() { _store.SaveTwice(); } }
`, counts{kept: 1}),
		none("outside type, plain instance method", "csharp", "Svc#Run(Session).", "Flush", []typedSrc{{rel: "app/Svc.cs", code: `
using Lib;
namespace Acme;
public class Helper { public void Flush() {} }
public class Svc { public void Run(Session s) { s.Flush(); } }
`}}, counts{typedOutside: 1}),
		none("outside type, static method without this", "csharp", "Svc#Run(Session).", "Flush", []typedSrc{{rel: "app/Svc.cs", code: `
using Lib;
namespace Acme;
public static class Util { public static void Flush(Session s) {} }
public class Svc { public void Run(Session s) { s.Flush(); } }
`}}, counts{typedOutside: 1}),
		none("missing method, extension beside an instance method", "csharp", "Svc#Run(UserStore).", "SaveTwice", []typedSrc{{rel: "app/Svc.cs", code: csExtStores + `
public class Other { public void SaveTwice() {} }
public class Svc { public void Run(UserStore p) { p.SaveTwice(); } }
`}}, counts{noEdge: 1}),
	})
}

// Spec 011: an augmented assignment is a fact for value sets only; it must
// not change receiver typing.
func TestAugmentedAssignmentKeepsTyping(t *testing.T) {
	cases := []struct {
		lang, rel, module, tmpl, op string
		control                     *strings.Replacer
	}{
		{lang: "python", rel: "app/svc.py", module: "app.svc", tmpl: `
class Foo:
    def m(self): pass

class Bar:
    def m(self): pass

class Box:
    def __init__(self):
        self.x = Foo()
        self.x ADD Bar()

    def run(self):
        self.x.m()

def run():
    s = Foo()
    s ADD Bar()
    s.m()
`, control: strings.NewReplacer("self.x ADD Bar()", "Bar()", "s ADD Bar()", "Bar()")},
		{lang: "csharp", rel: "app/Svc.cs", tmpl: `
class Foo { public void M() {} }
class Bar { public void M() {} }
class Box {
    Foo x = new Foo();
    Box() { this.x ADD new Bar(); }
    void Run() { x.M(); }
}
class Other {
    void Run() {
        var s = new Foo();
        s ADD new Bar();
        s.M();
    }
}
`, control: strings.NewReplacer("this.x ADD new Bar()", "new Bar()", "s ADD new Bar()", "new Bar()")},
	}
	for _, tc := range cases {
		t.Run(tc.lang, func(t *testing.T) {
			edgesFor := func(op string) []resolve.Edge {
				src := strings.ReplaceAll(tc.tmpl, "ADD", op)
				if op == "" { // control: the same call, bound to nothing
					src = tc.control.Replace(tc.tmpl)
				}
				fs := extractTyped(t, tc.lang, []typedSrc{{rel: tc.rel, module: tc.module, code: src}})
				edges, _ := resolve.Resolve(fs, resolve.DefaultCap)
				return edges
			}
			with, without := edgesFor("+="), edgesFor("")
			if len(without) == 0 {
				t.Fatal("control run has no edges")
			}
			if !reflect.DeepEqual(with, without) {
				t.Errorf("edges with += differ:\n with    %v\n without %v", with, without)
			}
		})
	}
}

// Spec 011: out/ref arguments, deconstruction targets and Python
// global/nonlocal are facts for value sets only (Local.Ref, Field.Ref);
// they must not change receiver typing.
func TestRefWritesKeepTyping(t *testing.T) {
	cases := []struct {
		name, lang, rel, module, tmpl, ref string
	}{
		{name: "csharp out", lang: "csharp", rel: "app/Svc.cs", ref: `d.TryGetValue("k", out s); d.TryGetValue("k", out this.x);`, tmpl: `
class Foo { public void M() {} }
class Other {
    Foo x = new Foo();
    void Run(System.Collections.Generic.Dictionary<string, Foo> d) {
        var s = new Foo();
        REF
        s.M();
        x.M();
    }
}
`},
		{name: "csharp deconstruction", lang: "csharp", rel: "app/Svc.cs", ref: `(s, this.x) = (null, null);`, tmpl: `
class Foo { public void M() {} }
class Other {
    Foo x = new Foo();
    void Run() {
        var s = new Foo();
        REF
        s.M();
        x.M();
    }
}
`},
		{name: "python global", lang: "python", rel: "app/svc.py", module: "app.svc", ref: "global s", tmpl: `
class Foo:
    def m(self): pass

s = Foo()

def run():
    REF
    s.m()
`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			edgesFor := func(ref string) []resolve.Edge {
				src := strings.ReplaceAll(tc.tmpl, "REF", ref)
				fs := extractTyped(t, tc.lang, []typedSrc{{rel: tc.rel, module: tc.module, code: src}})
				edges, _ := resolve.Resolve(fs, resolve.DefaultCap)
				return edges
			}
			control := "pass"
			if tc.lang == "csharp" {
				control = ""
			}
			with, without := edgesFor(tc.ref), edgesFor(control)
			if len(without) == 0 {
				t.Fatal("control run has no edges")
			}
			if !reflect.DeepEqual(with, without) {
				t.Errorf("edges with %q differ:\n with    %v\n without %v", tc.ref, with, without)
			}
		})
	}
}

// A receiver bound to a string-building expression (syntax.ExprConcat)
// holds no library type, exactly as one bound to a number does (spec 011
// R4): the call resolves as it does for an untyped receiver, and a
// declaration still types it.
func TestConcatBoundReceiverHoldsNoType(t *testing.T) {
	pyBoth := []string{pyAudit, pyUser}
	csBoth := []string{csAudit, csUser}
	checkTyped(t, []typedCase{
		pyCase("python number baseline", `
def run(x):
    v = 5
    v.save(x)
`, "run().", pyBoth, resolve.StepFile, true),
		pyCase("python f-string", `
def run(x):
    v = f"a{x}"
    v.save(x)
`, "run().", pyBoth, resolve.StepFile, true),
		pyCase("python plus concat", `
def run(x):
    v = "a" + x
    v.save(x)
`, "run().", pyBoth, resolve.StepFile, true),
		pyCase("python declared concat", `
def run(x):
    v: AuditLog = f"a{x}"
    v.save(x)
`, "run().", []string{pyAudit}, resolve.StepClass, false),
		pyCase("python concat and a constructor", `
def run(x):
    v = "a" + x
    v = UserStore()
    v.save(x)
`, "run().", []string{pyUser}, resolve.StepClass, false),
		csCase("csharp number baseline", `
public class Svc {
    public void Run(int x) { var v = 5; v.Save(x); }
}
`, "Svc#Run(int).", csBoth, resolve.StepFile, true),
		csCase("csharp interpolated string", `
public class Svc {
    public void Run(int x) { var v = $"a{x}"; v.Save(x); }
}
`, "Svc#Run(int).", csBoth, resolve.StepFile, true),
		csCase("csharp plus concat", `
public class Svc {
    public void Run(int x) { var v = "a" + x; v.Save(x); }
}
`, "Svc#Run(int).", csBoth, resolve.StepFile, true),
		csCase("csharp raw string", `
public class Svc {
    public void Run(int x) { var v = """a"""; v.Save(x); }
}
`, "Svc#Run(int).", csBoth, resolve.StepFile, true),
		csCase("csharp declared concat", `
public class Svc {
    public void Run(int x) { AuditLog v = $"a{x}"; v.Save(x); }
}
`, "Svc#Run(int).", []string{csAudit}, resolve.StepClass, false),
	})
}
