package python_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/python"
)

// testProject is the project every inline snippet belongs to.
var testProject = syntax.Project{Language: "python", Key: "svc", Root: "svc"}

func newExtractor(t *testing.T) *python.Extractor {
	t.Helper()
	ex, err := python.New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(ex.Close)
	return ex
}

// extract parses src as the file relPath with the given dotted module path.
func extract(t *testing.T, relPath, module, src string) syntax.FileResult {
	t.Helper()
	ex := newExtractor(t)
	res, err := ex.Extract(syntax.FileContext{RelPath: relPath, Project: testProject, Module: module}, []byte(src))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	return res
}

// bySCIP indexes symbols by Scip and fails on duplicates.
func bySCIP(t *testing.T, res syntax.FileResult) map[string]parser.Symbol {
	t.Helper()
	m := make(map[string]parser.Symbol, len(res.Symbols))
	for _, s := range res.Symbols {
		if _, dup := m[s.Scip]; dup {
			t.Fatalf("duplicate Scip %q", s.Scip)
		}
		m[s.Scip] = s
	}
	return m
}

func scips(res syntax.FileResult) []string {
	out := make([]string, 0, len(res.Symbols))
	for _, s := range res.Symbols {
		out = append(out, s.Scip)
	}
	return out
}

func mustSym(t *testing.T, syms map[string]parser.Symbol, scip string) parser.Symbol {
	t.Helper()
	s, ok := syms[scip]
	if !ok {
		keys := make([]string, 0, len(syms))
		for k := range syms {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		t.Fatalf("missing symbol %q; have %v", scip, keys)
	}
	return s
}

const kindsSrc = `"""Module doc."""
import os

MAX = 3
LIMIT: int = 10
a, b = 1, 2
x = y = 0


class Invoice(Base):
    rate = 0.2

    def total(self):
        return 1

    async def fetch(self):
        pass

    class Line:
        def amount(self):
            def helper():
                pass
            return helper()


def create(id):
    def inner():
        pass
    return inner()


async def load():
    pass
`

func TestExtractKindsReceiversAndScip(t *testing.T) {
	res := extract(t, "svc/billing/service.py", "billing.service", kindsSrc)

	if res.Path != "svc/billing/service.py" || res.Language != "python" || res.Package != "billing.service" {
		t.Fatalf("file result header = %q %q %q", res.Path, res.Language, res.Package)
	}
	if res.ErrorNodes != 0 {
		t.Fatalf("ErrorNodes = %d, want 0", res.ErrorNodes)
	}

	type want struct {
		scip, name, kind, receiver string
		start, end                 int
	}
	p := "python svc billing.service . "
	wants := []want{
		{p + "MAX.", "MAX", "module_var", "", 4, 4},
		{p + "LIMIT.", "LIMIT", "module_var", "", 5, 5},
		{p + "x.", "x", "module_var", "", 7, 7},
		{p + "y.", "y", "module_var", "", 7, 7},
		{p + "Invoice#", "Invoice", "class", "", 10, 23},
		{p + "Invoice#total().", "total", "method", "Invoice", 13, 14},
		{p + "Invoice#fetch().", "fetch", "method", "Invoice", 16, 17},
		{p + "Invoice#Line#", "Line", "class", "Invoice", 19, 23},
		{p + "Invoice#Line#amount().", "amount", "method", "Invoice.Line", 20, 23},
		{p + "Invoice#Line#amount().helper().", "helper", "func", "Invoice.Line", 21, 22},
		{p + "create().", "create", "func", "", 26, 29},
		{p + "create().inner().", "inner", "func", "", 27, 28},
		{p + "load().", "load", "func", "", 32, 33},
	}
	got := scips(res)
	if len(got) != len(wants) {
		t.Fatalf("symbols = %v, want %d", got, len(wants))
	}
	for i, w := range wants {
		s := res.Symbols[i]
		if s.Scip != w.scip || s.Name != w.name || s.Kind != w.kind || s.Receiver != w.receiver ||
			s.LineStart != w.start || s.LineEnd != w.end {
			t.Errorf("symbol %d = {%q %q %q %q %d-%d}, want %+v",
				i, s.Scip, s.Name, s.Kind, s.Receiver, s.LineStart, s.LineEnd, w)
		}
		if s.Language != "python" || s.Roles != 1 || s.Project != "svc" ||
			s.FilePath != "svc/billing/service.py" || s.Package != "billing.service" || s.Partial {
			t.Errorf("symbol %q common fields = %q %d %q %q %q %v",
				s.Scip, s.Language, s.Roles, s.Project, s.FilePath, s.Package, s.Partial)
		}
	}
}

func TestExtractBodyCoversDefinition(t *testing.T) {
	res := extract(t, "svc/m.py", "m", kindsSrc)
	syms := bySCIP(t, res)
	total := mustSym(t, syms, "python svc m . Invoice#total().")
	if total.Body != "def total(self):\n        return 1" {
		t.Errorf("Body = %q", total.Body)
	}
	limit := mustSym(t, syms, "python svc m . LIMIT.")
	if limit.Signature != "LIMIT: int = 10" || limit.Body != "LIMIT: int = 10" {
		t.Errorf("module var Signature/Body = %q / %q", limit.Signature, limit.Body)
	}
}

const docSrc = `class Box(Base, metaclass=Meta):
    '''Holds a value.'''

    @property
    def value(self) -> int:
        """Return the value.

        Details here.
            Indented line.
        """
        return self._v

    @value.setter
    def value(self, v):
        self._v = v

    @staticmethod
    @cache(maxsize=2)
    def make(
        a: int,
        b: str = "x",
    ) -> "Box":  # trailing comment
        return Box()

    def plain(self):
        x = "not a docstring"
        return x
`

func TestExtractDocstringsSignaturesAndSetterCollision(t *testing.T) {
	res := extract(t, "svc/box.py", "box", docSrc)
	syms := bySCIP(t, res)
	p := "python svc box . "

	box := mustSym(t, syms, p+"Box#")
	if box.Signature != "class Box(Base, metaclass=Meta)" {
		t.Errorf("class Signature = %q", box.Signature)
	}
	if box.DocComment != "Holds a value." {
		t.Errorf("class DocComment = %q", box.DocComment)
	}

	getter := mustSym(t, syms, p+"Box#value().")
	if getter.Signature != "@property def value(self) -> int" {
		t.Errorf("getter Signature = %q", getter.Signature)
	}
	if getter.DocComment != "Return the value.\n\nDetails here.\n    Indented line." {
		t.Errorf("getter DocComment = %q", getter.DocComment)
	}
	if getter.LineStart != 4 || !strings.HasPrefix(getter.Body, "@property\n") {
		t.Errorf("decorated LineStart/Body = %d / %q", getter.LineStart, getter.Body)
	}

	setter := mustSym(t, syms, p+"Box#value().[2]")
	if setter.Signature != "@value.setter def value(self, v)" || setter.Kind != "method" || setter.Name != "value" {
		t.Errorf("setter = %q %q %q", setter.Signature, setter.Kind, setter.Name)
	}

	mk := mustSym(t, syms, p+"Box#make().")
	if mk.Signature != `@staticmethod @cache def make(a: int, b: str = "x",) -> "Box"` {
		t.Errorf("multi-line Signature = %q", mk.Signature)
	}
	if mk.DocComment != "" {
		t.Errorf("make DocComment = %q, want empty", mk.DocComment)
	}
	if pl := mustSym(t, syms, p+"Box#plain()."); pl.DocComment != "" {
		t.Errorf("plain DocComment = %q, want empty", pl.DocComment)
	}
}

func TestExtractRedefinitionCollisions(t *testing.T) {
	src := "def f():\n    pass\n\n\ndef f():\n    pass\n\n\nasync def f():\n    pass\n\nX = 1\nX = 2\n"
	res := extract(t, "svc/c.py", "c", src)
	want := []string{"python svc c . f().", "python svc c . f().[2]", "python svc c . f().[3]", "python svc c . X."}
	if got := scips(res); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("scips = %v, want %v", got, want)
	}
	if res.Symbols[3].LineStart != 12 {
		t.Errorf("module var keeps first assignment: LineStart = %d, want 12", res.Symbols[3].LineStart)
	}
}

func exportedMap(res syntax.FileResult) map[string]bool {
	m := make(map[string]bool)
	for _, s := range res.Symbols {
		key := s.Name
		if s.Receiver != "" {
			key = s.Receiver + "." + s.Name
		}
		m[key] = s.Exported
	}
	return m
}

func checkExported(t *testing.T, res syntax.FileResult, want map[string]bool) {
	t.Helper()
	got := exportedMap(res)
	for k, w := range want {
		g, ok := got[k]
		if !ok {
			t.Errorf("missing symbol %q", k)
			continue
		}
		if g != w {
			t.Errorf("Exported[%q] = %v, want %v", k, g, w)
		}
	}
}

