package dataaccess_test

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/census"
	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/csharp"
	"github.com/hman-pro/projectlens/internal/syntax/python"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

const fixtureRoot = "../../testdata/data-workspace"

var fixtureMembers = []string{"shop-lib", "orders-svc", "billing-svc", "records-lib"}

// member is one parsed fixture repository: the facts and inferred call edges
// the indexer would hand to Recognise.
type member struct {
	name  string
	files []syntax.FileResult
	calls []resolve.Edge
}

// loadMember mirrors the indexer: census walk, handwritten non-test C#/Python
// candidates, extraction with facts, then C#/Python call resolution (inferred
// calls edges only, SCIPs declared by more than one file dropped).
func loadMember(t testing.TB, name string, cap int) member {
	t.Helper()
	root := filepath.Join(fixtureRoot, name)
	res, err := census.Walk(root, classifier.DefaultConfig())
	if err != nil {
		t.Fatalf("census %s: %v", name, err)
	}
	py, err := python.New()
	if err != nil {
		t.Fatal(err)
	}
	defer py.Close()
	cs, err := csharp.New()
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	m := member{name: name}
	for _, f := range res.Files {
		if f.Classification.IsTest || f.Classification.IsGenerated {
			continue
		}
		var ex syntax.Extractor
		switch f.Language {
		case classifier.LangPython:
			ex = py
		case classifier.LangCSharp:
			ex = cs
		default:
			continue
		}
		rel := filepath.ToSlash(f.RelPath)
		fc := syntax.FileContext{RelPath: rel, Project: f.Project, Facts: true}
		if f.Language == classifier.LangPython {
			fc.Module = res.Projects.PythonModulePath(rel)
		}
		src, err := os.ReadFile(f.Path)
		if err != nil {
			t.Fatal(err)
		}
		fr, err := ex.Extract(fc, src)
		if err != nil {
			t.Fatalf("extract %s: %v", rel, err)
		}
		m.files = append(m.files, fr)
	}
	sort.Slice(m.files, func(i, j int) bool { return m.files[i].Path < m.files[j].Path })
	shared := sharedScips(m.files)
	for _, e := range resolve.Resolve(m.files, cap) {
		if e.EdgeType == resolve.EdgeCalls && e.ConfidenceClass == resolve.ClassInferred &&
			!shared[e.SourceScip] && !shared[e.TargetScip] {
			m.calls = append(m.calls, e)
		}
	}
	return m
}

func sharedScips(files []syntax.FileResult) map[string]bool {
	owner := map[string]string{}
	out := map[string]bool{}
	for _, f := range files {
		for _, s := range f.Symbols {
			if s.Roles == 0 || s.Scip == "" {
				continue
			}
			if prev, ok := owner[s.Scip]; ok && prev != f.Path {
				out[s.Scip] = true
			}
			owner[s.Scip] = f.Path
		}
	}
	return out
}

