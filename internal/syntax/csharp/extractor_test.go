package csharp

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
)

var testProject = syntax.Project{Language: "csharp", Key: "src/App/App.csproj", Root: "src/App"}

func newExtractor(t *testing.T) *Extractor {
	t.Helper()
	e, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(e.Close)
	return e
}

func extract(t *testing.T, relPath, src string) syntax.FileResult {
	t.Helper()
	res, err := newExtractor(t).Extract(syntax.FileContext{RelPath: relPath, Project: testProject}, []byte(src))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	return res
}

func scips(res syntax.FileResult) []string {
	out := make([]string, 0, len(res.Symbols))
	for _, s := range res.Symbols {
		out = append(out, s.Scip)
	}
	return out
}

func byScip(t *testing.T, res syntax.FileResult, scip string) parser.Symbol {
	t.Helper()
	for _, s := range res.Symbols {
		if s.Scip == scip {
			return s
		}
	}
	t.Fatalf("no symbol %q; have:\n  %s", scip, strings.Join(scips(res), "\n  "))
	return parser.Symbol{}
}

func byName(res syntax.FileResult, name string) []parser.Symbol {
	var out []parser.Symbol
	for _, s := range res.Symbols {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func TestExtract_EveryKind(t *testing.T) {
	src := `namespace Acme.Kinds;

public class C
{
    public int F1, F2 = 2;
    public event System.EventHandler E1;
    public event System.EventHandler E2 { add { } remove { } }
    public int P { get; set; }
    public C(int a) { }
    public void M(string s) { }
}
public struct S { }
public record R(int A);
public record struct RS(int A);
public interface I { void N(); }
public enum Color { Red, Green }
public delegate void Handler(int x);
`
	res := extract(t, "src/App/Kinds.cs", src)

	const p = "csharp src/App/App.csproj Acme.Kinds . "
	want := []struct{ scip, kind, name, receiver string }{
		{p + "C#", "class", "C", ""},
		{p + "C#F1.", "field", "F1", "C"},
		{p + "C#F2.", "field", "F2", "C"},
		{p + "C#E1.", "event", "E1", "C"},
		{p + "C#E2.", "event", "E2", "C"},
		{p + "C#P.", "property", "P", "C"},
		{p + "C#.ctor(int).", "constructor", "C", "C"},
		{p + "C#M(string).", "method", "M", "C"},
		{p + "S#", "struct", "S", ""},
		{p + "R#", "record", "R", ""},
		{p + "RS#", "record", "RS", ""},
		{p + "I#", "interface", "I", ""},
		{p + "I#N().", "method", "N", "I"},
		{p + "Color#", "enum", "Color", ""},
		{p + "Handler#", "delegate", "Handler", ""},
	}
	if len(res.Symbols) != len(want) {
		t.Fatalf("got %d symbols, want %d (enum members are not symbols):\n  %s",
			len(res.Symbols), len(want), strings.Join(scips(res), "\n  "))
	}
	for i, w := range want {
		s := res.Symbols[i]
		if s.Scip != w.scip || s.Kind != w.kind || s.Name != w.name || s.Receiver != w.receiver {
			t.Errorf("symbol %d = {%q %q %q %q}, want {%q %q %q %q}",
				i, s.Scip, s.Kind, s.Name, s.Receiver, w.scip, w.kind, w.name, w.receiver)
		}
		if s.Package != "Acme.Kinds" || s.Language != "csharp" || s.Roles != 1 ||
			s.Project != testProject.Key || s.FilePath != "src/App/Kinds.cs" {
			t.Errorf("%s: common fields = pkg %q lang %q roles %d project %q path %q",
				s.Scip, s.Package, s.Language, s.Roles, s.Project, s.FilePath)
		}
	}
	if res.Path != "src/App/Kinds.cs" || res.Language != "csharp" || res.Package != "Acme.Kinds" {
		t.Errorf("file result = path %q lang %q pkg %q", res.Path, res.Language, res.Package)
	}
	if res.ErrorNodes != 0 {
		t.Errorf("ErrorNodes = %d, want 0", res.ErrorNodes)
	}
}

func TestExtract_Namespaces(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		filePkg string
		want    map[string]string // symbol name -> package
		scip    string            // one expected identifier
	}{
		{
			name:    "block",
			src:     "namespace A.B { public class X { } }",
			filePkg: "A.B",
			want:    map[string]string{"X": "A.B"},
			scip:    "csharp src/App/App.csproj A.B . X#",
		},
		{
			name:    "file scoped",
			src:     "using System;\nnamespace A.B;\npublic class X { }\n",
			filePkg: "A.B",
			want:    map[string]string{"X": "A.B"},
			scip:    "csharp src/App/App.csproj A.B . X#",
		},
		{
			name:    "nested and qualified",
			src:     "namespace A { class X { } namespace B.C { class Y { } } }",
			filePkg: "A",
			want:    map[string]string{"X": "A", "Y": "A.B.C"},
			scip:    "csharp src/App/App.csproj A.B.C . Y#",
		},
		{
			name:    "multiple",
			src:     "namespace One { class X { } }\nnamespace Two { class Y { } }",
			filePkg: "One",
			want:    map[string]string{"X": "One", "Y": "Two"},
			scip:    "csharp src/App/App.csproj Two . Y#",
		},
		{
			name:    "global",
			src:     "class Program { static void Main(string[] args) { } }",
			filePkg: "",
			want:    map[string]string{"Program": "", "Main": ""},
			scip:    "csharp src/App/App.csproj _ . Program#Main(string[]).",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := extract(t, "a.cs", tt.src)
			if res.Package != tt.filePkg {
				t.Errorf("FileResult.Package = %q, want %q", res.Package, tt.filePkg)
			}
			for name, pkg := range tt.want {
				syms := byName(res, name)
				if len(syms) != 1 {
					t.Fatalf("symbols named %s = %d, want 1", name, len(syms))
				}
				if syms[0].Package != pkg {
					t.Errorf("%s package = %q, want %q", name, syms[0].Package, pkg)
				}
			}
			byScip(t, res, tt.scip)
		})
	}
}

func TestExtract_NestedTypesChainReceiver(t *testing.T) {
	src := `namespace N;
public class Outer
{
    public class Inner
    {
        public struct Deep { public void Go() { } }
        public int Value;
    }
}
`
	res := extract(t, "a.cs", src)
	tests := []struct{ scip, receiver string }{
		{"csharp src/App/App.csproj N . Outer#", ""},
		{"csharp src/App/App.csproj N . Outer#Inner#", "Outer"},
		{"csharp src/App/App.csproj N . Outer#Inner#Deep#", "Outer.Inner"},
		{"csharp src/App/App.csproj N . Outer#Inner#Deep#Go().", "Outer.Inner.Deep"},
		{"csharp src/App/App.csproj N . Outer#Inner#Value.", "Outer.Inner"},
	}
	for _, tt := range tests {
		if got := byScip(t, res, tt.scip).Receiver; got != tt.receiver {
			t.Errorf("%s receiver = %q, want %q", tt.scip, got, tt.receiver)
		}
	}
}

