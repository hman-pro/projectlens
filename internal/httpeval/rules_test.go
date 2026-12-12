package httpeval

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func fixtureEndpoints(t *testing.T) []Endpoint {
	t.Helper()
	var eps []Endpoint
	for _, f := range []FileText{
		readFixture(t, "go", "catalog-api", "main.go"),
		readFixture(t, "go", "catalog-api", "admin.go"),
		readFixture(t, "csharp", "billing-api", "Program.cs"),
		readFixture(t, "csharp", "billing-api", "Controllers/InvoicesController.cs"),
	} {
		eps = append(eps, ExtractEndpoints(f)...)
	}
	return eps
}

var fixtureCfg = []ConfigValue{
	{Member: "storefront", File: "config.yaml", Line: 3, Key: "services.billing.base_url", Value: "http://billing-api:5000/api"},
	{Member: "storefront", File: "config.yaml", Line: 6, Key: "services.catalog.url", Value: "http://catalog-api:8080/v1"},
	{Member: "billing-api", File: "appsettings.json", Line: 4, Key: "Services.Catalog.BaseAddress", Value: "http://catalog-api:8080/"},
}

// TestRulesFixture asserts the rules outcome the fixture README lists per case.
func TestRulesFixture(t *testing.T) {
	eps := fixtureEndpoints(t)
	call := func(file string, line int, expr string) Caller {
		return Caller{Ref: Ref{Member: "storefront", File: file, Line: line}, Language: "python", Method: "GET", URLExpr: expr}
	}
	const (
		items   = "catalog-api:main.go:10"
		reviews = "catalog-api:main.go:11"
		inv     = "billing-api:Controllers/InvoicesController.cs:9"
		health  = "billing-api:Program.cs:6"
	)
	cases := []struct {
		tag    string
		caller Caller
		want   string
	}{
		{"direct", call("shop/catalog_client.py", 13, `f"http://catalog-api:8080/items/{item_id}"`), items},
		{"wrapper", wrapperCall(call("shop/billing_client.py", 11, `"/api/invoices/42"`), `"http://billing-api:5000" + path`), inv},
		{"wrapper-chain", wrapperCall(call("shop/catalog_client.py", 9, `path`), `"http://catalog-api:8080" + path`), "none"},
		{"config", call("shop/billing_client.py", 15, `f"{BILLING_BASE_URL}/invoices/{invoice_id}"`), inv},
		{"missing-config", call("shop/billing_client.py", 19, `f"{SHIPPING_BASE_URL}/items/{shipment_id}"`), "none"},
		{"lookalike", call("shop/catalog_client.py", 17, `f"http://catalog-api:8080/items/{item_id}/reviews"`), reviews},
		{"top-level", call("shop/billing_client.py", 23, `"http://billing-api:5000/health"`), health},
		{"external", call("shop/billing_client.py", 27, `"https://api.example.com/items/7"`), "none"},
		{"prefix", call("shop/catalog_client.py", 21, `"http://catalog-api:8080/admin/stats"`), "none"},
	}
	for _, c := range cases {
		q := Question{Caller: c.caller, Config: fixtureCfg, Candidates: Shortlist(c.caller, fixtureCfg, eps)}
		a := NewRules(fixtureCfg).Decide(context.Background(), q)
		if a.Choice != c.want || a.Err != nil || a.Probs != nil {
			t.Errorf("%s: %+v want %s", c.tag, a, c.want)
		}
		if c.want != "none" {
			found := false
			for _, e := range q.Candidates {
				found = found || e.ID() == c.want
			}
			if !found {
				t.Errorf("%s: shortlist dropped %s", c.tag, c.want)
			}
		}
	}
}

