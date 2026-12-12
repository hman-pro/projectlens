package resolve

import (
	"math"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// ---- fixture builder -------------------------------------------------------

// fb builds one FileResult by hand. pkg is the C# namespace or Python module
// that subsequent definitions are declared in.
type fb struct {
	r       syntax.FileResult
	pkg     string
	project string
}

func cs(path, ns, project string) *fb {
	return &fb{r: syntax.FileResult{Path: path, Language: "csharp", Package: ns, Project: project}, pkg: ns, project: project}
}

func py(path, module, project string) *fb {
	return &fb{r: syntax.FileResult{Path: path, Language: "python", Package: module, Project: project}, pkg: module, project: project}
}

var testTypeKinds = map[string]bool{"class": true, "struct": true, "record": true, "interface": true, "enum": true, "delegate": true}

// scipFor mirrors contracts/scip-ids.md closely enough for tests.
func scipFor(lang, pkg, recv, name, kind, params string) string {
	if pkg == "" {
		pkg = "_"
	}
	var d strings.Builder
	if recv != "" {
		for _, p := range strings.Split(recv, ".") {
			d.WriteString(p + "#")
		}
	}
	switch {
	case testTypeKinds[kind]:
		d.WriteString(name + "#")
	case kind == "constructor":
		d.WriteString(".ctor(" + params + ").")
	case kind == "method" || kind == "func":
		if lang == "python" {
			params = ""
		}
		d.WriteString(name + "(" + params + ").")
	default:
		d.WriteString(name + ".")
	}
	return lang + " . " + pkg + " . " + d.String()
}

// def declares a symbol (Roles=1) and returns its index. params, when given,
// disambiguates C# overloads in the SCIP id.
func (b *fb) def(kind, recv, name string, params ...string) int {
	p := strings.Join(params, ",")
	s := parser.Symbol{
		Name: name, Kind: kind, Package: b.pkg, Receiver: recv,
		Language: b.r.Language, Project: b.project, Roles: 1,
		Scip: scipFor(b.r.Language, b.pkg, recv, name, kind, p),
	}
	b.r.Symbols = append(b.r.Symbols, s)
	return len(b.r.Symbols) - 1
}

// partialPart declares a non-canonical C# partial type part (Roles=0).
func (b *fb) partialPart(kind, recv, name string) int {
	i := b.def(kind, recv, name)
	b.r.Symbols[i].Roles = 0
	b.r.Symbols[i].Partial = true
	return i
}

func (b *fb) ref(r syntax.Reference) *fb { b.r.Refs = append(b.r.Refs, r); return b }

func (b *fb) call(from int, qual, name string) *fb {
	return b.ref(syntax.Reference{Kind: syntax.RefCall, FromSymbol: from, Qualifier: qual, Name: name})
}

func (b *fb) newc(from int, qual, name string) *fb {
	return b.ref(syntax.Reference{Kind: syntax.RefCall, FromSymbol: from, Qualifier: qual, Name: name, IsConstructor: true})
}

func (b *fb) base(from int, qual, name string) *fb {
	return b.ref(syntax.Reference{Kind: syntax.RefBase, FromSymbol: from, Qualifier: qual, Name: name})
}

func (b *fb) imp(name, imported, member string) *fb {
	return b.ref(syntax.Reference{Kind: syntax.RefImport, FromSymbol: -1, Name: name, Imported: imported, Member: member})
}

func (b *fb) scip(i int) string { return b.r.Symbols[i].Scip }

func files(bs ...*fb) []syntax.FileResult {
	out := make([]syntax.FileResult, len(bs))
	for i, b := range bs {
		out[i] = b.r
	}
	return out
}

// checkedResolve runs Resolve and asserts that ResolveLinks returns the same
// edges for the same files (spec 004 FR-019: the outbound facts change no
// in-project edge), so every resolver test also covers ResolveLinks.
func checkedResolve(t *testing.T, fs []syntax.FileResult, cap int) []Edge {
	t.Helper()
	edges, _ := Resolve(fs, cap)
	if got, _, _, _ := ResolveLinks(fs, cap); !reflect.DeepEqual(got, edges) {
		t.Fatalf("ResolveLinks edges differ from Resolve:\n got  %+v\n want %+v", got, edges)
	}
	return edges
}

// from returns the edges whose source is src (and, if edgeType != "", whose
// type matches).
func from(edges []Edge, src, edgeType string) []Edge {
	var out []Edge
	for _, e := range edges {
		if e.SourceScip == src && (edgeType == "" || e.EdgeType == edgeType) {
			out = append(out, e)
		}
	}
	return out
}

func targets(es []Edge) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.TargetScip
	}
	sort.Strings(out)
	return out
}

func approx(a, b float32) bool { return math.Abs(float64(a-b)) < 1e-6 }

// wantInferred asserts exactly one edge from src of edgeType, to target,
// narrowed by step.
func wantInferred(t *testing.T, edges []Edge, src, edgeType, target, step string) {
	t.Helper()
	got := from(edges, src, edgeType)
	if len(got) != 1 {
		t.Fatalf("edges from %s (%s): got %d %v, want 1 to %s", src, edgeType, len(got), targets(got), target)
	}
	e := got[0]
	if e.TargetScip != target {
		t.Errorf("target = %s, want %s", e.TargetScip, target)
	}
	if e.ConfidenceClass != "inferred" || !approx(e.Confidence, 0.8) || e.Candidates != 1 {
		t.Errorf("class/conf/n = %s/%v/%d, want inferred/0.8/1", e.ConfidenceClass, e.Confidence, e.Candidates)
	}
	if e.NarrowedBy != step {
		t.Errorf("narrowed_by = %q, want %q", e.NarrowedBy, step)
	}
}

func wantAmbiguous(t *testing.T, edges []Edge, src, edgeType string, want []string, step string) {
	t.Helper()
	got := from(edges, src, edgeType)
	sort.Strings(want)
	if !reflect.DeepEqual(targets(got), want) {
		t.Fatalf("targets from %s = %v, want %v", src, targets(got), want)
	}
	n := len(want)
	for _, e := range got {
		if e.ConfidenceClass != "ambiguous" || !approx(e.Confidence, float32(0.8/float64(n))) || e.Candidates != n {
			t.Errorf("edge %s: class/conf/n = %s/%v/%d, want ambiguous/%v/%d", e.TargetScip, e.ConfidenceClass, e.Confidence, e.Candidates, 0.8/float64(n), n)
		}
		if e.NarrowedBy != step {
			t.Errorf("edge %s: narrowed_by = %q, want %q", e.TargetScip, e.NarrowedBy, step)
		}
	}
}

func wantNone(t *testing.T, edges []Edge, src, edgeType string) {
	t.Helper()
	if got := from(edges, src, edgeType); len(got) != 0 {
		t.Fatalf("edges from %s: got %v, want none", src, targets(got))
	}
}

// ---- step 1: class and its bases -----------------------------------------

func TestClassStepBeatsFile(t *testing.T) {
	f := cs("Svc.cs", "Acme", "app.csproj")
	f.def("class", "", "Svc")
	run := f.def("method", "Svc", "Run")
	save := f.def("method", "Svc", "Save")
	f.def("class", "", "Other")
	f.def("method", "Other", "Save")
	runThis := f.def("method", "Svc", "RunThis")
	f.call(run, "", "Save").call(runThis, "this", "Save")

	edges := checkedResolve(t, files(f), 5)
	wantInferred(t, edges, f.scip(run), "calls", f.scip(save), "class")
	wantInferred(t, edges, f.scip(runThis), "calls", f.scip(save), "class")
}

func TestClassStepWalksBasesTransitively(t *testing.T) {
	a := cs("A.cs", "Acme.Core", "app.csproj")
	a.def("class", "", "A")
	helper := a.def("method", "A", "Helper")

	b := cs("B.cs", "Acme.Core", "app.csproj")
	bt := b.def("class", "", "B")
	b.base(bt, "", "A")

	c := cs("C.cs", "Acme.Web", "app.csproj")
	c.imp("", "Acme.Core", "")
	ct := c.def("class", "", "C")
	c.base(ct, "", "B")
	run := c.def("method", "C", "Run")
	c.call(run, "", "Helper")
	// A same-file unrelated Helper must lose to the inherited one.
	c.def("class", "", "Unrelated")
	c.def("method", "Unrelated", "Helper")

	edges := checkedResolve(t, files(a, b, c), 5)
	wantInferred(t, edges, c.scip(run), "calls", a.scip(helper), "class")
}

func TestClassStepNearestDefinitionShadowsBase(t *testing.T) {
	f := cs("Shapes.cs", "Acme", "app.csproj")
	f.def("class", "", "Base")
	baseSave := f.def("method", "Base", "Save")
	d := f.def("class", "", "Derived")
	f.base(d, "", "Base")
	derivedSave := f.def("method", "Derived", "Save")
	run := f.def("method", "Derived", "Run")
	viaBase := f.def("method", "Derived", "ViaBase")
	f.call(run, "this", "Save").call(viaBase, "base", "Save")

	edges := checkedResolve(t, files(f), 5)
	wantInferred(t, edges, f.scip(run), "calls", f.scip(derivedSave), "class")
	wantInferred(t, edges, f.scip(viaBase), "calls", f.scip(baseSave), "class")
}