func TestExtract_OverloadsGenericsAndParameterTypes(t *testing.T) {
	src := `namespace N;
public class Repo<T, U> where T : class
{
    public Repo() { }
    public Repo(T seed) { }
    public T Get(int id) => default;
    public T Get(string key) => default;
    public V Map<V>(T item) => default;
    public void All(ref int a, out string b, in long c, params int[] d) { b = ""; }
    public void Ext(this Repo<T, U> self, int? n, Dictionary<string, List<int>> map, (string Id, decimal Amount) pair) { }
}
public delegate void Callback<T>(T value);
`
	res := extract(t, "a.cs", src)
	want := []string{
		"csharp src/App/App.csproj N . Repo`2#",
		"csharp src/App/App.csproj N . Repo`2#.ctor().",
		"csharp src/App/App.csproj N . Repo`2#.ctor(T).",
		"csharp src/App/App.csproj N . Repo`2#Get(int).",
		"csharp src/App/App.csproj N . Repo`2#Get(string).",
		"csharp src/App/App.csproj N . Repo`2#Map`1(T).",
		// Parameter modifiers (ref, out, in, params, this) are dropped; types
		// are kept as written with whitespace removed.
		"csharp src/App/App.csproj N . Repo`2#All(int,string,long,int[]).",
		"csharp src/App/App.csproj N . Repo`2#Ext(Repo<T,U>,int?,Dictionary<string,List<int>>,(stringId,decimalAmount)).",
		"csharp src/App/App.csproj N . Callback`1#",
	}
	if got := scips(res); !reflect.DeepEqual(got, want) {
		t.Errorf("scips =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if got := byScip(t, res, "csharp src/App/App.csproj N . Repo`2#").Name; got != "Repo" {
		t.Errorf("generic type Name = %q, want Repo (arity only in Scip)", got)
	}
	if got := byScip(t, res, "csharp src/App/App.csproj N . Repo`2#Get(int).").Receiver; got != "Repo" {
		t.Errorf("member receiver = %q, want Repo", got)
	}
}

func TestExtract_Exported(t *testing.T) {
	src := `namespace N;
public class Pub
{
    public void A() { }
    void B() { }
    internal void C() { }
    protected void P() { }
    public class Inner { public void D() { } }
    private class Hidden { public void E() { } }
}
class Internal { public void F() { } }
public interface IPub { void G(); private void H() { } int Prop { get; } }
interface IInt { void J(); }
public enum Color { Red }
public delegate void D1();
delegate void D2();
`
	res := extract(t, "a.cs", src)
	want := map[string]bool{
		"Pub": true, "A": true, "B": false, "C": false, "P": false,
		"Inner": true, "D": true, "Hidden": false, "E": false,
		"Internal": false, "F": false,
		"IPub": true, "G": true, "H": false, "Prop": true,
		"IInt": false, "J": false,
		"Color": true, "D1": true, "D2": false,
	}
	for name, exp := range want {
		syms := byName(res, name)
		if len(syms) != 1 {
			t.Errorf("symbols named %s = %d, want 1", name, len(syms))
			continue
		}
		if syms[0].Exported != exp {
			t.Errorf("%s Exported = %v, want %v", name, syms[0].Exported, exp)
		}
	}
}

func TestExtract_DocCommentAndSignature(t *testing.T) {
	src := `namespace N;

/// <summary>Stores things.</summary>
///   indented second line
[Serializable]
public sealed partial class Repo<T> : Base<T>, IFoo where T : class
{
    // plain comment, not a doc comment
    public decimal Charge(
        Invoice invoice,
        decimal tax)
    {
        return tax;
    }

    /// Detached by a blank line.

    public int Q => 4;

    /// <summary>Count.</summary>
    public int Count { get; set; } = 3;

    private readonly int _a, _b = 2;

    public Repo(int a) : base(a) { }
}

public record Invoice(string Id, decimal Amount);

public interface IFoo { void N(); }
`
	res := extract(t, "a.cs", src)
	tests := []struct {
		scip, signature, doc string
	}{
		{"csharp src/App/App.csproj N . Repo`1#", "public sealed partial class Repo<T> : Base<T>, IFoo where T : class",
			"<summary>Stores things.</summary>\n  indented second line"},
		{"csharp src/App/App.csproj N . Repo`1#Charge(Invoice,decimal).", "public decimal Charge( Invoice invoice, decimal tax)", ""},
		{"csharp src/App/App.csproj N . Repo`1#Q.", "public int Q", ""},
		{"csharp src/App/App.csproj N . Repo`1#Count.", "public int Count", "<summary>Count.</summary>"},
		{"csharp src/App/App.csproj N . Repo`1#_a.", "private readonly int _a", ""},
		{"csharp src/App/App.csproj N . Repo`1#_b.", "private readonly int _b", ""},
		{"csharp src/App/App.csproj N . Repo`1#.ctor(int).", "public Repo(int a) : base(a)", ""},
		{"csharp src/App/App.csproj N . Invoice#", "public record Invoice(string Id, decimal Amount)", ""},
		{"csharp src/App/App.csproj N . IFoo#N().", "void N()", ""},
	}
	for _, tt := range tests {
		s := byScip(t, res, tt.scip)
		if s.Signature != tt.signature {
			t.Errorf("%s signature = %q, want %q", tt.scip, s.Signature, tt.signature)
		}
		if s.DocComment != tt.doc {
			t.Errorf("%s doc = %q, want %q", tt.scip, s.DocComment, tt.doc)
		}
	}
}

func TestExtract_BodyAndLines(t *testing.T) {
	src := "namespace N;\n\npublic class A\n{\n    private int _x, _y;\n\n    public void M()\n    {\n    }\n}\n"
	res := extract(t, "a.cs", src)
	tests := []struct {
		scip       string
		start, end int
		body       string
	}{
		{"csharp src/App/App.csproj N . A#", 3, 10, "public class A\n{\n    private int _x, _y;\n\n    public void M()\n    {\n    }\n}"},
		{"csharp src/App/App.csproj N . A#_y.", 5, 5, "private int _x, _y;"},
		{"csharp src/App/App.csproj N . A#M().", 7, 9, "public void M()\n    {\n    }"},
	}
	for _, tt := range tests {
		s := byScip(t, res, tt.scip)
		if s.LineStart != tt.start || s.LineEnd != tt.end {
			t.Errorf("%s lines = %d-%d, want %d-%d", tt.scip, s.LineStart, s.LineEnd, tt.start, tt.end)
		}
		if s.Body != tt.body {
			t.Errorf("%s body = %q, want %q", tt.scip, s.Body, tt.body)
		}
	}
}

func TestExtract_PartialFlag(t *testing.T) {
	src := `namespace N;
public partial class Ledger { public void A() { } }
public partial class Ledger { public void B() { } }
public class Plain { }
`
	res := extract(t, "a.cs", src)
	var parts []parser.Symbol
	for _, s := range res.Symbols {
		if s.Name == "Ledger" {
			parts = append(parts, s)
		}
	}
	if len(parts) != 2 {
		t.Fatalf("Ledger parts = %d, want 2", len(parts))
	}
	for _, s := range parts {
		// Parts share the canonical identifier (no [n] suffix); partial.go
		// picks the canonical one.
		if !s.Partial || s.Scip != "csharp src/App/App.csproj N . Ledger#" || s.Roles != 1 {
			t.Errorf("part = partial %v scip %q roles %d", s.Partial, s.Scip, s.Roles)
		}
	}
	if byScip(t, res, "csharp src/App/App.csproj N . Plain#").Partial {
		t.Error("Plain flagged partial")
	}
	if byScip(t, res, "csharp src/App/App.csproj N . Ledger#A().").Partial {
		t.Error("member flagged partial")
	}
	byScip(t, res, "csharp src/App/App.csproj N . Ledger#B().")
}

// TestExtract_PartialMembers checks FR-011 for partial methods and
// properties: the defining and implementing declarations share one SCIP id
// (no [n] suffix), carry Partial, and CanonicalizePartials keeps exactly one
// of them as the definition (roles = 1), even across files.
func TestExtract_PartialMembers(t *testing.T) {
	declSrc := `namespace N;
public partial class Ledger
{
    partial void OnPost(decimal amount);
    public partial string Name { get; }
    public void Plain() { }
}
`
	implSrc := `namespace N;
public partial class Ledger
{
    partial void OnPost(decimal amount) { }
    public partial string Name => "ledger";
}
`
	const onPost = "csharp src/App/App.csproj N . Ledger#OnPost(decimal)."
	const name = "csharp src/App/App.csproj N . Ledger#Name."
	a := extract(t, "Ledger.cs", declSrc)
	b := extract(t, "Ledger.Impl.cs", implSrc)
	for _, res := range []syntax.FileResult{a, b} {
		for _, scip := range []string{onPost, name} {
			if s := byScip(t, res, scip); !s.Partial {
				t.Errorf("%s: %s not flagged partial", res.Path, scip)
			}
		}
	}
	if byScip(t, a, "csharp src/App/App.csproj N . Ledger#Plain().").Partial {
		t.Error("non-partial member flagged partial")
	}

	// Both parts in one file: shared identifier, no [n] suffix.
	both := extract(t, "Both.cs", `namespace N;
public partial class Ledger
{
    partial void OnPost(decimal amount);
    partial void OnPost(decimal amount) { }
}
`)
	if got := len(byName(both, "OnPost")); got != 2 {
		t.Fatalf("OnPost declarations = %d, want 2", got)
	}
	for _, s := range byName(both, "OnPost") {
		if s.Scip != onPost {
			t.Errorf("in-file part scip = %q, want %q", s.Scip, onPost)
		}
	}

	files := []syntax.FileResult{b, a}
	syntax.CanonicalizePartials(files)
	for _, scip := range []string{onPost, name, "csharp src/App/App.csproj N . Ledger#"} {
		defs := 0
		for _, f := range files {
			for _, s := range f.Symbols {
				if s.Scip == scip && s.Roles != 0 {
					defs++
				}
			}
		}
		if defs != 1 {
			t.Errorf("%s: %d definitions after CanonicalizePartials, want 1", scip, defs)
		}
	}
}

func TestExtract_CollisionSuffix(t *testing.T) {
	src := `namespace N;
public class A
{
#if X
    public void M() { }
#else
    public void M() { }
#endif
    public void M() { }
}
`
	res := extract(t, "a.cs", src)
	want := []string{
		"csharp src/App/App.csproj N . A#",
		"csharp src/App/App.csproj N . A#M().",
		"csharp src/App/App.csproj N . A#M().[2]",
		"csharp src/App/App.csproj N . A#M().[3]",
	}
	if got := scips(res); !reflect.DeepEqual(got, want) {
		t.Errorf("scips = %v, want %v", got, want)
	}
}

func TestExtract_SyntaxErrorKeepsSiblings(t *testing.T) {
	src := `namespace N;
public class Good { public void Fine() { } }
public class Half
{
    public void Oops(int x
    {
        if (x > {
    }
`
	res := extract(t, "a.cs", src)
	byScip(t, res, "csharp src/App/App.csproj N . Good#")
	byScip(t, res, "csharp src/App/App.csproj N . Good#Fine().")
	if res.ErrorNodes == 0 {
		t.Error("ErrorNodes = 0, want > 0")
	}
}

func TestExtract_CallReferences(t *testing.T) {
	src := `namespace N;
public class C : B
{
    private Helper _h;
    private int _n = Seed();
    public int P { get { return Compute(); } }
    public C() : base(1) { Init(); }
    public void M(Other obj)
    {
        Foo();
        this.Foo();
        base.Foo();
        obj.Foo();
        Type.Foo();
        _h.Bar.Baz();
        var t = new Thing(1);
        var g = new Ns.Gen<int>();
        Generic<int>(nameof(obj));
        obj?.Maybe();
        string.Join(",", Outer(Inner()));
    }
}
`
	res := extract(t, "a.cs", src)
	type call struct {
		from, name, qualifier string
		ctor                  bool
		line                  int
	}
	var got []call
	for _, r := range res.Refs {
		if r.Kind != syntax.RefCall {
			continue
		}
		from := "<file>"
		if r.FromSymbol >= 0 {
			from = res.Symbols[r.FromSymbol].Scip
		}
		got = append(got, call{from, r.Name, r.Qualifier, r.IsConstructor, r.Line})
	}
	const m = "csharp src/App/App.csproj N . C#M(Other)."
	want := []call{
		{"csharp src/App/App.csproj N . C#_n.", "Seed", "", false, 5},
		{"csharp src/App/App.csproj N . C#P.", "Compute", "", false, 6},
		{"csharp src/App/App.csproj N . C#.ctor().", "Init", "", false, 7},
		{m, "Foo", "", false, 10},
		{m, "Foo", "this", false, 11},
		{m, "Foo", "base", false, 12},
		{m, "Foo", "obj", false, 13},
		{m, "Foo", "Type", false, 14},
		{m, "Baz", "", false, 15},
		{m, "Thing", "", true, 16},
		{m, "Gen", "Ns", true, 17},
		{m, "Generic", "", false, 18},
		{m, "Maybe", "obj", false, 19},
		{m, "Join", "string", false, 20},
		{m, "Outer", "", false, 20},
		{m, "Inner", "", false, 20},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("calls =\n  %+v\nwant\n  %+v", got, want)
	}
}

// FR-012 (spec 005): a call on `this.<name>` keeps that receiver as its
// qualifier, so the resolver types it like the bare field name; deeper
// chains stay unqualified.
func TestExtract_ThisMemberQualifier(t *testing.T) {
	src := `namespace N;
public class C
{
    private Helper _h;
    public void M()
    {
        this._h.Save();
        this._h?.Maybe();
        this._h.Bar.Baz();
        this.Foo();
        this.Get().Run();
    }
}
`
	res := extract(t, "a.cs", src)
	var got []string
	for _, r := range res.Refs {
		if r.Kind == syntax.RefCall {
			got = append(got, fmt.Sprintf("%d %s|%s", r.Line, r.Qualifier, r.Name))
		}
	}
	want := []string{"7 this._h|Save", "8 this._h|Maybe", "9 |Baz", "10 this|Foo", "11 |Run", "11 this|Get"}
	if strings.Join(got, " ; ") != strings.Join(want, " ; ") {
		t.Errorf("call refs:\n got  %v\n want %v", got, want)
	}
}

func TestExtract_ImportReferences(t *testing.T) {
	src := `using System;
using System.Collections.Generic;
using Alias = Acme.Billing.Ledger;
using static System.Math;
global using Acme.Shared;
namespace N
{
    using Inner.Stuff;
    class C { }
}
`
	res := extract(t, "a.cs", src)
	var got []syntax.Reference
	for _, r := range res.Refs {
		if r.Kind == syntax.RefImport {
			got = append(got, r)
		}
	}
	imp := func(name, imported string, line int) syntax.Reference {
		return syntax.Reference{Kind: syntax.RefImport, FromSymbol: -1, Name: name, Imported: imported, Line: line}
	}
	want := []syntax.Reference{
		imp("", "System", 1),
		imp("", "System.Collections.Generic", 2),
		imp("Alias", "Acme.Billing.Ledger", 3),
		{Kind: syntax.RefImport, FromSymbol: -1, Imported: "System.Math", Static: true, Line: 4},
		{Kind: syntax.RefImport, FromSymbol: -1, Imported: "Acme.Shared", Global: true, Line: 5},
		{Kind: syntax.RefImport, FromSymbol: -1, Imported: "Inner.Stuff", Nested: true, Line: 8},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("imports =\n  %+v\nwant\n  %+v", got, want)
	}
}

// A using after a file-scoped namespace sits inside it: Nested.
func TestExtract_ImportInFileScopedNamespace(t *testing.T) {
	res := extract(t, "a.cs", "using System;\nnamespace N;\nusing Inner.Stuff;\nclass C { }\n")
	var got []string
	for _, r := range res.Refs {
		if r.Kind == syntax.RefImport {
			got = append(got, fmt.Sprintf("%s %v", r.Imported, r.Nested))
		}
	}
	if want := []string{"System false", "Inner.Stuff true"}; !reflect.DeepEqual(got, want) {
		t.Errorf("imports = %v, want %v", got, want)
	}
}

func TestExtract_BaseReferences(t *testing.T) {
	src := `namespace N;
public class C : ServiceBase, IRepo, IList<int>, Acme.Core.IThing
{
    public class Nested : Base<C> { }
}
public interface IX : IY { }
public record R(int A) : RBase(A);
public enum E : byte { One }
`
	res := extract(t, "a.cs", src)
	type base struct{ from, name, qualifier string }
	var got []base
	for _, r := range res.Refs {
		if r.Kind != syntax.RefBase {
			continue
		}
		got = append(got, base{res.Symbols[r.FromSymbol].Scip, r.Name, r.Qualifier})
		if r.Line == 0 {
			t.Errorf("base %s has no line", r.Name)
		}
	}
	want := []base{
		{"csharp src/App/App.csproj N . C#", "ServiceBase", ""},
		{"csharp src/App/App.csproj N . C#", "IRepo", ""},
		{"csharp src/App/App.csproj N . C#", "IList", ""},
		{"csharp src/App/App.csproj N . C#", "IThing", "Acme.Core"},
		{"csharp src/App/App.csproj N . C#Nested#", "Base", ""},
		{"csharp src/App/App.csproj N . IX#", "IY", ""},
		{"csharp src/App/App.csproj N . R#", "RBase", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("bases =\n  %+v\nwant\n  %+v", got, want)
	}
}

func TestClose_IsSafeTwice(t *testing.T) {
	e, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if e.Language() != "csharp" {
		t.Errorf("Language = %q", e.Language())
	}
	e.Close()
	e.Close()
	if _, err := e.Extract(syntax.FileContext{RelPath: "a.cs"}, []byte("class A {}")); err == nil {
		t.Error("Extract after Close: want error")
	}
}

func TestExtract_ReusesParserAcrossFiles(t *testing.T) {
	e := newExtractor(t)
	for i := 0; i < 3; i++ {
		res, err := e.Extract(syntax.FileContext{RelPath: "a.cs"}, []byte("namespace N; public class A { }"))
		if err != nil || len(res.Symbols) != 1 {
			t.Fatalf("run %d: err %v, symbols %d", i, err, len(res.Symbols))
		}
	}
}

// Satisfies the interface the indexer depends on.
var _ syntax.Extractor = (*Extractor)(nil)

func TestExtract_BillingFixture(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "testdata", "smoke-repo", "services", "billing")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	e := newExtractor(t)
	results := map[string]syntax.FileResult{}
	var all []syntax.FileResult
	for _, ent := range entries {
		if !strings.HasSuffix(ent.Name(), ".cs") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, ent.Name()))
		if err != nil {
			t.Fatal(err)
		}
		rel := "services/billing/" + ent.Name()
		res, err := e.Extract(syntax.FileContext{RelPath: rel, Project: syntax.Project{Language: "csharp", Key: "services/billing/Billing.csproj"}}, src)
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		results[ent.Name()] = res
		all = append(all, res)
	}

	svc := results["InvoiceService.cs"]
	if svc.Package != "Acme.Billing" {
		t.Errorf("InvoiceService.cs package = %q", svc.Package)
	}
	cls := byScip(t, svc, "csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#")
	if cls.Kind != "class" || !cls.Exported || cls.Package != "Acme.Billing" {
		t.Errorf("InvoiceService = kind %q exported %v pkg %q", cls.Kind, cls.Exported, cls.Package)
	}
	if !strings.Contains(cls.DocComment, "Charges invoices") {
		t.Errorf("InvoiceService doc = %q", cls.DocComment)
	}
	charge1 := byScip(t, svc, "csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#Charge(Invoice).")
	charge2 := byScip(t, svc, "csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#Charge(Invoice,decimal).")
	byScip(t, svc, "csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#.ctor(IRepo,Ledger,List<object>).")

	// Call references from the Charge overloads and Publish.
	calls := map[string]map[string]bool{} // from scip -> called names
	for _, r := range svc.Refs {
		if r.Kind == syntax.RefCall && r.FromSymbol >= 0 {
			from := svc.Symbols[r.FromSymbol].Scip
			if calls[from] == nil {
				calls[from] = map[string]bool{}
			}
			calls[from][r.Name] = true
		}
	}
	if !calls[charge1.Scip]["ComputeTax"] || !calls[charge1.Scip]["Charge"] {
		t.Errorf("Charge(Invoice) calls = %v, want ComputeTax and Charge", calls[charge1.Scip])
	}
	if !calls[charge2.Scip]["Post"] || !calls[charge2.Scip]["Save"] {
		t.Errorf("Charge(Invoice,decimal) calls = %v, want Post and Save", calls[charge2.Scip])
	}
	publish := "csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#Publish(Invoice,string)."
	for _, n := range []string{"Render", "Notify", "PickView"} {
		if !calls[publish][n] {
			t.Errorf("Publish calls = %v, missing %s", calls[publish], n)
		}
	}
	pick := "csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#PickView(string)."
	var ctors []string
	for _, r := range svc.Refs {
		if r.IsConstructor && r.FromSymbol >= 0 && svc.Symbols[r.FromSymbol].Scip == pick {
			ctors = append(ctors, r.Name)
		}
	}
	sort.Strings(ctors)
	if want := []string{"InvoiceHtmlView", "InvoicePdfView"}; !reflect.DeepEqual(ctors, want) {
		t.Errorf("PickView constructor refs = %v, want %v", ctors, want)
	}

	// Base references.
	baseOf := func(res syntax.FileResult, typ string) []string {
		var out []string
		for _, r := range res.Refs {
			if r.Kind == syntax.RefBase && res.Symbols[r.FromSymbol].Name == typ {
				out = append(out, r.Name)
			}
		}
		return out
	}
	if got := baseOf(svc, "InvoiceService"); !reflect.DeepEqual(got, []string{"ServiceBase"}) {
		t.Errorf("InvoiceService bases = %v", got)
	}
	for _, repo := range []string{"SqlRepo", "MemRepo"} {
		if got := baseOf(results["Repos.cs"], repo); !reflect.DeepEqual(got, []string{"IRepo"}) {
			t.Errorf("%s bases = %v", repo, got)
		}
	}

	// IRepo uses a block namespace.
	if s := byScip(t, results["IRepo.cs"], "csharp services/billing/Billing.csproj Acme.Billing . IRepo#Save(Invoice)."); !s.Exported {
		t.Error("IRepo.Save not exported (interface members are implicitly public)")
	}

	// Ledger parts are flagged partial and share one identifier.
	for _, f := range []string{"Ledger.cs", "Ledger.Posting.cs"} {
		if s := byScip(t, results[f], "csharp services/billing/Billing.csproj Acme.Billing . Ledger#"); !s.Partial {
			t.Errorf("%s Ledger not partial", f)
		}
	}
	byScip(t, results["Ledger.Posting.cs"], "csharp services/billing/Billing.csproj Acme.Billing . Ledger#Post(Invoice,decimal).")

	// Broken.cs keeps RefundPolicy and reports its error nodes.
	broken := results["Broken.cs"]
	byScip(t, broken, "csharp services/billing/Billing.csproj Acme.Billing . RefundPolicy#")
	byScip(t, broken, "csharp services/billing/Billing.csproj Acme.Billing . RefundPolicy#IsRefundable(Invoice).")
	if broken.ErrorNodes == 0 {
		t.Error("Broken.cs ErrorNodes = 0")
	}

	// Record and Notify fan-out.
	if s := byScip(t, results["Invoice.cs"], "csharp services/billing/Billing.csproj Acme.Billing . Invoice#"); s.Kind != "record" {
		t.Errorf("Invoice kind = %q", s.Kind)
	}
	if n := len(byName(results["Notifiers.cs"], "Notify")); n != 6 {
		t.Errorf("Notify methods = %d, want 6", n)
	}

	// Identifiers are unique among canonical symbols across the project.
	syntax.CanonicalizePartials(all)
	seen := map[string]string{}
	for _, res := range all {
		for _, s := range res.Symbols {
			if s.Roles == 0 {
				continue
			}
			if prev, dup := seen[s.Scip]; dup {
				t.Errorf("duplicate scip %s in %s and %s", s.Scip, prev, res.Path)
			}
			seen[s.Scip] = res.Path
		}
	}
}

