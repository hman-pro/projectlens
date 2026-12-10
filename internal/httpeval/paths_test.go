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
	for _, in := range []string{`"`, `'`, `""`, `"""`, `f"`, `'''`, "`", `f"{`, `f"{x`, `"abc`, `"/items`, "'''abc"} {
		parts := parseExpr(in)
		for _, pt := range parts {
			if !pt.isExpr && pt.lit != "" {
				t.Errorf("parseExpr(%q) produced literal %q", in, pt.lit)
			}
		}
	}
}

func TestParseExprEmptyLiteral(t *testing.T) {
	parts := parseExpr(`""`)
	if len(parts) != 1 || parts[0].isExpr || parts[0].lit != "" {
		t.Errorf("parseExpr(empty quotes) = %+v, want one empty literal", parts)
	}
}