func TestPythonSuperAndSelfUseBases(t *testing.T) {
	base := py("app/base.py", "app.base", "app")
	base.def("class", "", "Parent")
	pinit := base.def("method", "Parent", "__init__")
	phelp := base.def("method", "Parent", "helper")

	child := py("app/child.py", "app.child", "app")
	child.imp("Parent", "app.base", "Parent")
	ct := child.def("class", "", "Child")
	child.base(ct, "", "Parent")
	cinit := child.def("method", "Child", "__init__")
	work := child.def("method", "Child", "work")
	child.call(cinit, "super()", "__init__").call(work, "self", "helper")

	edges := checkedResolve(t, files(base, child), 5)
	wantInferred(t, edges, child.scip(cinit), "calls", base.scip(pinit), "class")
	wantInferred(t, edges, child.scip(work), "calls", base.scip(phelp), "class")
}

func TestClassStepSurvivesInheritanceCycle(t *testing.T) {
	f := cs("Cycle.cs", "Acme", "app.csproj")
	a := f.def("class", "", "A")
	b := f.def("class", "", "B")
	f.base(a, "", "B").base(b, "", "A")
	run := f.def("method", "A", "Run")
	bOnly := f.def("method", "B", "OnlyInB")
	f.call(run, "this", "OnlyInB").call(run, "this", "Nowhere")

	edges := checkedResolve(t, files(f), 5)
	wantInferred(t, edges, f.scip(run), "calls", f.scip(bOnly), "class")
}

// TestWalkCacheMatchesUncachedWalk checks that walk from one type, served
// from the per-type hierarchy cache (levels), finds what the uncached walk
// finds, in the same order: a diamond, a cycle, member-less types between
// levels, a hidden base member and a missing name.
func TestWalkCacheMatchesUncachedWalk(t *testing.T) {
	f := cs("H.cs", "Acme", "app.csproj")
	syms := map[string]int{}
	for _, n := range []string{"A", "B", "C", "D", "E", "F", "G"} {
		syms[n] = f.def("class", "", n)
	}
	// A : B, C; B : D; C : D, E; D : F; E : F; F : G; G : B (a cycle).
	for _, ab := range [][2]string{{"A", "B"}, {"A", "C"}, {"B", "D"}, {"C", "D"}, {"C", "E"},
		{"D", "F"}, {"E", "F"}, {"F", "G"}, {"G", "B"}} {
		f.base(syms[ab[0]], "", ab[1])
	}
	f.def("method", "A", "Run")
	f.def("method", "D", "Run") // hidden by A's
	f.def("method", "D", "Save")
	f.def("method", "E", "Save") // D and E sit at one level from A
	f.def("method", "G", "Load")
	f.def("field", "F", "Load")
	r, order := newResolver(files(f), 5)
	r.resolveBases(order, &[]Edge{}, map[[4]string]int{})
	flt := filter{kinds: callableKinds, memberOnly: true}
	for _, n := range []string{"A", "B", "C", "D", "E", "F", "G"} {
		k := typeKey("csharp", &r.files[0].Symbols[syms[n]])
		for _, name := range []string{"Run", "Save", "Load", "Missing"} {
			want := r.walkFrom([]classKey{k}, name, flt)
			for range 2 { // computed, then cached
				if got := r.walk([]classKey{k}, name, flt); !reflect.DeepEqual(got, want) {
					t.Errorf("walk(%s, %s) = %v, want %v", n, name, got, want)
				}
			}
		}
	}
}

// ---- step 2: file ----------------------------------------------------------

func TestFileStepBeatsModule(t *testing.T) {
	f1 := cs("One.cs", "Acme", "app.csproj")
	f1.def("class", "", "X")
	near := f1.def("method", "X", "Helper")
	f1.def("class", "", "Z")
	run := f1.def("method", "Z", "Run")
	f1.call(run, "", "Helper")

	f2 := cs("Two.cs", "Acme", "app.csproj")
	f2.def("class", "", "Y")
	f2.def("method", "Y", "Helper")

	edges := checkedResolve(t, files(f1, f2), 5)
	wantInferred(t, edges, f1.scip(run), "calls", f1.scip(near), "file")
}

// ---- step 3: module / namespace -------------------------------------------

func TestModuleStepBeatsImport(t *testing.T) {
	core := cs("Core.cs", "Acme.Core", "app.csproj")
	core.def("class", "", "Gateway")
	core.def("method", "Gateway", "Charge")

	same := cs("Billing2.cs", "Acme.Billing", "app.csproj")
	same.def("class", "", "Ledger")
	sameCharge := same.def("method", "Ledger", "Charge")

	f := cs("Billing.cs", "Acme.Billing", "app.csproj")
	f.imp("", "Acme.Core", "")
	f.def("class", "", "Invoice")
	pay := f.def("method", "Invoice", "Pay")
	f.call(pay, "svc", "Charge")

	edges := checkedResolve(t, files(core, same, f), 5)
	wantInferred(t, edges, f.scip(pay), "calls", same.scip(sameCharge), "module")
}

// ---- step 4: import --------------------------------------------------------

func TestImportStepBeatsProjectCSharp(t *testing.T) {
	core := cs("Core.cs", "Acme.Core", "app.csproj")
	core.def("class", "", "Logger")
	log := core.def("method", "Logger", "Log")

	other := cs("Other.cs", "Acme.Other", "app.csproj")
	other.def("class", "", "Audit")
	other.def("method", "Audit", "Log")

	f := cs("Web.cs", "Acme.Web", "app.csproj")
	f.imp("", "Acme.Core", "")
	f.def("class", "", "Page")
	render := f.def("method", "Page", "Render")
	f.call(render, "logger", "Log")

	edges := checkedResolve(t, files(core, other, f), 5)
	wantInferred(t, edges, f.scip(render), "calls", core.scip(log), "import")
}

func TestImportStepCSharpAlias(t *testing.T) {
	core := cs("Core.cs", "Acme.Core", "app.csproj")
	core.def("class", "", "Util")
	stamp := core.def("method", "Util", "Stamp")

	other := cs("Other.cs", "Acme.Other", "app.csproj")
	other.def("class", "", "Util")
	other.def("method", "Util", "Stamp")

	f := cs("Web.cs", "Acme.Web", "app.csproj")
	f.imp("U", "Acme.Core.Util", "")
	f.def("class", "", "Page")
	render := f.def("method", "Page", "Render")
	f.call(render, "U", "Stamp")

	edges := checkedResolve(t, files(core, other, f), 5)
	wantInferred(t, edges, f.scip(render), "calls", core.scip(stamp), "import")
}

func TestImportStepPython(t *testing.T) {
	util := py("reports/util.py", "reports.util", "app")
	build := util.def("func", "", "build")
	helper := util.def("func", "", "helper")
	starOnly := util.def("func", "", "star_only")

	other := py("misc/other.py", "misc.other", "app")
	other.def("func", "", "build")
	other.def("func", "", "helper")
	other.def("func", "", "star_only")
	other.def("func", "", "renamed")

	f := py("main.py", "main", "app")
	f.imp("h", "reports.util", "helper")
	f.imp("ru", "reports.util", "")
	f.imp("reports", "reports.util", "")
	f.imp("*", "reports.util", "")
	viaFrom := f.def("func", "", "via_from")
	viaAlias := f.def("func", "", "via_alias")
	viaDotted := f.def("func", "", "via_dotted")
	viaStar := f.def("func", "", "via_star")
	f.call(viaFrom, "", "h").
		call(viaAlias, "ru", "build").
		call(viaDotted, "reports.util", "build").
		call(viaStar, "", "star_only")

	edges := checkedResolve(t, files(util, other, f), 5)
	wantInferred(t, edges, f.scip(viaFrom), "calls", util.scip(helper), "import")
	wantInferred(t, edges, f.scip(viaAlias), "calls", util.scip(build), "import")
	wantInferred(t, edges, f.scip(viaDotted), "calls", util.scip(build), "import")
	wantInferred(t, edges, f.scip(viaStar), "calls", util.scip(starOnly), "import")
}

func TestImportBoundQualifierNeverFallsBackToBareName(t *testing.T) {
	// `import os; os.getcwd()` must not attach to a project getcwd.
	lib := py("lib.py", "lib", "app")
	lib.def("func", "", "getcwd")

	f := py("main.py", "main", "app")
	f.imp("os", "os", "")
	run := f.def("func", "", "run")
	f.call(run, "os", "getcwd")

	wantNone(t, checkedResolve(t, files(lib, f), 5), f.scip(run), "calls")
}

// ---- step 5: project -------------------------------------------------------