// TestScipManagerSlotCarriesProject pins FR-011 across projects: the project
// key fills the manager slot (spaces escaped), and the implicit root project
// keeps ".".
func TestScipManagerSlotCarriesProject(t *testing.T) {
	src := []byte("namespace N; public class A { public void Run() {} }")
	cases := []struct {
		project syntax.Project
		want    []string
	}{
		{syntax.Project{Language: "csharp"}, []string{"csharp . N . A#", "csharp . N . A#Run()."}},
		{testProject, []string{"csharp src/App/App.csproj N . A#", "csharp src/App/App.csproj N . A#Run()."}},
		{syntax.Project{Language: "csharp", Key: "My App/My App.csproj", Root: "My App"},
			[]string{"csharp My%20App/My%20App.csproj N . A#", "csharp My%20App/My%20App.csproj N . A#Run()."}},
	}
	for _, c := range cases {
		res, err := newExtractor(t).Extract(syntax.FileContext{RelPath: "x/A.cs", Project: c.project}, src)
		if err != nil {
			t.Fatalf("Extract: %v", err)
		}
		if got := scips(res); strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("project %q: scips = %v, want %v", c.project.Key, got, c.want)
		}
	}
}

// --- data-access facts (spec 003, data-model.md § In-memory facts) ---

const factsSrc = `using System;

namespace Shop.Data
{
    public class Outer
    {
        public static class ContainerNames
        {
            public const string Users = "users";
            internal static readonly string Groups = @"gr""oups";
            public const string Invoices = "inv" + "oices";
            public static string Mutable = "archive";
            public const int Count = 3;
            private const string A = "a", B = "b";
        }
    }

    public struct Keys { public const string Main = "main"; }

    public class Repo
    {
        public async Task Save(Item x, string q)
        {
            await this.containers(ContainerNames.Users).UpsertItemAsync(x);
            await (repo.QueryAsync(ContainerNames.Users, q, partitionKey: "pk"));
            var c = GetContainer(ContainerNames.Users);
            Container d = this._db.GetContainer("main", "groups");
            d = c;
            this.e = c;
            c?.GetItemQueryIterator<Item>($"select {q}");
            var v = Ctx.Items[Keys.Main];
        }
    }
}
`