func TestExportedUnderscoreRule(t *testing.T) {
	src := `PUBLIC = 1
_HIDDEN = 2
__version__ = "1"


def run():
    pass


def _helper():
    pass


class Api:
    def get(self):
        pass

    def _internal(self):
        pass

    def __init__(self):
        pass

    def __repr__(self):
        pass

    def __mangled(self):
        pass

    class Inner:
        def go(self):
            pass


class _Private:
    def get(self):
        pass


def outer():
    def nested():
        pass

    class Local:
        def m(self):
            pass
`
	res := extract(t, "svc/api.py", "api", src)
	checkExported(t, res, map[string]bool{
		"PUBLIC": true, "_HIDDEN": false, "__version__": false,
		"run": true, "_helper": false,
		"Api": true, "Api.get": true, "Api._internal": false,
		"Api.__init__": true, "Api.__repr__": true, "Api.__mangled": false,
		"Api.Inner": true, "Api.Inner.go": true,
		"_Private": false, "_Private.get": false,
		"outer": true, "nested": false, "Local": false, "Local.m": false,
	})
}

const allBody = `class Shown:
    def m(self):
        pass


class Hidden:
    def m(self):
        pass


def _odd():
    pass


def plain():
    pass
`

func TestExportedLiteralAll(t *testing.T) {
	cases := []struct {
		name string
		head string
		want map[string]bool
	}{
		{
			name: "list",
			head: `__all__ = ["Shown", "_odd"]` + "\n\n\n",
			want: map[string]bool{
				"__all__": false, "Shown": true, "Shown.m": true, "Hidden": false,
				"Hidden.m": false, "_odd": true, "plain": false,
			},
		},
		{
			name: "tuple with mixed quotes",
			head: `__all__ = ('plain', "Hidden",)` + "\n\n\n",
			want: map[string]bool{
				"Shown": false, "Shown.m": false, "Hidden": true, "Hidden.m": true,
				"_odd": false, "plain": true,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := extract(t, "svc/all.py", "all", tc.head+allBody)
			checkExported(t, res, tc.want)
		})
	}
}

func TestExportedDynamicAllFallsBackToUnderscoreRule(t *testing.T) {
	underscore := map[string]bool{
		"__all__": false, "Shown": true, "Shown.m": true, "Hidden": true,
		"Hidden.m": true, "_odd": false, "plain": true,
	}
	heads := map[string]string{
		"concatenation": `__all__ = base + ["Shown"]` + "\n\n\n",
		"augmented":     `__all__ = ["Shown"]` + "\n" + `__all__ += ["plain"]` + "\n\n\n",
		"extend":        `__all__ = ["Shown"]` + "\n" + `__all__.extend(["plain"])` + "\n\n\n",
		"comprehension": `__all__ = [n for n in dir() if not n.startswith("_")]` + "\n\n\n",
		"non-string":    `__all__ = [Shown.__name__]` + "\n\n\n",
	}
	for name, head := range heads {
		t.Run(name, func(t *testing.T) {
			res := extract(t, "svc/all.py", "all", head+allBody)
			checkExported(t, res, underscore)
		})
	}
}

func TestExtractRecoversFromSyntaxError(t *testing.T) {
	src := `def good():
    return 1

x = = 2
class Broken(
def after():
    pass
`
	res := extract(t, "svc/broken.py", "broken", src)
	if res.ErrorNodes < 1 {
		t.Errorf("ErrorNodes = %d, want >= 1", res.ErrorNodes)
	}
	syms := bySCIP(t, res)
	mustSym(t, syms, "python svc broken . good().")
	mustSym(t, syms, "python svc broken . after().")
	if _, ok := syms["python svc broken . Broken#"]; ok {
		t.Errorf("class inside an ERROR subtree was extracted")
	}
}

func TestEmptyModuleUsesPlaceholderPackage(t *testing.T) {
	res := extract(t, "svc/__init__.py", "", "def f():\n    pass\n")
	if res.Package != "" {
		t.Errorf("Package = %q, want empty", res.Package)
	}
	if got := scips(res); len(got) != 1 || got[0] != "python svc _ . f()." {
		t.Errorf("scips = %v", got)
	}
}

func TestCloseTwiceAndExtractAfterClose(t *testing.T) {
	ex, err := python.New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if ex.Language() != "python" {
		t.Errorf("Language = %q", ex.Language())
	}
	var _ syntax.Extractor = ex
	ex.Close()
	ex.Close()
	if _, err := ex.Extract(syntax.FileContext{RelPath: "a.py"}, []byte("x = 1\n")); err == nil {
		t.Errorf("Extract after Close: want error")
	}
}

func TestExtractorIsReusable(t *testing.T) {
	ex := newExtractor(t)
	for i := 0; i < 3; i++ {
		res, err := ex.Extract(syntax.FileContext{RelPath: "svc/m.py", Project: testProject, Module: "m"}, []byte(kindsSrc))
		if err != nil {
			t.Fatalf("Extract #%d: %v", i, err)
		}
		if len(res.Symbols) != 13 {
			t.Fatalf("Extract #%d: %d symbols", i, len(res.Symbols))
		}
	}
}

// --- References (T034) ---

const refsSrc = `import a.b
import a.b as c, d
from m import x as y, z
from m import *
from . import q
from .sub import r
from ..up import s


def top():
    foo()
    mod.bar()
    a.b.baz()
    x[0].qux()
    Widget()
    make().chain()


class Svc(Base, mod.Base2, Generic[T], *extra, metaclass=M):
    setup()

    def run(self):
        self.go()
        cls.make()
        super().run()

        def inner():
            helper()


module_level()
`

// refKey is a comparable view of a reference with FromSymbol replaced by Scip.
type refKey struct {
	Kind, From, Name, Qualifier, Imported, Member string
	Ctor                                          bool
	Line                                          int
}

func refKeys(t *testing.T, res syntax.FileResult, kind string) []refKey {
	t.Helper()
	var out []refKey
	for _, r := range res.Refs {
		if r.Kind != kind {
			continue
		}
		from := ""
		switch {
		case r.FromSymbol == -1:
		case r.FromSymbol >= 0 && r.FromSymbol < len(res.Symbols):
			from = res.Symbols[r.FromSymbol].Scip
		default:
			t.Fatalf("ref %+v: FromSymbol out of range", r)
		}
		out = append(out, refKey{r.Kind, from, r.Name, r.Qualifier, r.Imported, r.Member, r.IsConstructor, r.Line})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func compareRefs(t *testing.T, got, want []refKey) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("got %d refs, want %d", len(got), len(want))
	}
	for i := 0; i < len(got) || i < len(want); i++ {
		var g, w refKey
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g != w {
			t.Errorf("ref %d:\n got  %+v\n want %+v", i, g, w)
		}
	}
}

func TestCallReferences(t *testing.T) {
	res := extract(t, "svc/pkg/sub/mod.py", "pkg.sub.mod", refsSrc)
	p := "python svc pkg.sub.mod . "
	top, svc, run, inner := p+"top().", p+"Svc#", p+"Svc#run().", p+"Svc#run().inner()."
	want := []refKey{
		{Kind: "call", From: top, Name: "foo", Line: 11},
		{Kind: "call", From: top, Name: "bar", Qualifier: "mod", Line: 12},
		{Kind: "call", From: top, Name: "baz", Qualifier: "a.b", Line: 13},
		{Kind: "call", From: top, Name: "qux", Line: 14},
		{Kind: "call", From: top, Name: "Widget", Ctor: true, Line: 15},
		{Kind: "call", From: top, Name: "chain", Line: 16},
		{Kind: "call", From: top, Name: "make", Line: 16},
		{Kind: "call", From: svc, Name: "setup", Line: 20},
		{Kind: "call", From: run, Name: "go", Qualifier: "self", Line: 23},
		{Kind: "call", From: run, Name: "make", Qualifier: "self", Line: 24},
		{Kind: "call", From: run, Name: "run", Qualifier: "super()", Line: 25},
		{Kind: "call", From: inner, Name: "helper", Line: 28},
		{Kind: "call", From: "", Name: "module_level", Line: 31},
	}
	compareRefs(t, refKeys(t, res, syntax.RefCall), want)
}

func TestBaseReferences(t *testing.T) {
	res := extract(t, "svc/pkg/sub/mod.py", "pkg.sub.mod", refsSrc)
	svc := "python svc pkg.sub.mod . Svc#"
	want := []refKey{
		{Kind: "base", From: svc, Name: "Base", Line: 19},
		{Kind: "base", From: svc, Name: "Base2", Qualifier: "mod", Line: 19},
		{Kind: "base", From: svc, Name: "Generic", Line: 19},
	}
	compareRefs(t, refKeys(t, res, syntax.RefBase), want)
}