func TestRulesBasics(t *testing.T) {
	r := NewRules(nil)
	if r.Name() != "rules" {
		t.Errorf("name %q", r.Name())
	}
	a := ep("m", "a", 1, "GET", "/items/{id}")
	b := ep("m", "a", 2, "GET", "/items/{n}")
	c := Caller{Method: "GET", URLExpr: `"/items/7"`}
	if got := r.Decide(context.Background(), Question{Caller: c, Candidates: []Endpoint{a, b}}); got.Choice != "none" {
		t.Errorf("lookalike tie must be none, got %v", got.Choice)
	}
	if got := r.Decide(context.Background(), Question{Caller: c, Candidates: []Endpoint{a}}); got.Choice != a.ID() || got.Probs != nil {
		t.Errorf("unique: %+v", got)
	}
	post := ep("m", "a", 3, "POST", "/items/{id}")
	if got := r.Decide(context.Background(), Question{Caller: c, Candidates: []Endpoint{post}}); got.Choice != "none" {
		t.Errorf("method mismatch must be none: %v", got.Choice)
	}
	any := ep("m", "a", 4, "", "/items/{id}")
	if got := r.Decide(context.Background(), Question{Caller: c, Candidates: []Endpoint{any}}); got.Choice != any.ID() {
		t.Errorf("unknown method compatible: %v", got.Choice)
	}
	// exact literal beats a template wildcard
	lit := ep("m", "a", 5, "GET", "/items/stats")
	if got := r.Decide(context.Background(), Question{Caller: Caller{Method: "GET", URLExpr: `"/items/stats"`}, Candidates: []Endpoint{a, lit}}); got.Choice != lit.ID() {
		t.Errorf("exact beats wildcard: %v", got.Choice)
	}
}

func wrapperCall(c Caller, wrapperExpr string) Caller {
	c.Wrapper = &WrapperSite{Param: "path", URLExpr: wrapperExpr}
	return c
}

func TestRulesWrapperBase(t *testing.T) {
	eps := fixtureEndpoints(t)
	base := Caller{Ref: Ref{Member: "storefront", File: "shop/x.py", Line: 3}, Language: "python", Method: "GET", URLExpr: `"/items/7"`}
	for name, expr := range map[string]string{
		"unresolvable base": `SHIPPING_BASE_URL + path`,
		"external host":     `"https://api.example.com" + path`,
		"param not in expr": `"http://catalog-api:8080/items/7"`,
		"param embedded":    `"http://catalog-api:8080" + str(path)`,
	} {
		w := wrapperCall(base, expr)
		a := NewRules(fixtureCfg).Decide(context.Background(), Question{Caller: w, Config: fixtureCfg, Candidates: Shortlist(w, fixtureCfg, eps)})
		if a.Choice != "none" {
			t.Errorf("%s: %v", name, a.Choice)
		}
	}
	w := wrapperCall(base, `"http://catalog-api:8080" + path`)
	a := NewRules(fixtureCfg).Decide(context.Background(), Question{Caller: w, Config: fixtureCfg, Candidates: Shortlist(w, fixtureCfg, eps)})
	if a.Choice != "catalog-api:main.go:10" {
		t.Errorf("resolvable wrapper base: %v", a.Choice)
	}
	if _, ok := ResolvePath(Caller{URLExpr: `"/items/7"`, Wrapper: &WrapperSite{Param: "path"}}, fixtureCfg); ok {
		t.Error("wrapper without URLExpr must be unresolved")
	}
}

func TestRulesHostsFromOtherMembers(t *testing.T) {
	c := Caller{Method: "GET", URLExpr: `"http://other-svc:9/items/7"`}
	e := ep("m", "a", 1, "GET", "/items/{id}")
	q := Question{Caller: c, Config: fixtureCfg, Candidates: []Endpoint{e}}
	if a := NewRules(fixtureCfg).Decide(context.Background(), q); a.Choice != "none" {
		t.Errorf("unknown host: %v", a.Choice)
	}
	other := append([]ConfigValue{{Member: "other", Key: "svc.other.url", Value: "http://other-svc:9"}}, fixtureCfg...)
	if a := NewRules(other).Decide(context.Background(), q); a.Choice != e.ID() {
		t.Errorf("host from another member's config is not external: %v", a.Choice)
	}
}

