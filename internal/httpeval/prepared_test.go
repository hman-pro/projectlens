package httpeval

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// storedCopy is the caller as the link step will read it back: a JSON round
// trip keeps the exported fields (Res among them) and drops the unexported
// member-wide state (consts, locals, scopes).
func storedCopy(t *testing.T, c Caller) Caller {
	t.Helper()
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("marshal %s: %v", c.ID(), err)
	}
	var out Caller
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal %s: %v", c.ID(), err)
	}
	return out
}

// assertPreparedEquivalent extracts every caller of the corpus and requires
// that its stored copy (Res only) and its live form (Res nil, unexported
// state kept) give the same shortlist, rules answer, resolved paths, path
// tail and prompt material. It returns the prepared callers by id.
func assertPreparedEquivalent(t *testing.T, c *Corpus) map[string]Caller {
	t.Helper()
	eps, _, _, callers := extractAll(c, nil)
	if len(callers) == 0 {
		t.Fatal("corpus has no callers")
	}
	cfgOf := map[string][]ConfigValue{}
	for _, v := range c.Config {
		cfgOf[v.Member] = append(cfgOf[v.Member], v)
	}
	rules := NewRules(c.Config)
	allHosts := configHosts(c.Config)
	ctx := context.Background()
	out := map[string]Caller{}
	for _, cl := range callers {
		id := cl.ID()
		out[id] = cl
		if cl.Res == nil {
			t.Errorf("%s: Res not prepared at extraction", id)
			continue
		}
		live := cl
		live.Res = nil
		stored := storedCopy(t, cl)
		cfg := cfgOf[cl.Member]

		// The stored copy gets no config: it must decide from Res alone.
		liveShort, storedShort := Shortlist(live, cfg, eps), Shortlist(stored, nil, eps)
		if a, b := ids(liveShort), ids(storedShort); !reflect.DeepEqual(a, b) {
			t.Errorf("%s: shortlist\n live   %v\n stored %v", id, a, b)
		}
		la := rules.Decide(ctx, Question{Caller: live, Config: cfg, Candidates: liveShort})
		sa := rules.Decide(ctx, Question{Caller: stored, Candidates: storedShort})
		if la.Choice != sa.Choice {
			t.Errorf("%s: rules live %s stored %s", id, la.Choice, sa.Choice)
		}
		for name, hosts := range map[string]map[string]bool{"nil": nil, "all": allHosts} {
			lp, lok := resolvePath(live, cfg, hosts)
			sp, sok := resolvePath(stored, nil, hosts)
			if lp != sp || lok != sok {
				t.Errorf("%s: resolvePath hosts=%s live %q,%v stored %q,%v", id, name, lp, lok, sp, sok)
			}
		}
		lt, ltok := pathTail(live)
		st, stok := pathTail(stored)
		if lt != st || ltok != stok {
			t.Errorf("%s: pathTail live %q,%v stored %q,%v", id, lt, ltok, st, stok)
		}
		lr, lm, _ := questionPath(live, cfg, allHosts)
		sr, sm, _ := questionPath(stored, nil, allHosts)
		lq := Question{Caller: live, Config: cfg, Candidates: liveShort, resolved: lr, resolvedMode: lm}
		sq := Question{Caller: stored, Config: cfg, Candidates: storedShort, resolved: sr, resolvedMode: sm}
		if a, b := PromptMaterial(lq), PromptMaterial(sq); a != b {
			t.Errorf("%s: prompt material differs\n live:\n%s\n stored:\n%s", id, a, b)
		}
	}
	return out
}