// extractFacts is extract; the facts are collected in every run (spec 011).
func extractFacts(t *testing.T, relPath, src string) syntax.FileResult {
	t.Helper()
	res, err := newExtractor(t).Extract(syntax.FileContext{RelPath: relPath, Project: testProject}, []byte(src))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	return res
}

// fromName is the enclosing symbol's name, or "-" at file level.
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

func TestFacts_Calls(t *testing.T) {
	res := extractFacts(t, "Shop/Data/Repo.cs", factsSrc)
	compareFacts(t, "calls", callFacts(t, res), []string{
		`24 Save this.containers(ContainerNames.Users).UpsertItemAsync(x)`,
		`24 Save this.containers(ContainerNames.Users)`,
		`25 Save repo.QueryAsync(ContainerNames.Users, q, partitionKey="pk")`,
		`26 Save GetContainer(ContainerNames.Users)`,
		`27 Save this._db.GetContainer("main", "groups")`,
		`30 Save c.GetItemQueryIterator(concat("select ", q))`, // ?. is transparent; generic args dropped; $"" is a literal
	})

	// The receiver chain, structurally (research R2).
	for _, c := range res.Calls {
		if c.Expr.Text != "UpsertItemAsync" {
			continue
		}
		inner := c.Expr.Recv
		if inner == nil || inner.Kind != syntax.ExprCall || inner.Text != "containers" {
			t.Fatalf("UpsertItemAsync Recv = %+v, want call containers", inner)
		}
		if this := inner.Recv; this == nil || this.Kind != syntax.ExprName || this.Text != "this" {
			t.Errorf("containers Recv = %+v, want name this", this)
		}
		if len(inner.Args) != 1 || inner.Args[0].Kind != syntax.ExprAttr || inner.Args[0].Text != "Users" ||
			inner.Args[0].Recv.Kind != syntax.ExprName || inner.Args[0].Recv.Text != "ContainerNames" {
			t.Errorf("containers args = %+v, want [attr ContainerNames.Users]", inner.Args)
		}
	}
	for _, c := range res.Calls {
		if c.Expr.Text != "QueryAsync" {
			continue
		}
		if a := c.Expr.Args[2]; a.Kind != syntax.ExprString || a.Text != "pk" || a.Key != "partitionKey" {
			t.Errorf("QueryAsync arg 2 = %+v, want named partitionKey string pk", a)
		}
	}
}

func TestFacts_Assigns(t *testing.T) {
	res := extractFacts(t, "Shop/Data/Repo.cs", factsSrc)
	compareFacts(t, "assigns", assignFacts(t, res), []string{
		`26 Save c = GetContainer(ContainerNames.Users)`,
		`27 Save d = this._db.GetContainer("main", "groups")`,
		`28 Save d = c`,
		`31 Save v = Ctx.Items[Keys.Main]`,
	})
}