func TestProjectStep(t *testing.T) {
	lib := py("pkg/lib.py", "pkg.lib", "app")
	target := lib.def("func", "", "compute")

	f := py("main.py", "main", "app")
	run := f.def("func", "", "run")
	f.call(run, "", "compute")

	edges := checkedResolve(t, files(lib, f), 5)
	wantInferred(t, edges, f.scip(run), "calls", lib.scip(target), "project")
}

// ---- outcomes --------------------------------------------------------------

func renderProject(n int) (*fb, []*fb, int) {
	var defs []*fb
	for i := 0; i < n; i++ {
		d := cs("W"+string(rune('A'+i))+".cs", "Acme.W"+string(rune('A'+i)), "app.csproj")
		d.def("class", "", "Widget")
		d.def("method", "Widget", "Render")
		defs = append(defs, d)
	}
	f := cs("Page.cs", "Acme.Pages", "app.csproj")
	f.def("class", "", "Page")
	show := f.def("method", "Page", "Show")
	f.call(show, "x", "Render")
	return f, defs, show
}

func TestCapBoundary(t *testing.T) {
	f, defs, show := renderProject(5)
	var want []string
	for _, d := range defs {
		want = append(want, d.scip(1))
	}
	edges := checkedResolve(t, files(append(defs, f)...), 5)
	wantAmbiguous(t, edges, f.scip(show), "calls", want, "project")

	f6, defs6, show6 := renderProject(6)
	wantNone(t, checkedResolve(t, files(append(defs6, f6)...), 5), f6.scip(show6), "calls")
}

func TestTwoCandidatesAmbiguous(t *testing.T) {
	f, defs, show := renderProject(2)
	edges := checkedResolve(t, files(append(defs, f)...), 5)
	wantAmbiguous(t, edges, f.scip(show), "calls", []string{defs[0].scip(1), defs[1].scip(1)}, "project")
	for _, e := range edges {
		if !approx(e.Confidence, 0.4) {
			t.Errorf("confidence = %v, want 0.4", e.Confidence)
		}
	}
}

func TestCapIsConfigurable(t *testing.T) {
	f, defs, show := renderProject(3)
	wantNone(t, checkedResolve(t, files(append(defs, f)...), 2), f.scip(show), "calls")
	if got := from(checkedResolve(t, files(append(defs, f)...), 0), f.scip(show), "calls"); len(got) != 3 {
		t.Fatalf("cap 0 must fall back to DefaultCap (%d): got %d edges", DefaultCap, len(got))
	}
}

func TestZeroCandidates(t *testing.T) {
	f := py("main.py", "main", "app")
	run := f.def("func", "", "run")
	f.call(run, "", "missing").call(run, "x", "missing")
	if edges := checkedResolve(t, files(f), 5); len(edges) != 0 {
		t.Fatalf("got %v, want none", edges)
	}
}

func TestFileLevelRefsProduceNoEdge(t *testing.T) {
	f := py("main.py", "main", "app")
	f.def("func", "", "run")
	f.call(-1, "", "run")
	if edges := checkedResolve(t, files(f), 5); len(edges) != 0 {
		t.Fatalf("got %v, want none (no source symbol)", edges)
	}
}

// ---- isolation -------------------------------------------------------------

func TestCrossProjectIsolation(t *testing.T) {
	a := py("svc_a/store.py", "store_a", "svc_a")
	run := a.def("func", "", "run")
	a.call(run, "", "save")

	b := py("svc_b/store.py", "store_b", "svc_b")
	b.def("func", "", "save")

	wantNone(t, checkedResolve(t, files(a, b), 5), a.scip(run), "calls")

	// With a local definition in its own project it resolves there only.
	a2 := py("svc_a/db.py", "db_a", "svc_a")
	own := a2.def("func", "", "save")
	edges := checkedResolve(t, files(a, b, a2), 5)
	wantInferred(t, edges, a.scip(run), "calls", a2.scip(own), "project")
}

func TestCrossLanguageIsolation(t *testing.T) {
	c := cs("Repo.cs", "Acme", "app.csproj")
	c.def("class", "", "Repo")
	csRun := c.def("method", "Repo", "Run")
	c.call(csRun, "x", "save")

	p := py("repo.py", "repo", "app.csproj") // same project key on purpose
	pRun := p.def("func", "", "run")
	p.def("func", "", "save")
	p.call(pRun, "x", "Save")
	p.def("class", "", "Repo")
	p.def("method", "Repo", "save")

	c2 := cs("Other.cs", "Acme", "app.csproj")
	c2.def("class", "", "Other")
	c2.def("method", "Other", "Save")

	edges := checkedResolve(t, files(c, p, c2), 5)
	for _, e := range edges {
		srcLang := strings.SplitN(e.SourceScip, " ", 2)[0]
		dstLang := strings.SplitN(e.TargetScip, " ", 2)[0]
		if srcLang != dstLang || e.Language != srcLang {
			t.Errorf("cross-language edge %+v", e)
		}
	}
	wantNone(t, edges, c.scip(csRun), "calls")
	wantNone(t, edges, p.scip(pRun), "calls")
}

// ---- kind filtering --------------------------------------------------------

func TestCallsOnlyResolveToCallableKinds(t *testing.T) {
	f := cs("Order.cs", "Acme", "app.csproj")
	f.def("class", "", "Order")
	f.def("property", "Order", "Total")
	f.def("field", "Order", "Count")
	f.def("class", "", "Count2")
	run := f.def("method", "Order", "Run")
	f.call(run, "", "Total").call(run, "", "Count").call(run, "", "Count2")

	edges := checkedResolve(t, files(f), 5)
	wantNone(t, edges, f.scip(run), "calls")

	// A method elsewhere in the project is still reachable by the same name.
	g := cs("Calc.cs", "Acme.Calc", "app.csproj")
	g.def("class", "", "Calc")
	total := g.def("method", "Calc", "Total")
	edges = checkedResolve(t, files(f, g), 5)
	wantInferred(t, edges, f.scip(run), "calls", g.scip(total), "project")
}

func TestPythonUnqualifiedCallSkipsMethods(t *testing.T) {
	f := py("svc.py", "svc", "app")
	f.def("class", "", "Service")
	f.def("method", "Service", "save")
	fn := f.def("func", "", "save")
	run := f.def("method", "Service", "run")
	f.call(run, "", "save")

	edges := checkedResolve(t, files(f), 5)
	wantInferred(t, edges, f.scip(run), "calls", f.scip(fn), "file")
}

func TestDelegateIsCallable(t *testing.T) {
	f := cs("Events.cs", "Acme", "app.csproj")
	d := f.def("delegate", "", "Handler")
	f.def("class", "", "Bus")
	fire := f.def("method", "Bus", "Fire")
	f.call(fire, "", "Handler")
	wantInferred(t, checkedResolve(t, files(f), 5), f.scip(fire), "calls", f.scip(d), "file")
}

// ---- constructors ----------------------------------------------------------

func TestConstructorCalls(t *testing.T) {
	w := cs("Widget.cs", "Acme", "app.csproj")
	w.def("class", "", "Widget")
	c1 := w.def("constructor", "Widget", "Widget")
	c2 := w.def("constructor", "Widget", "Widget", "int")
	plain := w.def("class", "", "Plain")

	f := cs("Factory.cs", "Acme", "app.csproj")
	f.def("class", "", "Factory")
	mk := f.def("method", "Factory", "Make")
	mkPlain := f.def("method", "Factory", "MakePlain")
	f.newc(mk, "", "Widget").newc(mkPlain, "", "Plain")

	edges := checkedResolve(t, files(w, f), 5)
	wantAmbiguous(t, edges, f.scip(mk), "calls", []string{w.scip(c1), w.scip(c2)}, "module")
	wantInferred(t, edges, f.scip(mkPlain), "calls", w.scip(plain), "module")
}

func TestPythonConstructorCalls(t *testing.T) {
	p := py("shop/models.py", "shop.models", "app")
	p.def("class", "", "Cart")
	cinit := p.def("method", "Cart", "__init__")
	bare := p.def("class", "", "Bare")
	mkCart := p.def("func", "", "make_cart")
	mkBare := p.def("func", "", "make_bare")
	p.newc(mkCart, "", "Cart").newc(mkBare, "", "Bare")

	edges := checkedResolve(t, files(p), 5)
	wantInferred(t, edges, p.scip(mkCart), "calls", p.scip(cinit), "file")
	wantInferred(t, edges, p.scip(mkBare), "calls", p.scip(bare), "file")
}

func TestNestedTypeConstructorViaClassStep(t *testing.T) {
	f := cs("Outer.cs", "Acme", "app.csproj")
	f.def("class", "", "Outer")
	inner := f.def("class", "Outer", "Inner")
	mk := f.def("method", "Outer", "Make")
	f.newc(mk, "", "Inner")
	g := cs("Elsewhere.cs", "Acme.Else", "app.csproj")
	g.def("class", "", "Inner")

	wantInferred(t, checkedResolve(t, files(f, g), 5), f.scip(mk), "calls", f.scip(inner), "class")
}