func TestRulesShortlistKeepsUniqueMatch(t *testing.T) {
	var all []Endpoint
	for i := 0; i < 25; i++ {
		all = append(all, ep("a-svc", "x.go", i+1, "GET", fmt.Sprintf("/api/invoices/{id}/sub%d", i)))
	}
	target := ep("y-svc", "y.go", 1, "GET", "/api/invoices/{id}")
	all = append(all, target)
	c := Caller{Method: "GET", URLExpr: `"/api/invoices/42"`}
	sl := Shortlist(c, nil, all)
	if len(sl) != ShortlistSize || sl[0].ID() != target.ID() {
		t.Fatalf("target must lead the shortlist: %v", ids(sl)[:3])
	}
	if a := NewRules(nil).Decide(context.Background(), Question{Caller: c, Candidates: sl}); a.Choice != target.ID() {
		t.Errorf("got %v", a.Choice)
	}
	dup := append(all, ep("z-svc", "z.go", 1, "GET", "/api/invoices/{id}"))
	if a := NewRules(nil).Decide(context.Background(), Question{Caller: c, Candidates: Shortlist(c, nil, dup)}); a.Choice != "none" {
		t.Errorf("lookalike tie: %v", a.Choice)
	}
}

func TestRulesConfigBaseProbes(t *testing.T) {
	eps := fixtureEndpoints(t)
	c := Caller{Ref: Ref{Member: "storefront"}, Method: "GET", URLExpr: `f"{SHIPPING_BASE_URL}/items/{shipment_id}"`}
	cfg := append([]ConfigValue{{Key: "base_url", Value: "http://billing-api:5000"}}, fixtureCfg...)
	if a := NewRules(cfg).Decide(context.Background(), Question{Caller: c, Config: cfg, Candidates: Shortlist(c, cfg, eps)}); a.Choice != "none" {
		t.Errorf("single-segment key attached a base: %v", a.Choice)
	}
	c.URLExpr = `f"{SHIPPING_URL}/items/{shipment_id}"`
	cfg = append([]ConfigValue{{Key: "services.ship.url", Value: "http://billing-api:5000"}}, fixtureCfg...)
	if a := NewRules(cfg).Decide(context.Background(), Question{Caller: c, Config: cfg, Candidates: Shortlist(c, cfg, eps)}); a.Choice != "none" {
		t.Errorf("substring key attached a base: %v", a.Choice)
	}
}

func TestShortlistHostOnlyInOtherMember(t *testing.T) {
	var all []Endpoint
	for i := 0; i < 25; i++ {
		all = append(all, ep("a-svc", "x.go", i+1, "GET", fmt.Sprintf("/api/invoices/{id}/sub%d", i)))
	}
	target := ep("y-svc", "y.go", 1, "GET", "/api/invoices/{id}")
	all = append(all, target)
	c := Caller{Method: "GET", URLExpr: `"http://inv-svc/api/invoices/42"`}
	sl := Shortlist(c, fixtureCfg, all)
	if sl[0].ID() != target.ID() {
		t.Fatalf("target cut from shortlist: %v", ids(sl)[:3])
	}
	other := []ConfigValue{{Member: "inventory", Key: "svc.inv.url", Value: "http://inv-svc"}}
	q := Question{Caller: c, Config: fixtureCfg, Candidates: sl}
	if a := NewRules(append(other, fixtureCfg...)).Decide(context.Background(), q); a.Choice != target.ID() {
		t.Errorf("host in another member's config: %v", a.Choice)
	}
	ext := Caller{Method: "GET", URLExpr: `"https://api.example.com/api/invoices/42"`}
	sl = Shortlist(ext, fixtureCfg, all)
	if len(sl) != ShortlistSize || sl[0].ID() != target.ID() {
		t.Errorf("external caller still gets a ranked shortlist: %v", ids(sl)[:2])
	}
	if a := NewRules(fixtureCfg).Decide(context.Background(), Question{Caller: ext, Config: fixtureCfg, Candidates: sl}); a.Choice != "none" {
		t.Errorf("external host: %v", a.Choice)
	}
	var nilRules *Rules
	if a := nilRules.Decide(context.Background(), Question{Caller: ext, Candidates: sl}); a.Choice != "none" {
		t.Errorf("nil Rules: %v", a.Choice)
	}
}