// A typed local keeps its declared type, and an object creation is marked
// New; a target-typed `new()` is a New call with no name (spec 004 way 3).
func TestFacts_ConstructorAssigns(t *testing.T) {
	src := `global using static Records.Users.Helpers;
namespace Billing;
class C
{
    void M()
    {
        var a = new UserStore(db);
        UserStore b = new();
        Records.Users.UserStore c = new(db);
        var d = new Records.Users.UserStore();
        List<int> e = GetList();
        var f = GetStore();
    }
}
`
	res := extractFacts(t, "C.cs", src)
	type fact struct {
		Target, Type, Value string
		New                 bool
		Text                string
	}
	var got []fact
	for _, a := range res.Assigns {
		got = append(got, fact{a.Target, a.Type, a.Value.String(), a.Value.New, a.Value.Text})
	}
	want := []fact{
		{"a", "", "UserStore(db)", true, "UserStore"},
		{"b", "UserStore", "()", true, ""},
		{"c", "Records.Users.UserStore", "(db)", true, ""},
		{"d", "", "Records.Users.UserStore()", true, "UserStore"},
		{"e", "List", "GetList()", false, "GetList"},
		{"f", "", "GetStore()", false, "GetStore"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("assigns:\n got  %+v\n want %+v", got, want)
	}
	if res.Project != testProject.Key {
		t.Errorf("FileResult.Project = %q, want %q", res.Project, testProject.Key)
	}
	var imp syntax.Reference
	for _, r := range res.Refs {
		if r.Kind == syntax.RefImport {
			imp = r
		}
	}
	if !imp.Global || !imp.Static || imp.Imported != "Records.Users.Helpers" {
		t.Errorf("global using static = %+v, want Global and Static", imp)
	}
}

func TestFacts_Constants(t *testing.T) {
	res := extractFacts(t, "Shop/Data/Repo.cs", factsSrc)
	want := []syntax.Constant{
		{Class: "Shop.Data.Outer.ContainerNames", Name: "Users", Value: "users", Line: 9},
		{Class: "Shop.Data.Outer.ContainerNames", Name: "Groups", Value: `gr"oups`, Line: 10},
		{Class: "Shop.Data.Outer.ContainerNames", Name: "A", Value: "a", Line: 14},
		{Class: "Shop.Data.Outer.ContainerNames", Name: "B", Value: "b", Line: 14},
		{Class: "Shop.Data.Keys", Name: "Main", Value: "main", Line: 18},
	}
	if !reflect.DeepEqual(res.Constants, want) {
		t.Errorf("constants:\n got  %+v\n want %+v", res.Constants, want)
	}
}

func TestFacts_FileLevelAndDepth(t *testing.T) {
	src := `Console.WriteLine("hi");
var z = a.b.c.d.e.f.g;
class Holder
{
    private static readonly Container _c = Factory.Make(@"C:\data");
}
`
	res := extractFacts(t, "Program.cs", src)
	compareFacts(t, "calls", callFacts(t, res), []string{
		`1 - Console.WriteLine("hi")`,
		`5 _c Factory.Make("C:\\data")`,
	})
	compareFacts(t, "assigns", assignFacts(t, res), []string{
		`2 - z = ?.b.c.d.e.f.g`, // depth > MaxExprDepth is other
	})
	if len(res.Constants) != 0 {
		t.Errorf("constants = %+v, want none (not a string field)", res.Constants)
	}
}

func TestFacts_DoNotChangeSymbolsOrRefs(t *testing.T) {
	res := extractFacts(t, "Shop/Data/Repo.cs", factsSrc)
	var calls []string
	for _, r := range res.Refs {
		if r.Kind == syntax.RefCall {
			calls = append(calls, fmt.Sprintf("%d %s.%s", r.Line, r.Qualifier, r.Name))
		}
	}
	want := []string{"24 .UpsertItemAsync", "24 this.containers", "25 repo.QueryAsync", "26 .GetContainer",
		"27 this._db.GetContainer", "30 c.GetItemQueryIterator"} // spec 005 FR-012: this.<name> is a qualifier
	if strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Errorf("call refs:\n got  %v\n want %v", calls, want)
	}
	if n := len(res.Symbols); n != 13 {
		t.Errorf("got %d symbols, want 13: %v", n, scips(res))
	}
}

func TestFacts_DeepReceiverAndMore(t *testing.T) {
	src := `namespace Shop.Data;
public static class Names { public static readonly string? Groups = "groups"; }
public class Repo
{
    public async Task Read(Item x)
    {
        await this.Archive.Containers[Names.Users].ReadItemAsync(x);
        using var c = GetContainer(Names.Groups);
        var v = c?[Names.Users];
    }
}
`
	res := extractFacts(t, "Repo.cs", src)
	compareFacts(t, "calls", callFacts(t, res), []string{
		`7 Read this.Archive.Containers[Names.Users].ReadItemAsync(x)`,
		`8 Read GetContainer(Names.Groups)`,
	})
	compareFacts(t, "assigns", assignFacts(t, res), []string{
		`8 Read c = GetContainer(Names.Groups)`,
		`9 Read v = c[Names.Users]`, // ?[ is transparent
	})
	want := []syntax.Constant{{Class: "Shop.Data.Names", Name: "Groups", Value: "groups", Line: 2}}
	if !reflect.DeepEqual(res.Constants, want) {
		t.Errorf("constants = %+v, want %+v", res.Constants, want)
	}
	// call(1) -> subscript(2) -> attr Containers(3) -> attr Archive(4) -> name this(5)
	for _, c := range res.Calls {
		if c.Expr.Text != "ReadItemAsync" {
			continue
		}
		r := c.Expr.Recv.Recv.Recv.Recv
		if r == nil || r.Kind != syntax.ExprName || r.Text != "this" {
			t.Errorf("chain root = %+v, want name this", r)
		}
	}
}

// `new T(...)` is a call expression named after the type, so an assignment
// `var x = new T(...)` can bind x to a declared access class (research R7).
func TestFacts_ObjectCreation(t *testing.T) {
	src := `namespace Shop.Svc;
class Reader {
    void Read() {
        var a = new Records(db);
        var b = new Shop.Data.Records<int>(db, "main");
        Records c = new(db);
        var d = new int[3];
    }
}
`
	res := extractFacts(t, "Shop/Svc/Reader.cs", src)
	compareFacts(t, "assigns", assignFacts(t, res), []string{
		`4 Read a = Records(db)`,
		`5 Read b = Shop.Data.Records(db, "main")`,
		`6 Read c = (db)`, // target-typed new(): a nameless New call, the type is Assign.Type
		`7 Read d = {lit}`,
	})
	if len(res.Calls) != 0 {
		t.Errorf("object creation recorded as call facts: %+v", res.Calls)
	}
}

// Parameters, foreach, catch, pattern, out-var, LINQ and local
// declarations bind function-local names (T026 I-2): they shadow fields. An
// assignment (`users = ...`) may set a field: no local.
func TestFacts_Locals(t *testing.T) {
	src := `namespace N;
class C {
  UserStore users;
  void M(UserStore users, ref int n, int d = 1) {
    foreach (var u in all) {}
    foreach (var (k, v) in pairs) {}
    try {} catch (Exception ex) {}
    if (o is UserStore s) {}
    Try(out var r);
    UserStore decl;
    Action<int> g = y => {};
    Func<int, int> f = (x) => x;
    var (a, b) = pair;
    var q = from qi in xs select qi;
    var set = 1;
    users = null;
    string Loc(int z) => "";
  }
}`
	res := extractFacts(t, "C.cs", src)
	var got []string
	for _, l := range res.Locals {
		got = append(got, fmt.Sprintf("%d %s %s", l.Line, res.Symbols[l.FromSymbol].Name, l.Name))
	}
	// A local function's name is a local of the member (it hides a method
	// of that name), as are its parameters.
	want := []string{
		"4 M users", "4 M n", "4 M d",
		"5 M u", "6 M k", "6 M v", "7 M ex", "8 M s", "9 M r", "10 M decl",
		"11 M g", "11 M y", "12 M f", "12 M x", "13 M a", "13 M b", "14 M q", "14 M qi", "15 M set",
		"17 M Loc", "17 M z",
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("locals:\n got  %v\n want %v", got, want)
	}
}

// A conditional value keeps both branches and null is a null value; a
// local declaration binds no value of its own (its value, if any, is an
// Assign), unlike a parameter, loop, catch, pattern or deconstruction
// variable (T027).
func TestFacts_BindingTypes(t *testing.T) {
	src := `namespace N;
class C {
  void M(UserStore p) {
    var a = c ? new UserStore() : new InvoiceArchive();
    UserStore b = null;
    UserStore d;
    d = c ? new() : null;
    foreach (var u in all) {}
    var (k, v) = pair;
  }
}`
	res := extractFacts(t, "C.cs", src)
	compareFacts(t, "assigns", assignFacts(t, res), []string{
		`4 M a = <UserStore() | InvoiceArchive()>`,
		`5 M b = null`,
		`7 M d = <() | null>`,
	})
	var got []string
	for _, l := range res.Locals {
		got = append(got, fmt.Sprintf("%d %s declared=%v", l.Line, l.Name, l.Declared))
	}
	sort.Strings(got)
	compareFacts(t, "locals", got, []string{
		"3 p declared=false",
		"4 a declared=true",
		"5 b declared=true",
		"6 d declared=true",
		"8 u declared=false",
		"9 k declared=false",
		"9 v declared=false",
	})
}