// fixtureCorpus is testdata/http-workspace read without a database: the
// member files with their symbols typed in, the wrapper call edges, and the
// fixture's config values.
func fixtureCorpus(t *testing.T) *Corpus {
	t.Helper()
	sym := func(id int64, name, sig string, start, end int) SymbolSpan {
		return SymbolSpan{ID: id, Name: name, Signature: sig, Start: start, End: end}
	}
	billing := readFixture(t, "python", "storefront", "shop/billing_client.py")
	billing.Symbols = []SymbolSpan{
		sym(1, "get_json", "def get_json(path)", 6, 7),
		sym(2, "show_invoice", "def show_invoice()", 10, 11),
		sym(3, "invoice_from_config", "def invoice_from_config(invoice_id)", 14, 15),
		sym(4, "shipment_status", "def shipment_status(shipment_id)", 18, 19),
		sym(5, "billing_health", "def billing_health()", 22, 23),
		sym(6, "exchange_rate", "def exchange_rate()", 26, 27),
	}
	catalog := readFixture(t, "python", "storefront", "shop/catalog_client.py")
	catalog.Symbols = []SymbolSpan{
		sym(11, "get_catalog_json", "def get_catalog_json(path)", 4, 5),
		sym(12, "fetch_catalog", "def fetch_catalog(path)", 8, 9),
		sym(13, "show_item", "def show_item(item_id)", 12, 13),
		sym(14, "show_reviews", "def show_reviews(item_id)", 16, 17),
		sym(15, "show_stats", "def show_stats()", 20, 21),
		sym(16, "show_featured", "def show_featured()", 24, 25),
	}
	settings := readFixture(t, "python", "storefront", "shop/settings.py")
	sites := map[symKey][]CallSite{
		{"storefront", 1}:  {{Member: "storefront", Caller: billing.Symbols[1], File: billing.Path, Line: 11}},
		{"storefront", 11}: {{Member: "storefront", Caller: catalog.Symbols[1], File: catalog.Path, Line: 9}},
		{"storefront", 12}: {{Member: "storefront", Caller: catalog.Symbols[5], File: catalog.Path, Line: 25}},
	}
	return &Corpus{
		Redactor: NewRedactor(),
		Files: []FileText{
			readFixture(t, "go", "catalog-api", "main.go"),
			readFixture(t, "go", "catalog-api", "admin.go"),
			readFixture(t, "go", "catalog-api", "items.go"),
			readFixture(t, "csharp", "billing-api", "Program.cs"),
			readFixture(t, "csharp", "billing-api", "Controllers/InvoicesController.cs"),
			billing, catalog, settings,
		},
		Config: fixtureCfg,
		sites:  sites,
	}
}

