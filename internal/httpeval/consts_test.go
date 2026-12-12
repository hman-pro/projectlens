package httpeval

import (
	"context"
	"fmt"
	"testing"

	"github.com/hman-pro/projectlens/internal/classifier"
)

func TestBuildPathConstsPython(t *testing.T) {
	src := `ITEMS = "/items"
NOT_PATH = "items"
TYPED: str = "/typed"  # note
ABS = "https://x/items"
F = f"/items/{x}"

class Paths:
    ORDERS = "/orders"

apis = SimpleNamespace(
    list_items="/items",
    host="x",
)
ROUTES = {"get": "/items/get"}
`
	p := buildPathConsts([]FileText{ft(classifier.LangPython, "a.py", src)})["m"]
	for _, k := range []string{"ITEMS", "TYPED", "Paths.ORDERS", "self.ORDERS", "apis.list_items", `ROUTES["get"]`, `ROUTES['get']`} {
		if _, ok := p.lookup(k); !ok {
			t.Errorf("lookup(%q) want true", k)
		}
	}
	for _, k := range []string{"NOT_PATH", "ABS", "F", "apis.host"} {
		if v, ok := p.lookup(k); ok {
			t.Errorf("lookup(%q) want false, got %q", k, v)
		}
	}
	if v, _ := p.lookup("apis.list_items"); v != "/items" {
		t.Errorf("value %q", v)
	}
}

func TestBuildPathConstsCSharp(t *testing.T) {
	src := `class Routes { public const string Health = "/health"; static readonly string Items = "/items"; public string Orders { get; } = "/orders"; }`
	p := buildPathConsts([]FileText{ft(classifier.LangCSharp, "a.cs", src)})["m"]
	for _, k := range []string{"Routes.Health", "Health", "Items", "this.Orders"} {
		if _, ok := p.lookup(k); !ok {
			t.Errorf("lookup(%q) want true", k)
		}
	}
}

func TestPathConstsAmbiguous(t *testing.T) {
	a := ft(classifier.LangPython, "a.py", `ITEMS = "/a"`)
	b := ft(classifier.LangPython, "b.py", `ITEMS = "/b"`)
	o := ft(classifier.LangPython, "c.py", `ITEMS = "/c"`)
	o.Member = "other"
	tabs := buildPathConsts([]FileText{a, b, o})
	if v, ok := tabs["m"].lookup("ITEMS"); ok {
		t.Errorf("ambiguous resolved to %q", v)
	}
	if v, ok := tabs["other"].lookup("ITEMS"); !ok || v != "/c" {
		t.Errorf("other member: %q %v", v, ok)
	}
}

func TestPathConstsRefsIn(t *testing.T) {
	p := buildPathConsts([]FileText{ft(classifier.LangPython, "a.py", "apis = SimpleNamespace(list_items=\"/items\")")})["m"]
	got := p.refsIn("self.get_url(path=apis.list_items)")
	if fmt.Sprint(got) != "[/items]" {
		t.Errorf("got %v", got)
	}
}

func TestPathConstsSkipsContinuationLines(t *testing.T) {
	src := `@router.get(
    path="/items"
)
def list_items(): pass

class Api:
    call = make(
        url="/orders"
    )
    ROOT = "/root"
`
	p := buildPathConsts([]FileText{ft(classifier.LangPython, "a.py", src)})["m"]
	for _, k := range []string{"path", "url", "Api.url", "Api.path"} {
		if v, ok := p.lookup(k); ok {
			t.Errorf("lookup(%q) = %q, want none", k, v)
		}
	}
	if v, ok := p.lookup("Api.ROOT"); !ok || v != "/root" {
		t.Errorf("Api.ROOT: %q %v", v, ok)
	}
	if v, ok := p.lookup("call.url"); !ok || v != "/orders" {
		t.Errorf("call.url: %q %v", v, ok)
	}
}