// ---- qualifier naming a type ----------------------------------------------

func TestQualifierNamingATypeNarrowsToItsMembers(t *testing.T) {
	repo := cs("Repo.cs", "Acme.Data", "app.csproj")
	repo.def("class", "", "Repo")
	create := repo.def("method", "Repo", "Create")

	other := cs("Other.cs", "Acme.Data", "app.csproj")
	other.def("class", "", "Cache")
	other.def("method", "Cache", "Create")

	f := cs("Svc.cs", "Acme.Web", "app.csproj")
	f.imp("", "Acme.Data", "")
	f.def("class", "", "Svc")
	run := f.def("method", "Svc", "Run")
	missing := f.def("method", "Svc", "Missing")
	f.call(run, "Repo", "Create").call(missing, "Repo", "Destroy")
	f.def("class", "", "Zap")
	f.def("method", "Zap", "Destroy")

	edges := checkedResolve(t, files(repo, other, f), 5)
	wantInferred(t, edges, f.scip(run), "calls", repo.scip(create), "import")
	// The type is known but has no such member: no fallback to a bare-name match.
	wantNone(t, edges, f.scip(missing), "calls")
}

func TestUnknownQualifierResolvesByBareName(t *testing.T) {
	f, defs, show := renderProject(2)
	edges := checkedResolve(t, files(append(defs, f)...), 5)
	if got := from(edges, f.scip(show), "calls"); len(got) != 2 {
		t.Fatalf("x.Render() on unknown x: got %d edges, want 2", len(got))
	}
}

// ---- base references (T043) -----------------------------------------------

func TestBasesImplementsVersusInherits(t *testing.T) {
	core := cs("Core.cs", "Acme.Core", "app.csproj")
	iface := core.def("interface", "", "IHandler")
	baseCls := core.def("class", "", "BaseHandler")
	core.def("method", "", "BaseHandler2") // not a type: never a base candidate

	f := cs("Handler.cs", "Acme.Web", "app.csproj")
	f.imp("", "Acme.Core", "")
	h := f.def("class", "", "Handler")
	f.base(h, "", "BaseHandler").base(h, "", "IHandler")
	s := f.def("struct", "", "Point")
	f.base(s, "", "IHandler")
	f.base(h, "", "BaseHandler2")

	edges := checkedResolve(t, files(core, f), 5)
	wantInferred(t, edges, f.scip(h), "inherits", core.scip(baseCls), "import")
	wantInferred(t, edges, f.scip(h), "implements", core.scip(iface), "import")
	wantInferred(t, edges, f.scip(s), "implements", core.scip(iface), "import")
	if n := len(from(edges, f.scip(h), "")); n != 2 {
		t.Errorf("Handler: %d edges, want 2 (BaseHandler2 is a method)", n)
	}
}

func TestBasesNamespaceQualified(t *testing.T) {
	core := cs("Core.cs", "Acme.Core", "app.csproj")
	baseCls := core.def("class", "", "BaseHandler")
	alt := cs("Alt.cs", "Acme.Alt", "app.csproj")
	alt.def("class", "", "BaseHandler")

	f := cs("Handler.cs", "Acme.Web", "app.csproj")
	h := f.def("class", "", "Handler")
	f.base(h, "Acme.Core", "BaseHandler")

	wantInferred(t, checkedResolve(t, files(core, alt, f), 5), f.scip(h), "inherits", core.scip(baseCls), "project")
}

func TestPythonBasesAlwaysInherit(t *testing.T) {
	b := py("app/proto.py", "app.proto", "app")
	proto := b.def("class", "", "Proto")

	f := py("app/impl.py", "app.impl", "app")
	f.imp("Proto", "app.proto", "Proto")
	f.imp("abc", "abc", "")
	impl := f.def("class", "", "Impl")
	f.base(impl, "", "Proto").base(impl, "abc", "ABC")

	edges := checkedResolve(t, files(b, f), 5)
	wantInferred(t, edges, f.scip(impl), "inherits", b.scip(proto), "import")
	if n := len(from(edges, f.scip(impl), "")); n != 1 {
		t.Errorf("Impl: %d edges, want 1 (abc.ABC is external)", n)
	}
}

func TestBaseNeverTargetsItself(t *testing.T) {
	b := py("app/base.py", "app.base", "app")
	orig := b.def("class", "", "Foo")

	f := py("app/ext.py", "app.ext", "app")
	f.imp("Foo", "app.base", "Foo")
	foo := f.def("class", "", "Foo")
	f.base(foo, "", "Foo")

	wantInferred(t, checkedResolve(t, files(b, f), 5), f.scip(foo), "inherits", b.scip(orig), "import")
}

func TestBaseOnPartialPartAndRolesZeroIgnored(t *testing.T) {
	// IRepo canonical in A.cs; a Roles=0 duplicate part in B.cs must not
	// make the base ambiguous.
	a := cs("A.cs", "Acme", "app.csproj")
	irepo := a.def("interface", "", "IRepo")
	widget := a.def("class", "", "Widget")
	b := cs("B.cs", "Acme", "app.csproj")
	b.partialPart("interface", "", "IRepo")
	part := b.partialPart("class", "", "Widget")
	b.base(part, "", "IRepo") // base list on the non-canonical part

	edges := checkedResolve(t, files(a, b), 5)
	wantInferred(t, edges, a.scip(widget), "implements", a.scip(irepo), "module")

	// Constructor call with a Roles=0 duplicate type part: still one candidate.
	c := cs("C.cs", "Acme", "app.csproj")
	c.def("class", "", "Maker")
	mk := c.def("method", "Maker", "Make")
	c.newc(mk, "", "Widget")
	edges = checkedResolve(t, files(a, b, c), 5)
	wantInferred(t, edges, c.scip(mk), "calls", a.scip(widget), "module")
}

func TestPartialMembersReachableThroughClassStep(t *testing.T) {
	a := cs("A.cs", "Acme", "app.csproj")
	a.def("class", "", "Svc")
	run := a.def("method", "Svc", "Run")
	a.call(run, "this", "Flush")
	b := cs("B.cs", "Acme", "app.csproj")
	b.partialPart("class", "", "Svc")
	flush := b.def("method", "Svc", "Flush")

	wantInferred(t, checkedResolve(t, files(a, b), 5), a.scip(run), "calls", b.scip(flush), "class")
}

// ---- dedup and order -------------------------------------------------------

func TestDeduplicatesIdenticalEdges(t *testing.T) {
	f := py("m.py", "m", "app")
	tgt := f.def("func", "", "helper")
	run := f.def("func", "", "run")
	f.call(run, "", "helper").call(run, "", "helper")
	edges := checkedResolve(t, files(f), 5)
	wantInferred(t, edges, f.scip(run), "calls", f.scip(tgt), "file")
}

func TestDeterministicOrder(t *testing.T) {
	f, defs, _ := renderProject(3)
	extra := py("x.py", "x", "app")
	xr := extra.def("func", "", "run")
	extra.def("func", "", "go_")
	extra.call(xr, "", "go_")
	all := append(defs, f, extra)

	first := checkedResolve(t, files(all...), 5)
	rev := make([]*fb, len(all))
	for i := range all {
		rev[i] = all[len(all)-1-i]
	}
	second := checkedResolve(t, files(rev...), 5)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("output depends on input order:\n%v\n%v", first, second)
	}
	if !sort.SliceIsSorted(first, func(i, j int) bool { return edgeLess(first[i], first[j]) }) {
		t.Fatalf("output not sorted: %v", first)
	}
	if len(first) != 4 {
		t.Fatalf("got %d edges, want 4", len(first))
	}
}

func edgeLess(a, b Edge) bool {
	if a.Language != b.Language {
		return a.Language < b.Language
	}
	if a.SourceScip != b.SourceScip {
		return a.SourceScip < b.SourceScip
	}
	if a.EdgeType != b.EdgeType {
		return a.EdgeType < b.EdgeType
	}
	return a.TargetScip < b.TargetScip
}

// ---- C# extractor qualifier conventions ------------------------------------

func TestConstructorQualifierIsANamespaceHint(t *testing.T) {
	// `new Widgets.Gen<int>()`: Qualifier "Widgets" is a namespace, even
	// though a type named Widgets exists elsewhere.
	ns := cs("Gen.cs", "Acme.Widgets", "app.csproj")
	gen := ns.def("class", "", "Gen")
	decoy := cs("Decoy.cs", "Acme.Other", "app.csproj")
	decoy.def("class", "", "Widgets")
	decoy.def("class", "Widgets", "Gen")
	decoy.def("class", "", "Gen")

	f := cs("Use.cs", "Acme.App", "app.csproj")
	f.def("class", "", "Use")
	mk := f.def("method", "Use", "Make")
	ext := f.def("method", "Use", "External")
	f.newc(mk, "Acme.Widgets", "Gen").newc(ext, "System.Text", "Gen")

	edges := checkedResolve(t, files(ns, decoy, f), 5)
	wantInferred(t, edges, f.scip(mk), "calls", ns.scip(gen), "project")
	// An explicit namespace that matches nothing in the project is external.
	wantNone(t, edges, f.scip(ext), "calls")
}

