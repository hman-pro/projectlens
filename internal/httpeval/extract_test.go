package httpeval

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func ft(lang, path, src string, syms ...SymbolSpan) FileText {
	return FileText{Member: "m", Path: path, Language: lang, Lines: strings.Split(src, "\n"), Symbols: syms}
}

type epWant struct {
	Method, Template, Handler string
	Line                      int
}

func gotEndpoints(eps []Endpoint) []epWant {
	var out []epWant
	for _, e := range eps {
		out = append(out, epWant{e.Method, e.Template, e.Handler, e.Line})
	}
	return out
}

func TestExtractEndpoints(t *testing.T) {
	tests := []struct {
		name string
		f    FileText
		want []epWant
	}{
		{"python multi-line decorator", ft("python", "a.py", `from flask import Flask
@app.route(
    "/orders/<int:oid>",
    methods=["POST"],
)
def make_order(oid):
    pass

@router.get("/items")
async def list_items():
    pass
`), []epWant{{"POST", "/orders/<int:oid>", "make_order", 3}, {"GET", "/items", "list_items", 9}}},
		{"python route default and django", ft("python", "u.py", `@bp.route("/x")
def x(): pass
urlpatterns = [
    path("items/<int:id>/", views.item),
]`), []epWant{{"GET", "/x", "x", 1}, {"", "items/<int:id>/", TopLevel, 4}}},
		{"csharp controller", ft("csharp", "C.cs", `[ApiController]
[Route("api/[controller]")]
public class InvoicesController : ControllerBase
{
    [HttpGet("{id}/items")]
    public IActionResult Items(int id) { }

    [HttpPost]
    public IActionResult Create() { }

    [HttpDelete("/abs/{id}")]
    public IActionResult Del(int id) { }
}`), []epWant{
			{"GET", "api/Invoices/{id}/items", "Items", 5},
			{"POST", "api/Invoices", "Create", 8},
			{"DELETE", "/abs/{id}", "Del", 11},
		}},
		{"csharp minimal api", ft("csharp", "Program.cs", `var app = builder.Build();
app.MapControllers();
app.MapPost("/orders", (Order o) => Results.Ok());`), []epWant{{"POST", "/orders", TopLevel, 3}}},
		{"python add_api_route", ft("python", "r.py", `self.router.add_api_route("/items", list_items, methods=["POST"])
router.add_api_route(
    f"/{name}/poll",
    endpoint=handlers.poll,
    methods=["GET", "POST"],
)
app.add_api_route("/any", handler)`), []epWant{
			{"POST", "/items", "list_items", 1},
			{"", "/{name}/poll", "poll", 3},
			{"", "/any", "handler", 7},
		}},
		{"python path keyword decorator", ft("python", "k.py", `@router.put(path="/{id}/pause")
def pause(id): pass

@router.get(
    path="",
)
def root(): pass`), []epWant{{"PUT", "/{id}/pause", "pause", 1}, {"GET", "", "root", 5}}},
		{"csharp health checks and map methods", ft("csharp", "Program.cs", `app.MapHealthChecks("/health/ready");
app.MapMethods("/check", new[] { "OPTIONS" }, h);
app.MapMethods("/multi", ["GET", "POST"], h);
app.MapMethods("/hm", new[] { HttpMethods.Options }, h);`), []epWant{
			{"GET", "/health/ready", TopLevel, 1},
			{"OPTIONS", "/check", TopLevel, 2},
			{"", "/multi", TopLevel, 3},
			{"OPTIONS", "/hm", TopLevel, 4},
		}},
		{"go forms", ft("go", "m.go", "package main\n"+`func main() {
	http.HandleFunc("/plain", getItem)
	mux.HandleFunc("GET /y/{id}", h.show)
	mux.Handle("POST /z", http.HandlerFunc(create))
	r.Get("/chi/{id}",
		h.list)
	r.Post("/chi", func(w http.ResponseWriter, r *http.Request) { createChi(w, r) })
	gr.HandleFunc("/g/{id}", func(w http.ResponseWriter, r *http.Request) { a(w); b(w) }).Methods("PUT")
	mux.Handle("/admin/", http.StripPrefix("/admin", adminMux()))
	r.Delete("/chi/{id}", newHandler("x(", other()))
	r.Put("/chi/{id}", newHandler(db, "y()"))
	r.Get("/ok", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Get("/ping", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	r.Get("/items", mw(h.list))
	r.Post("/items", middleware.Auth(listItems))
	mux.Handle("/t", http.TimeoutHandler(h, 5*time.Second, "slow"))
	r.Patch("/fwd", func(w http.ResponseWriter, r *http.Request) { w.Write(w, r) })
	resp, _ := http.Get("http://other/x")
}`, SymbolSpan{Name: "main", Start: 2, End: 20}), []epWant{
			// the handler argument: a name or selector as written
			{"", "/plain", "getItem", 3},
			{"GET", "/y/{id}", "h.show", 4},
			// a single name passed to an http.* adapter
			{"POST", "/z", "create", 5},
			{"GET", "/chi/{id}", "h.list", 6},
			// a func literal forwarding its own parameters to one call
			{"POST", "/chi", "createChi", 8},
			// anything else: the enclosing function and the method
			{"PUT", "/g/{id}", "main:PUT", 9},
			{"", "/admin/", "main:*", 10},
			{"DELETE", "/chi/{id}", "main:DELETE", 11},
			{"PUT", "/chi/{id}", "main:PUT", 12},
			{"GET", "/ok", "main:GET", 13},
			{"GET", "/ping", "main:GET", 14},
			// the only argument of any wrapper call
			{"GET", "/items", "h.list", 15},
			{"POST", "/items", "listItems", 16},
			{"", "/t", "h", 17},
			// a call on the literal's own parameter is no forwarding call
			{"PATCH", "/fwd", "main:PATCH", 18},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := gotEndpoints(ExtractEndpoints(tc.f))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestExtractEndpointsNegativeAndMulti(t *testing.T) {
	py := ft("python", "u.py", `urlpatterns = [
    re_path(r"^items/(?P<id>\d+)/$", views.item),
    path("api/", include("x.urls")),
    path("ok/", views.ok),
]`)
	got := gotEndpoints(ExtractEndpoints(py))
	want := []epWant{{"", "ok/", TopLevel, 4}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("django: got %+v want %+v", got, want)
	}
	if got := gotEndpoints(ExtractEndpoints(ft("python", "v.py", "router.add_api_route(some_var, handler)"))); len(got) != 0 {
		t.Fatalf("add_api_route without literal: got %+v", got)
	}
	g := ft("go", "m.go", "r.HandleFunc(\"/a\", h).Methods(\"GET\", \"POST\")\nr.HandleFunc(\"/b\", h).\n\tMethods(\"put\")")
	got = gotEndpoints(ExtractEndpoints(g))
	want = []epWant{{"", "/a", "h", 1}, {"PUT", "/b", "h", 2}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("gorilla: got %+v want %+v", got, want)
	}
}

func TestExtractEndpointsFields(t *testing.T) {
	eps := ExtractEndpoints(ft("go", "m.go", `mux.HandleFunc("GET /items/{id}", h)`))
	if len(eps) != 1 {
		t.Fatal(eps)
	}
	e := eps[0]
	if e.Member != "m" || e.File != "m.go" || e.Language != "go" || e.Norm != "/items/{}" || e.ID() != "m:m.go:1" {
		t.Fatalf("%+v", e)
	}
}

type callWant struct {
	Method, URL string
	Line        int
}

func gotCalls(cs []RawCall) []callWant {
	var out []callWant
	for _, c := range cs {
		out = append(out, callWant{c.Method, c.URLExpr, c.Line})
	}
	return out
}

func TestExtractCalls(t *testing.T) {
	tests := []struct {
		name string
		f    FileText
		want []callWant
	}{
		{"python", ft("python", "c.py", `def f(i):
    requests.get(f"http://a/items/{i}")
    x = httpx.post(
        "http://a/" + path,
        json=1,
    )
    self.session.delete(url)
    requests.request("PATCH", "/p")
`), []callWant{
			{"GET", `f"http://a/items/{i}"`, 2},
			{"POST", `"http://a/" + path`, 3},
			{"DELETE", "url", 7},
			{"PATCH", `"/p"`, 8},
		}},
		{"csharp", ft("csharp", "c.cs", `class C {
 void F(int id) {
  await client.GetAsync($"{Base}/items/{id}");
  await http.PostAsJsonAsync("/orders", o);
  var r = new HttpRequestMessage(HttpMethod.Delete, url);
  var s = await c.GetFromJsonAsync<Item>("items/" + id);
 }
}`), []callWant{
			{"GET", `$"{Base}/items/{id}"`, 3},
			{"POST", `"/orders"`, 4},
			{"DELETE", "url", 5},
			{"GET", `"items/" + id`, 6},
		}},
		{"go", ft("go", "c.go", `func f() {
	http.Get("http://a/x")
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, "http://a/"+id,
		body)
	http.NewRequest("DELETE", u, nil)
	http.Post("http://a/p", "text/plain", nil)
}`), []callWant{
			{"GET", `"http://a/x"`, 2},
			{"PUT", `"http://a/"+id`, 3},
			{"DELETE", "u", 5},
			{"POST", `"http://a/p"`, 6},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := gotCalls(ExtractCalls(tc.f))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestExtractCallsSymbol(t *testing.T) {
	f := ft("python", "c.py", "def f():\n    requests.get(u)\nrequests.get(v)", SymbolSpan{ID: 7, Name: "f", Start: 1, End: 2})
	cs := ExtractCalls(f)
	if len(cs) != 2 || cs[0].Symbol.ID != 7 || cs[0].TopLevel || !cs[1].TopLevel || cs[1].Symbol.ID != 0 {
		t.Fatalf("%+v", cs)
	}
}

func TestSnippet(t *testing.T) {
	var lines []string
	for i := 1; i <= 100; i++ {
		lines = append(lines, fmt.Sprintf("L%02d", i))
	}
	f := FileText{Lines: lines, Symbols: []SymbolSpan{{Name: "g", Start: 45, End: 52}}}
	got := strings.Split(Snippet(f, 50), "\n")
	if got[0] != "L45" || got[len(got)-1] != "L52" || len(got) != 8 {
		t.Fatalf("clipped: %v", got)
	}
	got = strings.Split(Snippet(f, 80), "\n")
	if got[0] != "L60" || got[len(got)-1] != "L100" || len(got) != 41 {
		t.Fatalf("top-level: %v %d", got[0], len(got))
	}
	got = strings.Split(Snippet(f, 3), "\n")
	if got[0] != "L01" || len(got) != 23 {
		t.Fatalf("file start: %v %d", got[0], len(got))
	}
}

func readFixture(t *testing.T, lang, member, rel string) FileText {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "http-workspace", member, rel))
	if err != nil {
		t.Fatal(err)
	}
	return FileText{Member: member, Path: rel, Language: lang, Lines: strings.Split(string(b), "\n")}
}

func TestFixtureExtraction(t *testing.T) {
	var eps []Endpoint
	for _, f := range []FileText{
		readFixture(t, "go", "catalog-api", "main.go"),
		readFixture(t, "go", "catalog-api", "admin.go"),
		readFixture(t, "csharp", "billing-api", "Program.cs"),
		readFixture(t, "csharp", "billing-api", "Controllers/InvoicesController.cs"),
	} {
		eps = append(eps, ExtractEndpoints(f)...)
	}
	ids := map[string]Endpoint{}
	for _, e := range eps {
		ids[e.ID()] = e
	}
	for id, tm := range map[string][2]string{
		"catalog-api:main.go:10":                           {"GET", "/items/{id}"},
		"catalog-api:main.go:11":                           {"GET", "/items/{id}/reviews"},
		"catalog-api:admin.go:8":                           {"GET", "/stats"},
		"billing-api:Program.cs:6":                         {"GET", "/health"},
		"billing-api:Controllers/InvoicesController.cs:9":  {"GET", "api/invoices/{id}"},
		"billing-api:Controllers/InvoicesController.cs:15": {"POST", "api/invoices"},
		"catalog-api:main.go:12":                           {"", "/admin/"},
	} {
		e, ok := ids[id]
		if !ok || e.Method != tm[0] || e.Template != tm[1] {
			t.Errorf("%s: got %+v ok=%v want %v", id, e, ok, tm)
		}
	}
	if ids["billing-api:Program.cs:6"].Handler != TopLevel {
		t.Errorf("handler %q", ids["billing-api:Program.cs:6"].Handler)
	}
	if len(eps) != 7 { // six listed in the README plus the /admin/ mount
		t.Errorf("want 7 endpoints, got %d: %+v", len(eps), gotEndpoints(eps))
	}

	var calls []RawCall
	for _, rel := range []string{"shop/catalog_client.py", "shop/billing_client.py"} {
		calls = append(calls, ExtractCalls(readFixture(t, "python", "storefront", rel))...)
	}
	byID := map[string]RawCall{}
	for _, c := range calls {
		byID[c.ID()] = c
	}
	for id, want := range map[string]string{
		"storefront:shop/catalog_client.py:13": `f"http://catalog-api:8080/items/{item_id}"`,
		"storefront:shop/catalog_client.py:17": `f"http://catalog-api:8080/items/{item_id}/reviews"`,
		"storefront:shop/catalog_client.py:21": `"http://catalog-api:8080/admin/stats"`,
		"storefront:shop/catalog_client.py:5":  `"http://catalog-api:8080" + path`,
		"storefront:shop/billing_client.py:7":  `"http://billing-api:5000" + path`,
		"storefront:shop/billing_client.py:15": `f"{BILLING_BASE_URL}/invoices/{invoice_id}"`,
		"storefront:shop/billing_client.py:19": `f"{SHIPPING_BASE_URL}/items/{shipment_id}"`,
		"storefront:shop/billing_client.py:23": `"http://billing-api:5000/health"`,
		"storefront:shop/billing_client.py:27": `"https://api.example.com/items/7"`,
	} {
		if c, ok := byID[id]; !ok || c.URLExpr != want || c.Method != "GET" {
			t.Errorf("%s: got %+v ok=%v", id, c, ok)
		}
	}
	if len(calls) != 9 {
		t.Errorf("want 9 calls, got %d", len(calls))
	}
}

// TestExtractCallsSkipsNonHTTP: a bare synchronous Get/Post/Put/Patch/Delete
// in C# is an HTTP call only on an HTTP-like receiver, and in either language
// a call whose URL is a plain string literal with no "/" (a cache key, a
// session field, a config key) is not one, except in C# on an HTTP-like
// receiver, through a *JsonAsync extension or in a new HttpRequestMessage.
// Async verbs and URLs built from variables, interpolation or concatenation
// are kept.
func TestExtractCallsSkipsNonHTTP(t *testing.T) {
	tests := []struct {
		name string
		f    FileText
		want []callWant
	}{
		{"csharp", ft("csharp", "c.cs", `class C {
 void F(int id) {
  var o = _cache.Get<Order>("k");
  _repo.Delete(id);
  var u = _config.Get("Billing:Url");
  await _apiClient.GetAsync("user_id");
  var r = new HttpRequestMessage(HttpMethod.Get, "health");
  restClient.Delete(url);
  _httpClient.Get("api/items");
  await _repo.DeleteAsync(id);
  await client.GetAsync($"{key}");
  await client.GetAsync("http://billing-api");
  await _cache.GetAsync("k");
  await client.GetAsync("health");
  var x = await c.GetFromJsonAsync<Item>("health");
  rapidCache.Get(u);
  _apiRepository.Delete(id);
  restoreStore.Put(x);
 }
}`), []callWant{
			{"GET", `"user_id"`, 6},
			{"GET", `"health"`, 7},
			{"DELETE", "url", 8},
			{"GET", `"api/items"`, 9},
			{"DELETE", "id", 10},
			{"GET", `$"{key}"`, 11},
			{"GET", `"http://billing-api"`, 12},
			{"GET", `"health"`, 14},
			{"GET", `"health"`, 15},
		}},
		{"python", ft("python", "c.py", `def f(key):
    uid = session.get("user_id")
    v = redis_client.get('k')
    w = session.get(key)
    x = requests.request("GET", "health")
    y = client.get("/items")
    z = session.get(f"user_{key}")
    requests.get("http://catalog-api" + "")
`), []callWant{
			{"GET", "key", 4},
			{"GET", `"/items"`, 6},
			{"GET", `f"user_{key}"`, 7},
			{"GET", `"http://catalog-api" + ""`, 8},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := gotCalls(ExtractCalls(tc.f))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// TestHTTPReceiver: a C# receiver is HTTP-like when its last name segment
// (split on "_", digits and camel case) is http, client, api or rest, or any
// segment is http; a word merely containing one of them is not.
func TestHTTPReceiver(t *testing.T) {
	for name, want := range map[string]bool{
		"client": true, "_client": true, "httpClient": true, "_httpClient": true, "HttpClient": true,
		"HTTPClient": true, "http": true, "_http": true, "_http_client": true, "apiClient": true,
		"_apiClient": true, "restClient": true, "billingApi": true, "ordersClient": true, "client2": true,
		"api": true, "rest": true, "_httpService": true,
		"rapidCache": false, "_apiRepository": false, "restoreStore": false, "_cache": false, "_repo": false,
		"_config": false, "clientele": false, "restaurant": false, "capital": false, "_httpish": false,
	} {
		if got := httpReceiver(name); got != want {
			t.Errorf("httpReceiver(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestExtract_IgnoresCommentedCode(t *testing.T) {
	cases := []struct {
		name, lang, src string
		wantCall        int // line of the one real call
		wantRoute       int // line of the one real route, 0 for none
	}{
		{"go", "go", "package a\nfunc f() {\n\t// http.Get(\"http://x/old\")\n\t/* http.Post(\"http://x/blk\", \"\", nil)\n\t*/\n\thttp.Get(\"http://x/a//b#c\")\n\t// mux.HandleFunc(\"/old\", h)\n\t/* mux.HandleFunc(\"/blk\", h) */\n\tmux.HandleFunc(\"/real//\", h)\n}\n", 6, 9},
		{"csharp", "csharp", "class A {\n  void F() {\n    // client.GetAsync(\"/old\");\n    /* client.PostAsync(\"/blk\", null);\n    */\n    client.GetAsync(\"http://x/a//b#c\");\n  }\n  // [HttpGet(\"/old\")]\n  /* [HttpGet(\"/blk\")] */\n  [HttpGet(\"/real//\")]\n  void G() {}\n}\n", 6, 10},
		{"python", "python", "def f():\n    # requests.get(\"http://x/old\")\n    requests.get(\"http://x/a#c//d\")  # requests.get(\"http://x/tail\")\n\n# @app.route(\"/old\")\n@app.route(\"/real#\")\ndef g(): pass\n", 3, 6},
	}
	for _, c := range cases {
		f := ft(c.lang, "a."+c.lang, c.src)
		calls := ExtractCalls(f)
		if len(calls) != 1 || calls[0].Line != c.wantCall {
			t.Errorf("%s: calls = %+v, want one at line %d", c.name, calls, c.wantCall)
		}
		eps := ExtractEndpoints(f)
		if len(eps) != 1 || eps[0].Line != c.wantRoute {
			t.Errorf("%s: endpoints = %+v, want one at line %d", c.name, eps, c.wantRoute)
		}
	}
}

func TestBlankComments_KeepsOffsetsAndRawStrings(t *testing.T) {
	src := "a := `x // not a comment`\n// gone\nb := \"//\" /* c\nd */ e\n"
	got := blankCComments(src)
	if len(got) != len(src) || strings.Count(got, "\n") != strings.Count(src, "\n") {
		t.Fatalf("offsets or lines changed: %q", got)
	}
	if !strings.Contains(got, "`x // not a comment`") || !strings.Contains(got, `"//"`) {
		t.Errorf("string literal blanked: %q", got)
	}
	if strings.Contains(got, "gone") || strings.Contains(got, " c\n") && strings.Contains(got, "d */") {
		t.Errorf("comment kept: %q", got)
	}
}