func TestRelativePathConstants(t *testing.T) {
	cs := buildPathConsts([]FileText{ft(classifier.LangCSharp, "A.cs", `class Paths {
    const string ProbePath = "items/me";
    const string Json = "application/json";
    const string Plain = "items";
    const string Spaced = "a b/c";
    const string Abs = "https://x/items";
}`)})["m"]
	if v, ok := cs.lookup("ProbePath"); !ok || v != "items/me" {
		t.Errorf("ProbePath %q %v", v, ok)
	}
	for _, k := range []string{"Json", "Plain", "Spaced", "Abs"} {
		if v, ok := cs.lookup(k); ok {
			t.Errorf("lookup(%q) want false, got %q", k, v)
		}
	}
	py := buildPathConsts([]FileText{ft(classifier.LangPython, "a.py", "ME = \"user/me\"\nCT = \"text/plain\"\n")})["m"]
	if v, ok := py.lookup("ME"); !ok || v != "user/me" {
		t.Errorf("ME %q %v", v, ok)
	}
	if _, ok := py.lookup("CT"); ok {
		t.Error("media type must not enter the table")
	}
}

func TestPartialPathConstants(t *testing.T) {
	cs := buildPathConsts([]FileText{ft(classifier.LangCSharp, "A.cs", `class Paths {
    static readonly string Result = $"{Base}/items/result";
    public string Ready { get => $"{Base}/items/ready"; }
    string Done => Base + "/items/done";
    const string Dup = $"{Base}/items/a";
    const string Dup2 = "/items/full";
    void M() { string local = $"{b}/items/local"; }
}`), ft(classifier.LangCSharp, "B.cs", `class Other {
    static readonly string Dup = $"{Base}/items/b";
    static readonly string Dup2 = $"{Base}/items/partial";
}`)})["m"]
	for k, want := range map[string]string{"Result": "/items/result", "Ready": "/items/ready", "Done": "/items/done"} {
		got := cs.refsIn(k)
		if len(got) != 1 || got[0] != want {
			t.Errorf("refsIn(%q) = %v, want [%s]", k, got, want)
		}
		if v, ok := cs.lookup(k); ok {
			t.Errorf("lookup(%q) must be false, got %q", k, v)
		}
	}
	for _, k := range []string{"Dup", "Dup2", "local"} {
		if got := cs.refsIn(k); len(got) != 0 {
			t.Errorf("refsIn(%q) = %v, want none", k, got)
		}
	}
	py := buildPathConsts([]FileText{ft(classifier.LangPython, "a.py", "URL = f\"{BASE}/items/result\"  # c\nTAIL = BASE + \"/items/tail\"\nNO = f\"{BASE}x\"\n")})["m"]
	if got := py.refsIn("URL"); len(got) != 1 || got[0] != "/items/result" {
		t.Errorf("URL %v", got)
	}
	if got := py.refsIn("TAIL"); len(got) != 1 || got[0] != "/items/tail" {
		t.Errorf("TAIL %v", got)
	}
	if got := py.refsIn("NO"); len(got) != 0 {
		t.Errorf("NO %v", got)
	}
}

func TestPythonCommentsInsideNamespaceCall(t *testing.T) {
	src := "apis = SimpleNamespace(\n    # base, \"x\"\n    access=\"/access\",\n    # legacy=\"/old\",  # deprecated, don't use\n    items=\"/items\",\n)\n"
	p := buildPathConsts([]FileText{ft(classifier.LangPython, "a.py", src)})["m"]
	for k, want := range map[string]string{"apis.access": "/access", "apis.items": "/items"} {
		if v, ok := p.lookup(k); !ok || v != want {
			t.Errorf("lookup(%q) = %q %v", k, v, ok)
		}
	}
	if v, ok := p.lookup("apis.legacy"); ok {
		t.Errorf("apis.legacy resolved to %q", v)
	}
}

func TestLocalCompoundAssignmentContributesNothing(t *testing.T) {
	for lang, src := range map[string]string{
		"csharp": "void M() {\n var url = $\"{b}/items\";\n url += \"/x\";\n c.Get(url);\n}",
		"python": "def m():\n    url = f\"{b}/items\"\n    url += \"/x\"\n    c.get(url)",
	} {
		f := ft(lang, "f", src, SymbolSpan{Start: 1, End: 5})
		c := Caller{Ref: Ref{Line: 4}, URLExpr: "url"}
		if lang == "python" {
			c.Line = 4
		}
		if got := localPathTexts(f, c); len(got) != 0 {
			t.Errorf("%s: %v", lang, got)
		}
	}
}