// Fields a type binds (T027 fix round 1): `this.x = v` in a member and a
// field declarator with a value; a declarator without a value records only its
// declared type (spec 005), and `x = v` stays an Assign of the member.
func TestFacts_Fields(t *testing.T) {
	src := `namespace N;
class C {
  IRecordCounter counter = new UserStore();
  UserStore users;
  C(UserStore users) { this.users = users; }
  void Reset(bool c) {
    this.counter = c ? new InvoiceArchive() : null;
    counter = new UserStore();
    other.users = null;
    this.inner.users = null;
  }
  dynamic Store { get; set; } = new UserStore();
  object Make(object r) {
    var h = new Holder { Store = new InvoiceArchive(), Inner = { Kept = null }, [0] = null };
    var q = new Repo.Holder() { Store = null };
    Holder t = new() { Store = null };
    return r with { Store = null };
  }
}`
	res := extractFacts(t, "C.cs", src)
	var got []string
	for _, f := range res.Fields {
		v := "-"
		if f.Value != nil {
			v = f.Value.String()
		}
		owner := ""
		if f.Owner != "" {
			owner = " owner=" + f.Owner
		}
		if f.Outside {
			owner = " outside"
		}
		got = append(got, fmt.Sprintf("%d %s %s = %s%s", f.Line, res.Symbols[f.FromSymbol].Name, f.Name, v, owner))
	}
	sort.Strings(got)
	compareFacts(t, "fields", got, []string{
		"10 Reset users = - outside", // this.inner.users: another object's field
		"12 Store Store = UserStore()",
		"14 Make Inner = ? owner=Holder",
		"14 Make Kept = - outside",
		"14 Make Store = InvoiceArchive() owner=Holder",
		"15 Make Store = null owner=Repo.Holder",
		"16 Make Store = - outside", // target-typed new(): the type is not written
		"17 Make Store = - outside", // with: the type is not written
		"3 counter counter = UserStore()",
		"4 users users = -",
		"5 C users = users",
		"7 Reset counter = <InvoiceArchive() | null>",
		"9 Reset users = - outside",
	})
	// An initializer's `X = v` is no assignment of the member.
	compareFacts(t, "assigns", assignFacts(t, res), []string{
		`14 Make h = Holder()`,
		`15 Make q = Repo.Holder()`,
		`16 Make t = ()`,
		`8 Reset counter = UserStore()`,
	})
}

// (I-1 shape 2) A C# field or property records its declared type, which a
// target-typed `new()` builds (a predefined or array type is not recorded);
// a numeric, boolean, character or
// interpolated literal and a collection or array value are literals.
func TestFacts_FieldTypesAndLiterals(t *testing.T) {
	src := `namespace N;
class C {
  private Dictionary<string, int> cache = new Dictionary<string, int>();
  private List<string> items = new();
  private System.Collections.Generic.HashSet<int> seen = new();
  private int count = 0;
  private double ratio = 0.5;
  private bool on = true;
  private char sep = ',';
  private string label = $"x{count}";
  private int[] ids = { 1, 2 };
  private List<int> more = [];
  private int[] arr = new int[3];
  private string name = "users";
  public List<string> Names { get; set; } = new();
  void M() {
    var n = 3;
    List<int> xs = [];
  }
}`
	res := extractFacts(t, "C.cs", src)
	var got []string
	for _, f := range res.Fields {
		got = append(got, fmt.Sprintf("%d %s = %s type=%s", f.Line, f.Name, f.Value, f.Type))
	}
	sort.Strings(got)
	compareFacts(t, "fields", got, []string{
		"3 cache = Dictionary() type=Dictionary",
		"4 items = () type=List",
		"5 seen = () type=System.Collections.Generic.HashSet",
		"6 count = {lit 0} type=int",
		"7 ratio = {lit} type=double",
		"8 on = {lit True} type=bool",
		"9 sep = {lit} type=char",
		`10 label = concat("x", count) type=string`,
		"11 ids = {lit} type=System.Array",
		"12 more = {lit} type=List",
		"13 arr = {lit} type=System.Array",
		`14 name = "users" type=string`,
		"15 Names = () type=List",
	})
	compareFacts(t, "assigns", assignFacts(t, res), []string{
		`17 M n = {lit 3}`,
		`18 M xs = {lit}`,
	})
}

// Declared types ride on the binding facts (spec 005, research R1): every
// parameter and typed local declaration carries Local.Type, normalised.
func TestFacts_DeclaredLocalTypes(t *testing.T) {
	src := `namespace N;
class Repo<TItem> {
  void M<T>(UserStore a, UserStore? b, int? c, string d, int[] e, (int, string) f, object g, dynamic h,
            T i, TItem j, List<UserStore> k, Acme.Shop.IRepo l, global::Acme.SqlRepo m,
            params UserStore[] n, ref UserStore o, out UserStore p, in UserStore q, int r = 1) {
    UserStore s;
    UserStore t = new UserStore();
    var u = new UserStore();
    T v;
    Func<int, int> w = (int x) => x;
    Func<int, int> y = (z) => z;
    int Local<U>(UserStore aa, U bb) => 0;
  }
  Repo(AuditLog log) { }
  static void Ext(this UserStore self) { }
}
record Rec(UserStore Store, int Count);
class Prim(UserStore store, IRepo repo) { }`
	res := extractFacts(t, "C.cs", src)
	got := map[string]string{}
	for _, l := range res.Locals {
		got[res.Symbols[l.FromSymbol].Name+"."+l.Name] = l.Type
	}
	want := map[string]string{
		"M.a": "UserStore", "M.b": "UserStore", "M.c": "int", "M.d": "string",
		"M.e": "System.Array", "M.f": "System.ValueTuple", "M.g": "", "M.h": "",
		"M.i": "", "M.j": "", "M.k": "List", "M.l": "Acme.Shop.IRepo", "M.m": "Acme.SqlRepo",
		"M.n": "System.Array", "M.o": "UserStore", "M.p": "UserStore", "M.q": "UserStore", "M.r": "int",
		"M.s": "UserStore", "M.t": "UserStore", "M.u": "", "M.v": "",
		"M.w": "Func", "M.x": "int", "M.y": "Func", "M.z": "",
		"M.aa": "UserStore", "M.bb": "",
		"Repo.log":  "AuditLog",
		"Ext.self":  "UserStore",
		"Rec.Store": "UserStore", "Rec.Count": "int",
		"Prim.store": "UserStore", "Prim.repo": "IRepo",
	}
	for k, v := range want {
		g, ok := got[k]
		if !ok {
			t.Errorf("no local %s", k)
		} else if g != v {
			t.Errorf("local %s type = %q, want %q", k, g, v)
		}
	}
	for _, l := range res.Locals {
		if l.Name == "log" || l.Name == "Store" || l.Name == "store" {
			if l.FromSymbol < 0 {
				t.Errorf("%s has no FromSymbol", l.Name)
			}
		}
	}
}

// A field or property declarator without an initializer records its declared
// type as a Field with no Value.
func TestFacts_DeclaredFieldTypes(t *testing.T) {
	src := `namespace N;
class C<TItem> {
  private UserStore users;
  private int a, b = 2;
  private TItem item;
  public IRepo Repo { get; set; }
  public AuditLog? Log { get; }
  public object Any { get; }
  public List<int> Names { get; set; } = new();
  public event System.EventHandler Changed;
}
interface IHasStore { UserStore Store { get; } }`
	res := extractFacts(t, "C.cs", src)
	var got []string
	for _, f := range res.Fields {
		got = append(got, fmt.Sprintf("%d %s value=%v type=%s", f.Line, f.Name, f.Value != nil, f.Type))
	}
	sort.Strings(got)
	compareFacts(t, "fields", got, []string{
		"3 users value=false type=UserStore",
		"4 a value=false type=int",
		"4 b value=true type=int",
		"6 Repo value=false type=IRepo",
		"7 Log value=false type=AuditLog",
		"9 Names value=true type=List",
		"12 Store value=false type=UserStore",
	})
}

// A field or property with an initializer records its declared type with the
// same normaliser as a declaration-only one (spec 005 R1, FR-003): a type
// parameter, dynamic and object are untyped; `T?` is T; `global::` dropped.
// The target-typed `new()` takes that type.
func TestFacts_ValuedFieldTypesNormalised(t *testing.T) {
	src := `namespace N;
class Svc<T> {
  private T _x = Make();
  private dynamic _d = Make();
  private object _o = Make();
  private IRepo? _r = Make();
  private global::Acme.SqlRepo _g = Make();
  private List<int>? _l = new();
  public T Item { get; } = Make();
  public IRepo? Repo { get; set; } = Make();
}`
	res := extractFacts(t, "C.cs", src)
	var got []string
	for _, f := range res.Fields {
		got = append(got, fmt.Sprintf("%d %s value=%v type=%s", f.Line, f.Name, f.Value != nil, f.Type))
	}
	sort.Strings(got)
	compareFacts(t, "fields", got, []string{
		"3 _x value=true type=",
		"4 _d value=true type=",
		"5 _o value=true type=",
		"6 _r value=true type=IRepo",
		"7 _g value=true type=Acme.SqlRepo",
		"8 _l value=true type=List",
		"9 Item value=true type=",
		"10 Repo value=true type=IRepo",
	})
}

// An explicitly typed foreach variable and a named catch variable are typed
// declarations; `var`, and declaration patterns, carry no Type.
func TestFacts_DeclaredLoopAndCatchTypes(t *testing.T) {
	src := `namespace N;
class C {
  void M() {
    foreach (UserStore u in all) {}
    foreach (var v in all) {}
    try {} catch (IOException e) {}
    try {} catch (Exception) {}
    if (o is AuditLog s) {}
  }
}`
	res := extractFacts(t, "C.cs", src)
	got := map[string]string{}
	for _, l := range res.Locals {
		got[l.Name] = l.Type
	}
	want := map[string]string{"u": "UserStore", "v": "", "e": "IOException", "s": ""}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Errorf("local %s = %q (present %v), want %q", k, g, ok, v)
		}
	}
}

// A declared type is stamped only on a Local recorded by its own declaration:
// an unnamed catch or a binding outside a function never types a neighbour.
func TestFacts_DeclaredTypeNeverLeaks(t *testing.T) {
	src := `namespace N;
class C {
  void M() {
    var v = new UserStore();
    try {} catch (Exception) {}
  }
}
int Top(UserStore p) => 0;
UserStore tl = null;
Func<int, int> f = (int x) => x;`
	res := extractFacts(t, "C.cs", src)
	for _, l := range res.Locals {
		if l.FromSymbol >= 0 && l.Name == "v" && l.Type != "" {
			t.Errorf("v typed %q, want none", l.Type)
		}
		if l.FromSymbol < 0 && l.Type != "" {
			t.Errorf("top-level local %s typed %q", l.Name, l.Type)
		}
	}
}