func TestImportReferences(t *testing.T) {
	res := extract(t, "svc/pkg/sub/mod.py", "pkg.sub.mod", refsSrc)
	want := []refKey{
		{Kind: "import", Name: "a", Imported: "a.b", Line: 1},
		{Kind: "import", Name: "c", Imported: "a.b", Line: 2},
		{Kind: "import", Name: "d", Imported: "d", Line: 2},
		{Kind: "import", Name: "y", Imported: "m", Member: "x", Line: 3},
		{Kind: "import", Name: "z", Imported: "m", Member: "z", Line: 3},
		{Kind: "import", Name: "*", Imported: "m", Line: 4},
		{Kind: "import", Name: "q", Imported: "pkg.sub", Member: "q", Line: 5},
		{Kind: "import", Name: "r", Imported: "pkg.sub.sub", Member: "r", Line: 6},
		{Kind: "import", Name: "s", Imported: "pkg.up", Member: "s", Line: 7},
	}
	compareRefs(t, refKeys(t, res, syntax.RefImport), want)
}

func TestRelativeImportsFromPackageInit(t *testing.T) {
	src := "from . import q\nfrom .x import y\nfrom .. import z\nfrom ...too.far import w\n"
	res := extract(t, "svc/pkg/sub/__init__.py", "pkg.sub", src)
	want := []refKey{
		{Kind: "import", Name: "q", Imported: "pkg.sub", Member: "q", Line: 1},
		{Kind: "import", Name: "y", Imported: "pkg.sub.x", Member: "y", Line: 2},
		{Kind: "import", Name: "z", Imported: "pkg", Member: "z", Line: 3},
		{Kind: "import", Name: "w", Imported: "too.far", Member: "w", Line: 4},
	}
	compareRefs(t, refKeys(t, res, syntax.RefImport), want)
}

func TestFunctionLocalImportIsModuleLevelRef(t *testing.T) {
	res := extract(t, "svc/m.py", "m", "def f():\n    import json\n    return json.dumps(1)\n")
	want := []refKey{{Kind: "import", Name: "json", Imported: "json", Line: 2}}
	compareRefs(t, refKeys(t, res, syntax.RefImport), want)
}

// Nested marks imports inside a function or class body: they bind no name of
// the module, so they are never re-exports (spec 004 R3).
func TestNestedImportFlag(t *testing.T) {
	src := "from a import x\ntry:\n    import b\nexcept ImportError:\n    b = None\n" +
		"def f():\n    from c import y\nclass K:\n    import d\n"
	res := extract(t, "svc/m.py", "m", src)
	got := map[string]bool{}
	for _, r := range res.Refs {
		if r.Kind == syntax.RefImport {
			got[r.Imported] = r.Nested
		}
	}
	want := map[string]bool{"a": false, "b": false, "c": true, "d": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("nested = %v, want %v", got, want)
	}
	if res.Project != testProject.Key {
		t.Errorf("FileResult.Project = %q, want %q", res.Project, testProject.Key)
	}
}

// --- Real fixture ---

const smokeRepo = "../../../testdata/smoke-repo"

func extractFixture(t *testing.T, relPath string) syntax.FileResult {
	t.Helper()
	idx := syntax.BuildProjectIndex([]string{
		"services/reports/pyproject.toml",
		"services/notify/pyproject.toml",
	}, nil)
	src, err := os.ReadFile(filepath.Join(smokeRepo, filepath.FromSlash(relPath)))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	ex := newExtractor(t)
	fc := syntax.FileContext{
		RelPath: relPath,
		Project: idx.ProjectFor("python", relPath),
		Module:  idx.PythonModulePath(relPath),
	}
	res, err := ex.Extract(fc, src)
	if err != nil {
		t.Fatalf("Extract %s: %v", relPath, err)
	}
	if res.ErrorNodes != 0 {
		t.Fatalf("%s: ErrorNodes = %d", relPath, res.ErrorNodes)
	}
	return res
}

func hasRef(refs []refKey, want refKey) bool {
	for _, r := range refs {
		if r == want {
			return true
		}
	}
	return false
}

func TestFixtureReportsService(t *testing.T) {
	res := extractFixture(t, "services/reports/reports/service.py")
	if res.Package != "reports.service" {
		t.Fatalf("Package = %q", res.Package)
	}
	syms := bySCIP(t, res)
	p := "python services/reports reports.service . "
	for scip, exported := range map[string]bool{
		p + "SalesReport#":         true,
		p + "make_report().":       true,
		p + "BaseReport#":          false,
		p + "TaxReport#":           false,
		p + "_private_helper().":   false,
		p + "build_rows().":        false,
		p + "SalesReport#total().": true,
		p + "BaseReport#render().": false,
	} {
		s := mustSym(t, syms, scip)
		if s.Exported != exported {
			t.Errorf("%s Exported = %v, want %v", scip, s.Exported, exported)
		}
		if s.Project != "services/reports" {
			t.Errorf("%s Project = %q", scip, s.Project)
		}
	}
	if _, ok := syms[p+"BaseReport#title."]; ok {
		t.Errorf("class attributes must not become symbols")
	}

	bases := refKeys(t, res, syntax.RefBase)
	for _, cls := range []string{"SalesReport#", "TaxReport#"} {
		want := refKey{Kind: "base", From: p + cls, Name: "BaseReport"}
		found := false
		for _, b := range bases {
			b.Line = 0
			if b == want {
				found = true
			}
		}
		if !found {
			t.Errorf("missing base ref %+v in %+v", want, bases)
		}
	}
	if len(bases) != 2 {
		t.Errorf("base refs = %+v, want 2", bases)
	}

	calls := refKeys(t, res, syntax.RefCall)
	for _, want := range []refKey{
		{Kind: "call", From: p + "BaseReport#render().", Name: "_format", Qualifier: "self", Line: 17},
		{Kind: "call", From: p + "SalesReport#summary().", Name: "_format", Qualifier: "self", Line: 32},
		{Kind: "call", From: p + "TaxReport#__init__().", Name: "__init__", Qualifier: "super()", Line: 39},
		{Kind: "call", From: p + "make_report().", Name: "build_rows", Line: 55},
		{Kind: "call", From: p + "make_report().", Name: "SalesReport", Ctor: true, Line: 56},
		{Kind: "call", From: p + "make_report().", Name: "save", Line: 57},
		{Kind: "call", From: p + "make_report().", Name: "render", Qualifier: "report", Line: 57},
		{Kind: "call", From: p + "build_rows().", Name: "_private_helper", Line: 51},
	} {
		if !hasRef(calls, want) {
			t.Errorf("missing call ref %+v", want)
		}
	}

	imports := refKeys(t, res, syntax.RefImport)
	wantImports := []refKey{{Kind: "import", Name: "save", Imported: "reports.util", Member: "save", Line: 3}}
	compareRefs(t, imports, wantImports)
}

func TestFixtureReportsUtilAndNotify(t *testing.T) {
	util := extractFixture(t, "services/reports/reports/util.py")
	if got := scips(util); strings.Join(got, "|") !=
		"python services/reports reports.util . save().|python services/reports reports.util . charge()." {
		t.Errorf("util scips = %v", got)
	}

	send := extractFixture(t, "services/notify/notify/send.py")
	syms := bySCIP(t, send)
	sendSym := mustSym(t, syms, "python services/notify notify.send . send().")
	if sendSym.Project != "services/notify" || !sendSym.Exported {
		t.Errorf("send symbol = %+v", sendSym)
	}
	calls := refKeys(t, send, syntax.RefCall)
	from := "python services/notify notify.send . send()."
	for _, want := range []refKey{
		{Kind: "call", From: from, Name: "save", Line: 21},
		{Kind: "call", From: from, Name: "build_rows", Line: 21},
	} {
		if !hasRef(calls, want) {
			t.Errorf("missing call ref %+v in %+v", want, calls)
		}
	}
}

// TestScipManagerSlotCarriesProject pins FR-011 across projects: the project
// key fills the manager slot (spaces escaped), and the implicit root project
// keeps ".".
func TestScipManagerSlotCarriesProject(t *testing.T) {
	src := []byte("def run():\n    pass\n")
	cases := []struct {
		project syntax.Project
		want    string
	}{
		{syntax.Project{Language: "python"}, "python . app.main . run()."},
		{syntax.Project{Language: "python", Key: "svc/a", Root: "svc/a"}, "python svc/a app.main . run()."},
		{syntax.Project{Language: "python", Key: "my svc", Root: "my svc"}, "python my%20svc app.main . run()."},
	}
	for _, c := range cases {
		res, err := newExtractor(t).Extract(syntax.FileContext{RelPath: "x/app/main.py", Project: c.project, Module: "app.main"}, src)
		if err != nil {
			t.Fatalf("Extract: %v", err)
		}
		if got := scips(res); len(got) != 1 || got[0] != c.want {
			t.Errorf("project %q: scips = %v, want [%s]", c.project.Key, got, c.want)
		}
	}
}