func TestPathConstsConflictingBindings(t *testing.T) {
	py, cs := classifier.LangPython, classifier.LangCSharp
	cases := []struct {
		name  string
		files []FileText
		keys  []string
	}{
		{"python absolute url", []FileText{ft(py, "a.py", "class A:\n    URL = \"/a\"\n"), ft(py, "b.py", "class B:\n    URL = \"https://b/x\"\n")}, []string{"self.URL", "URL"}},
		{"csharp absolute url", []FileText{ft(cs, "A.cs", `class A { const string Url = "/a"; }`), ft(cs, "B.cs", `class B { const string Url = "https://b/x"; }`)}, []string{"this.Url", "Url"}},
		{"python partial", []FileText{ft(py, "a.py", "class A:\n    BASE = \"/a\"\n"), ft(py, "b.py", "class B:\n    BASE = f\"{HOST}/b\"\n")}, []string{"self.BASE", "BASE"}},
		{"python computed", []FileText{ft(py, "a.py", "URL = \"/a\"\n"), ft(py, "b.py", "URL = build()\n")}, []string{"URL"}},
		{"csharp computed", []FileText{ft(cs, "A.cs", `class A { const string Url = "/a"; }`), ft(cs, "B.cs", `class B { static readonly string Url = Build(); }`)}, []string{"Url"}},
	}
	for _, c := range cases {
		p := buildPathConsts(c.files)["m"]
		for _, k := range c.keys {
			if v, ok := p.lookup(k); ok {
				t.Errorf("%s: lookup(%q) = %q, want none", c.name, k, v)
			}
			if got := p.refsIn(k); len(got) != 0 {
				t.Errorf("%s: refsIn(%q) = %v, want none", c.name, k, got)
			}
		}
	}
	same := buildPathConsts([]FileText{ft(py, "a.py", "class A:\n    URL = \"/a\"\n"), ft(py, "b.py", "class B:\n    URL = \"/a\"\n")})["m"]
	if v, ok := same.lookup("self.URL"); !ok || v != "/a" {
		t.Errorf("same path twice: %q %v", v, ok)
	}
}

// scopedCaller runs the corpus through extractAll and returns the caller at id.
func scopedCaller(t *testing.T, c *Corpus, id string) Caller {
	t.Helper()
	_, _, _, callers := extractAll(c, nil)
	for _, cl := range callers {
		if cl.ID() == id {
			return cl
		}
	}
	t.Fatalf("no caller %s", id)
	return Caller{}
}

func TestBareNameIgnoresLocalsAndParameters(t *testing.T) {
	models := memFile("m", "models.py", "python", "class Probe(BaseModel):\n    path: str = \"/health\"\n",
		SymbolSpan{ID: 1, Name: "Probe", Signature: "class Probe(BaseModel):", Start: 1, End: 2})
	client := memFile("m", "client.py", "python", "def fetch(base):\n    path = f\"{base}/orders\"\n    return requests.get(path)\n",
		SymbolSpan{ID: 2, Name: "fetch", Signature: "def fetch(base):", Start: 1, End: 3})
	c := &Corpus{Redactor: NewRedactor(), Files: []FileText{models, client}}
	cl := scopedCaller(t, c, "m:client.py:3")
	if p, ok := ResolvePath(cl, nil); ok {
		t.Errorf("local name resolved from a member constant to %q", p)
	}
	all := []Endpoint{ep("srv", "a.py", 1, "GET", "/health"), ep("srv", "b.py", 1, "GET", "/orders")}
	if got := Shortlist(cl, nil, all); got[0].ID() != "srv:b.py:1" {
		t.Errorf("shortlist ranked by the member constant: %v", ids(got))
	}
	if a := (&Rules{}).Decide(context.Background(), Question{Caller: cl, Candidates: all}); a.Choice != "none" {
		t.Errorf("rules linked %s", a.Choice)
	}

	consts := memFile("m", "consts.py", "python", "path = \"/x\"\n")
	param := memFile("m", "client.py", "python", "@retry(\"x\")\ndef get(path):\n    return requests.get(path)\n",
		SymbolSpan{ID: 3, Name: "get", Signature: "@retry(\"x\") def get(path):", Start: 1, End: 3})
	c = &Corpus{Redactor: NewRedactor(), Files: []FileText{consts, param}}
	if p, ok := ResolvePath(scopedCaller(t, c, "m:client.py:3"), nil); ok {
		t.Errorf("parameter resolved from a module constant to %q", p)
	}
}

