package syntax_test

import (
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/csharp"
	"github.com/hman-pro/projectlens/internal/syntax/python"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// SC-006: code-stage indexing of about 3,000 C#/Python files finishes in under
// 5 minutes on a laptop, excluding embeddings. The corpus is synthetic but
// shaped like testdata/smoke-repo/services: projects with markers, files with
// usings/imports, several classes with base classes, constructors and methods
// that call methods defined in other files of the same project.
const (
	benchProjects        = 10  // per language
	benchFilesPerProject = 150 // 10 x 150 x 2 languages = 3,000 files
	benchClasses         = 3   // per file
	benchMethods         = 5   // per class
	sc006Budget          = 5 * time.Minute
)

var (
	benchVerbs = strings.Fields("Get Save Load Find Build Apply Post Charge Render Notify Send Parse " +
		"Check Compute Merge Sync Fetch Store Update Delete")
	benchNouns = strings.Fields("Order Invoice Item Customer Ledger Report Tax Rate Account Payment " +
		"Refund Batch Entry Total Summary Price Line Note Event Record")
)

type benchFile struct {
	fc  syntax.FileContext
	src []byte
	py  bool
}

// benchMethod returns a method name drawn from a small pool, so names repeat
// across files and the resolver sees realistic ambiguity.
func benchMethod(r *rand.Rand, py bool) string {
	v, n := benchVerbs[r.Intn(len(benchVerbs))], benchNouns[r.Intn(len(benchNouns))]
	if py {
		return strings.ToLower(v) + "_" + strings.ToLower(n)
	}
	return v + n
}

func genCSharp(r *rand.Rand, p, i int) string {
	var b strings.Builder
	o := func() int { return r.Intn(benchFilesPerProject) } // another file in the project
	fmt.Fprintf(&b, "using System;\nusing System.Collections.Generic;\nusing Acme.P%d.Sub%d;\n\nnamespace Acme.P%d.Sub%d;\n\n", p, o()%5, p, i%5)
	for k := 0; k < benchClasses; k++ {
		dep := fmt.Sprintf("C%d_%d", o(), r.Intn(benchClasses))
		fmt.Fprintf(&b, "/// <summary>Class %d of file %d.</summary>\npublic class C%d_%d : C%d_%d\n{\n", k, i, i, k, o(), r.Intn(benchClasses))
		fmt.Fprintf(&b, "    private readonly %s _dep;\n\n    public C%d_%d(int seed) : base(seed)\n    {\n        _dep = new %s(seed);\n    }\n", dep, i, k, dep)
		for m := 0; m < benchMethods; m++ {
			fmt.Fprintf(&b, "\n    public int %s%d(int x)\n    {\n        var y = x + %d;\n", benchMethod(r, false), m, m)
			fmt.Fprintf(&b, "        _dep.%s(y);\n        this.%s(y);\n        var z = %s(y) + base.%s(x);\n", benchMethod(r, false), benchMethod(r, false), benchMethod(r, false), benchMethod(r, false))
			fmt.Fprintf(&b, "        if (z > 10)\n        {\n            return new C%d_%d(z).%s(z);\n        }\n        return z;\n    }\n", o(), r.Intn(benchClasses), benchMethod(r, false))
		}
		b.WriteString("}\n\n")
	}
	return b.String()
}

func genPython(r *rand.Rand, p, i int) string {
	var b strings.Builder
	o := func() int { return r.Intn(benchFilesPerProject) }
	j, m := o(), o()
	fmt.Fprintf(&b, "\"\"\"Module %d of project %d.\"\"\"\n\nfrom pkg%d.mod%d import C%d_0, C%d_1\nimport pkg%d.mod%d as m%d\n\n", i, p, p, j, j, j, p, m, m)
	for k := 0; k < benchClasses; k++ {
		fmt.Fprintf(&b, "\nclass C%d_%d(C%d_%d):\n    \"\"\"Class %d.\"\"\"\n\n    def __init__(self, seed):\n        super().__init__(seed)\n        self.dep = C%d_1(seed)\n", i, k, j, k%2, k, j)
		for n := 0; n < benchMethods; n++ {
			fmt.Fprintf(&b, "\n    def %s%d(self, x):\n        y = x + %d\n        self.dep.%s(y)\n        self.%s(y)\n", benchMethod(r, true), n, n, benchMethod(r, true), benchMethod(r, true))
			fmt.Fprintf(&b, "        z = m%d.%s(y) + %s(x)\n        if z > 10:\n            return C%d_0(z).%s(z)\n        return z\n", m, benchMethod(r, true), benchMethod(r, true), j, benchMethod(r, true))
		}
	}
	fmt.Fprintf(&b, "\n\ndef %s(x):\n    return C%d_0(x).%s(x)\n", benchMethod(r, true), i, benchMethod(r, true))
	return b.String()
}

// genCorpus builds the deterministic 3,000-file corpus in memory.
func genCorpus() []benchFile {
	r := rand.New(rand.NewSource(6))
	var markers []string
	for p := 0; p < benchProjects; p++ {
		markers = append(markers, fmt.Sprintf("services/cs%d/Cs%d.csproj", p, p), fmt.Sprintf("services/py%d/pyproject.toml", p))
	}
	idx := syntax.BuildProjectIndex(markers, func(string) ([]byte, error) { return nil, errors.New("synthetic") })
	var out []benchFile
	for p := 0; p < benchProjects; p++ {
		for i := 0; i < benchFilesPerProject; i++ {
			cs := fmt.Sprintf("services/cs%d/Sub%d/F%d.cs", p, i%5, i)
			out = append(out, benchFile{fc: syntax.FileContext{RelPath: cs, Project: idx.ProjectFor("csharp", cs)}, src: []byte(genCSharp(r, p, i))})
			py := fmt.Sprintf("services/py%d/pkg%d/mod%d.py", p, p, i)
			out = append(out, benchFile{fc: syntax.FileContext{RelPath: py, Project: idx.ProjectFor("python", py), Module: idx.PythonModulePath(py)}, src: []byte(genPython(r, p, i)), py: true})
		}
	}
	return out
}

type pipelineStats struct {
	files, lines, symbols, refs, edges, errorNodes int
	extract, resolve                               time.Duration
}

// runPipeline extracts every file with one extractor per language, then
// canonicalizes partials and resolves references. facts sets
// FileContext.Facts (data-access facts, spec 003).
func runPipeline(tb testing.TB, corpus []benchFile, facts bool) pipelineStats {
	tb.Helper()
	cs, err := csharp.New()
	if err != nil {
		tb.Fatalf("csharp.New: %v", err)
	}
	defer cs.Close()
	py, err := python.New()
	if err != nil {
		tb.Fatalf("python.New: %v", err)
	}
	defer py.Close()

	st := pipelineStats{files: len(corpus)}
	start := time.Now()
	results := make([]syntax.FileResult, 0, len(corpus))
	for _, f := range corpus {
		var ex syntax.Extractor = cs
		if f.py {
			ex = py
		}
		fc := f.fc
		fc.Facts = facts
		res, err := ex.Extract(fc, f.src)
		if err != nil {
			tb.Fatalf("extract %s: %v", f.fc.RelPath, err)
		}
		st.lines += strings.Count(string(f.src), "\n")
		st.symbols += len(res.Symbols)
		st.refs += len(res.Refs)
		st.errorNodes += res.ErrorNodes
		results = append(results, res)
	}
	st.extract = time.Since(start)

	start = time.Now()
	syntax.CanonicalizePartials(results)
	edges, _ := resolve.Resolve(results, resolve.DefaultCap)
	st.edges = len(edges)
	st.resolve = time.Since(start)
	return st
}

func TestSC006Budget(t *testing.T) {
	if testing.Short() {
		t.Skip("SC-006 budget test skipped in -short mode")
	}
	corpus := genCorpus()
	st := runPipeline(t, corpus, false)
	total := st.extract + st.resolve
	t.Logf("files=%d lines=%d symbols=%d refs=%d edges=%d errorNodes=%d", st.files, st.lines, st.symbols, st.refs, st.edges, st.errorNodes)
	t.Logf("extract=%s resolve=%s total=%s (budget %s)", st.extract, st.resolve, total, sc006Budget)
	if st.errorNodes != 0 {
		t.Errorf("synthetic corpus produced %d error nodes; the generator emits invalid code", st.errorNodes)
	}
	if total > sc006Budget {
		t.Fatalf("SC-006: code stage took %s, budget %s", total, sc006Budget)
	}
}

func BenchmarkExtractAndResolve3000(b *testing.B) { benchPipeline(b, false) }

// BenchmarkExtractAndResolve3000Facts is the same run with data-access facts
// collected, as for a workspace with a data declaration.
func BenchmarkExtractAndResolve3000Facts(b *testing.B) { benchPipeline(b, true) }

func benchPipeline(b *testing.B, facts bool) {
	corpus := genCorpus()
	b.ResetTimer()
	var st pipelineStats
	for i := 0; i < b.N; i++ {
		st = runPipeline(b, corpus, facts)
	}
	b.ReportMetric(float64(st.symbols), "symbols")
	b.ReportMetric(float64(st.edges), "edges")
	b.ReportMetric(st.extract.Seconds(), "extract-s")
	b.ReportMetric(st.resolve.Seconds(), "resolve-s")
}