// --- data-access facts (spec 003, data-model.md § In-memory facts) ---

const factsSrc = `from shop_lib.data import thing

TABLE = "users"
db.connect("main")


class Containers(StrEnum):
    users = "users"
    invoices: str = 'invoices'
    groups = auto()
    archive = f"arc"

    class Nested:
        GROUPS = """groups"""

    def method(self):
        LOCAL = "x"


class Repo:
    async def get(self, q):
        items = self.containers[Containers.users].query_items(q)
        c = self.containers[Containers.users]
        c.read_item("id-1", partition_key=r"pk")
        await (db.query(Containers.users, *rest, **kw))
        deep = a.b.c.d.e
        self.cache = c
        x, y = 1, 2
        super().get(q)
        return items
`

// extractFacts is extract; the facts are collected in every run (spec 011).
func extractFacts(t *testing.T, relPath, module, src string) syntax.FileResult {
	t.Helper()
	res, err := newExtractor(t).Extract(syntax.FileContext{RelPath: relPath, Project: testProject, Module: module}, []byte(src))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	return res
}

// fromName is the enclosing symbol's name, or "-" at module level.
func fromName(t *testing.T, res syntax.FileResult, from int) string {
	t.Helper()
	switch {
	case from == -1:
		return "-"
	case from >= 0 && from < len(res.Symbols):
		return res.Symbols[from].Name
	}
	t.Fatalf("FromSymbol %d out of range", from)
	return ""
}

func callFacts(t *testing.T, res syntax.FileResult) []string {
	t.Helper()
	var out []string
	for _, c := range res.Calls {
		if c.Expr.Kind != syntax.ExprCall {
			t.Errorf("call fact at line %d has kind %q", c.Line, c.Expr.Kind)
		}
		out = append(out, fmt.Sprintf("%d %s %s", c.Line, fromName(t, res, c.FromSymbol), c.Expr))
	}
	sort.Strings(out)
	return out
}

func assignFacts(t *testing.T, res syntax.FileResult) []string {
	t.Helper()
	var out []string
	for _, a := range res.Assigns {
		out = append(out, fmt.Sprintf("%d %s %s = %s", a.Line, fromName(t, res, a.FromSymbol), a.Target, a.Value))
	}
	sort.Strings(out)
	return out
}

func compareFacts(t *testing.T, what string, got, want []string) {
	t.Helper()
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s:\n got:\n  %s\n want:\n  %s", what, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestFactsCalls(t *testing.T) {
	res := extractFacts(t, "svc/pkg/data/containers.py", "pkg.data.containers", factsSrc)
	compareFacts(t, "calls", callFacts(t, res), []string{
		`4 - db.connect("main")`,
		`10 Containers auto()`,
		`22 get self.containers[Containers.users].query_items(q)`,
		`24 get c.read_item("id-1", partition_key="pk")`,
		`25 get db.query(Containers.users, ?, ?)`,
		`29 get super().get(q)`,
		`29 get super()`,
	})

	// The receiver chain, structurally (research R2).
	var qi *syntax.Call
	for i := range res.Calls {
		if res.Calls[i].Expr.Text == "query_items" {
			qi = &res.Calls[i]
		}
	}
	if qi == nil {
		t.Fatal("no query_items call fact")
	}
	sub := qi.Expr.Recv
	if sub == nil || sub.Kind != syntax.ExprSubscript || len(sub.Args) != 1 {
		t.Fatalf("query_items Recv = %+v, want a subscript with one index", sub)
	}
	if r := sub.Recv; r == nil || r.Kind != syntax.ExprAttr || r.Text != "containers" ||
		r.Recv == nil || r.Recv.Kind != syntax.ExprName || r.Recv.Text != "self" {
		t.Errorf("subscript Recv = %+v, want attr containers on name self", r)
	}
	if idx := sub.Args[0]; idx.Kind != syntax.ExprAttr || idx.Text != "users" || idx.Recv.Text != "Containers" {
		t.Errorf("subscript index = %+v, want attr Containers.users", idx)
	}
	if len(qi.Expr.Args) != 1 || qi.Expr.Args[0].Kind != syntax.ExprName || qi.Expr.Args[0].Text != "q" {
		t.Errorf("query_items args = %+v, want [name q]", qi.Expr.Args)
	}

	for _, c := range res.Calls {
		if c.Expr.Text != "read_item" {
			continue
		}
		if len(c.Expr.Args) != 2 {
			t.Fatalf("read_item args = %+v", c.Expr.Args)
		}
		if a := c.Expr.Args[0]; a.Kind != syntax.ExprString || a.Text != "id-1" || a.Key != "" {
			t.Errorf("read_item arg 0 = %+v, want positional string id-1", a)
		}
		if a := c.Expr.Args[1]; a.Kind != syntax.ExprString || a.Text != "pk" || a.Key != "partition_key" {
			t.Errorf("read_item arg 1 = %+v, want keyword partition_key string pk", a)
		}
	}
}

func TestFactsAssigns(t *testing.T) {
	res := extractFacts(t, "svc/pkg/data/containers.py", "pkg.data.containers", factsSrc)
	compareFacts(t, "assigns", assignFacts(t, res), []string{
		`3 - TABLE = "users"`,
		`17 method LOCAL = "x"`,
		`22 get items = self.containers[Containers.users].query_items(q)`,
		`23 get c = self.containers[Containers.users]`,
		`26 get deep = a.b.c.d.e`,
	})
}

func TestFactsConstants(t *testing.T) {
	res := extractFacts(t, "svc/pkg/data/containers.py", "pkg.data.containers", factsSrc)
	want := []syntax.Constant{
		{Class: "pkg.data.containers.Containers", Name: "users", Value: "users", Line: 8},
		{Class: "pkg.data.containers.Containers", Name: "invoices", Value: "invoices", Line: 9},
		{Class: "pkg.data.containers.Containers.Nested", Name: "GROUPS", Value: "groups", Line: 14},
	}
	if !reflect.DeepEqual(res.Constants, want) {
		t.Errorf("constants:\n got  %+v\n want %+v", res.Constants, want)
	}
}

func TestFactsDoNotChangeSymbolsOrRefs(t *testing.T) {
	res := extractFacts(t, "svc/pkg/data/containers.py", "pkg.data.containers", factsSrc)
	p := "python svc pkg.data.containers . "
	wantSyms := []string{
		p + "TABLE.", p + "Containers#", p + "Containers#Nested#", p + "Containers#method().",
		p + "Repo#", p + "Repo#get().",
	}
	if got := scips(res); strings.Join(got, "\n") != strings.Join(wantSyms, "\n") {
		t.Errorf("symbols:\n got  %v\n want %v", got, wantSyms)
	}
	var calls []string
	for _, r := range res.Refs {
		if r.Kind == syntax.RefCall {
			calls = append(calls, fmt.Sprintf("%d %s.%s", r.Line, r.Qualifier, r.Name))
		}
	}
	wantCalls := []string{"4 db.connect", "10 .auto", "22 .query_items", "24 c.read_item", "25 db.query", "29 super().get"}
	if strings.Join(calls, "|") != strings.Join(wantCalls, "|") {
		t.Errorf("call refs:\n got  %v\n want %v", calls, wantCalls)
	}
}

func TestFactsDeepReceiverKeepsSelf(t *testing.T) {
	src := `class Repo:
    def get(self, q):
        self.archive.containers[C.groups].query_items(q)
        self.containers[shop_lib.data.Names.users].read_item(q)
        deep = a.b.c.d.e.f.g
`
	res := extractFacts(t, "svc/pkg/repo.py", "pkg.repo", src)
	compareFacts(t, "calls", callFacts(t, res), []string{
		`3 get self.archive.containers[C.groups].query_items(q)`,
		`4 get self.containers[shop_lib.data.Names.users].read_item(q)`,
	})
	compareFacts(t, "assigns", assignFacts(t, res), []string{
		`5 get deep = ?.b.c.d.e.f.g`, // depth > MaxExprDepth is other
	})
	// call(1) -> subscript(2) -> attr containers(3) -> attr archive(4) -> name self(5)
	r := res.Calls[0].Expr.Recv.Recv.Recv.Recv
	if r == nil || r.Kind != syntax.ExprName || r.Text != "self" {
		t.Errorf("chain root = %+v, want name self", r)
	}
}

func TestFactsConstantInProjectRootInit(t *testing.T) {
	res := extractFacts(t, "svc/__init__.py", "", "class Names:\n    USERS = \"users\"\n")
	want := []syntax.Constant{{Class: "Names", Name: "USERS", Value: "users", Line: 2}}
	if !reflect.DeepEqual(res.Constants, want) {
		t.Errorf("constants = %+v, want %+v", res.Constants, want)
	}
}