// Symbol.Abstract marks a member with no body to dispatch to (spec 005 R6).
func TestExtract_AbstractFlag(t *testing.T) {
	src := `namespace N;
public interface IRepo {
  void Save();
  int Count { get; }
  event System.EventHandler Changed;
  void Log() { }
  string Name => "x";
  static void Make() { }
  static abstract IRepo Create();
  class Nested { public void Run() { } }
}
public abstract class Base {
  public abstract void Step();
  public abstract int Size { get; }
  public abstract event System.EventHandler Done;
  public virtual void Hook() { }
  public int Plain { get; set; }
  public void Concrete() { }
  public Base() { }
  public int Field;
}
public class Impl : Base { public override void Step() { } }
`
	res := extract(t, "a.cs", src)
	want := map[string]bool{
		"IRepo#Save().": true, "IRepo#Count.": true, "IRepo#Changed.": true,
		"IRepo#Log().": false, "IRepo#Name.": false, "IRepo#Make().": false, "IRepo#Create().": true,
		"IRepo#Nested#Run().": false,
		"Base#Step().":        true, "Base#Size.": true, "Base#Done.": true,
		"Base#Hook().": false, "Base#Plain.": false, "Base#Concrete().": false, "Base#Field.": false,
		"Impl#Step().": false, "IRepo#": false, "Base#": false,
	}
	for suffix, abs := range want {
		if got := byScip(t, res, "csharp src/App/App.csproj N . "+suffix).Abstract; got != abs {
			t.Errorf("%s Abstract = %v, want %v", suffix, got, abs)
		}
	}
}

// Symbol.ExplicitInterface names the interface a member implements
// explicitly; name and SCIP id stay the plain member's (spec 012 R8).
func TestExtract_ExplicitInterface(t *testing.T) {
	src := `namespace N;
public class Store : IStore, Data.IRepo<int> {
  void IStore.Save() { }
  void Data.IRepo<int>.Load() { }
  int IStore.Count => 1;
  event System.EventHandler IStore.Changed { add { } remove { } }
  public void Plain() { }
}
`
	res := extract(t, "a.cs", src)
	want := map[string]string{
		"Store#Save().": "IStore", "Store#Load().": "IRepo", "Store#Count.": "IStore",
		"Store#Changed.": "IStore", "Store#Plain().": "",
	}
	for suffix, iface := range want {
		if got := byScip(t, res, "csharp src/App/App.csproj N . "+suffix).ExplicitInterface; got != iface {
			t.Errorf("%s ExplicitInterface = %q, want %q", suffix, got, iface)
		}
	}
}

// Symbol.Extension marks a C# extension method: a static method whose first
// parameter has the `this` modifier (spec 005 final review I-1).
func TestExtract_ExtensionFlag(t *testing.T) {
	src := `namespace N;
public static class Ext {
  public static void A(this int x, int y) { }
  public static void B([X] this ref int x) { }
  public static void C(int x, int y) { }
  public static void D() { }
  public static void E(params int[] x) { }
  public void F(int x) { }
}
public class G { public void H(int x) { } }
`
	res := extract(t, "a.cs", src)
	want := map[string]bool{
		"Ext#A(int,int).": true, "Ext#B(int).": true,
		"Ext#C(int,int).": false, "Ext#D().": false, "Ext#E(int[]).": false, "Ext#F(int).": false,
		"G#H(int).": false, "Ext#": false,
	}
	for suffix, ext := range want {
		if got := byScip(t, res, "csharp src/App/App.csproj N . "+suffix).Extension; got != ext {
			t.Errorf("%s Extension = %v, want %v", suffix, got, ext)
		}
	}
}

// --- spec 011 value-set facts ---

// assignValue is the rendered value of the first assignment to target in src.
func assignValue(t *testing.T, src, target string) string {
	t.Helper()
	res := extractFacts(t, "C.cs", src)
	for _, a := range res.Assigns {
		if a.Target == target {
			return a.Value.String()
		}
	}
	t.Fatalf("no assignment to %s in %v", target, res.Assigns)
	return ""
}

