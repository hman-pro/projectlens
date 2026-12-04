package resolve_test

// Spec 005 research R4: a Python class imported through a package that
// re-exports it (`from pkg import Store`, pkg/__init__.py binding Store by
// an import of its own) is the project's class, as Python finds it. The R4
// lookup follows the re-export's binding in the project's own files only,
// so a library name still never lands on a same-named project class
// (FR-006).

import (
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// pyStoreModule defines Store, whose get_counters comes from Base, and a
// lookalike get_counters on Other: a match by name is ambiguous.
const pyStoreModule = `
class Base:
    def get_counters(self): pass

class Store(Base):
    pass

class Other:
    def get_counters(self): pass
`

const pyCtorCaller = `
from pkg import Store

def clean(conn):
    s = Store(conn)
    s.get_counters()
`

const pyDeclCaller = `
from pkg import Store

def clean(s: Store):
    s.get_counters()
`

const pyBase = "Base#get_counters()."

// reexported is a case whose caller clean() reaches Base.get_counters
// through the receiver's type, step class.
func reexported(name string, files []typedSrc, stats counts) outsideCase {
	return outsideCase{typedCase: typedCase{name: name, lang: "python", caller: "clean().",
		want: []string{pyBase}, step: resolve.StepClass, files: files}, project: "app", stats: stats}
}

func store(rel, module string) typedSrc {
	return typedSrc{rel: rel, module: module, code: pyStoreModule}
}

func TestTypedReceiverPythonReexport(t *testing.T) {
	ctor := typedSrc{rel: "app/clean.py", module: "app.clean", code: pyCtorCaller}
	decl := typedSrc{rel: "app/clean.py", module: "app.clean", code: pyDeclCaller}
	relative := typedSrc{rel: "pkg/__init__.py", module: "pkg", code: "from .db.store import Store\n"}
	absolute := typedSrc{rel: "pkg/__init__.py", module: "pkg", code: "from pkg.db.store import Store\n"}
	impl := store("pkg/db/store.py", "pkg.db.store")
	// Store(conn) itself resolves by name (the project's class); the call
	// on s is typed.
	ctorStats := counts{typed: 1, byName: 1}
	checkOutside(t, []outsideCase{
		reexported("constructor, relative re-export", []typedSrc{relative, impl, ctor}, ctorStats),
		reexported("constructor, absolute re-export", []typedSrc{absolute, impl, ctor}, ctorStats),
		reexported("annotation, relative re-export", []typedSrc{relative, impl, decl}, counts{typed: 1}),
		reexported("annotation, absolute re-export", []typedSrc{absolute, impl, decl}, counts{typed: 1}),
		reexported("two-hop chain with an alias", []typedSrc{
			{rel: "pkg/__init__.py", module: "pkg", code: "from .db import Store\n"},
			{rel: "pkg/db/__init__.py", module: "pkg.db", code: "from .store import Impl as Store\n"},
			{rel: "pkg/db/store.py", module: "pkg.db.store", code: `
class Base:
    def get_counters(self): pass

class Impl(Base):
    pass

class Other:
    def get_counters(self): pass
`},
			ctor,
		}, counts{typed: 1, noEdge: 1}), // Store(conn) names no project class: Impl is its name
		reexported("star re-export", []typedSrc{
			{rel: "pkg/__init__.py", module: "pkg", code: "from .db.store import *\n"}, impl, ctor,
		}, ctorStats),
		reexported("module alias re-export", []typedSrc{
			{rel: "pkg/__init__.py", module: "pkg", code: "import pkg.db.store as store\n"}, impl,
			{rel: "app/clean.py", module: "app.clean", code: `
from pkg import store

def clean(s: store.Store):
    s.get_counters()
`},
		}, counts{typed: 1}),
		// A cycle of re-exports binds Store to no class: it terminates, and
		// the type is outside the project (no edge).
		none("re-export cycle", "python", "clean().", "get_counters", []typedSrc{
			{rel: "pkg/__init__.py", module: "pkg", code: "from .a import Store\n"},
			{rel: "pkg/a.py", module: "pkg.a", code: "from pkg import Store\n"},
			impl, ctor,
		}, counts{typedOutside: 1, byName: 1}),
		// FR-006: a library's Store never lands on the project's, whatever
		// the project's package re-exports.
		none("library import beside a project re-export", "python", "clean().", "get_counters", []typedSrc{
			relative, impl,
			{rel: "app/clean.py", module: "app.clean", code: `
from lib import Store

def clean(conn):
    s = Store(conn)
    s.get_counters()
`},
		}, counts{typedOutside: 1, byName: 1}),
		none("library annotation beside a project re-export", "python", "clean().", "get_counters", []typedSrc{
			relative, impl,
			{rel: "app/clean.py", module: "app.clean", code: `
from lib import Store

def clean(s: Store):
    s.get_counters()
`},
		}, counts{typedOutside: 1}),
		// The caller's own star import follows the package's re-export.
		reexported("annotation, caller star import", []typedSrc{relative, impl,
			{rel: "app/clean.py", module: "app.clean", code: `
from pkg import *

def clean(s: Store):
    s.get_counters()
`}}, counts{typed: 1}),
		reexported("constructor, caller star import", []typedSrc{relative, impl,
			{rel: "app/clean.py", module: "app.clean", code: `
from pkg import *

def clean(conn):
    s = Store(conn)
    s.get_counters()
`}}, ctorStats),
		// FR-006: a library star import never lands on the project's Store.
		none("library star import beside a project class", "python", "clean().", "get_counters", []typedSrc{
			relative, impl,
			{rel: "app/clean.py", module: "app.clean", code: `
from lib import *

def clean(s: Store):
    s.get_counters()
`},
		}, counts{typedOutside: 1}),
		// A re-export only follows the project's own files: a package of
		// another project is outside this one (spec 004 links it).
		none("re-export in another project", "python", "clean().", "get_counters", []typedSrc{
			{rel: "pkg/__init__.py", module: "pkg", proj: "pkg", code: "from .db.store import Store\n"},
			{rel: "pkg/db/store.py", module: "pkg.db.store", proj: "pkg", code: pyStoreModule},
			decl,
		}, counts{typedOutside: 1}),
	})
}
