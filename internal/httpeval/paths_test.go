package httpeval

import "testing"

func TestNormalize(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/orders/{id}", "/orders/{}"},
		{"/orders/{id:int}/items/", "/orders/{}/items"},
		{"/c/<int:pk>/", "/c/{}"},
		{"/c/<pk>", "/c/{}"},
		{"https://h:8080/a/:x?q=1", "/a/{}"},
		{"http://billing-api/invoices/", "/invoices"},
		{"https://host", "/"},
		{"/", "/"},
		{"", "/"},
		{"api/x", "/api/x"},
		{"/Api/Items/{ID}", "/Api/Items/{}"},
		{"/a?x=1", "/a"},
		{"/a/:id/b/:n", "/a/{}/b/{}"},
	}
	for _, c := range cases {
		if got := Normalize(c.in); got != c.want {
			t.Errorf("Normalize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestParseExprLoneQuoteIsOpaque(t *testing.T) {
	for _, in := range []string{`"`, `'`, `""`, `"""`, `f"`, `'''`, "`", `f"{`, `f"{x`} {
		parts := parseExpr(in)
		if in == `""` {
			continue // an empty literal is legitimate
		}
		for _, pt := range parts {
			if !pt.isExpr && pt.lit != "" {
				t.Errorf("parseExpr(%q) produced literal %q", in, pt.lit)
			}
		}
	}
}
