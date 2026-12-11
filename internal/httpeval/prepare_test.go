package httpeval

import "testing"

func TestPreparePatternAndBase(t *testing.T) {
	cfg := []ConfigValue{{Member: "m", Key: "services.orders.base_url", Value: "http://Orders-Svc:8080/api"}}
	cases := []struct {
		name                          string
		c                             Caller
		state, pattern                string
		baseKey, baseHost, resolvedTo string
	}{
		{"literal absolute resolved", Caller{URLExpr: `"http://a.example.com/items/" + id`}, StateResolved, "", "", "a.example.com", "http://a.example.com/items/{}"},
		{"relative resolved", Caller{URLExpr: `"/orders"`}, StateResolved, "", "", "", "/orders"},
		{"fstring drops host and query", Caller{Language: "python", URLExpr: `f"http://a/{kind}?x={y}#z"`}, StateUnresolved, "/*", "", "a", ""},
		{"opaque base and literal", Caller{URLExpr: `self.base + "/xcoms/" + x`}, StatePartial, "*/xcoms/*", "", "", ""},
		{"relative joined path is partial", Caller{URLExpr: `"pools/" + id`}, StatePartial, "*/pools/*", "", "", "pools/{}"},
		{"absolute with host stays resolved", Caller{URLExpr: `"http://h/x"`}, StateResolved, "", "", "h", "http://h/x"},
		{"fully opaque", Caller{URLExpr: `url`}, StateUnresolved, "*", "", "", ""},
		{"adjacent opaque parts collapse", Caller{URLExpr: `a + b + "/z"`}, StatePartial, "*/z", "", "", ""},
		{"config base resolved", Caller{URLExpr: `ORDERS_BASE_URL + "/items/" + id`}, StateResolved, "", "services.orders.base_url", "orders-svc", "http://Orders-Svc:8080/api/items/{}"},
		{"config base with opaque tail", Caller{URLExpr: `ORDERS_BASE_URL + tail`}, StateUnresolved, "/api*", "services.orders.base_url", "orders-svc", ""},
	}
	for _, tc := range cases {
		r := prepare(tc.c, cfg)
		if r.State != tc.state && !(tc.state == StateUnresolved && r.State == StatePartial && len(r.Segments) > 0) {
			t.Errorf("%s: State = %q, want %q (%+v)", tc.name, r.State, tc.state, r)
		}
		if r.Pattern != tc.pattern {
			t.Errorf("%s: Pattern = %q, want %q", tc.name, r.Pattern, tc.pattern)
		}
		if r.BaseKey != tc.baseKey || r.BaseHost != tc.baseHost {
			t.Errorf("%s: BaseKey/BaseHost = %q/%q, want %q/%q", tc.name, r.BaseKey, r.BaseHost, tc.baseKey, tc.baseHost)
		}
		if tc.resolvedTo != "" && r.Full != tc.resolvedTo {
			t.Errorf("%s: Full = %q, want %q", tc.name, r.Full, tc.resolvedTo)
		}
	}
}

// TestPrepareState: resolved when Full is set, partial when only literal
// segments are known, unresolved otherwise.
func TestPrepareState(t *testing.T) {
	cases := []struct {
		expr, state string
	}{
		{`"/orders/" + id`, StateResolved},
		{`prefix + "/orders/" + id`, StatePartial},
		{`url`, StateUnresolved},
	}
	for _, tc := range cases {
		if r := prepare(Caller{URLExpr: tc.expr}, nil); r.State != tc.state {
			t.Errorf("%s: State = %q, want %q", tc.expr, r.State, tc.state)
		}
	}
}