// richCorpus exercises what the fixture does not: module and class path
// constants (in a wrapper's scope and the call site's), a config base with a
// trailing slash under a wrapper, a local variable's assignment, an
// unresolved base with a path tail, an external host, and C# routes that
// match case-insensitively.
func richCorpus() *Corpus {
	consts := memFile("web", "web/paths.py", "python", "ITEMS = \"/items\"\nAPI = \"/api\"\n")
	client := memFile("web", "web/client.py", "python", strings.Join([]string{
		"import requests", // 1
		"",
		"class Client:",            // 3
		"    ORDERS = \"/orders\"", // 4
		"",
		"    def get(self, path):", // 6
		"        return requests.get(ORDERS_BASE_URL + API + path)", // 7
		"",
		"    def orders(self):",                // 9
		"        return self.get(self.ORDERS)", // 10
		"",
		"    def items(self, i):", // 12
		"        return self.get(f\"{ITEMS}/{i}\")", // 13
		"",
		"    def direct(self, i):", // 15
		"        return requests.get(f\"{SERVICES_ORDERS_URL}/orders/{i}\")", // 16
		"",
		"    def external(self):", // 18
		"        return requests.get(\"https://other.example.org/orders/1\")", // 19
		"",
		"    def tail(self, i):", // 21
		"        return requests.get(f\"{self.base}/orders/{i}/lines\")", // 22
		"",
		"    def local(self):", // 24
		"        url = f\"{self.base}/orders/open\"", // 25
		"        return requests.get(url)",           // 26
		"",
		"    def unbound(self):", // 28
		"        return requests.get(\"http://orders-svc:8000/API/Orders/OPEN\")", // 29
	}, "\n"),
		SymbolSpan{ID: 1, Name: "Client", Signature: "class Client:", Start: 3, End: 29},
		SymbolSpan{ID: 2, Name: "get", Signature: "def get(self, path):", Start: 6, End: 7},
		SymbolSpan{ID: 3, Name: "orders", Signature: "def orders(self):", Start: 9, End: 10},
		SymbolSpan{ID: 4, Name: "items", Signature: "def items(self, i):", Start: 12, End: 13},
		SymbolSpan{ID: 5, Name: "direct", Signature: "def direct(self, i):", Start: 15, End: 16},
		SymbolSpan{ID: 6, Name: "external", Signature: "def external(self):", Start: 18, End: 19},
		SymbolSpan{ID: 7, Name: "tail", Signature: "def tail(self, i):", Start: 21, End: 22},
		SymbolSpan{ID: 8, Name: "local", Signature: "def local(self):", Start: 24, End: 26},
		SymbolSpan{ID: 9, Name: "unbound", Signature: "def unbound(self):", Start: 28, End: 29},
	)
	site := func(caller SymbolSpan, line int) CallSite {
		return CallSite{Member: "web", Caller: caller, File: client.Path, Line: line}
	}
	server := memFile("orders-svc", "Controllers/OrdersController.cs", "csharp", strings.Join([]string{
		"[ApiController]",                                // 1
		"[Route(\"api/orders\")]",                        // 2
		"public class OrdersController : ControllerBase", // 3
		"{",
		"    [HttpGet(\"{id}\")]", // 5
		"    public IActionResult Get(int id) => Ok();",
		"    [HttpGet(\"open\")]", // 7
		"    public IActionResult Open() => Ok();",
		"}",
	}, "\n"))
	app := memFile("orders-svc", "app.py", "python", strings.Join([]string{
		"from fastapi import FastAPI",
		"app = FastAPI()",
		"@app.get(\"/v1/orders/{id}\")", // 3
		"def get_order(id): ...",
		"@app.get(\"/orders/{id}/lines\")", // 5
		"def lines(id): ...",
		"@app.get(\"/orders/open\")", // 7
		"def open_orders(): ...",
		"@app.get(\"/items/{id}\")", // 9
		"def item(id): ...",
		"@app.post(\"/orders/open\")", // 11
		"def open_post(): ...",
		"@app.get(\"/api/orders\")", // 13
		"def api_orders(): ...",
		"@app.get(\"/api/items/{id}\")", // 15
		"def api_item(id): ...",
	}, "\n"))
	local := memFile("ui", "Ui/Api.cs", "csharp",
		"class Api {\n  void M() {\n    var url = $\"{baseUrl}/items/ready\";\n    client.GetAsync(url);\n  }\n}",
		SymbolSpan{ID: 1, Name: "Api", Signature: "class Api", Start: 1, End: 6},
		SymbolSpan{ID: 2, Name: "M", Signature: "void M()", Start: 2, End: 5})
	return &Corpus{
		Redactor: NewRedactor(),
		Files:    []FileText{consts, client, server, app, local},
		Config: []ConfigValue{
			{Member: "web", File: "config.yaml", Line: 1, Key: "orders.base_url", Value: "http://orders-svc:8000/"},
			{Member: "web", File: "config.yaml", Line: 2, Key: "services.orders.url", Value: "http://orders-svc:8000/v1"},
			{Member: "ui", File: "appsettings.json", Line: 1, Key: "Services.Ui.BaseUrl", Value: "http://ui:80/"},
		},
		sites: map[symKey][]CallSite{{"web", 2}: {site(client.Symbols[2], 10), site(client.Symbols[3], 13)}},
	}
}

// TestPreparedFixtureEquivalent: every caller of testdata/http-workspace
// decides the same from its stored resolution as from live extraction state.
func TestPreparedFixtureEquivalent(t *testing.T) {
	got := assertPreparedEquivalent(t, fixtureCorpus(t))
	for id, want := range map[string]Resolution{
		// wrapper caller: the bound argument joined into the wrapper's base
		"storefront:shop/billing_client.py:11": {Full: "http://billing-api:5000/api/invoices/42", Host: "billing-api", Segments: []string{"42", "api", "invoices"}},
		// config base
		"storefront:shop/billing_client.py:15": {Full: "http://billing-api:5000/api/invoices/{}", Host: "billing-api", Segments: []string{"api", "invoices"}, Tail: "/invoices/{}"},
		// absolute URL whose host is in no config
		"storefront:shop/billing_client.py:27": {Full: "https://api.example.com/items/7", Host: "api.example.com", Segments: []string{"7", "items"}},
	} {
		cl, ok := got[id]
		if !ok {
			t.Errorf("no caller %s", id)
			continue
		}
		if cl.Res == nil || !reflect.DeepEqual(legacyRes(*cl.Res), want) {
			t.Errorf("%s: Res = %+v, want %+v", id, cl.Res, want)
		}
	}
	if cl := got["storefront:shop/billing_client.py:11"]; cl.Wrapper == nil {
		t.Errorf("billing_client.py:11 is no wrapper caller: %+v", cl)
	}
}