// controllerEndpoints are the endpoints of an ASP.NET controller whose route
// takes the [controller] token: the class name keeps its PascalCase.
func controllerEndpoints() []Endpoint {
	f := FileText{Member: "billing-api", Path: "Controllers/InvoicesController.cs", Language: "csharp",
		Lines: strings.Split(`[ApiController]
[Route("api/[controller]")]
public class InvoicesController : ControllerBase
{
    [HttpGet("{id}")]
    public IActionResult Get(int id) { }

    [HttpPost]
    public IActionResult Create() { }
}`, "\n")}
	return ExtractEndpoints(f)
}

// TestRulesCSharpRoutesIgnoreCase: ASP.NET matches routes case-insensitively,
// so a lowercase client path reaches the PascalCase controller route, both
// through a {} segment and outright.
func TestRulesCSharpRoutesIgnoreCase(t *testing.T) {
	eps := controllerEndpoints()
	if len(eps) != 2 || eps[0].Norm != "/api/Invoices/{}" || eps[1].Norm != "/api/Invoices" {
		t.Fatalf("endpoints %+v", eps)
	}
	for _, tc := range []struct {
		method, expr, want string
	}{
		{"GET", `"http://billing-api:5000/api/invoices/42"`, eps[0].ID()},
		{"POST", `"http://billing-api:5000/api/INVOICES"`, eps[1].ID()},
	} {
		c := Caller{Ref: Ref{Member: "storefront", File: "c.py", Line: 1}, Language: "python", Method: tc.method, URLExpr: tc.expr}
		q := Question{Caller: c, Config: fixtureCfg, Candidates: Shortlist(c, fixtureCfg, eps)}
		if a := NewRules(fixtureCfg).Decide(context.Background(), q); a.Choice != tc.want {
			t.Errorf("%s %s: choice %q, want %s", tc.method, tc.expr, a.Choice, tc.want)
		}
	}
}

// TestRulesPythonAndGoRoutesKeepCase: Flask, FastAPI, Django and Go routers
// match case-sensitively, so a path differing in case does not link.
func TestRulesPythonAndGoRoutesKeepCase(t *testing.T) {
	for _, lang := range []string{"python", "go"} {
		e := ep("catalog-api", "x", 1, "GET", "/Items/{id}")
		e.Language = lang
		c := Caller{Ref: Ref{Member: "storefront", File: "c.py", Line: 1}, Language: "python", Method: "GET",
			URLExpr: `"http://catalog-api:8080/items/7"`}
		q := Question{Caller: c, Config: fixtureCfg, Candidates: []Endpoint{e}}
		if a := NewRules(fixtureCfg).Decide(context.Background(), q); a.Choice != NoneChoice {
			t.Errorf("%s: choice %q, want none", lang, a.Choice)
		}
	}
}

func TestRulesResolvesConstantPart(t *testing.T) {
	consts := buildPathConsts([]FileText{ft("python", "a.py", `ITEMS = "/items"`)})["m"]
	cfg := []ConfigValue{{Member: "m", Key: "services.base.url", Value: "http://items-api"}}
	items := ep("m", "s.py", 1, "GET", "/items")
	orders := ep("m", "s.py", 2, "GET", "/orders")
	c := Caller{Method: "GET", URLExpr: "BASE_URL + ITEMS", consts: consts}
	got := NewRules(cfg).Decide(context.Background(), Question{Caller: c, Config: cfg, Candidates: []Endpoint{orders, items}})
	if got.Choice != items.ID() {
		t.Errorf("got %v", got.Choice)
	}
}