func loadDecl(t testing.TB) (*dataaccess.Compiled, *config.DataDeclaration, int) {
	t.Helper()
	cfg, err := config.Load(filepath.Join(fixtureRoot, "index.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	d := cfg.Datastore.Data
	if d == nil {
		t.Fatal("fixture index.yaml has no datastore.data")
	}
	if err := d.Validate(); err != nil {
		t.Fatalf("fixture declaration: %v", err)
	}
	c, err := dataaccess.Compile(d, cfg.Resolution.AmbiguityCap)
	if err != nil {
		t.Fatal(err)
	}
	return c, d, cfg.Resolution.AmbiguityCap
}

// expectations reads every `expect:` comment of a member, keyed by
// "relpath:line"; `expect: none` yields an empty, present entry. Spec 004
// entries (a linked line with `repo=`, `unresolved`) are links across
// projects, which spec 003 never records: they add nothing.
func expectations(t *testing.T, name string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	root := filepath.Join(fixtureRoot, name)
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || (filepath.Ext(p) != ".py" && filepath.Ext(p) != ".cs") {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		rel, _ := filepath.Rel(root, p)
		sc := bufio.NewScanner(f)
		for line := 1; sc.Scan(); line++ {
			text := sc.Text()
			i := strings.Index(text, "expect: ")
			if i < 0 || !(strings.Contains(text[:i], "# ") || strings.Contains(text[:i], "// ")) {
				continue
			}
			key := fmt.Sprintf("%s:%d", filepath.ToSlash(rel), line)
			out[key] = []string{}
			spec := strings.TrimSpace(text[i+len("expect: "):])
			if spec == "none" {
				continue
			}
			for _, e := range strings.Split(spec, ";") {
				f := strings.Fields(e)
				if isLinkExpect(f) {
					continue
				}
				out[key] = append(out[key], strings.Join(f, " "))
			}
		}
		return sc.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// isLinkExpect reports whether an `expect:` entry is spec 004's (a line
// linked across projects, or an unresolved call).
func isLinkExpect(fields []string) bool {
	if len(fields) > 0 && fields[0] == "unresolved" {
		return true
	}
	for _, f := range fields {
		if strings.HasPrefix(f, "repo=") {
			return true
		}
	}
	return false
}

// describe renders an access as "<direction> <class> <database> <container>",
// mapping a catalog node to its value through every member's catalog values
// (research R6).
func describe(a dataaccess.Access, values map[[2]string]string) string {
	db := a.Node.Database
	if db == "" {
		db = "-"
	}
	name := a.Node.Name
	if a.Node.Catalog != "" {
		v, ok := values[[2]string{a.Node.Catalog, a.Node.Member}]
		if !ok {
			v = "<unresolved " + a.Node.Catalog + "." + a.Node.Member + ">"
		}
		name = v
	}
	return strings.Join([]string{a.Direction, a.Class, db, name}, " ")
}

func TestFixtureExpectations(t *testing.T) {
	decl, d, cap := loadDecl(t)
	results := map[string]dataaccess.Result{}
	values := map[[2]string]string{}
	matched := map[string]bool{}
	for _, name := range fixtureMembers {
		m := loadMember(t, name, cap)
		res := dataaccess.Recognise(m.files, m.calls, decl)
		results[name] = res
		for _, v := range res.CatalogValues {
			if strings.Contains(v.File, "vendored") {
				t.Errorf("%s: catalog value from an excluded path: %+v", name, v)
			}
			values[[2]string{v.Catalog, v.Member}] = v.Value
		}
		for _, id := range res.MatchedDecls {
			matched[id] = true
		}
	}

	for _, name := range fixtureMembers {
		want := expectations(t, name)
		got := map[string][]string{}
		for _, a := range results[name].Accesses {
			key := fmt.Sprintf("%s:%d", a.File, a.Line)
			got[key] = append(got[key], describe(a, values))
			if a.Class == dataaccess.ClassInferred && (a.Via == "" || a.ViaScip == "" || a.Hops < 1 || a.Hops > 3) {
				t.Errorf("%s %s: inferred access without via/hops: %+v", name, key, a)
			}
		}
		keys := map[string]bool{}
		for k := range want {
			keys[k] = true
		}
		for k := range got {
			keys[k] = true
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			w, g := append([]string(nil), want[k]...), append([]string(nil), got[k]...)
			sort.Strings(w)
			sort.Strings(g)
			if _, seeded := want[k]; !seeded {
				t.Errorf("%s %s: unexpected %q (no expect: comment)", name, k, g)
				continue
			}
			if strings.Join(w, "; ") != strings.Join(g, "; ") {
				t.Errorf("%s %s:\n got  %q\n want %q", name, k, g, w)
			}
		}
	}

	// Every declaration matches somewhere in the workspace.
	var all []string
	for i, c := range d.Catalogs {
		all = append(all, fmt.Sprintf("catalogs[%d] %s", i, c.Class))
	}
	for i, a := range d.AccessClasses {
		all = append(all, fmt.Sprintf("access_classes[%d] %s", i, a.Class))
		for j, m := range a.Methods {
			all = append(all, fmt.Sprintf("access_classes[%d].methods[%d] %s", i, j, m.Name))
		}
	}
	for i, c := range d.Exclude.Classes {
		all = append(all, fmt.Sprintf("exclude.classes[%d] %s", i, c))
	}
	for _, id := range all {
		if !matched[id] {
			t.Errorf("declaration %q matched nothing in the fixture", id)
		}
	}
	for id := range matched {
		found := false
		for _, a := range all {
			found = found || a == id
		}
		if !found {
			t.Errorf("unknown MatchedDecls id %q", id)
		}
	}

	wantValues := map[[2]string]string{
		{"shop_lib.catalog.Containers", "users"}:    "users",
		{"shop_lib.catalog.Containers", "invoices"}: "invoices",
		{"shop_lib.catalog.Containers", "groups"}:   "groups",
		{"Billing.Data.ContainerNames", "Users"}:    "users",
		{"Billing.Data.ContainerNames", "Invoices"}: "invoices",
	}
	if fmt.Sprint(values) != fmt.Sprint(wantValues) {
		t.Errorf("catalog values = %v, want %v", values, wantValues)
	}
}

func BenchmarkRecognise(b *testing.B) {
	decl, _, cap := loadDecl(b)
	var members []member
	for _, name := range fixtureMembers {
		members = append(members, loadMember(b, name, cap))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		for _, m := range members {
			dataaccess.Recognise(m.files, m.calls, decl)
		}
	}
}