func TestConstructorQualifierNestedType(t *testing.T) {
	f := cs("Outer.cs", "Acme", "app.csproj")
	f.def("class", "", "Outer")
	inner := f.def("class", "Outer", "Inner")
	f.def("class", "", "Inner")
	f.def("class", "", "User")
	mk := f.def("method", "User", "Make")
	f.newc(mk, "Outer", "Inner")
	wantInferred(t, checkedResolve(t, files(f), 5), f.scip(mk), "calls", f.scip(inner), "file")
}

func TestBuiltinTypeQualifierIsExternal(t *testing.T) {
	f := cs("Text.cs", "Acme", "app.csproj")
	f.def("class", "", "Text")
	f.def("method", "Text", "Join")
	run := f.def("method", "Text", "Run")
	f.call(run, "string", "Join").call(run, "int", "Parse")
	f.def("method", "Text", "Parse")
	wantNone(t, checkedResolve(t, files(f), 5), f.scip(run), "calls")
}

func TestFieldQualifierResolvesByMemberName(t *testing.T) {
	// `_ledger.Post()`: a field receiver gives no type, so the bare member
	// name decides.
	l := cs("Ledger.cs", "Acme", "app.csproj")
	l.def("class", "", "Ledger")
	post := l.def("method", "Ledger", "Post")
	f := cs("Svc.cs", "Acme.Svc", "app.csproj")
	f.def("class", "", "Svc")
	run := f.def("method", "Svc", "Run")
	f.call(run, "_ledger", "Post")
	wantInferred(t, checkedResolve(t, files(l, f), 5), f.scip(run), "calls", l.scip(post), "project")
}

// ---- binder: declared types beside value types (spec 005 T009) -----------

// testBinder builds the binder Resolve builds for fs: the files indexed
// and their base references resolved.
func testBinder(fs []syntax.FileResult) *binder {
	r, order := newResolver(fs, 0)
	var out []Edge
	r.resolveBases(order, &out, map[[4]string]int{})
	return newBinder(r, order)
}

func typeNames(ts []boundType) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.name)
	}
	sort.Strings(out)
	return out
}

func (b *fb) localFact(v syntax.Local) *fb { b.r.Locals = append(b.r.Locals, v); return b }

func (b *fb) assignFact(a syntax.Assign) *fb { b.r.Assigns = append(b.r.Assigns, a); return b }

func (b *fb) fieldFact(fd syntax.Field) *fb { b.r.Fields = append(b.r.Fields, fd); return b }

func newExpr(t string) syntax.Expr { return syntax.Expr{Kind: syntax.ExprCall, Text: t, New: true} }

func callExpr(t string) syntax.Expr { return syntax.Expr{Kind: syntax.ExprCall, Text: t} }

func nameExpr(n string) *syntax.Expr { return &syntax.Expr{Kind: syntax.ExprName, Text: n} }

func wantEffective(t *testing.T, what string, s bound, byDecl bool, want ...string) {
	t.Helper()
	if !s.effTyped() {
		t.Fatalf("%s: effTyped() = false, want true (%+v)", what, s)
	}
	if got := typeNames(s.effective()); !reflect.DeepEqual(got, want) {
		t.Errorf("%s: effective() = %v, want %v", what, got, want)
	}
	if s.byDecl() != byDecl {
		t.Errorf("%s: byDecl() = %v, want %v", what, s.byDecl(), byDecl)
	}
}

func TestBinderConstructorBeatsDeclaration(t *testing.T) {
	// `IStore s = new SqlStore();`: typed by the constructor (FR-004).
	f := cs("Svc.cs", "Acme", "app.csproj")
	f.def("class", "", "Svc")
	run := f.def("method", "Svc", "Run")
	f.localFact(syntax.Local{FromSymbol: run, Name: "s", Declared: true, Type: "IStore"})
	f.assignFact(syntax.Assign{FromSymbol: run, Target: "s", Value: newExpr("SqlStore"), Type: "IStore"})
	b := testBinder(files(f))
	s := b.local(0, run, "s")
	wantEffective(t, "s", s, false, "SqlStore")
	if got := typeNames(s.types); !reflect.DeepEqual(got, []string{"SqlStore"}) || !s.typed() {
		t.Errorf("today's view changed: types %v typed %v", got, s.typed())
	}
	if got := typeNames(s.decl); !reflect.DeepEqual(got, []string{"IStore"}) {
		t.Errorf("decl = %v, want [IStore]", got)
	}
}

func TestBinderDeclarationBeatsUntypedValue(t *testing.T) {
	// `db: Db = make()`, later `db = other()`: the declaration stands.
	f := py("svc.py", "app.svc", "app")
	h := f.def("func", "", "handler")
	f.localFact(syntax.Local{FromSymbol: h, Name: "db", Declared: true, Type: "Db"})
	f.assignFact(syntax.Assign{FromSymbol: h, Target: "db", Value: callExpr("make")})
	f.assignFact(syntax.Assign{FromSymbol: h, Target: "db", Value: callExpr("other")})
	b := testBinder(files(f))
	s := b.local(0, h, "db")
	wantEffective(t, "db", s, true, "Db")
	if s.typed() || len(s.types) != 0 || !s.unknown {
		t.Errorf("today's view changed: %+v", s)
	}
}

func TestBinderDeclaredFieldSurvivesOutsideAssignment(t *testing.T) {
	// class Svc: `db: Db`; elsewhere `obj.db = x`: still Db.
	f := py("svc.py", "app.svc", "app")
	cls := f.def("class", "", "Svc")
	f.fieldFact(syntax.Field{FromSymbol: cls, Name: "db", Type: "Db"})
	g := py("wire.py", "app.wire", "app")
	w := g.def("func", "", "wire")
	g.fieldFact(syntax.Field{FromSymbol: w, Name: "db", Outside: true})
	b := testBinder(files(f, g))
	s := b.field(typeKey("python", &b.r.files[0].Symbols[cls]), "db")
	wantEffective(t, "self.db", s, true, "Db")
	if !s.unknown || s.typed() {
		t.Errorf("today's view changed: %+v", s)
	}

	// Not declared: the outside assignment leaves it untyped, as today.
	f2 := py("svc.py", "app.svc", "app")
	cls2 := f2.def("class", "", "Svc")
	f2.fieldFact(syntax.Field{FromSymbol: cls2, Name: "db", Value: &syntax.Expr{Kind: syntax.ExprCall, Text: "Db"}})
	b2 := testBinder(files(f2, g))
	if s2 := b2.field(typeKey("python", &b2.r.files[0].Symbols[cls2]), "db"); s2.effTyped() {
		t.Errorf("undeclared field with an outside assignment: effTyped() = true, effective %v", typeNames(s2.effective()))
	}
}

func TestBinderFieldTakesParameterType(t *testing.T) {
	// C# `_repo = repo;` in a constructor taking `IRepo repo`.
	c := cs("Svc.cs", "Acme", "app.csproj")
	cls := c.def("class", "", "Svc")
	ctor := c.def("constructor", "Svc", "Svc", "IRepo")
	c.localFact(syntax.Local{FromSymbol: ctor, Name: "repo", Type: "IRepo"})
	c.assignFact(syntax.Assign{FromSymbol: ctor, Target: "_repo", Value: *nameExpr("repo")})
	// Python `self.store = store` in __init__(self, store: Store).
	p := py("svc.py", "app.svc", "app")
	pcls := p.def("class", "", "Svc")
	initf := p.def("method", "Svc", "__init__")
	p.localFact(syntax.Local{FromSymbol: initf, Name: "store", Type: "Store"})
	p.fieldFact(syntax.Field{FromSymbol: initf, Name: "store", Value: nameExpr("store")})
	b := testBinder(files(c, p))
	cs0 := b.field(typeKey("csharp", &b.r.files[0].Symbols[cls]), "_repo")
	wantEffective(t, "_repo", cs0, false, "IRepo")
	py0 := b.field(typeKey("python", &b.r.files[1].Symbols[pcls]), "store")
	wantEffective(t, "self.store", py0, false, "Store")
	if cs0.typed() || py0.typed() || len(cs0.types) > 0 || len(py0.types) > 0 {
		t.Errorf("today's view changed: %+v %+v", cs0, py0)
	}
	if len(cs0.decl) > 0 || len(py0.decl) > 0 {
		t.Errorf("a parameter's declaration bounds the parameter, not the field: decl %v %v", typeNames(cs0.decl), typeNames(py0.decl))
	}
}

