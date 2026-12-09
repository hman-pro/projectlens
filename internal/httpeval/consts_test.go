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