func TestRouteMatches(t *testing.T) {
	for _, c := range []struct {
		path, norm string
		fold, want bool
	}{
		{"/orders/42", "/orders/{}", false, true},
		{"/orders/42", "/orders", false, false},
		{"/Orders/42", "/orders/{}", false, false},
		{"/Orders/42", "/orders/{}", true, true},
		{"/orders/{}", "/orders/{}", false, true},
	} {
		if got := RouteMatches(c.path, c.norm, c.fold); got != c.want {
			t.Errorf("RouteMatches(%q, %q, %v) = %v", c.path, c.norm, c.fold, got)
		}
	}
}

func TestFoldsCase(t *testing.T) {
	if !FoldsCase("csharp") || FoldsCase("go") || FoldsCase("python") {
		t.Error("only csharp folds case")
	}
}

func TestRulesIgnoreTestDoubleEndpoints(t *testing.T) {
	r := NewRules(nil)
	c := Caller{Method: "GET", URLExpr: `"/items/7"`}
	fake := ep("m", "Svc.FakeBackend/FakeBackendServer.cs", 3, "GET", "/items/{id}")
	real := ep("other", "api/items.py", 5, "GET", "/items/{id}")
	if a := r.Decide(context.Background(), Question{Caller: c, Candidates: []Endpoint{fake}}); a.Choice != "none" {
		t.Errorf("only a fake matches: %v", a.Choice)
	}
	if a := r.Decide(context.Background(), Question{Caller: c, Candidates: []Endpoint{fake, real}}); a.Choice != real.ID() {
		t.Errorf("fake and real: %v", a.Choice)
	}
}

func severalCall(own bool, vals ...ValueRes) Caller {
	var pats []string
	for _, v := range vals {
		pats = append(pats, v.Pattern)
	}
	return Caller{Method: "GET", URLExpr: "url", Res: &Resolution{
		// Full keeps the text rule's value; the decider must not match on it.
		Full: "/items/7", State: StateSeveral, Closed: true, ValueSets: true, OwnLocal: own, Values: vals, Patterns: pats,
	}}
}