// Parameters and loop, with, except, walrus, tuple and annotation-only
// targets are function-local names (T026 I-2): they shadow module-level
// names and imports. A module-level loop target is no local.
func TestFactsLocals(t *testing.T) {
	src := `for top in items: pass
def f(a, b: int, c=1, d: str = "", *args, e, **kw):
    for x, (y, z) in items: pass
    with open(p) as fh, g() as (h1, h2): pass
    try: pass
    except Exception as err: pass
    if (w := 3): pass
    t1, t2 = 1, 2
    [l1, *l2] = 3
    ann: int
    q = lambda la, lb=1: la
    [cx for cx in ys]
    self.attr = 1
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	var got []string
	for _, l := range res.Locals {
		from := "<module>"
		if l.FromSymbol >= 0 {
			from = res.Symbols[l.FromSymbol].Name
		}
		got = append(got, fmt.Sprintf("%d %s %s", l.Line, from, l.Name))
	}
	want := []string{
		"1 <module> top", // a module-level binder (spec 011)
		"2 f a", "2 f b", "2 f c", "2 f d", "2 f args", "2 f e", "2 f kw",
		"3 f x", "3 f y", "3 f z",
		"4 f fh", "4 f h1", "4 f h2",
		"6 f err",
		"7 f w",
		"8 f t1", "8 f t2",
		"9 f l1", "9 f l2",
		"10 f ann",
		"11 f la", "11 f lb",
		"12 f cx",
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("locals:\n got  %v\n want %v", got, want)
	}
	if plain := extract(t, "svc/pkg/m.py", "pkg.m", src); !reflect.DeepEqual(plain.Locals, res.Locals) {
		t.Errorf("Facts false: got %d locals, want the %d of a Facts run (bindings in every run, T027)", len(plain.Locals), len(res.Locals))
	}
}

// A conditional value keeps both branches and None is a null value; an
// annotation is a declared local that binds no value of its own, and a
// union annotation lists its members (T027: a receiver bound to more than
// one type gets one candidate per type).
func TestFactsBindingTypes(t *testing.T) {
	src := `def f(c, d):
    a = A() if c else B()
    b = None
    s: A | B = A()
    t: "Optional[A]"
    u: Union[A, mod.B, None]
    v: int
    w = (A() if c else (B() if d else None))
    k: int = 3
x: "A | B" = A()
y: A = A()
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	compareFacts(t, "assigns", assignFacts(t, res), []string{
		`10 - x = A()`,
		`11 - y = A()`,
		`2 f a = <A() | B()>`,
		`3 f b = null`,
		`4 f s = A()`,
		`8 f w = <A() | <B() | null>>`,
		`9 f k = {lit 3}`,
	})
	var got []string
	for _, l := range res.Locals {
		if l.Declared || l.Union != nil {
			got = append(got, fmt.Sprintf("%d %s %s declared=%v %v", l.Line, fromName(t, res, l.FromSymbol), l.Name, l.Declared, l.Union))
		}
	}
	sort.Strings(got)
	compareFacts(t, "declared locals", got, []string{
		"10 - x declared=true [A B]",
		"11 - y declared=true []", // spec 005: a single declared type, now recorded with a value (Type A)
		"4 f s declared=true [A B]",
		"5 f t declared=true []",
		"6 f u declared=true [A mod.B]",
		"7 f v declared=true []",
		"9 f k declared=true []",
	})
}

// Fields a class binds (T027 fix round 1): `self.x = v` and `self.x: T`
// in a method, `x = v` and `x: T` in a class body; a local attribute
// (`other.x = v`) is no field of the class. Aliased and Optional unions
// parse too.
func TestFactsFields(t *testing.T) {
	src := `import typing as t
class Svc:
    db: A | B
    plain = A()
    def __init__(self, store, c):
        self.store = store
        self.db = A() if c else B()
        self.other: t.Union[A, mod.B] = A()
        self.opt: Optional[A] = None
        self.either: t.Optional[A | B]
        other.x = A()
    def reset(self):
        self.store = None
        self.inner.kept = A()
        self.pair, holder.pair = make()
def swap(holder):
    holder.store = B()
holder.db = None
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	var got []string
	for _, f := range res.Fields {
		v := "-"
		if f.Value != nil {
			v = f.Value.String()
		}
		from := "-"
		if f.FromSymbol >= 0 {
			from = fromName(t, res, f.FromSymbol)
		}
		out := ""
		if f.Outside {
			out = " outside"
		}
		got = append(got, fmt.Sprintf("%d %s %s = %s %v%s", f.Line, from, f.Name, v, f.Union, out))
	}
	sort.Strings(got)
	compareFacts(t, "fields", got, []string{
		"10 __init__ either = - [A B]",
		"11 __init__ x = - [] outside", // another object's attribute
		"13 reset store = null []",
		"14 reset kept = - [] outside", // self.inner.kept
		"15 reset pair = - [] outside",
		"15 reset pair = ? []", // self.pair in a tuple target: a value nobody recorded
		"17 swap store = - [] outside",
		"18 - db = - [] outside",
		"3 Svc db = - [A B]",
		"4 Svc plain = A() []",
		"6 __init__ store = store []",
		"7 __init__ db = <A() | B()> []",
		"8 __init__ other = A() [A mod.B]",
		"9 __init__ opt = null []",
	})
	if plain := extract(t, "svc/pkg/m.py", "pkg.m", src); !reflect.DeepEqual(plain.Fields, res.Fields) {
		t.Errorf("Facts false: got %d fields, want the %d of a Facts run (bindings in every run, T027)", len(plain.Fields), len(res.Fields))
	}
}

// A parameter's union annotation bounds the caller's value (T027 fix round
// 2, A4): the Local lists the members; a single type or no annotation
// lists none.
func TestFactsParameterUnions(t *testing.T) {
	src := `def f(self, a: A | B, b: Union[A, mod.B] = None, c: Optional[A] = None, d: A, e, *args: A | B, **kw):
    pass
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	var got []string
	for _, l := range res.Locals {
		got = append(got, fmt.Sprintf("%s declared=%v %v", l.Name, l.Declared, l.Union))
	}
	sort.Strings(got)
	compareFacts(t, "parameters", got, []string{
		"a declared=false [A B]",
		"args declared=false []",
		"b declared=false [A mod.B]",
		"c declared=false []",
		"d declared=false []",
		"e declared=false []",
		"kw declared=false []",
		"self declared=false []",
	})
}

// (I-1 shape 2) A literal or a builtin collection display is recorded as a
// literal value, so a receiver bound to one has a known type that is no
// library's; a plain string stays a string, a call to dict() a call.
func TestFactsLiteralValues(t *testing.T) {
	src := `SETTINGS = {}
NAMES = ["a"]
COUNT = 3
RATIO = 0.5
FLAG = True
PAIR = (1, 2)
SEEN = {1}
SQUARES = [x * x for x in range(3)]
INDEX = {k: v for k, v in PAIRS}
LABEL = f"v{COUNT}"
JOINED = "a" "b"
PLAIN = "users"
EMPTY = dict()
HEX = 0x10
BIG = 1_000
OFF = False
class Svc:
    def __init__(self):
        self.cache = {}
        self.items = []
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	compareFacts(t, "assigns", assignFacts(t, res), []string{
		`1 - SETTINGS = {lit}`,
		`2 - NAMES = {lit}`,
		`3 - COUNT = {lit 3}`,
		`4 - RATIO = {lit}`,
		`5 - FLAG = {lit True}`,
		`6 - PAIR = {lit}`,
		`7 - SEEN = {lit}`,
		`8 - SQUARES = {lit}`,
		`9 - INDEX = {lit}`,
		`10 - LABEL = concat("v", COUNT)`,
		`11 - JOINED = {lit}`,
		`12 - PLAIN = "users"`,
		`13 - EMPTY = dict()`,
		`14 - HEX = {lit}`,
		`15 - BIG = {lit}`,
		`16 - OFF = {lit False}`,
	})
	var fields []string
	for _, f := range res.Fields {
		fields = append(fields, fmt.Sprintf("%d %s = %s", f.Line, f.Name, f.Value))
	}
	compareFacts(t, "fields", fields, []string{"19 cache = {lit}", "20 items = {lit}"})
}

// Spec 005 (R1): a single declared type travels on the binding facts:
// Local.Type for typed parameters, annotated locals (with or without a
// value) and annotated module-level names, Field.Type for class-body and
// `self.x` annotations (kept without a value). Two or more members keep
// Union and no Type.
func TestFactsDeclaredTypes(t *testing.T) {
	src := `import typing
import typing as t
from typing import TypeVar, Any, Optional
T = TypeVar("T", bound=Base)
U = typing.TypeVar("U")
P = t.ParamSpec("P")
Ts = TypeVarTuple("Ts")
def f(a: User, b: "Repo" = None, c: Optional[User] = None, d: User | None, e: Union[User, None],
      g: list[User], h: typing.List[User], i: collections.abc.Sequence[X], j: mod.Store,
      k: A | B, l: Any, m: typing.Any, n: object, o: type[User], p: Type[User], q: typing.Type[User],
      r: T, s: U, u: P, v: Ts, w, *args: A, **kw: A):
    x: Repo
    y: Repo = make()
    z: typing.Optional[Repo] = None
    zz: "mod.Repo | None"
    q1: A | B = A()
def g2[X](a: X, b: User):
    pass
class Box[Y]:
    inner: Y
    other: Y2
    def put[Z](self, a: Z, b: Y, c: Y2):
        pass
mod_a: Repo
mod_b: Repo = make()
mod_c: Any
mod_d: A | B
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	var got []string
	for _, l := range res.Locals {
		if l.Type != "" || l.Union != nil || l.Declared {
			got = append(got, fmt.Sprintf("%s %s declared=%v type=%q %v", fromName(t, res, l.FromSymbol), l.Name, l.Declared, l.Type, l.Union))
		}
	}
	sort.Strings(got)
	compareFacts(t, "locals", got, []string{
		`- mod_a declared=true type="Repo" []`,
		`- mod_b declared=true type="Repo" []`,
		`- mod_d declared=true type="" [A B]`,
		`f a declared=false type="User" []`,
		`f b declared=false type="Repo" []`,
		`f c declared=false type="User" []`,
		`f d declared=false type="User" []`,
		`f e declared=false type="User" []`,
		`f g declared=false type="list" []`,
		`f h declared=false type="typing.List" []`,
		`f i declared=false type="collections.abc.Sequence" []`,
		`f j declared=false type="mod.Store" []`,
		`f k declared=false type="" [A B]`,
		`f q1 declared=true type="" [A B]`,
		`f x declared=true type="Repo" []`,
		`f y declared=true type="Repo" []`,
		`f z declared=true type="Repo" []`,
		`f zz declared=true type="mod.Repo" []`,
		`g2 b declared=false type="User" []`,
		`put c declared=false type="Y2" []`,
	})
	var fields []string
	for _, f := range res.Fields {
		fields = append(fields, fmt.Sprintf("%s %s type=%q", fromName(t, res, f.FromSymbol), f.Name, f.Type))
	}
	compareFacts(t, "fields", fields, []string{`Box other type="Y2"`}) // inner: Y is a type parameter, no Field
}

