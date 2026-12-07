package httpeval

import (
	"strings"
	"testing"
)

func TestRedactorURL(t *testing.T) {
	r := NewRedactor()
	if got := r.URL("https://user:pw@billing-api.example.com/v1/invoices?token=abc#x"); got != "https://billing-api.example.com/v1/invoices#x" {
		t.Fatalf("got %q", got)
	}
	if got := r.URL("http://catalog-api/items?page=2"); got != "http://catalog-api/items" {
		t.Fatalf("got %q", got)
	}
	for _, s := range []string{"/api/items", "plain text", "http://catalog-api/items", ""} {
		if got := r.URL(s); got != s {
			t.Fatalf("%q changed to %q", s, got)
		}
	}
	if c := r.Counts(); c.URLsStripped != 2 || c.ExcerptRedactions != 0 {
		t.Fatalf("counts = %+v", c)
	}
}

func TestRedactorExcerpt(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcDEF123_-xyz"
	hex := strings.Repeat("a1b2c3d4", 5)
	cases := map[string]string{
		"-----BEGIN RSA PRIVATE KEY-----\nMIIabc\n-----END RSA PRIVATE KEY-----": "[REDACTED]",
		`h := "Authorization: Bearer abc.def-123"`:                               `h := "Authorization: [REDACTED]"`,
		"tok = " + jwt:      "tok = [REDACTED]",
		`k = "` + hex + `"`: `k = "[REDACTED]"`,
	}
	for in, want := range cases {
		r := NewRedactor()
		if got := r.Excerpt(in); got != want {
			t.Errorf("Excerpt(%q) = %q, want %q", in, got, want)
		}
		if r.Counts().ExcerptRedactions != 1 {
			t.Errorf("counts for %q = %+v", in, r.Counts())
		}
	}

	r := NewRedactor()
	keep := `name := "abcdefghij0123456789"` // ordinary 20-char literal
	if got := r.Excerpt(keep); got != keep || r.Counts() != (RedactionCounts{}) {
		t.Fatalf("kept = %q, %+v", got, r.Counts())
	}
	got := r.Excerpt(`http.Get("https://u:p@billing-api/v1/x?key=1")`)
	if got != `http.Get("https://billing-api/v1/x")` || r.Counts().URLsStripped != 1 {
		t.Fatalf("got %q, %+v", got, r.Counts())
	}
}

func TestRedactorZeroValue(t *testing.T) {
	var r Redactor
	_ = r.Excerpt("Bearer abcdef")
	if r.Counts().ExcerptRedactions != 1 {
		t.Fatal("zero value unusable")
	}
}