func TestSelfNameResolvesInEnclosingClass(t *testing.T) {
	src := "class A:\n    ORDERS = \"/a\"\n\nclass B:\n    ORDERS = \"/b\"\n\n    def list(self):\n        return requests.get(self.ORDERS)\n"
	f := memFile("m", "svc.py", "python", src,
		SymbolSpan{ID: 1, Name: "A", Signature: "class A:", Start: 1, End: 2},
		SymbolSpan{ID: 2, Name: "B", Signature: "class B:", Start: 4, End: 8},
		SymbolSpan{ID: 3, Name: "list", Signature: "def list(self):", Start: 7, End: 8})
	cl := scopedCaller(t, &Corpus{Redactor: NewRedactor(), Files: []FileText{f}}, "m:svc.py:8")
	if p, ok := ResolvePath(cl, nil); !ok || p != "/b" {
		t.Errorf("self.ORDERS in B = %q,%v want /b", p, ok)
	}
}

func TestThisNameResolvesInEnclosingCSharpClass(t *testing.T) {
	src := "class A {\n    string Orders { get; } = \"/a\";\n}\nclass B {\n    string Orders { get; } = \"/b\";\n    async Task<string> List() {\n        return await client.GetStringAsync(this.Orders);\n    }\n}\n"
	f := memFile("m", "Svc.cs", "csharp", src,
		SymbolSpan{ID: 1, Name: "A", Signature: "class A", Start: 1, End: 3},
		SymbolSpan{ID: 2, Name: "B", Signature: "class B", Start: 4, End: 9},
		SymbolSpan{ID: 3, Name: "List", Signature: "async Task<string> List()", Start: 6, End: 8})
	cl := scopedCaller(t, &Corpus{Redactor: NewRedactor(), Files: []FileText{f}}, "m:Svc.cs:7")
	if p, ok := ResolvePath(cl, nil); !ok || p != "/b" {
		t.Errorf("this.Orders in B = %q,%v want /b", p, ok)
	}
}

// TestWrapperNamesReadInWrapperScope: names from the wrapper's own URL
// expression are read in the wrapper's scope, the bound argument's in the
// call site's.
func TestWrapperNamesReadInWrapperScope(t *testing.T) {
	consts := buildPathConsts([]FileText{ft(classifier.LangPython, "c.py", "PREFIX = \"/api\"\nITEMS = \"/items\"\n")})["m"]
	shadow := func(names ...string) nameScope {
		sc := nameScope{local: map[string]bool{}}
		for _, n := range names {
			sc.local[n] = true
		}
		return sc
	}
	c := Caller{URLExpr: "ITEMS", consts: consts, Wrapper: &WrapperSite{Param: "path", URLExpr: "PREFIX + path"}}
	if p, ok := ResolvePath(c, nil); !ok || p != "/api/items" {
		t.Fatalf("unscoped: %q %v", p, ok)
	}
	c.scope = shadow("PREFIX")
	if p, ok := ResolvePath(c, nil); !ok || p != "/api/items" {
		t.Errorf("call-site local must not shadow a wrapper name: %q %v", p, ok)
	}
	c.scope, c.wscope = nameScope{}, shadow("PREFIX")
	if p, ok := ResolvePath(c, nil); ok {
		t.Errorf("wrapper local resolved to %q", p)
	}
	c.scope, c.wscope = shadow("ITEMS"), nameScope{}
	if p, ok := ResolvePath(c, nil); ok {
		t.Errorf("call-site local resolved to %q", p)
	}
}

func TestPathConstsMultilineStringOpener(t *testing.T) {
	src := "DOC = \"\"\"\nsome text\n\"\"\"\nBASE = \"/items\"\n"
	p := buildPathConsts([]FileText{ft(classifier.LangPython, "a.py", src)})["m"]
	if v, ok := p.lookup("BASE"); !ok || v != "/items" {
		t.Errorf("BASE = %q, %v", v, ok)
	}
}