func TestFactsDeclaredFieldTypes(t *testing.T) {
	src := `class Svc:
    db: Store
    opt: Optional[Store] = None
    plain = A()
    either: A | B
    nothing: Any
    def __init__(self, store: Store):
        self.store: Store
        self.valued: Repo = make()
        self.maybe: "Repo | None" = None
        self.many: A | B
        self.generic: dict[str, X]
        self.untyped = store
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	var got []string
	for _, f := range res.Fields {
		v := "-"
		if f.Value != nil {
			v = f.Value.String()
		}
		got = append(got, fmt.Sprintf("%d %s %s = %s type=%q %v", f.Line, fromName(t, res, f.FromSymbol), f.Name, v, f.Type, f.Union))
	}
	sort.Strings(got)
	compareFacts(t, "fields", got, []string{
		`10 __init__ maybe = null type="Repo" []`,
		`11 __init__ many = - type="" [A B]`,
		`12 __init__ generic = - type="dict" []`,
		`13 __init__ untyped = store type="" []`,
		`2 Svc db = - type="Store" []`,
		`3 Svc opt = null type="Store" []`,
		`4 Svc plain = A() type="" []`,
		`5 Svc either = - type="" [A B]`,
		`8 __init__ store = - type="Store" []`,
		`9 __init__ valued = make() type="Repo" []`,
	})
}

// Symbol.Abstract marks a method with no body to dispatch to (spec 005 R6).
func TestAbstractFlag(t *testing.T) {
	src := `import abc
from abc import ABC, ABCMeta, abstractmethod
from typing import Protocol
import typing

class A(ABC):
    @abstractmethod
    def m1(self): ...
    @abc.abstractmethod
    def m2(self): return 1
    @property
    @abstractmethod
    def m3(self): ...
    @classmethod
    @abc.abstractmethod
    def m4(cls): pass
    def b1(self): ...
    def b2(self): pass
    def b3(self):
        """doc"""
    def b4(self):
        """doc"""
        raise NotImplementedError
    def b5(self): raise NotImplementedError("x")
    def c1(self): return 1
    def c2(self):
        print(1)
        ...
    def c3(self): raise ValueError()

class P(Protocol):
    def p1(self) -> int: ...

class TP(typing.Protocol[int]):
    def p2(self): ...

class M(metaclass=ABCMeta):
    def q1(self): ...

class M2(Base, metaclass=abc.ABCMeta):
    def q2(self): ...

class AB(abc.ABC):
    def r1(self): ...

class Plain:
    def s1(self): ...
    def s2(self): pass
    @abstractmethod
    def s3(self): ...

def top(): ...
@abstractmethod
def top2(): ...

class Outer(ABC):
    def run(self):
        def inner(): ...
`
	res := extract(t, "pkg/m.py", "pkg.m", src)
	want := map[string]bool{
		"m1": true, "m2": true, "m3": true, "m4": true,
		"b1": true, "b2": true, "b3": true, "b4": true, "b5": true,
		"c1": false, "c2": false, "c3": false,
		"p1": true, "p2": true, "q1": true, "q2": true, "r1": true,
		"s1": false, "s2": false, "s3": true,
		"top": false, "top2": false, "inner": false, "run": false,
		"A": false, "P": false,
	}
	seen := map[string]bool{}
	for _, s := range res.Symbols {
		if abs, ok := want[s.Name]; ok {
			seen[s.Name] = true
			if s.Abstract != abs {
				t.Errorf("%s Abstract = %v, want %v", s.Name, s.Abstract, abs)
			}
		}
	}
	for k := range want {
		if !seen[k] {
			t.Errorf("symbol %s not found", k)
		}
	}
}

// A bare special form declares no type (spec 005 R1).
func TestDeclaredTypeSpecialForms(t *testing.T) {
	src := `import typing
import typing as t
from typing import Final, ClassVar, Self, Annotated, Callable, NoReturn, Never, LiteralString
def f(a: Final, b: ClassVar, c: Self, d: Annotated, e: Callable, f1: Callable[[int], str], g: NoReturn,
      h: Never, i: LiteralString, j: typing.Final, k: t.Self, l: typing.Callable[..., int], m: t.LiteralString, n: User):
    pass
`
	res := extractFacts(t, "pkg/m.py", "pkg.m", src)
	for _, l := range res.Locals {
		if l.Name == "n" {
			if l.Type != "User" {
				t.Errorf("n type = %q, want User", l.Type)
			}
		} else if l.Type != "" {
			t.Errorf("%s type = %q, want none", l.Name, l.Type)
		}
	}
}

// Spec 011 (R4): f-strings and `+` chains with a string literal operand are
// ExprConcat with ordered parts; format specs and conversions are dropped.
func TestFactsConcat(t *testing.T) {
	for _, c := range []struct{ expr, want string }{
		{`f"a{x}b"`, `concat("a", x, "b")`},
		{`f"{x!r:>8}"`, `concat(?)`}, // a conversion or format spec: any text
		{`f"{x:03d}/{y}"`, `concat(?, "/", y)`},
		{`f"{x=}"`, `concat(?)`},
		{`f"/items/{a.b}/{c}"`, `concat("/items/", a.b, "/", c)`},
		{`f"{{lit}}{x}"`, `concat("{lit}", x)`},
		{`f"plain"`, `concat("plain")`},
		{`"a" + x`, `concat("a", x)`},
		{`x + "a"`, `concat(x, "a")`},
		{`"a" + x + "b"`, `concat("a", x, "b")`},
		{`"a" + (x + "b")`, `concat("a", x, "b")`},
		{`a + b`, `?`},
		{`"%s" % x`, `?`},
		{`b"raw"`, `{lit}`},
		{`"a" "b"`, `{lit}`},
	} {
		res := extractFacts(t, "svc/pkg/m.py", "pkg.m", "v = "+c.expr+"\n")
		if len(res.Assigns) != 1 {
			t.Errorf("%s: got %d assigns", c.expr, len(res.Assigns))
			continue
		}
		if got := res.Assigns[0].Value.String(); got != c.want {
			t.Errorf("%s: got %s, want %s", c.expr, got, c.want)
		}
	}
}

func TestFactsArgPos(t *testing.T) {
	src := `f(a, key=v)
g(x); h(  y, *rest)
class C:
    def m(self):
        return super().m(
            p,
            q=r,
        )
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	var got []string
	for _, c := range res.Calls {
		if len(c.ArgPos) != len(c.Expr.Args) {
			t.Errorf("%s: %d positions for %d args", c.Expr, len(c.ArgPos), len(c.Expr.Args))
		}
		got = append(got, fmt.Sprintf("%d %s %v", c.Line, c.Expr.Text, c.ArgPos))
	}
	compareFacts(t, "arg positions", got, []string{
		"1 f [{1 2} {1 9}]",
		"2 g [{2 2}]",
		"2 h [{2 10} {2 13}]",
		"5 super []",
		"5 m [{6 12} {7 14}]",
	})
}

