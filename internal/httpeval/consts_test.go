package httpeval

import (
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