func TestBinderFieldParameterAndConstructorValues(t *testing.T) {
	// self.x = p (p: Repo) in __init__, self.x = SqlRepo() in reset: the
	// field holds either; neither bounds the other.
	f := py("svc.py", "app.svc", "app")
	cls := f.def("class", "", "Svc")
	initf := f.def("method", "Svc", "__init__")
	f.localFact(syntax.Local{FromSymbol: initf, Name: "p", Type: "Repo"})
	f.fieldFact(syntax.Field{FromSymbol: initf, Name: "x", Value: nameExpr("p")})
	reset := f.def("method", "Svc", "reset")
	f.fieldFact(syntax.Field{FromSymbol: reset, Name: "x", Value: &syntax.Expr{Kind: syntax.ExprCall, Text: "SqlRepo"}})
	b := testBinder(files(f))
	s := b.field(typeKey("python", &b.r.files[0].Symbols[cls]), "x")
	wantEffective(t, "self.x", s, false, "Repo", "SqlRepo")
	if got := typeNames(s.types); !reflect.DeepEqual(got, []string{"SqlRepo"}) || !s.unknown {
		t.Errorf("today's view changed: types %v unknown %v", got, s.unknown)
	}

	// A third, untyped value leaves the field untyped.
	f.fieldFact(syntax.Field{FromSymbol: reset, Name: "x", Value: &syntax.Expr{Kind: syntax.ExprCall, Text: "make"}})
	b = testBinder(files(f))
	if s := b.field(typeKey("python", &b.r.files[0].Symbols[cls]), "x"); s.effTyped() {
		t.Errorf("an untyped value beside: effTyped() = true, effective %v", typeNames(s.effective()))
	}
}

func TestBinderLiteralOnlyValues(t *testing.T) {
	// `string s = "x";`: the declaration types it (FR-004), not today's
	// literal-only answer.
	c := cs("Svc.cs", "Acme", "app.csproj")
	c.def("class", "", "Svc")
	run := c.def("method", "Svc", "Run")
	c.localFact(syntax.Local{FromSymbol: run, Name: "s", Declared: true, Type: "string"})
	c.assignFact(syntax.Assign{FromSymbol: run, Target: "s", Value: syntax.Expr{Kind: syntax.ExprString, Text: "x"}})
	// Python `s = ""` with no annotation: literal-only, today's answer (FR-009).
	p := py("svc.py", "app.svc", "app")
	h := p.def("func", "", "handler")
	p.assignFact(syntax.Assign{FromSymbol: h, Target: "s", Value: syntax.Expr{Kind: syntax.ExprString, Text: ""}})
	b := testBinder(files(c, p))
	wantEffective(t, "string s", b.local(0, run, "s"), true, "string")
	u := b.local(1, h, "s")
	if u.byValue() || u.byDecl() || len(u.effective()) != 0 || !u.typed() || !u.effTyped() {
		t.Errorf("undeclared literal-only: byValue %v byDecl %v effective %v typed %v", u.byValue(), u.byDecl(), typeNames(u.effective()), u.typed())
	}
}

func TestBinderFieldRedeclaredInSubtypeBindsBoth(t *testing.T) {
	f := py("svc.py", "app.svc", "app")
	base := f.def("class", "", "Base")
	f.fieldFact(syntax.Field{FromSymbol: base, Name: "repo", Type: "Repo"})
	sub := f.def("class", "", "Sub")
	f.base(sub, "", "Base")
	f.fieldFact(syntax.Field{FromSymbol: sub, Name: "repo", Type: "SqlRepo"})
	b := testBinder(files(f))
	for _, i := range []int{base, sub} {
		s := b.field(typeKey("python", &b.r.files[0].Symbols[i]), "repo")
		wantEffective(t, b.r.files[0].Symbols[i].Name+".repo", s, true, "Repo", "SqlRepo")
	}
}

func TestBinderPrimaryConstructorParameter(t *testing.T) {
	// class Svc(IRepo repo, ILog log) { IRepo _repo = repo; ILog log = log;
	//   void Run() { repo.Get(); } void Other() { OtherRepo repo; ... }
	//   void Write() { log.Info(); } }
	f := cs("Svc.cs", "Acme", "app.csproj")
	cls := f.def("class", "", "Svc")
	f.localFact(syntax.Local{FromSymbol: cls, Name: "repo", Type: "IRepo"})
	f.localFact(syntax.Local{FromSymbol: cls, Name: "log", Type: "ILog"})
	fRepo := f.def("field", "Svc", "_repo")
	f.fieldFact(syntax.Field{FromSymbol: fRepo, Name: "_repo", Value: nameExpr("repo"), Type: "IRepo"})
	fLog := f.def("field", "Svc", "log")
	f.fieldFact(syntax.Field{FromSymbol: fLog, Name: "log", Value: nameExpr("log"), Type: "ILog"})
	run := f.def("method", "Svc", "Run")
	other := f.def("method", "Svc", "Other")
	f.localFact(syntax.Local{FromSymbol: other, Name: "repo", Declared: true, Type: "OtherRepo"})
	write := f.def("method", "Svc", "Write")
	// int Count => log.Size(); : a property body is a member body.
	count := f.def("property", "Svc", "Count")
	// ILog L { get; } = log; : a property initializer sees the parameter.
	propL := f.def("property", "Svc", "L")
	f.fieldFact(syntax.Field{FromSymbol: propL, Name: "L", Value: nameExpr("log"), Type: "ILog"})
	// void Write() { this._y = log; } : the field log, not the parameter.
	f.fieldFact(syntax.Field{FromSymbol: write, Name: "_y", Value: nameExpr("log")})
	b := testBinder(files(f))

	if !b.isLocal(0, run, "repo") {
		t.Fatalf("primary-constructor parameter not local in a member")
	}
	wantEffective(t, "Run repo", b.local(0, run, "repo"), true, "IRepo")
	wantEffective(t, "Other repo (shadowed)", b.local(0, other, "repo"), true, "OtherRepo")
	// A member named like the parameter hides it in member bodies, not in
	// the member's own initializer.
	if b.isLocal(0, write, "log") {
		t.Errorf("field log should hide the parameter log in a member body")
	}
	if !b.isLocal(0, fLog, "log") {
		t.Errorf("parameter log should be visible in the field initializer")
	}
	if b.isLocal(0, count, "log") {
		t.Errorf("field log should hide the parameter log in a property body")
	}
	k := typeKey("csharp", &b.r.files[0].Symbols[cls])
	wantEffective(t, "L (property initializer)", b.field(k, "L"), false, "ILog")
	if y := b.field(k, "_y"); y.effTyped() {
		t.Errorf("this._y = log in a member body is the field log (untyped value), got effective %v", typeNames(y.effective()))
	}
	s := b.field(k, "_repo")
	wantEffective(t, "_repo", s, false, "IRepo")
	if s.typed() || !s.unknown {
		t.Errorf("_repo today's view: a parameter value is unknown; got %+v", s)
	}
}

func TestBinderModuleLevelAnnotatedName(t *testing.T) {
	// db: Db (module level), used in a function.
	f := py("svc.py", "app.svc", "app")
	h := f.def("func", "", "handler")
	f.localFact(syntax.Local{FromSymbol: -1, Name: "db", Declared: true, Type: "Db"})
	f.call(h, "db", "query")
	b := testBinder(files(f))
	ref := b.r.files[0].Refs[0]
	c, ok := b.r.ctx(0, ref)
	if !ok {
		t.Fatal("no ctx")
	}
	s, ok := b.receiver(c, ref)
	if !ok {
		t.Fatal("module-level annotated name not found as a receiver")
	}
	wantEffective(t, "db", s, true, "Db")
}

// bindingView renders what the binder gives a few names, files named by
// path, so two binders over the same files in another order compare equal.
func bindingView(b *binder, path string, sym func(f *syntax.FileResult) int, name string) string {
	for fi := range b.r.files {
		f := &b.r.files[fi]
		if f.Path != path {
			continue
		}
		s := b.local(fi, sym(f), name)
		var ts []string
		for _, t := range s.effective() {
			ts = append(ts, b.r.files[t.file].Path+":"+t.name)
		}
		sort.Strings(ts)
		return strings.Join(ts, ",") + " local=" + map[bool]string{true: "y", false: "n"}[b.isLocal(fi, sym(f), name)]
	}
	return "no file " + path
}

func TestBinderOrderIndependentAndPartialPrimary(t *testing.T) {
	// partial class Svc(IRepo repo) in Svc.cs; partial class Svc { void Run()
	// { repo.Get(); } } in Svc.Run.cs (FR-011: any file order).
	a := cs("Svc.cs", "Acme", "app.csproj")
	cls := a.def("class", "", "Svc")
	a.r.Symbols[cls].Partial = true
	a.localFact(syntax.Local{FromSymbol: cls, Name: "repo", Type: "IRepo"})
	z := cs("Svc.Run.cs", "Acme", "app.csproj")
	z.partialPart("class", "", "Svc")
	z.def("method", "Svc", "Run")
	p := py("svc.py", "app.svc", "app")
	p.localFact(syntax.Local{FromSymbol: -1, Name: "db", Declared: true, Type: "Db"})
	runOf := func(f *syntax.FileResult) int {
		for i := range f.Symbols {
			if f.Symbols[i].Name == "Run" {
				return i
			}
		}
		return -2
	}
	module := func(*syntax.FileResult) int { return -1 }
	views := func(fs []syntax.FileResult) []string {
		b := testBinder(fs)
		return []string{bindingView(b, "Svc.Run.cs", runOf, "repo"), bindingView(b, "svc.py", module, "db")}
	}
	fwd := views(files(a, z, p))
	rev := views(files(p, z, a))
	if want := []string{"Svc.cs:IRepo local=y", "svc.py:Db local=n"}; !reflect.DeepEqual(fwd, want) {
		t.Errorf("forward order: %v, want %v", fwd, want)
	}
	if !reflect.DeepEqual(fwd, rev) {
		t.Errorf("file order changes the binding: %v vs %v", fwd, rev)
	}
}