func TestFactsAugmented(t *testing.T) {
	src := `total = 0
total += 1
class C:
    n += 1
    def m(self):
        s = "a"
        s += "b"
        self.p += s
        self.q = "x"
        other.r += 1
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	var got []string
	for _, a := range res.Assigns {
		got = append(got, fmt.Sprintf("assign %d %s %s aug=%v", a.Line, a.Target, a.Value, a.Aug))
	}
	for _, f := range res.Fields {
		if f.Outside {
			got = append(got, fmt.Sprintf("outside %d %s aug=%v value=%v", f.Line, f.Name, f.Aug, f.Value))
		} else if f.Value != nil {
			got = append(got, fmt.Sprintf("field %d %s %s aug=%v", f.Line, f.Name, f.Value, f.Aug))
		}
	}
	compareFacts(t, "augmented", got, []string{
		"assign 1 total {lit 0} aug=false",
		"assign 2 total {lit 1} aug=true",
		"assign 6 s \"a\" aug=false",
		"assign 7 s \"b\" aug=true",
		"field 4 n {lit 1} aug=true",
		"field 8 p s aug=true",
		"field 9 q \"x\" aug=false",
		"outside 10 r aug=true value=<nil>",
	})
}

func TestFactsParams(t *testing.T) {
	src := `def f(self, a, b=1, *args, k, d="x", **kw): ...
def g(p: str = "z", /, q: int = 2, *, r, **opts: int): ...
def h(x):
    return lambda y, z=3: y
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	var got []string
	for _, l := range res.Locals {
		def := "-"
		if l.Default != nil {
			def = l.Default.String()
		}
		got = append(got, fmt.Sprintf("%s %s param=%d default=%s variadic=%v", fromName(t, res, l.FromSymbol), l.Name, l.Param, def, l.Variadic))
	}
	sort.Strings(got)
	compareFacts(t, "params", got, []string{
		"f self param=0 default=- variadic=false",
		"f a param=1 default=- variadic=false",
		"f b param=2 default={lit 1} variadic=false",
		"f args param=3 default=- variadic=true",
		"f k param=4 default=- variadic=false",
		`f d param=5 default="x" variadic=false`,
		"f kw param=6 default=- variadic=true",
		`g p param=0 default="z" variadic=false`,
		"g q param=1 default={lit 2} variadic=false",
		"g r param=2 default=- variadic=false",
		"g opts param=3 default=- variadic=true",
		"h x param=0 default=- variadic=false",
		"h y param=-1 default=- variadic=false",
		"h z param=-1 default=- variadic=false",
	})
}

func TestFactsReturns(t *testing.T) {
	src := `def a():
    return "x"
def b(q):
    if q:
        return
    return None
def c():
    def inner():
        return f"{q}"
    return inner
def d():
    return lambda: 1
def g():
    yield "y"
def h():
    x = yield from g()
    return x
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	var got []string
	for _, r := range res.Returns {
		v := r.Value.String()
		if r.Yield {
			v = "yield"
		}
		got = append(got, fmt.Sprintf("%d %s %s", r.Line, fromName(t, res, r.FromSymbol), v))
	}
	sort.Strings(got)
	compareFacts(t, "returns", got, []string{
		`2 a "x"`,
		"5 b null",
		"6 b null",
		"9 inner concat(q)",
		"10 c inner",
		"12 d ?",
		"14 g yield",
		"16 h yield",
		"17 h x",
	})
}

// Spec 011: `global x` and `nonlocal x` record a Ref Local in the function;
// `*a` and `**k` call arguments are ExprOther marked "*" and "**".
func TestFactsGlobalAndSplat(t *testing.T) {
	src := `def f():
    global A, B
    def g():
        nonlocal c
    h(x, *a, **k)
class K:
    global D
    D = "/d"
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	var got []string
	for _, l := range res.Locals {
		if l.Ref {
			got = append(got, fmt.Sprintf("ref %d %s %s", l.Line, l.Name, res.Symbols[l.FromSymbol].Name))
		}
	}
	for _, c := range res.Calls {
		if c.Expr.Text == "h" {
			for _, a := range c.Expr.Args {
				got = append(got, fmt.Sprintf("arg %s %q", a.Kind, a.Text))
			}
		}
	}
	sort.Strings(got)
	compareFacts(t, "global and splat", got, []string{
		`arg name "x"`,
		`arg other "*"`,
		`arg other "**"`,
		"ref 2 A f",
		"ref 2 B f",
		"ref 4 c g",
		"ref 7 D K",
	})
}

// Spec 011: Uses are the names read as values, not called, per scope.
func TestFactsUses(t *testing.T) {
	src := `import os
from m import (helper,
    other as alias)


def cb(url, *rest, opt=fallback, **kw):
    x = [cb, helper]
    y: Client = {"k": mod.fn, key: z}
    obj.attr = x
    self.store = 1
    run(handler=cb2, *args)
    for item in items:
        pass
    print(self.field, obj.method(), mod.Plug.make(), cb.__call__)
    lam = lambda a: a + outer
    t = (n := w)
    load("app.mod:func", "has space", "plain")
    return f"{interp}"


class K(Base, metaclass=Meta):
    HANDLERS = {"a": cb}

    def m(self, p: Annotated[int, check]) -> Plug:
        global g
        del dropped
        return self.cb


H = [mod_cb]
for u in lst:
    cb(u)
`
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", src)
	var got []string
	for _, u := range res.Uses {
		k := "name"
		switch {
		case u.Self:
			k = "self"
		case u.Attr:
			k = "attr"
		}
		from := "<module>"
		if u.FromSymbol >= 0 {
			from = res.Symbols[u.FromSymbol].Name
		}
		got = append(got, fmt.Sprintf("%s %s %s", from, k, u.Name))
	}
	sort.Strings(got)
	compareFacts(t, "uses", got, []string{
		"<module> name Meta",
		"<module> name fallback",
		"<module> name lst",
		"<module> name mod_cb",
		"<module> name u",
		"K attr a",
		"K name Annotated",
		"K name cb",
		"K name check",
		"K name int",
		"cb attr __call__",
		"cb attr app",
		"cb attr fn",
		"cb attr func",
		"cb attr k",
		"cb attr mod",
		"cb attr plain",
		"cb name a",
		"cb name args",
		"cb name cb",
		"cb name cb2",
		"cb name helper",
		"cb name interp",
		"cb name items",
		"cb name key",
		"cb name outer",
		"cb name w",
		"cb name x",
		"cb name z",
		"cb self field",
		"m self cb",
	})
}

// Spec 011: every identifier inside a syntax error is a Use.
func TestFactsUsesInSyntaxError(t *testing.T) {
	res := extractFacts(t, "svc/pkg/m.py", "pkg.m", "x = (cb,\nregister(hs\n")
	var got []string
	for _, u := range res.Uses {
		got = append(got, u.Name)
	}
	sort.Strings(got)
	compareFacts(t, "uses", got, []string{"cb", "hs", "register", "x"})
}

// Spec 011: match captures are binders, module level and in a function.
func TestFactsMatchCaptures(t *testing.T) {
	src := "match cmd:\n    case {\"u\": u, **kw}:\n        pass\n    case [v, *rest]:\n        pass\n    case Point(x=w, y=0) | Q(z):\n        pass\n    case Color.RED as k:\n        pass\n\n\ndef f(cmd):\n    match cmd:\n        case [a]:\n            pass\n"
	res := extractFacts(t, "m.py", "m", src)
	var got []string
	for _, l := range res.Locals {
		got = append(got, fmt.Sprintf("%d %d %s", l.Line, l.FromSymbol, l.Name))
	}
	sort.Strings(got)
	compareFacts(t, "captures", got, []string{
		"12 0 cmd", "14 0 a", "2 -1 kw", "2 -1 u", "4 -1 rest", "4 -1 v", "6 -1 w", "6 -1 z", "8 -1 k",
	})
}

// spineOf renders a spine as `Order objects filter() [] delete()`.
func spineOf(e syntax.Expr) string {
	var parts []string
	for _, s := range e.Spine {
		if s.Called {
			s.Name += "()"
		}
		parts = append(parts, s.Name)
	}
	return strings.Join(parts, " ")
}

// callNamed returns the one Call of res whose Expr.Text is name.
func callNamed(t *testing.T, res syntax.FileResult, name string) syntax.Call {
	t.Helper()
	var out []syntax.Call
	for _, c := range res.Calls {
		if c.Expr.Text == name {
			out = append(out, c)
		}
	}
	if len(out) != 1 {
		t.Fatalf("calls named %q = %d, want 1", name, len(out))
	}
	return out[0]
}

