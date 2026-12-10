package httpeval

import (
	"sort"
	"testing"

	"github.com/hman-pro/projectlens/internal/classifier"
)

func composeFiles(files ...FileText) []Endpoint {
	var eps []Endpoint
	for _, f := range files {
		eps = append(eps, ExtractEndpoints(f)...)
	}
	return composePrefixes(files, eps)
}

func templatesOf(eps []Endpoint) []string {
	var out []string
	for _, e := range eps {
		out = append(out, e.Template)
	}
	sort.Strings(out)
	return out
}

func wantTemplates(t *testing.T, eps []Endpoint, want ...string) {
	t.Helper()
	got := templatesOf(eps)
	sort.Strings(want)
	if len(got) != len(want) {
		t.Fatalf("templates = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("templates = %v, want %v", got, want)
		}
	}
	for _, e := range eps {
		if e.Norm != Normalize(e.Template) {
			t.Errorf("Norm %q not recomputed for %q", e.Norm, e.Template)
		}
	}
}

func TestJoinPrefix(t *testing.T) {
	for _, c := range [][3]string{
		{"/p/", "/{id}", "/p/{id}"},
		{"/p", "", "/p"},
		{"", "/x", "/x"},
		{"api/orders", "/", "api/orders"},
		{"api/", "items/<int:id>/", "api/items/<int:id>/"},
	} {
		if got := joinPrefix(c[0], c[1]); got != c[2] {
			t.Errorf("joinPrefix(%q,%q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestComposeSameFileFastAPI(t *testing.T) {
	src := "items_router = APIRouter(\n    prefix=\"/items\",\n    tags=[\"x\"],\n)\n\n@items_router.get(\"/{id}\")\ndef get_item(id): pass\n"
	wantTemplates(t, composeFiles(ft(classifier.LangPython, "app/items.py", src)), "/items/{id}")
}

func TestComposeAcrossFiles(t *testing.T) {
	a := ft(classifier.LangPython, "routes/items.py", "router = APIRouter()\n\n@router.get(\"/{id}\")\ndef get_item(id): pass\n")
	b := ft(classifier.LangPython, "routes/__init__.py", "from . import items\napi = APIRouter(prefix=\"/api\")\napi.include_router(items.router, prefix=\"/items\")\n")
	wantTemplates(t, composeFiles(a, b), "/api/items/{id}")
}

func TestComposeAmbiguousIncludeKeepsOwnPrefix(t *testing.T) {
	a := ft(classifier.LangPython, "routes/items.py", "router = APIRouter(prefix=\"/items\")\n\n@router.get(\"/{id}\")\ndef get_item(id): pass\n")
	b := ft(classifier.LangPython, "routes/a.py", "api = APIRouter()\napi.include_router(items.router)\n")
	c := ft(classifier.LangPython, "routes/b.py", "api = APIRouter()\napi.include_router(items.router, prefix=\"/v1\")\n")
	wantTemplates(t, composeFiles(a, b, c), "/items/{id}")
}

func TestComposeCycleTerminates(t *testing.T) {
	a := ft(classifier.LangPython, "pkg/a.py", "ra = APIRouter(prefix=\"/a\")\nra.include_router(b.rb)\n\n@ra.get(\"/x\")\ndef x(): pass\n")
	b := ft(classifier.LangPython, "pkg/b.py", "rb = APIRouter(prefix=\"/b\")\nrb.include_router(a.ra)\n\n@rb.get(\"/y\")\ndef y(): pass\n")
	wantTemplates(t, composeFiles(a, b), "/a/x", "/b/y")
}

func TestComposeFlaskBlueprint(t *testing.T) {
	src := "bp = Blueprint(\"items\", __name__, url_prefix=\"/items\")\n\n@bp.route(\"/<int:id>\")\ndef item(id): pass\n"
	wantTemplates(t, composeFiles(ft(classifier.LangPython, "app/items.py", src)), "/items/<int:id>")
}

func TestComposeFlaskRegisterBlueprint(t *testing.T) {
	a := ft(classifier.LangPython, "app/items.py", "bp = Blueprint(\"items\", __name__)\n\n@bp.route(\"/<int:id>\")\ndef item(id): pass\n")
	b := ft(classifier.LangPython, "app/main.py", "app.register_blueprint(items.bp, url_prefix=\"/shop\")\n")
	wantTemplates(t, composeFiles(a, b), "/shop/<int:id>")
}

func TestComposeNonLiteralPrefixStaysOwn(t *testing.T) {
	a := ft(classifier.LangPython, "routes/items.py", "router = APIRouter(prefix=PREFIX)\n\n@router.get(\"/{id}\")\ndef get_item(id): pass\n")
	b := ft(classifier.LangPython, "routes/main.py", "app.include_router(items.router, prefix=\"/api\")\n")
	wantTemplates(t, composeFiles(a, b), "/{id}")
}

func TestComposeDjangoInclude(t *testing.T) {
	root := ft(classifier.LangPython, "urls.py", "urlpatterns = [\n    path(\"api/\", include(\"shop.urls\")),\n]\n")
	shop := ft(classifier.LangPython, "shop/urls.py", "urlpatterns = [\n    path(\"items/<int:id>/\", views.item),\n]\n")
	wantTemplates(t, composeFiles(root, shop), "api/items/<int:id>/")
}

func TestComposeCSharpMapGroup(t *testing.T) {
	src := "var api = app.MapGroup(\"api/orders\").HasApiVersion(1.0);\napi.MapGet(\"/{id:int}\", h);\napi.MapGet(\"/\", h);\n"
	wantTemplates(t, composeFiles(ft(classifier.LangCSharp, "Program.cs", src)), "api/orders/{id:int}", "api/orders")
}

func TestComposeCSharpNestedGroup(t *testing.T) {
	src := "var v1 = app.MapGroup(\"v1\");\nvar orders = v1.MapGroup(\"orders\").WithTags(\"x\");\norders.MapPost(\"\", h);\n"
	wantTemplates(t, composeFiles(ft(classifier.LangCSharp, "Program.cs", src)), "v1/orders")
}

func TestComposeKeepsIDs(t *testing.T) {
	a := ft(classifier.LangPython, "routes/items.py", "router = APIRouter()\n\n@router.get(\"/{id}\")\ndef get_item(id): pass\n")
	b := ft(classifier.LangPython, "routes/__init__.py", "api = APIRouter(prefix=\"/api\")\napi.include_router(items.router, prefix=\"/items\")\n")
	var before []Endpoint
	for _, f := range []FileText{a, b} {
		before = append(before, ExtractEndpoints(f)...)
	}
	after := composePrefixes([]FileText{a, b}, before)
	if len(before) != len(after) {
		t.Fatalf("len %d -> %d", len(before), len(after))
	}
	for i := range before {
		if before[i].ID() != after[i].ID() {
			t.Errorf("id changed: %s -> %s", before[i].ID(), after[i].ID())
		}
	}
	if before[0].Template != "/{id}" {
		t.Errorf("input mutated: %q", before[0].Template)
	}
}

func TestComposeCSharpRedeclaredGroupScoped(t *testing.T) {
	src := "static void MapOrders(this WebApplication app)\n{\n    var group = app.MapGroup(\"/orders\");\n    group.MapGet(\"/{id}\", h);\n}\nstatic void MapItems(this WebApplication app)\n{\n    var group = app.MapGroup(\"/items\");\n    group.MapGet(\"/{id}\", h);\n}\n"
	f := ft(classifier.LangCSharp, "Endpoints.cs", src,
		SymbolSpan{Name: "MapOrders", Start: 1, End: 5}, SymbolSpan{Name: "MapItems", Start: 6, End: 10})
	wantTemplates(t, composeFiles(f), "/orders/{id}", "/items/{id}")
}

func TestComposeRedeclaredSameScopeStaysUnprefixed(t *testing.T) {
	src := "static void MapAll(this WebApplication app)\n{\n    var group = app.MapGroup(\"/orders\");\n    group.MapGet(\"/a\", h);\n    var group2 = 1;\n    group = app.MapGroup(\"/items\");\n    group.MapGet(\"/b\", h);\n}\n"
	f := ft(classifier.LangCSharp, "Endpoints.cs", src, SymbolSpan{Name: "MapAll", Start: 1, End: 8})
	wantTemplates(t, composeFiles(f), "/a", "/b")
}

func TestComposePythonRedeclaredSelfRouterScoped(t *testing.T) {
	src := "class A:\n    def __init__(self):\n        self.router = APIRouter(prefix=\"/a\")\n        self.router.add_api_route(\"/x\", h)\n\nclass B:\n    def __init__(self):\n        self.router = APIRouter(prefix=\"/b\")\n        self.router.add_api_route(\"/x\", h)\n"
	f := ft(classifier.LangPython, "svc.py", src,
		SymbolSpan{Name: "A", Start: 1, End: 4}, SymbolSpan{Name: "__init__", Start: 2, End: 4},
		SymbolSpan{Name: "B", Start: 6, End: 9}, SymbolSpan{Name: "__init__", Start: 7, End: 9})
	wantTemplates(t, composeFiles(f), "/a/x", "/b/x")
}

func TestComposeRegisterBlueprintURLPrefixReplacesOwn(t *testing.T) {
	items := ft(classifier.LangPython, "app/items.py", "bp = Blueprint(\"items\", __name__, url_prefix=\"/items\")\n\n@bp.route(\"/<int:id>\")\ndef item(id): pass\n")
	replaced := ft(classifier.LangPython, "app/main.py", "app.register_blueprint(items.bp, url_prefix=\"/api/items\")\n")
	wantTemplates(t, composeFiles(items, replaced), "/api/items/<int:id>")
	kept := ft(classifier.LangPython, "app/main.py", "api = Blueprint(\"api\", __name__, url_prefix=\"/api\")\napi.register_blueprint(items.bp)\n")
	wantTemplates(t, composeFiles(items, kept), "/api/items/<int:id>")
	nested := ft(classifier.LangPython, "app/main.py", "api = Blueprint(\"api\", __name__, url_prefix=\"/api\")\napi.register_blueprint(items.bp, url_prefix=\"/v2\")\n")
	wantTemplates(t, composeFiles(items, nested), "/api/v2/<int:id>")
	router := ft(classifier.LangPython, "app/items.py", "router = APIRouter(prefix=\"/items\")\n\n@router.get(\"/{id}\")\ndef get_item(id): pass\n")
	include := ft(classifier.LangPython, "app/main.py", "app.include_router(items.router, prefix=\"/api\")\n")
	wantTemplates(t, composeFiles(router, include), "/api/items/{id}")
}

func TestComposeIgnoresCommentedOutCode(t *testing.T) {
	a := ft(classifier.LangPython, "routes/items.py", "router = APIRouter()\n\n@router.get(\"/{id}\")\ndef get_item(id): pass\n")
	b := ft(classifier.LangPython, "routes/main.py", "# app.include_router(items.router, prefix=\"/old\")\nx = \"# not a comment\"\n")
	wantTemplates(t, composeFiles(a, b), "/{id}")
	cs := "var g = app.MapGroup(\"/api\");\n// var g = app.MapGroup(\"/old\");\n/* var g = app.MapGroup(\"/older\"); */\ng.MapGet(\"/{id}\", h);\n"
	wantTemplates(t, composeFiles(ft(classifier.LangCSharp, "Program.cs", cs)), "/api/{id}")
}