// ---- binder: declared-type lookup (spec 005 T010, research R4) -----------

// scipsOf renders a lookup's entries as sorted SCIP ids.
func scipsOf(es []*entry) []string {
	out := []string{}
	for _, e := range es {
		out = append(out, e.sym.Scip)
	}
	sort.Strings(out)
	return out
}

type lookupCase struct {
	name string   // the type as written
	file int      // the binding's file (boundType.file)
	want []string // SCIP ids declaredTypes returns
}

func checkDeclared(t *testing.T, b *binder, c refCtx, cases []lookupCase) {
	t.Helper()
	for _, tc := range cases {
		got := scipsOf(b.declaredTypes(c, boundType{file: tc.file, name: tc.name, origin: originDeclared}))
		want := tc.want
		if want == nil {
			want = []string{}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("declaredTypes(%q from file %d) = %v, want %v", tc.name, tc.file, got, want)
		}
	}
}

func TestBinderDeclaredTypesPython(t *testing.T) {
	models := py("app/models.py", "app.models", "app")
	session := models.def("class", "", "Session")
	repo := models.def("class", "", "Repo")
	other := py("app/other.py", "app.other", "app")
	helper := other.def("class", "", "Helper")
	svc := py("app/svc.py", "app.svc", "app")
	svc.imp("Session", "lib", "Session") // from lib import Session (outside)
	svc.imp("Repo", "app.models", "Repo")
	svc.imp("app", "app.models", "") // import app.models
	svc.imp("m", "app.models", "")   // import app.models as m
	svc.imp("lib2", "lib2", "")      // import lib2 (outside)
	local := svc.def("class", "", "Local")
	h := svc.def("func", "", "handler")
	stub := py("app/svc.pyi", "app.svc", "app") // same module, another file
	stubT := stub.def("class", "", "Stub")
	star := py("app/star.py", "app.star", "app")
	star.imp("*", "app.other", "")
	b := testBinder(files(models, other, svc, stub, star))
	c := b.fileCtx(2, h)

	checkDeclared(t, b, c, []lookupCase{
		// FR-006: an imported library name never lands on a project type.
		{name: "Session", file: 2},
		{name: "Repo", file: 2, want: []string{models.scip(repo)}},
		{name: "app.models.Session", file: 2, want: []string{models.scip(session)}},
		{name: "m.Session", file: 2, want: []string{models.scip(session)}},
		{name: "m.Missing", file: 2},
		{name: "lib2.Session", file: 2},
		{name: "Local", file: 2, want: []string{svc.scip(local)}},
		{name: "Stub", file: 2, want: []string{stub.scip(stubT)}},
		// Not imported, only elsewhere in the project: outside.
		{name: "Helper", file: 2},
		// A star import is the import step.
		{name: "Helper", file: 4, want: []string{other.scip(helper)}},
		// Resolved from the binding's file, not the caller's.
		{name: "Repo", file: 0, want: []string{models.scip(repo)}},
	})
	// Today's lookup still reaches the project-wide step.
	for _, n := range []string{"Session", "Helper"} {
		if got := b.projectTypes(c, boundType{file: 2, name: n}); len(got) != 1 {
			t.Errorf("projectTypes(%q) = %v, want the project type", n, scipsOf(got))
		}
	}
}

func TestBinderDeclaredTypesCSharp(t *testing.T) {
	data := cs("Data.cs", "Acme.Data", "app.csproj")
	sql := data.def("class", "", "SqlRepo")
	outer := data.def("class", "", "Outer")
	inner := data.def("class", "Outer", "Inner")
	top := cs("Top.cs", "Acme", "app.csproj")
	clockTop := top.def("class", "", "Clock")
	top.def("class", "", "Timer")
	web := cs("Web.cs", "Acme.Web", "app.csproj")
	page := web.def("class", "", "Page")
	clockWeb := web.def("class", "", "Clock")
	misc := cs("Misc.cs", "Other.Stuff", "app.csproj")
	gadget := misc.def("class", "", "Gadget")
	api := cs("Api.cs", "Acme.Web.Api", "app.csproj")
	api.imp("R", "Acme.Data.SqlRepo", "") // using R = Acme.Data.SqlRepo;
	api.imp("D", "Acme.Data", "")         // using D = Acme.Data;
	ctrl := api.def("class", "", "Controller")
	run := api.def("method", "Controller", "Run")
	api2 := cs("Api2.cs", "Acme.Web.Api", "app.csproj")
	sib := api2.def("class", "", "Sibling")
	use := cs("Use.cs", "Shop", "app.csproj")
	use.imp("", "Acme.Data", "") // using Acme.Data;
	use.def("class", "", "Cart")
	b := testBinder(files(data, top, web, misc, api, api2, use))
	c := b.fileCtx(4, run)

	checkDeclared(t, b, c, []lookupCase{
		{name: "R", file: 4, want: []string{data.scip(sql)}},
		{name: "D.SqlRepo", file: 4, want: []string{data.scip(sql)}},
		{name: "D.Outer.Inner", file: 4, want: []string{data.scip(inner)}},
		{name: "D.Missing", file: 4},
		{name: "Controller", file: 4, want: []string{api.scip(ctrl)}},
		{name: "Sibling", file: 4, want: []string{api2.scip(sib)}},
		{name: "Page", file: 4, want: []string{web.scip(page)}},
		// Parent namespaces, nearest first.
		{name: "Clock", file: 4, want: []string{web.scip(clockWeb)}},
		{name: "Clock", file: 1, want: []string{top.scip(clockTop)}},
		// No using of Acme.Data in Api.cs, no global using: outside.
		{name: "SqlRepo", file: 4},
		{name: "Gadget", file: 4},
		// Qualified names: a path relative to a namespace in scope.
		{name: "Data.SqlRepo", file: 4, want: []string{data.scip(sql)}},
		{name: "Acme.Data.SqlRepo", file: 4, want: []string{data.scip(sql)}},
		{name: "Data.Outer", file: 4, want: []string{data.scip(outer)}},
		{name: "Other.Stuff.Gadget", file: 4, want: []string{misc.scip(gadget)}},
		{name: "Stuff.Gadget", file: 4},
		// `using Acme.Data;` in the binding's file.
		{name: "SqlRepo", file: 6, want: []string{data.scip(sql)}},
		{name: "Outer.Inner", file: 6, want: []string{data.scip(inner)}},
		{name: "Gadget", file: 6},
	})
	for _, n := range []string{"Gadget", "Stuff.Gadget", "SqlRepo"} {
		if got := b.projectTypes(c, boundType{file: 4, name: n}); len(got) != 1 {
			t.Errorf("projectTypes(%q) = %v, want the project type", n, scipsOf(got))
		}
	}
}

func TestBinderDeclaredTypesCSharpGlobalUsing(t *testing.T) {
	g := cs("GlobalUsings.cs", "", "app.csproj")
	g.ref(syntax.Reference{Kind: syntax.RefImport, FromSymbol: -1, Imported: "Acme.Data", Global: true})
	g.ref(syntax.Reference{Kind: syntax.RefImport, FromSymbol: -1, Name: "GR", Imported: "Acme.Data.SqlRepo", Global: true})
	data := cs("Data.cs", "Acme.Data", "app.csproj")
	sql := data.def("class", "", "SqlRepo")
	main := cs("Main.cs", "Shop", "app.csproj")
	run := main.def("method", "", "Run")
	// Another project's global using is not in scope.
	o := cs("Other.cs", "Shop", "other.csproj")
	o.ref(syntax.Reference{Kind: syntax.RefImport, FromSymbol: -1, Imported: "Acme.Misc", Global: true})
	misc := cs("Misc.cs", "Acme.Misc", "app.csproj")
	misc.def("class", "", "Tool")
	b := testBinder(files(g, data, main, o, misc))
	checkDeclared(t, b, b.fileCtx(2, run), []lookupCase{
		{name: "SqlRepo", file: 2, want: []string{data.scip(sql)}},
		{name: "GR", file: 2, want: []string{data.scip(sql)}},
		{name: "Tool", file: 2},
	})
}