// Spec 013 R1: a chain deeper than MaxExprDepth keeps its root in
// Expr.Spine; a chain the tree holds whole has none.
func TestSpineLongChain(t *testing.T) {
	res := extract(t, "svc/pkg/m.py", "pkg.m", `def f(a, b, c):
    Order.objects.filter(a).exclude(b).order_by(c).all().delete()
    Short.objects.filter(a).exclude(b).order_by(c).count()
    Item.objects.filter(a)[0].lines.select_related("x").prefetch(b).update(n=1)
    make(a).one().two().three().four().five().six()
`)
	for name, want := range map[string]string{
		"delete": "Order objects filter() exclude() order_by() all() delete()",
		"count":  "", // six levels: the tree has the root
		"update": "Item objects filter() [] lines select_related() prefetch() update()",
		"six":    "make() one() two() three() four() five() six()",
	} {
		if got := spineOf(callNamed(t, res, name).Expr); got != want {
			t.Errorf("%s: spine = %q, want %q", name, got, want)
		}
	}
}

func TestSpineRoots(t *testing.T) {
	res := extract(t, "svc/pkg/m.py", "pkg.m", `class C(B):
    async def f(self, xs):
        super().a().b().c().d().e().via_super()
        (await Order.objects.a().b().c().d()).awaited()
        xs[0].a().b().c().d().e().sub_root()
        "".a().b().c().d().e().f().str_root()
        xs.pick()().a().b().c().d().e().call_root()
`)
	for name, want := range map[string]string{
		"via_super": "super() a() b() c() d() e() via_super()",
		"awaited":   "Order objects a() b() c() d() awaited()",
		"sub_root":  "xs [] a() b() c() d() e() sub_root()",
		"str_root":  "",
		"call_root": "",
	} {
		if got := spineOf(callNamed(t, res, name).Expr); got != want {
			t.Errorf("%s: spine = %q, want %q", name, got, want)
		}
	}
}

// Spec 013 R1: every recorded root expression carries the spine.
func TestSpineRecordedExpressions(t *testing.T) {
	const chain = "M.objects.a().b().c().d().e()"
	const want = "M objects a() b() c() d() e()"
	res := extract(t, "svc/pkg/m.py", "pkg.m", `class C:
    q = `+chain+`

    def f(self):
        x = `+chain+`
        x += `+chain+`
        self.y = `+chain+`
        self.z += `+chain+`
        for row in `+chain+`:
            pass
        return `+chain+`
`)
	var got []syntax.Expr
	for _, a := range res.Assigns {
		got = append(got, a.Value)
	}
	for _, f := range res.Fields {
		got = append(got, *f.Value)
	}
	for _, r := range res.Returns {
		got = append(got, r.Value)
	}
	for _, l := range res.Locals {
		if l.From != nil {
			got = append(got, *l.From)
		}
	}
	if len(got) != 7 {
		t.Fatalf("recorded expressions = %d, want 7", len(got))
	}
	for i, e := range got {
		if s := spineOf(e); s != want {
			t.Errorf("expression %d: spine = %q, want %q", i, s, want)
		}
	}
}

// Spec 013 R1: Call.Inner marks a call that is only the receiver of a
// longer chain ending in a call.
func TestCallInner(t *testing.T) {
	res := extract(t, "svc/pkg/m.py", "pkg.m", `class C(B):
    async def f(self):
        Order.objects.first_(x).second_().last_()
        a.sub_()[0].after_sub()
        a.attr_().rel.after_attr()
        (await a.awaited_()).after_await()
        super().after_super()
        a.indexed_()[0]
        a.read_().name
        outer(a.arg_())
        a.factory_()()
`)
	inner := map[string]bool{
		"first_": true, "second_": true, "sub_": true, "attr_": true, "awaited_": true, "super": true,
		"last_": false, "after_sub": false, "after_attr": false, "after_await": false, "after_super": false,
		"indexed_": false, "read_": false, "arg_": false, "outer": false, "factory_": false,
	}
	for name, want := range inner {
		if got := callNamed(t, res, name).Inner; got != want {
			t.Errorf("%s: Inner = %v, want %v", name, got, want)
		}
	}
}

// Spec 013 R1: Local.From is what a loop or comprehension target iterates
// and the value whose first item a tuple target takes.
func TestLocalFrom(t *testing.T) {
	res := extract(t, "svc/pkg/m.py", "pkg.m", `for top in Order.objects.all():
    pass

async def f(v):
    for row in Order.objects.filter(v):
        pass
    async for arow in Order.objects.aiterator():
        pass
    [c.save() for c in Order.objects.comp()]
    {g for g in await Order.objects.gen()}
    for k, val in v.items():
        pass
    for m in 1, 2:
        pass
    [n for n in v, v]
    obj, created = await Order.objects.aget_or_create(pk=1)
    [first, second] = pair()
    (one, two) = pair()
    (nest_a, nest_b), tail = pair()
    *star, after = pair()
    lit_a, lit_b = v, v
    for num in [1, 2]:
        pass
    [e for e in None]
    pair_a, pair_b = (1, 2)
    none_a, none_b = None
    with open(v) as handle:
        pass
    if (walrus := v):
        pass
`)
	want := map[string]string{
		"top":     "iter Order.objects.all()",
		"row":     "iter Order.objects.filter(v)",
		"arow":    "iter Order.objects.aiterator()",
		"c":       "iter Order.objects.comp()",
		"g":       "iter Order.objects.gen()",
		"obj":     "first Order.objects.aget_or_create(pk={lit 1})",
		"first":   "first pair()",
		"one":     "first pair()",
		"created": "", "second": "", "two": "", "k": "", "val": "", "m": "", "n": "",
		"nest_a": "", "nest_b": "", "tail": "", "star": "", "after": "",
		"lit_a": "", "lit_b": "", "num": "", "e": "", "pair_a": "", "pair_b": "",
		"none_a": "", "none_b": "", "handle": "", "walrus": "", "v": "",
	}
	seen := map[string]bool{}
	for _, l := range res.Locals {
		got := ""
		if l.From != nil {
			got = l.FromKind + " " + l.From.String()
		} else if l.FromKind != "" {
			got = l.FromKind + " without From"
		}
		w, ok := want[l.Name]
		if !ok {
			t.Errorf("unexpected local %q", l.Name)
			continue
		}
		seen[l.Name] = true
		if got != w {
			t.Errorf("%s: from = %q, want %q", l.Name, got, w)
		}
	}
	if len(seen) != len(want) {
		t.Errorf("locals seen = %d, want %d", len(seen), len(want))
	}
}

// Spec 013 R1: only the outermost call of a long chain gets the spine; the
// calls it is reached through would each repeat it.
func TestSpineInnerCall(t *testing.T) {
	res := extract(t, "svc/pkg/m.py", "pkg.m", "a.c1().c2().c3().c4().c5().c6().c7().c8()\n")
	if got, want := spineOf(callNamed(t, res, "c8").Expr), "a c1() c2() c3() c4() c5() c6() c7() c8()"; got != want {
		t.Errorf("outermost spine = %q, want %q", got, want)
	}
	if c := callNamed(t, res, "c7"); !c.Inner || c.Expr.Spine != nil {
		t.Errorf("c7: Inner = %v, spine = %q, want an inner call without spine", c.Inner, spineOf(c.Expr))
	}
}

// Spec 013 R1: a chain of more than MaxSpineSteps steps has no spine.
func TestSpineStepBound(t *testing.T) {
	for _, tc := range []struct{ steps, want int }{
		{syntax.MaxSpineSteps, syntax.MaxSpineSteps},
		{syntax.MaxSpineSteps + 1, 0},
	} {
		// The root name is a step, so steps-1 calls follow it.
		res := extract(t, "svc/pkg/m.py", "pkg.m", "x = a"+strings.Repeat(".b()", tc.steps-1)+"\n")
		if got := len(res.Assigns[0].Value.Spine); got != tc.want {
			t.Errorf("%d steps: spine has %d steps, want %d", tc.steps, got, tc.want)
		}
	}
}

// Spec 013 R1: the indexer reads arbitrary repositories, so a chain of
// thousands of calls must not cost a spine per call.
func TestSpineHugeChain(t *testing.T) {
	const n = 4000
	res := extract(t, "svc/pkg/m.py", "pkg.m", "x = a"+strings.Repeat(".b()", n)+"\n")
	if len(res.Calls) != n {
		t.Fatalf("calls = %d, want %d", len(res.Calls), n)
	}
	steps := len(res.Assigns[0].Value.Spine)
	for _, c := range res.Calls {
		steps += len(c.Expr.Spine)
	}
	if steps != 0 {
		t.Errorf("total spine steps = %d, want 0", steps)
	}
}
