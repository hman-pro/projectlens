package httpeval

import "testing"

var testCfg = []ConfigValue{
	{Member: "storefront", File: "config.yaml", Line: 3, Key: "services.billing.base_url", Value: "http://billing-api:5000/api"},
	{Member: "storefront", File: "config.yaml", Line: 6, Key: "services.catalog.url", Value: "http://catalog-api:8080/v1"},
	{Member: "billing-api", File: "appsettings.json", Line: 4, Key: "Services.Orders.BaseAddress", Value: "http://orders:9000/"},
}

func TestResolvePath(t *testing.T) {
	cases := []struct {
		name, expr string
		want       string
		ok         bool
	}{
		{"literal", `"http://catalog-api:8080/items/7"`, "/items/7", true},
		{"python fstring", `f"http://catalog-api:8080/items/{item_id}"`, "/items/{}", true},
		{"python fstring nested braces", `f"http://catalog-api:8080/items/{ids[0]}/x"`, "/items/{}/x", true},
		{"csharp interpolation", `$"http://billing-api:5000/api/invoices/{id}"`, "/api/invoices/{}", true},
		{"csharp relative", `$"/api/invoices/{id}"`, "/api/invoices/{}", true},
		{"plus concat", `"http://catalog-api:8080/items/" + item_id`, "/items/{}", true},
		{"plus concat middle", `"/items/" + id + "/reviews"`, "/items/{}/reviews", true},
		{"go sprintf", `fmt.Sprintf("http://catalog-api:8080/items/%d", id)`, "/items/{}", true},
		{"config base plus suffix", `f"{BILLING_BASE_URL}/invoices/{invoice_id}"`, "/api/invoices/{}", true},
		{"config via lookup text", `settings.get("services.billing.base_url") + "/invoices"`, "/api/invoices", true},
		{"config camel", `$"{Config.Orders.BaseAddress}/orders/{id}"`, "/orders/{}", true},
		{"unresolvable base", `f"{SHIPPING_BASE_URL}/items/{shipment_id}"`, "", false},
		{"bare variable", `path`, "", false},
		{"host then variable only", `"http://catalog-api:8080" + path`, "", false},
		{"external host", `"https://api.example.com/items/7"`, "", false},
		{"unresolvable first var plus concat", `base + "/items/7"`, "", false},
		{"empty", ``, "", false},
		{"urljoin call", `urljoin(BILLING_BASE_URL, f"invoices/{invoice_id}")`, "", false},
		{"function call base", `get_base() + "/invoices"`, "", false},
		{"index expression", `CONFIG["services"]["billing"]["base_url"] + "/invoices"`, "/api/invoices", true},
		{"getter with key", `settings.get('services.billing.base_url') + "/invoices"`, "/api/invoices", true},
		{"getter with extra arg", `settings.get("services.billing.base_url", "x") + "/invoices"`, "", false},
		{"partial token", `f"{BILLINGS_BASE_URL}/invoices"`, "", false},
		{"single segment key", `f"{URL}/invoices"`, "", false},
	}
	for _, c := range cases {
		got, ok := ResolvePath(Caller{URLExpr: c.expr}, testCfg)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: ResolvePath(%q) = %q,%v want %q,%v", c.name, c.expr, got, ok, c.want, c.ok)
		}
	}
}

func TestResolvePathAmbiguousConfig(t *testing.T) {
	cfg := []ConfigValue{
		{Key: "a.billing.base_url", Value: "http://x/one"},
		{Key: "b.billing.base_url", Value: "http://y/two"},
	}
	if p, ok := ResolvePath(Caller{URLExpr: `f"{BILLING_BASE_URL}/i"`}, cfg); ok {
		t.Errorf("conflicting config values resolved to %q", p)
	}
	same := []ConfigValue{
		{Key: "a.billing.base_url", Value: "http://x/one"},
		{Key: "b.billing.base_url", Value: "http://x/one"},
	}
	if p, ok := ResolvePath(Caller{URLExpr: `f"{BILLING_BASE_URL}/i"`}, same); !ok || p != "/one/i" {
		t.Errorf("same-valued config: %q %v", p, ok)
	}
}

func TestResolvePathRelativeLiteralAfterBase(t *testing.T) {
	cfg := []ConfigValue{{Key: "services.items.base_url", Value: "http://items-api/"}}
	consts := buildPathConsts([]FileText{{Member: "m", Path: "c.py", Language: "python", Lines: []string{`ME = "items/me"`}}})["m"]
	for _, expr := range []string{`ITEMS_BASE_URL + ME`, `ITEMS_BASE_URL + "items/me"`, `ITEMS_BASE_URL + "/items/me"`} {
		if got, ok := ResolvePath(Caller{URLExpr: expr, consts: consts}, cfg); !ok || got != "/items/me" {
			t.Errorf("ResolvePath(%q) = %q,%v want /items/me", expr, got, ok)
		}
	}
	// A base without a trailing "/" is concatenated exactly as written.
	bare := []ConfigValue{{Key: "services.items.base_url", Value: "http://items-api/v1"}}
	if got, ok := ResolvePath(Caller{URLExpr: `ITEMS_BASE_URL + "items/me"`}, bare); !ok || got != "/v1items/me" {
		t.Errorf("no trailing slash: %q,%v want /v1items/me", got, ok)
	}
}
