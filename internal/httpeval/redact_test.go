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

func TestRedactorURLFailsClosed(t *testing.T) {
	cases := map[string]string{
		"https://admin:s3cret@${HOST}:${PORT}/v1":        "https://${HOST}:${PORT}/v1",
		"https://admin:hunter2@{host}/api?key={k}":       "https://{host}/api",
		"http://user:pa%zz@billing-api/v1":               "http://billing-api/v1",
		"admin:s3cret@db.internal":                       "db.internal",
		"http://catalog-api/items/{id}?api_key=abc":      "http://catalog-api/items/{id}",
		"http://catalog-api/items/{id}?api_key=abc#frag": "http://catalog-api/items/{id}#frag",
		"http://a:b@x/p@q?z=1":                           "http://q",
		"http://x/p@q":                                   "http://q", // over-stripped on purpose
		"http://user:pa/ss@host/v1":                      "http://host/v1",
		"http://user:pa?ss@host/v1":                      "http://host/v1",
		"http://user:pa#ss@host/v1?k=v":                  "http://host/v1",
		"http://catalog-api/items/{id}":                  "http://catalog-api/items/{id}",
		"user@example.com":                               "user@example.com",
	}
	for in, want := range cases {
		r := NewRedactor()
		if got := r.URL(in); got != want {
			t.Errorf("URL(%q) = %q, want %q", in, got, want)
		}
		wantN := 1
		if in == want {
			wantN = 0
		}
		if r.Counts().URLsStripped != wantN {
			t.Errorf("URL(%q) count = %d, want %d", in, r.Counts().URLsStripped, wantN)
		}
	}
}

func TestRedactorExcerptAnyScheme(t *testing.T) {
	cases := map[string]string{
		`dsn := "postgres://u:pw@db/x?sslmode=disable"`: `dsn := "postgres://db/x"`,
		`url = amqp://guest:guest@rabbit/vh`:            `url = amqp://rabbit/vh`,
		`c := redis://:pw@host:6379/0`:                  `c := redis://host:6379/0`,
	}
	for in, want := range cases {
		r := NewRedactor()
		if got := r.Excerpt(in); got != want || r.Counts().URLsStripped != 1 {
			t.Errorf("Excerpt(%q) = %q (%+v), want %q", in, got, r.Counts(), want)
		}
	}
}

func TestRedactorTruncatedPrivateKey(t *testing.T) {
	r := NewRedactor()
	got := r.Excerpt("k := `-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBg\nabcdef")
	if got != "k := `[REDACTED]" || r.Counts().ExcerptRedactions != 1 {
		t.Fatalf("got %q, %+v", got, r.Counts())
	}
}

func TestRedactorExcerptOddPasswords(t *testing.T) {
	cases := map[string]string{
		`dsn := "postgres://u:p'w@db/x"`:     `dsn := "postgres://db/x"`,
		`dsn := "postgres://u:p)w@db/x"`:     `dsn := "postgres://db/x"`,
		`dsn := "postgres://u:p]w@db/x?a=1"`: `dsn := "postgres://db/x"`,
		`get('http://a/b?x=1')`:              `get('http://a/b')`,
		`call(http://a/b?x=1)`:               `call(http://a/b)`,
	}
	for in, want := range cases {
		r := NewRedactor()
		if got := r.Excerpt(in); got != want {
			t.Errorf("Excerpt(%q) = %q, want %q", in, got, want)
		}
	}
}

// oneRule is the shared userinfo/query table; every case must come out with no credential text.
var oneRule = []struct{ in, want string }{
	{"https://ghp_abcdef0123456789@github.com/org/repo", "https://github.com/org/repo"},
	{"urls = ['http://a/x','http://u:p@b/y']", "urls = ['http://a/x','http://b/y']"},
	{"f(http://a/x)+g(http://u:p@b/y)", "f(http://a/x)+g(http://b/y)"},
	{"[http://a/x](http://u:p@b/y)", "[http://a/x](http://b/y)"},
	{`"http://a/x,http://u:p@b/y"`, `"http://a/x,http://b/y"`},
	{"http://a/x;http://u:p@b/y", "http://a/x;http://b/y"},
	{"http://user:pa/ss@host/v1", "http://host/v1"},
	{"http://user:pa?ss@host/v1", "http://host/v1"},
	{"http://user:pa#ss@host/v1?k=v", "http://host/v1"},
	{"postgres://u:p'w@db/x", "postgres://db/x"},
	{"postgres://u:p)w@db/x", "postgres://db/x"},
	{"postgres://u:p]w@db/x", "postgres://db/x"},
	{`dsn := "postgres://u:p'w@db/x"`, `dsn := "postgres://db/x"`},
	{"admin:pa/ss@db.internal", "db.internal"},
	{"admin:Ab/cd+ef==@db.internal:5432", "db.internal:5432"},
	{"admin:pa#ss@db.internal", "db.internal"},
	{"admin:pa?ss@db.internal", "db.internal"},
	{"admin:s3cret@db.internal", "db.internal"},
	{"https://onlyuser@host/x", "https://host/x"},
	{"mail ops@example.com", "mail ops@example.com"},
	{"http://catalog-api/items/{id}", "http://catalog-api/items/{id}"},
	{"http://host:8080/api?email=a@b.com", "http://b.com"}, // over-stripped on purpose
	{"http://h/items/{id}?k={k}", "http://h/items/{id}"},
}

func TestRedactorOneRuleExcerpt(t *testing.T) {
	for _, c := range oneRule {
		if got := NewRedactor().Excerpt(c.in); got != c.want {
			t.Errorf("Excerpt(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRedactorOneRuleURL(t *testing.T) {
	for _, c := range oneRule {
		if strings.ContainsAny(c.in, " \t") {
			continue
		}
		r := NewRedactor()
		if got := r.URL(c.in); got != c.want {
			t.Errorf("URL(%q) = %q, want %q", c.in, got, c.want)
		}
		if (c.in != c.want) != (r.Counts().URLsStripped == 1) {
			t.Errorf("URL(%q) count = %d", c.in, r.Counts().URLsStripped)
		}
	}
}