// TestPreparedRichEquivalent covers path constants, locals, tails and a
// wrapper with a config base, then pins the stored resolution of each kind.
func TestPreparedRichEquivalent(t *testing.T) {
	got := assertPreparedEquivalent(t, richCorpus())
	for id, want := range map[string]Resolution{
		// wrapper caller, class constant substituted, config base with "/"
		"web:web/client.py:10": {Full: "http://orders-svc:8000/api/orders", Host: "orders-svc", Segments: []string{"api", "orders"}, Tail: "/api/orders"},
		// wrapper caller, module constant substituted
		"web:web/client.py:13": {Full: "http://orders-svc:8000/api/items/{}", Host: "orders-svc", Segments: []string{"api", "items"}, Tail: "/api/items/{}"},
		// config base, no wrapper
		"web:web/client.py:16": {Full: "http://orders-svc:8000/v1/orders/{}", Host: "orders-svc", Segments: []string{"orders", "v1"}, Tail: "/orders/{}"},
		// absolute URL whose host is in no config
		"web:web/client.py:19": {Full: "https://other.example.org/orders/1", Host: "other.example.org", Segments: []string{"1", "orders"}},
		// unresolved base: no Full, only a tail
		"web:web/client.py:22": {Segments: []string{"lines", "orders"}, Tail: "/orders/{}/lines"},
		// local variable: segments from its one assignment
		"web:web/client.py:26": {Segments: []string{"open", "orders"}},
		"ui:Ui/Api.cs:4":       {Segments: []string{"items", "ready"}},
	} {
		cl, ok := got[id]
		if !ok {
			t.Errorf("no caller %s", id)
			continue
		}
		if cl.Res == nil || !reflect.DeepEqual(legacyRes(*cl.Res), want) {
			t.Errorf("%s: Res = %+v, want %+v", id, cl.Res, want)
		}
	}

	// The stored callers link where the live ones do: a wrapper with a class
	// constant, a wrapper with a module constant, a config base, a C# route
	// matched case-insensitively; the external host links nothing.
	c := richCorpus()
	eps, _, _, _ := extractAll(c, nil)
	rules := NewRules(c.Config)
	for id, want := range map[string]string{
		"web:web/client.py:10": "orders-svc:app.py:13",
		"web:web/client.py:13": "orders-svc:app.py:15",
		"web:web/client.py:16": "orders-svc:app.py:3",
		"web:web/client.py:19": NoneChoice,
		"web:web/client.py:29": "orders-svc:Controllers/OrdersController.cs:7",
	} {
		stored := storedCopy(t, got[id])
		q := Question{Caller: stored, Candidates: Shortlist(stored, nil, eps)}
		if a := rules.Decide(context.Background(), q); a.Choice != want {
			t.Errorf("%s: stored caller decided %s, want %s", id, a.Choice, want)
		}
	}
}

// TestPrepareFullMeansResolvesWithHostCheckOff: Full and Host are set only
// when the joined URL resolves, so a base with no literal path segment leaves
// both empty instead of naming a host the caller does not resolve to.
func TestPrepareFullMeansResolvesWithHostCheckOff(t *testing.T) {
	cases := []struct {
		expr, full, host string
	}{
		{`"https://api.example.com/{}"`, "", ""},
		{`"https://api.example.com/orders"`, "https://api.example.com/orders", "api.example.com"},
		{`"/orders"`, "/orders", ""},
	}
	for _, tc := range cases {
		r := prepare(Caller{URLExpr: tc.expr}, nil, nil)
		if r.Full != tc.full || r.Host != tc.host {
			t.Errorf("%s: Full=%q Host=%q, want %q %q", tc.expr, r.Full, r.Host, tc.full, tc.host)
		}
	}
}

// legacyRes is r without the fields added in extractor version 2 (State,
// Pattern, Source, SourceName, BaseKey, BaseHost), which prepare_test.go and
// pathsource_test.go assert.
func legacyRes(r Resolution) Resolution {
	r.State, r.Pattern, r.Source, r.SourceName, r.BaseKey, r.BaseHost = "", "", "", "", "", ""
	return r
}
