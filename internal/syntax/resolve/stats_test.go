package resolve_test

// Spec 005 T012 (FR-013, research R8): the resolver counts every call
// reference that has a source symbol into exactly one bucket, per language
// and project.

import (
	"reflect"
	"slices"
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// callRefs counts the call references of fs that have a source symbol.
func callRefs(fs []syntax.FileResult) int {
	n := 0
	for _, f := range fs {
		for _, r := range f.Refs {
			if r.Kind == syntax.RefCall && r.FromSymbol >= 0 && r.Name != "" {
				n++
			}
		}
	}
	return n
}

// counts is the bucket part of a Stats.
type counts struct{ typed, typedOutside, kept, dispatch, byName, noEdge int }

func countsOf(s resolve.Stats) counts {
	return counts{s.Typed, s.TypedOutside, s.Kept, s.Dispatch, s.ByName, s.NoEdge}
}

type statsCase struct {
	name    string
	lang    string
	project string
	files   []typedSrc
	want    counts
}

func checkStats(t *testing.T, cases []statsCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := extractTyped(t, tc.lang, tc.files)
			_, stats := resolve.Resolve(fs, resolve.DefaultCap)
			if len(stats) != 1 || stats[0].Language != tc.lang || stats[0].Project != tc.project {
				t.Fatalf("stats = %+v, want one entry for %s %s", stats, tc.lang, tc.project)
			}
			if got := countsOf(stats[0]); got != tc.want {
				t.Errorf("counts = %+v, want %+v", got, tc.want)
			}
			total := tc.want.typed + tc.want.typedOutside + tc.want.kept + tc.want.dispatch + tc.want.byName + tc.want.noEdge
			if n := callRefs(fs); n != total {
				t.Errorf("%d call references with a source symbol, buckets sum to %d", n, total)
			}
			_, _, _, linkStats := resolve.ResolveLinks(fs, resolve.DefaultCap)
			if !reflect.DeepEqual(linkStats, stats) {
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

func py(name, code string, want counts) statsCase {
	return statsCase{name: name, lang: "python", project: "app", want: want,
		files: []typedSrc{{rel: "app/svc.py", module: "app.svc", code: pyStores + code}}}
}

func cs(name, code string, want counts) statsCase {
	return statsCase{name: name, lang: "csharp", project: "app/App.csproj", want: want,
		files: []typedSrc{{rel: "app/Svc.cs", code: csStores + code}}}
}

const pyAbstract = `
from abc import ABC, abstractmethod

class Repo(ABC):
    @abstractmethod
    def get(self): pass

class SqlRepo(Repo):
    def get(self): pass
`

const csAbstract = `
public interface IRepo { void Get(); }
public class SqlRepo : IRepo { public void Get() {} }
`

func TestStatsBucketsPython(t *testing.T) {
	checkStats(t, []statsCase{
		py("typed", "def run(store: UserStore):\n    store.save(1)\n", counts{typed: 1}),
		py("typed outside", `
from lib import Session

def run(u):
    s = UserStore()
    s = Session()
    s.save(u)
`, counts{typedOutside: 1, byName: 1, noEdge: 1}), // UserStore() by name, Session() has no project class
		py("dispatch", pyAbstract+"\ndef run(r: Repo):\n    r.get()\n", counts{dispatch: 1}), // spec 012: was kept
		py("by name", "def run(x):\n    x.save(1)\n", counts{byName: 1}),
		py("no edge: method missing in the type", "def run(store: UserStore):\n    store.purge()\n", counts{noEdge: 1}),
		py("no edge: untyped without candidate", "def run(x):\n    x.nothing()\n", counts{noEdge: 1}),
		py("no edge: over the cap", func() string {
			s := ""
			for _, n := range []string{"A", "B", "C", "D", "E", "F"} {
				s += "class " + n + ":\n    def spin(self): pass\n"
			}
			return s + "def run(x):\n    x.spin()\n"
		}(), counts{noEdge: 1}),
		py("mixed", pyAbstract+`
def run(store: UserStore, r: Repo, x):
    store.save(1)
    store.purge()
    r.get()
    x.save(2)
    x.nothing()
    helper()

def helper(): pass
`, counts{typed: 1, dispatch: 1, byName: 2, noEdge: 2}),
	})
}

func TestStatsBucketsCSharp(t *testing.T) {
	checkStats(t, []statsCase{
		cs("typed", "public class Svc { public void Run(UserStore s) { s.Save(1); } }\n", counts{typed: 1}),
		cs("typed outside", `
public class Svc { public void Run() { var s = new UserStore(); s = new Session(); s.Save(1); } }
`, counts{typedOutside: 1, byName: 1, noEdge: 1}), // new UserStore() by name; new Session() has no project class
		cs("dispatch", csAbstract+"public class Svc { public void Run(IRepo r) { r.Get(); } }\n", counts{dispatch: 1}), // spec 012: was kept
		cs("kept", `
public class Lib : IOut { public void Get() {} }
public class Svc { public void Run(IOut r) { r.Get(); } }
`, counts{kept: 1}), // an outside base: the name match stays a candidate
		cs("by name", "public class Svc { public void Run(dynamic x) { x.Save(1); } }\n", counts{byName: 1}),
		cs("no edge: method missing in the type", "public class Svc { public void Run(UserStore s) { s.Purge(); } }\n", counts{noEdge: 1}),
		cs("no edge: untyped without candidate", "public class Svc { public void Run(dynamic x) { x.Nothing(); } }\n", counts{noEdge: 1}),
		cs("mixed", csAbstract+`
public class Svc {
    public void Run(UserStore s, IRepo r, dynamic x) {
        s.Save(1);
        s.Purge();
        r.Get();
        x.Save(2);
        x.Nothing();
        Help();
    }
    void Help() {}
}
`, counts{typed: 1, dispatch: 1, byName: 2, noEdge: 2}),
	})
}