func TestFacts_InterpolatedAndRawStrings(t *testing.T) {
	tests := []struct{ name, lit, want string }{
		{"plain", `$"a/{x}/b"`, `concat("a/", x, "/b")`},
		{"verbatim then dollar", `$@"a{x}b"`, `concat("a", x, "b")`},
		{"dollar then verbatim", `@$"a{x}b"`, `concat("a", x, "b")`},
		{"alignment and format: any text", `$"{x,8:N2}"`, `concat(?)`},
		{"format only", `$"{d:yyyy}-{e}"`, `concat(?, "-", e)`},
		{"alignment only", `$"{x,4}"`, `concat(?)`},
		{"member expression", `$"/api/{this.id}/{o.Name}"`, `concat("/api/", this.id, "/", o.Name)`},
		{"escaped braces", `$"{{x}}{y}"`, `concat("{x}", y)`},
		{"verbatim quotes", `$@"say ""{x}"""`, `concat("say \"", x, "\"")`},
		{"raw interpolated", `$"""a "{x}" b"""`, `concat("a \"", x, "\" b")`},
		{"no interpolation", `$"abc"`, `concat("abc")`},
		{"verbatim", `@"c:\dir\{x}"`, `"c:\\dir\\{x}"`},
		{"raw", `"""a "q" b"""`, `"a \"q\" b"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := "class C { void M() { var v = " + tc.lit + "; } }"
			if got := assignValue(t, src, "v"); got != tc.want {
				t.Errorf("%s = %s, want %s", tc.lit, got, tc.want)
			}
		})
	}
}

func TestFacts_StringPlusConcat(t *testing.T) {
	tests := []struct{ name, expr, want string }{
		{"left literal", `"a" + x`, `concat("a", x)`},
		{"right literal", `x + "b"`, `concat(x, "b")`},
		{"chain flattened", `"a" + x + "b" + y`, `concat("a", x, "b", y)`},
		{"literal after other", `x + y + "b"`, `concat(?, "b")`},
		{"interpolated operand", `"p/" + $"{x}/q"`, `concat("p/", x, "/q")`},
		{"no literal operand", `a + b`, `?`},
		{"other operator", `"a" - x`, `?`},
		{"parenthesized", `"a" + (x + y)`, `concat("a", ?)`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := "class C { void M() { var v = " + tc.expr + "; } }"
			if got := assignValue(t, src, "v"); got != tc.want {
				t.Errorf("%s = %s, want %s", tc.expr, got, tc.want)
			}
		})
	}
}

func TestFacts_CallArgPositions(t *testing.T) {
	src := "class C {\n" +
		"  void M(int r) {\n" +
		"    Foo(a, b); Bar(c);\n" +
		"    Baz(\n" +
		"      ref r,\n" +
		"      out var k,\n" +
		"      name: v,\n" +
		"      in w);\n" +
		"    new T(x);\n" +
		"    A.B().C(y);\n" +
		"  }\n" +
		"}\n"
	res := extractFacts(t, "C.cs", src)
	got := map[string][]syntax.Pos{}
	for _, c := range res.Calls {
		if len(c.ArgPos) != len(c.Expr.Args) {
			t.Errorf("call %s: %d positions for %d args", c.Expr, len(c.ArgPos), len(c.Expr.Args))
		}
		got[c.Expr.Text] = c.ArgPos
	}
	want := map[string][]syntax.Pos{
		"Foo": {{Line: 3, Col: 8}, {Line: 3, Col: 11}},
		"Bar": {{Line: 3, Col: 19}},
		"Baz": {{Line: 5, Col: 10}, {Line: 6, Col: 10}, {Line: 7, Col: 12}, {Line: 8, Col: 9}},
		"C":   {{Line: 10, Col: 12}},
		"B":   nil,
	}
	for name, w := range want {
		if fmt.Sprint(got[name]) != fmt.Sprint(w) {
			t.Errorf("%s ArgPos = %v, want %v", name, got[name], w)
		}
	}
}

func TestFacts_AugmentedAssignments(t *testing.T) {
	src := `class C {
  string f;
  void M(C other) {
    x += "a";
    this.f += "b";
    other.f += "c";
    s -= 1;
    y ??= "d";
    z = "e";
    arr[0] += "g";
  }
}`
	res := extractFacts(t, "C.cs", src)
	var assigns []string
	for _, a := range res.Assigns {
		assigns = append(assigns, fmt.Sprintf("%s aug=%v %s", a.Target, a.Aug, a.Value))
	}
	sort.Strings(assigns)
	compareFacts(t, "assigns", assigns, []string{
		`x aug=true "a"`, `s aug=true {lit 1}`, `y aug=true "d"`, `z aug=false "e"`,
	})
	var fields []string
	for _, f := range res.Fields {
		if f.Aug || f.Outside {
			v := "-"
			if f.Value != nil {
				v = f.Value.String()
			}
			fields = append(fields, fmt.Sprintf("%s aug=%v outside=%v %s", f.Name, f.Aug, f.Outside, v))
		}
	}
	sort.Strings(fields)
	compareFacts(t, "fields", fields, []string{`f aug=true outside=false "b"`, `f aug=true outside=true -`})
}

func TestFacts_ParameterPositions(t *testing.T) {
	src := `class C(int a, string b = "x") {
  static string M(this string s, ref int r, string z = "d") { int local = 1; return z; }
  void V(int p, params string[] rest) { Func<int> g = () => 1; void Inner(int i) {} }
  C(int q) : base(q) {}
}`
	res := extractFacts(t, "C.cs", src)
	type row struct {
		name     string
		param    int
		def      string
		variadic bool
	}
	var got []row
	for _, l := range res.Locals {
		r := row{name: l.Name, param: l.Param, variadic: l.Variadic}
		if l.Default != nil {
			r.def = l.Default.String()
		}
		got = append(got, r)
	}
	want := []row{
		{"a", 0, "", false}, {"b", 1, `"x"`, false},
		{"s", 0, "", false}, {"r", 1, "", false}, {"z", 2, `"d"`, false}, {"local", -1, "", false},
		{"rest", 1, "", true}, {"p", 0, "", false}, {"g", -1, "", false}, {"Inner", -1, "", false}, {"i", -1, "", false},
		{"q", 0, "", false},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("locals:\n got  %v\n want %v", got, want)
	}
}

func TestFacts_Returns(t *testing.T) {
	src := `class C {
  string A() { return "a"; }
  void B() { if (x) return; Func<string> f = () => { return "lam"; }; }
  string P => "p";
  string Q { get { return "q"; } }
  string R { get => "r"; set => _v = value; }
  string D() { string Loc() => "loc"; return Loc(); }
  string E() => "e";
  Func<string> L() => () => "inner";
  string M { protected get => "m"; set => _v = value; }
  string N { [Obsolete] get => "n"; protected set => _v = value; }
  IEnumerable<string> G() { yield return "g"; yield break; }
  string H() { string Inner() { return "in"; } return "h"; }
}`
	res := extractFacts(t, "C.cs", src)
	var got []string
	for _, r := range res.Returns {
		v := r.Value.String()
		if r.Yield {
			v = "yield"
		}
		got = append(got, fmt.Sprintf("%s %s", fromName(t, res, r.FromSymbol), v))
	}
	sort.Strings(got)
	// A local function's returns are its own, not the member's.
	compareFacts(t, "returns", got, []string{
		`A "a"`, `B null`, `P "p"`, `Q "q"`, `R "r"`, `D Loc()`, `E "e"`, `L ?`, `M "m"`, `N "n"`,
		`G yield`, `G yield`, `H "h"`,
	})
	for _, r := range res.Returns {
		if r.Line < 1 {
			t.Errorf("return without line: %+v", r)
		}
	}
}

func TestFacts_ConstructorInitializers(t *testing.T) {
	src := "class C : B {\n" +
		"  C(int p) : base(p, \"k\") {}\n" +
		"  C() : this(1) {}\n" +
		"}\n"
	res := extractFacts(t, "C.cs", src)
	var got []string
	for _, c := range res.Calls {
		got = append(got, fmt.Sprintf("%d %s %s %v", c.Line, fromName(t, res, c.FromSymbol), c.Expr, c.ArgPos))
	}
	sort.Strings(got)
	compareFacts(t, "calls", got, []string{
		`2 C base(p, "k") [{2 18} {2 21}]`,
		`3 C this({lit 1}) [{3 13}]`,
	})
	for _, c := range res.Calls {
		if c.Expr.Text != "base" && c.Expr.Text != "this" {
			t.Errorf("unexpected call %s", c.Expr)
		}
	}
}

// Spec 011: an out/ref argument or a deconstruction target writes a name
// with no recorded value: a Ref Local for a simple name, a Ref Field for a
// member access (Outside through another object). `in` and `out var` are not.
func TestFacts_RefWrites(t *testing.T) {
	src := `class C {
  string f;
  void M(C other, System.Collections.Generic.Dictionary<string, string> d) {
    string x;
    d.TryGetValue("k", out x);
    d.TryGetValue("k", out this.f);
    Foo(ref other.f);
    Foo(in x);
    d.TryGetValue("k", out var y);
    (x, _) = ("a", "b");
    (this.f, var z) = ("a", "b");
    ref string r = ref x;
  }
}`
	res := extractFacts(t, "C.cs", src)
	var got []string
	for _, l := range res.Locals {
		if l.Ref {
			got = append(got, fmt.Sprintf("local %d %s", l.Line, l.Name))
		}
	}
	for _, f := range res.Fields {
		if f.Ref {
			got = append(got, fmt.Sprintf("field %d %s outside=%v value=%v", f.Line, f.Name, f.Outside, f.Value))
		}
	}
	sort.Strings(got)
	compareFacts(t, "ref writes", got, []string{
		"field 11 f outside=false value=<nil>",
		"field 6 f outside=false value=<nil>",
		"field 7 f outside=true value=<nil>",
		"local 10 _",
		"local 10 x",
		"local 12 x",
		"local 5 x",
	})
}

// Object creations are construction facts (spec 011 U8: a constructor's
// call sites), kept apart from Calls: no method is invoked. Their line and
// name match the constructor reference's.
func TestFacts_Constructions(t *testing.T) {
	src := "namespace N {\n" +
		"class C {\n" +
		"  C f = new C(\"/f\");\n" +
		"  void M(string u) {\n" +
		"    new C(u, k: \"/k\");\n" +
		"    var x = new A.B.T(\n" +
		"      \"/t\");\n" +
		"    C y = new(\"/n\");\n" +
		"    var z = new List<int> { 1 };\n" +
		"  }\n" +
		"  C R() { return new(\"/r\"); }\n" +
		"  C A() => (new(\"/a\"));\n" +
		"  async Task<C> S() { return new(\"/s\"); }\n" +
		"  C P { get; } = new(\"/p\");\n" +
		"  C Q { get { return new(\"/q\"); } }\n" +
		"  Func<C> L() => () => new(\"/l\");\n" +
		"  void U() { Use(new(\"/u\")); }\n" +
		"}\n" +
		"}\n"
	res := extractFacts(t, "C.cs", src)
	var got []string
	for _, c := range res.Constructions {
		if !c.Expr.New || len(c.ArgPos) != len(c.Expr.Args) {
			t.Errorf("construction %s: New %v, %d positions for %d args", c.Expr, c.Expr.New, len(c.ArgPos), len(c.Expr.Args))
		}
		got = append(got, fmt.Sprintf("%d %s %s %v %s", c.Line, fromName(t, res, c.FromSymbol), c.Expr, c.ArgPos, c.Type))
	}
	sort.Strings(got)
	compareFacts(t, "constructions", got, []string{
		`11 R ("/r") [{11 21}] C`,
		`12 A ("/a") [{12 16}] C`,
		`13 S ("/s") [{13 33}] `,
		`14 P ("/p") [{14 21}] C`,
		`15 Q ("/q") [{15 25}] C`,
		`16 L ("/l") [{16 27}] `,
		`17 U ("/u") [{17 21}] `,
		`3 f C("/f") [{3 14}] `,
		`5 M C(u, k="/k") [{5 10} {5 16}] `,
		`6 M A.B.T("/t") [{7 6}] `,
		`8 M ("/n") [{8 14}] C`,
		`9 M List() [] `,
	})
	for _, c := range res.Calls {
		if c.Expr.New {
			t.Errorf("call fact %s is a construction", c.Expr)
		}
	}
	var refs []string
	for _, r := range res.Refs {
		if r.IsConstructor {
			refs = append(refs, fmt.Sprintf("%d %s %s", r.Line, r.Qualifier, r.Name))
		}
	}
	sort.Strings(refs)
	compareFacts(t, "constructor refs", refs, []string{"3  C", "5  C", "6 A.B T", "9  List"})
}

// Spec 011: a decimal integer or boolean literal keeps the text C#
// renders it as in a string; other literals keep none.
func TestFacts_LiteralText(t *testing.T) {
	src := "class C { void M() { var a = 42; var b = true; var c = 0x10; var d = 2L; var e = 1.5; var f = 'x'; var g = false; } }\n"
	res := extractFacts(t, "C.cs", src)
	var got []string
	for _, a := range res.Assigns {
		got = append(got, fmt.Sprintf("%s = %s", a.Target, a.Value))
	}
	compareFacts(t, "assigns", got, []string{"a = {lit 42}", "b = {lit True}", "c = {lit}", "d = {lit}", "e = {lit}", "f = {lit}", "g = {lit False}"})
}

// Spec 011: `x++`, `++x`, `x--`, `--x` are augmented assignments (Aug).
func TestFacts_Increments(t *testing.T) {
	src := "class C { int n; void M() { int i = 0; i++; --i; this.n++; o.k--; var j = -i; (a)++; c!++; (b) += 1; ((this.n))--; } }\n"
	res := extractFacts(t, "C.cs", src)
	var got []string
	for _, a := range res.Assigns {
		got = append(got, fmt.Sprintf("assign %s aug=%v %s", a.Target, a.Aug, a.Value))
	}
	for _, f := range res.Fields {
		if f.Aug {
			got = append(got, fmt.Sprintf("field %s outside=%v", f.Name, f.Outside))
		}
	}
	sort.Strings(got)
	compareFacts(t, "increments", got, []string{
		"assign a aug=true ?", "assign b aug=true {lit 1}", "assign c aug=true ?",
		"assign i aug=false {lit 0}", "assign i aug=true ?", "assign i aug=true ?", "assign j aug=false ?",
		"field k outside=true", "field n outside=false", "field n outside=false",
	})
}