func TestBinderDeclaredTypesCSharpAliasAfterNamespaces(t *testing.T) {
	// A file-level using alias sits at the global-namespace level: the
	// enclosing namespace's members (and its parents') come first, using
	// namespace imports after it.
	other := cs("Other.cs", "Acme.Other", "app.csproj")
	sql := other.def("class", "", "SqlRepo")
	web := cs("Web.cs", "Acme.Web", "app.csproj")
	repo := web.def("class", "", "Repo")
	data := cs("Data.cs", "Acme.Data", "app.csproj")
	data.def("class", "", "Store")
	api := cs("Api.cs", "Acme.Web", "app.csproj")
	api.imp("Repo", "Acme.Other.SqlRepo", "")  // using Repo = Acme.Other.SqlRepo;
	api.imp("Store", "Acme.Other.SqlRepo", "") // using Store = Acme.Other.SqlRepo;
	api.imp("", "Acme.Data", "")               // using Acme.Data;
	run := api.def("method", "", "Run")
	shop := cs("Shop.cs", "Shop", "app.csproj")
	shop.imp("Repo", "Acme.Other.SqlRepo", "")
	shop.def("class", "", "Cart")
	b := testBinder(files(other, web, data, api, shop))
	checkDeclared(t, b, b.fileCtx(3, run), []lookupCase{
		// The enclosing namespace declares Repo: it wins over the alias.
		{name: "Repo", file: 3, want: []string{web.scip(repo)}},
		// No namespace in scope declares Repo: the alias target.
		{name: "Repo", file: 4, want: []string{other.scip(sql)}},
		// The alias beats a using namespace's type of the same name.
		{name: "Store", file: 3, want: []string{other.scip(sql)}},
	})
}

func TestBinderDeclaredTypesCSharpNested(t *testing.T) {
	// namespace Acme { class Svc { class Data { class Repo; void Load(); }
	//   class Node; void Run(); } } and class Sub : Svc in another file.
	svc := cs("Svc.cs", "Acme", "app.csproj")
	svc.def("class", "", "Svc")
	svc.def("class", "Svc", "Data")
	repo := svc.def("class", "Svc.Data", "Repo")
	load := svc.def("method", "Svc.Data", "Load")
	node := svc.def("class", "Svc", "Node")
	run := svc.def("method", "Svc", "Run")
	sub := cs("Sub.cs", "Acme", "app.csproj")
	subCls := sub.def("class", "", "Sub")
	sub.base(subCls, "", "Svc")
	work := sub.def("method", "Sub", "Work")
	web := cs("Web.cs", "Acme.Web", "app.csproj")
	web.imp("", "Lib", "") // using Lib;
	web.def("class", "", "Page")
	page := web.def("method", "Page", "Show")
	shop := cs("Shop.cs", "Shop", "app.csproj")
	shop.imp("", "Acme", "") // using Acme;
	shop.def("class", "", "Cart")
	gocart := shop.def("method", "Cart", "Go")
	b := testBinder(files(svc, sub, web, shop))

	// A nested type is no namespace member: not from outside its class.
	checkDeclared(t, b, b.fileCtx(2, page), []lookupCase{
		{name: "Repo", file: 2},
		{name: "Data.Repo", file: 2},
		{name: "Node", file: 2},
	})
	checkDeclared(t, b, b.fileCtx(3, gocart), []lookupCase{
		{name: "Node", file: 3},
		{name: "Svc.Node", file: 3, want: []string{svc.scip(node)}},
	})
	// Inside its enclosing class, its outer classes and their subtypes.
	checkDeclared(t, b, b.fileCtx(0, run), []lookupCase{
		{name: "Node", file: 0, want: []string{svc.scip(node)}},
		{name: "Data.Repo", file: 0, want: []string{svc.scip(repo)}},
		{name: "Repo", file: 0},
	})
	checkDeclared(t, b, b.fileCtx(0, load), []lookupCase{
		{name: "Repo", file: 0, want: []string{svc.scip(repo)}},
		{name: "Node", file: 0, want: []string{svc.scip(node)}},
	})
	checkDeclared(t, b, b.fileCtx(1, work), []lookupCase{
		{name: "Node", file: 1, want: []string{svc.scip(node)}},
	})
	// Bound from another file (no enclosing class known): top-level only.
	checkDeclared(t, b, b.fileCtx(2, page), []lookupCase{
		{name: "Node", file: 0},
	})
}

func TestBinderDeclaredTypesPythonNested(t *testing.T) {
	// from lib import *; class A: class Session: ...
	f := py("app/models.py", "app.models", "app")
	f.imp("*", "lib", "")
	f.def("class", "", "A")
	sess := f.def("class", "A", "Session")
	h := f.def("func", "", "handler")
	g := py("app/models.pyi", "app.models", "app") // same module
	g.def("class", "", "B")
	g.def("class", "B", "Store")
	b := testBinder(files(f, g))
	checkDeclared(t, b, b.fileCtx(0, h), []lookupCase{
		{name: "Session", file: 0},
		{name: "Store", file: 0},
		{name: "A.Session", file: 0, want: []string{f.scip(sess)}},
		{name: "X.A.Session", file: 0},
	})
}

// ---- per-reference call candidates (spec 011 research R7, T008) ------------

// refTargets returns the SCIP ids of the candidates ResolveAll recorded for
// the call of file fi named name on line line in symbol from.
func refTargets(t *testing.T, res Resolution, fi, from, line int, name string) []string {
	t.Helper()
	c := syntax.Call{FromSymbol: from, Line: line, Expr: syntax.Expr{Kind: syntax.ExprCall, Text: name}}
	refs := res.Values.callRefs(fi, c)
	if refs == nil {
		return nil
	}
	var out []string
	for _, cr := range refs {
		for _, e := range cr.cands {
			out = append(out, e.sym.Scip)
		}
	}
	sort.Strings(out)
	return out
}

func TestCallRefsKeepFinalCandidates(t *testing.T) {
	// `Store s = ...; s.Save();` beside `x.Save()` (untyped), `new Store()`,
	// and a module-level Python call.
	f := cs("Svc.cs", "Acme", "app.csproj")
	f.def("class", "", "Store")
	save := f.def("method", "Store", "Save")
	ctor := f.def("constructor", "Store", "Store")
	f.def("class", "", "Other")
	other := f.def("method", "Other", "Save")
	f.def("class", "", "Svc")
	run := f.def("method", "Svc", "Run")
	f.localFact(syntax.Local{FromSymbol: run, Name: "s", Declared: true, Type: "Store", Param: -1})
	f.ref(syntax.Reference{Kind: syntax.RefCall, FromSymbol: run, Qualifier: "s", Name: "Save", Line: 3})
	f.ref(syntax.Reference{Kind: syntax.RefCall, FromSymbol: run, Qualifier: "x", Name: "Save", Line: 4})
	f.ref(syntax.Reference{Kind: syntax.RefCall, FromSymbol: run, Name: "Store", IsConstructor: true, Line: 5})
	// Two references of one name on one line: the union.
	f.ref(syntax.Reference{Kind: syntax.RefCall, FromSymbol: run, Qualifier: "s", Name: "Save", Line: 6})
	f.ref(syntax.Reference{Kind: syntax.RefCall, FromSymbol: run, Qualifier: "x", Name: "Save", Line: 6})
	p := py("app/m.py", "app.m", "app")
	mk := p.def("func", "", "make")
	p.ref(syntax.Reference{Kind: syntax.RefCall, FromSymbol: -1, Name: "make", Line: 9})
	fs := files(f, p)

	edges := checkedResolve(t, fs, 0)
	res := ResolveAll(fs, 0, false)
	if !reflect.DeepEqual(res.Edges, edges) {
		t.Fatalf("ResolveAll edges differ from Resolve")
	}
	wantEdges := []string{f.scip(ctor), f.scip(save), f.scip(other)}
	sort.Strings(wantEdges)
	if got := targets(from(edges, f.scip(run), EdgeCalls)); !reflect.DeepEqual(got, wantEdges) {
		t.Errorf("edges from Run: got %v, want %v", got, wantEdges)
	}

	both := []string{f.scip(save), f.scip(other)}
	sort.Strings(both)
	for _, tc := range []struct {
		what     string
		fi, from int
		line     int
		name     string
		want     []string
	}{
		{"typed receiver", 0, run, 3, "Save", []string{f.scip(save)}},
		{"untyped receiver", 0, run, 4, "Save", both},
		{"constructor", 0, run, 5, "Store", []string{f.scip(ctor)}},
		{"two references, one line", 0, run, 6, "Save", both},
		{"module level, no edge", 1, -1, 9, "make", []string{p.scip(mk)}},
		{"no reference", 0, run, 7, "Save", nil},
	} {
		got := refTargets(t, res, tc.fi, tc.from, tc.line, tc.name)
		if tc.what == "two references, one line" {
			got = slicesCompactSorted(got)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.what, got, tc.want)
		}
	}
}

func slicesCompactSorted(xs []string) []string {
	var out []string
	for i, x := range xs {
		if i == 0 || x != xs[i-1] {
			out = append(out, x)
		}
	}
	return out
}