func TestRulesSeveral(t *testing.T) {
	r := NewRules(nil)
	items := ep("m", "a", 1, "GET", "/items/{id}")
	orders := ep("m", "a", 2, "GET", "/orders/{id}")
	other := ep("m", "a", 3, "GET", "/items/{n}")
	decide := func(c Caller, eps ...Endpoint) string {
		return r.Decide(context.Background(), Question{Caller: c, Candidates: eps}).Choice
	}
	v := func(full string) ValueRes { return ValueRes{Full: full, Pattern: full} }
	if got := decide(severalCall(true, v("/items/1"), v("/items/2")), items, orders); got != items.ID() {
		t.Errorf("two own-local values, one endpoint: %q", got)
	}
	if got := decide(severalCall(true, v("/items/1"), v("/orders/2")), items, orders); got != "none" {
		t.Errorf("two endpoints must not match: %q", got)
	}
	if got := decide(severalCall(false, v("/items/1"), v("/items/2")), items, orders); got != "none" {
		t.Errorf("a field value must not match: %q", got)
	}
	if got := decide(severalCall(true, v("/items/1"), ValueRes{Pattern: "/items/*"}), items, orders); got != "none" {
		t.Errorf("an unresolved value must not match: %q", got)
	}
	if got := decide(severalCall(true, v("/items/1"), v("/items/2")), items, other); got != "none" {
		t.Errorf("a tie between lookalike endpoints must not match: %q", got)
	}
	mixed := severalCall(true,
		ValueRes{Full: "http://a.example/items/1", Host: "a.example", Pattern: "/items/1"},
		ValueRes{Full: "http://b.example/items/2", Host: "b.example", Pattern: "/items/2"})
	r2 := &Rules{hosts: map[string]bool{"a.example": true, "b.example": true}}
	if got := r2.Decide(context.Background(), Question{Caller: mixed, Candidates: []Endpoint{items}}).Choice; got != "none" {
		t.Errorf("mixed hosts must not match: %q", got)
	}
	same := severalCall(true,
		ValueRes{Full: "http://a.example/items/1", Host: "a.example", Pattern: "/items/1"},
		ValueRes{Full: "http://a.example/items/2", Host: "a.example", Pattern: "/items/2"})
	if got := r2.Decide(context.Background(), Question{Caller: same, Candidates: []Endpoint{items}}).Choice; got != items.ID() {
		t.Errorf("same host: %q", got)
	}
	// Hosts compare case-insensitively, as the host map's Place does.
	cased := severalCall(true,
		ValueRes{Full: "http://A.example/items/1", Host: "A.example", Pattern: "/items/1"},
		ValueRes{Full: "http://a.example/items/2", Host: "a.example", Pattern: "/items/2"})
	if got := r2.Decide(context.Background(), Question{Caller: cased, Candidates: []Endpoint{items}}).Choice; got != items.ID() {
		t.Errorf("same host in another case: %q", got)
	}
	// A value relative to an unknown base (pattern "*/...") does not
	// decide a several match: `jobs` may be /api/v2/jobs as well as /jobs.
	jobsAPI := ep("m", "api/job.py", 52, "GET", "/api/v2/jobs")
	jobsUI := ep("m", "edge3/ui.py", 103, "GET", "/jobs")
	rel := severalCall(true, ValueRes{Full: "jobs", Pattern: "*/jobs"})
	if got := decide(rel, jobsAPI, jobsUI); got != "none" {
		t.Errorf("a relative value matched %q", got)
	}
	if got := decide(severalCall(true, ValueRes{Full: "jobs", Pattern: "*/jobs"}, v("/jobs")), jobsUI); got != "none" {
		t.Errorf("a relative value among rooted ones matched %q", got)
	}
	// Res.Full alone never matches a several call.
	c := severalCall(true, v("/orders/1"))
	if got := decide(c, items); got != "none" {
		t.Errorf("Full of a several call matched: %q", got)
	}
}

// TestRulesCatchAllNeverDecides: a catch-all route (`/{rest_of_path:path}`,
// normalised to `/{}`) never decides a rule match, on the several path or
// the resolved/text path; the model and the shortlist still see it.
func TestRulesCatchAllNeverDecides(t *testing.T) {
	r := NewRules(nil)
	webapp := ep("m", "auth/simple_auth_manager.py", 466, "GET", "/{rest_of_path:path}")
	providers := ep("m", "api/providers.py", 38, "GET", "/api/v2/providers")
	decide := func(c Caller, eps ...Endpoint) string {
		return r.Decide(context.Background(), Question{Caller: c, Candidates: eps}).Choice
	}
	if got := decide(severalCall(true, ValueRes{Full: "/providers", Pattern: "/providers"}), webapp, providers); got != "none" {
		t.Errorf("several: a catch-all matched %q", got)
	}
	if got := decide(Caller{Method: "GET", URLExpr: `"/openapi.json"`}, webapp); got != "none" {
		t.Errorf("text path: a catch-all matched %q", got)
	}
	if got := decide(Caller{Method: "GET", URLExpr: `"/api/v2/providers"`}, webapp, providers); got != providers.ID() {
		t.Errorf("text path with a catch-all beside: %q, want providers", got)
	}
	for _, tmpl := range []string{"/{*rest}", "/{**rest}", "/<path:rest>", "/{rest...}"} {
		if got := decide(Caller{Method: "GET", URLExpr: `"/x"`}, ep("m", "a", 1, "GET", tmpl)); got != "none" {
			t.Errorf("%s matched %q", tmpl, got)
		}
	}
}
