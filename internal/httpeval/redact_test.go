package httpeval

import (
	"strings"
	"testing"
	"time"
)

func TestRedactorURL(t *testing.T) {
	r := NewRedactor()
	if got := r.URL("https://user:pw@billing-api.example.com/v1/invoices?token=abc#x"); got != "https://billing-api.example.com/v1/invoices" {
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
		"http://catalog-api/items/{id}?api_key=abc#frag": "http://catalog-api/items/{id}", // URL() drops query to the end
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
	{"urls = ['http://a/x','http://u:p@b/y']", "urls = ['http://b/y']"}, // first "://" to last "@": over-strip
	{"f(http://a/x)+g(http://u:p@b/y)", "f(http://b/y)"},
	{"[http://a/x](http://u:p@b/y)", "[http://b/y)"},
	{`"http://a/x,http://u:p@b/y"`, `"http://b/y"`},
	{"http://a/x;http://u:p@b/y", "http://b/y"},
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

// Round 4: the query rule leaves no parameter text, whatever separators it holds.
func TestRedactorQueryLeaks(t *testing.T) {
	cases := []struct{ in, url, excerpt string }{
		{"https://api.example.com/x?fields=a,b&api_key=SECRET", "https://api.example.com/x", "https://api.example.com/x"},
		{"https://h/x?ids=1,2,3&sig=SECRET#f", "https://h/x", "https://h/x#f"},
		{"https://h/x?a=1;token=SECRET", "https://h/x", "https://h/x"},
		{"https://h/x?q=(a)&key=SECRET", "https://h/x", "https://h/x"},
		// A URL inside a query value must not end the deletion (OAuth redirect shape).
		{"https://h/auth?redirect_uri=myapp://cb&client_secret=SECRET", "https://h/auth", "https://h/auth"},
		{"https://h/auth?next=https://b/y&api_key=SECRET", "https://h/auth", "https://h/auth"},
	}
	for _, c := range cases {
		r := NewRedactor()
		if got := r.URL(c.in); got != c.url || r.Counts().URLsStripped != 1 {
			t.Errorf("URL(%q) = %q (%+v), want %q", c.in, got, r.Counts(), c.url)
		}
		for _, w := range []string{"%s", "'%s'", `"%s"`, "[%s]", "(%s)", `get("%s")`, "x = '%s',"} {
			in := strings.Replace(w, "%s", c.in, 1)
			want := strings.Replace(w, "%s", c.excerpt, 1)
			r := NewRedactor()
			got := r.Excerpt(in)
			if strings.Contains(got, "SECRET") || got != want || r.Counts().URLsStripped != 1 {
				t.Errorf("Excerpt(%q) = %q (%+v), want %q", in, got, r.Counts(), want)
			}
		}
	}
	// Closing brackets matched inside the query are not given back.
	if got := NewRedactor().Excerpt(`$"http://{b}/items/{id}?page={page}&key=SECRET"`); got != `$"http://{b}/items/{id}"` {
		t.Errorf("interpolated = %q", got)
	}
	// A later URL in the same token after a query is dropped with it (over-strip by ruling).
	if got := NewRedactor().Excerpt("['https://a/x?k=SECRET','https://b/y']"); got != "['https://a/x']" {
		t.Errorf("list = %q", got)
	}
}

var schemelessPasswords = []string{
	"admin:p@ss@db.internal", "admin:pa,ss@db.internal", "admin:pa=ss@db.internal",
	"admin:pa;ss@db.internal", "admin:pa(ss@db.internal", "admin:pa'ss@db.internal",
	"admin:pa[ss@db.internal",
}

func noCreds(s string) bool {
	return !strings.Contains(s, "admin") && !strings.Contains(s, "pa") && !strings.Contains(s, "ss")
}

func TestRedactorSchemelessPasswords(t *testing.T) {
	for _, in := range schemelessPasswords {
		r := NewRedactor()
		if got := r.URL(in); got != "db.internal" || r.Counts().URLsStripped != 1 {
			t.Errorf("URL(%q) = %q (%+v)", in, got, r.Counts())
		}
		r = NewRedactor()
		if got := r.Excerpt(in); got != "db.internal" || r.Counts().URLsStripped != 1 {
			t.Errorf("Excerpt(%q) = %q (%+v)", in, got, r.Counts())
		}
		quoted := `h := "` + in + `"`
		if got := NewRedactor().Excerpt(quoted); got != `h := db.internal"` || !noCreds(got) {
			t.Errorf("Excerpt(%q) = %q", quoted, got)
		}
	}
}

func TestRedactorEmbeddedSchemeAndSchemelessQuery(t *testing.T) {
	if got := NewRedactor().URL("http://u:p://x@host/v"); got != "http://host/v" {
		t.Errorf("URL embedded scheme = %q", got)
	}
	if got := NewRedactor().Excerpt("http://u:p://x@host/v"); got != "http://host/v" {
		t.Errorf("Excerpt embedded scheme = %q", got)
	}
	r := NewRedactor()
	if got := r.URL("db.internal/x?token=S"); got != "db.internal/x" || r.Counts().URLsStripped != 1 {
		t.Errorf("URL scheme-less query = %q (%+v)", got, r.Counts())
	}
}

func TestRedactorStillTrue(t *testing.T) {
	r := NewRedactor()
	cases := map[string]string{
		"http://catalog-api/items/{id}":     "http://catalog-api/items/{id}",
		"mail ops@example.com":              "mail ops@example.com",
		"https://ghp_x@github.com/o/r":      "https://github.com/o/r",
		"http://a/x,http://u:p@b/y":         "http://b/y",
		"k := `-----BEGIN PRIVATE KEY-----": "k := `[REDACTED]",
	}
	for in, want := range cases {
		if got := r.Excerpt(in); got != want {
			t.Errorf("Excerpt(%q) = %q, want %q", in, got, want)
		}
	}
	if got := r.URL("ops@example.com"); got != "ops@example.com" {
		t.Errorf("URL email = %q", got)
	}
}

func TestRedactorLinearTime(t *testing.T) {
	inputs := map[string]string{
		"a@":        strings.Repeat("a@", 50000),
		"http://a@": strings.Repeat("http://a@", 20000),
		"http://a?": strings.Repeat("http://a?b#", 20000),
	}
	for name, in := range inputs {
		for _, f := range []struct {
			kind string
			fn   func(string) string
		}{{"URL", NewRedactor().URL}, {"Excerpt", NewRedactor().Excerpt}} {
			start := time.Now()
			f.fn(in)
			// Target < 100 ms (a few ms in practice); the bound is generous for
			// -race and slow CI, and the old quadratic code took ~40 s here.
			d := time.Since(start)
			t.Logf("%s(%s x N) took %v", f.kind, name, d)
			if d > time.Second {
				t.Errorf("%s(%s x N) took %v", f.kind, name, d)
			}
		}
	}
}

func TestRedactorCaps(t *testing.T) {
	if got := NewRedactor().URL(strings.Repeat("a", 9000)); len(got) != 8192+len("[TRUNCATED]") || !strings.HasSuffix(got, "[TRUNCATED]") {
		t.Errorf("URL cap: len %d", len(got))
	}
	if got := NewRedactor().Excerpt(strings.Repeat("a", 70000)); len(got) != 65536+len("[TRUNCATED]") || !strings.HasSuffix(got, "[TRUNCATED]") {
		t.Errorf("Excerpt cap: len %d", len(got))
	}
	// Userinfo straddling the cap must not survive (strip before cutting).
	u := "http://" + strings.Repeat("a", 8177) + ":hunter2@host"
	if got := NewRedactor().URL(u); strings.Contains(got, "hunter2") {
		t.Errorf("URL cap leaked the password")
	}
	e := strings.Repeat("a ", 32758) + "http://admin:hunter2@host/x"
	if got := NewRedactor().Excerpt(e); strings.Contains(got, "hunter2") || strings.Contains(got, "admin") {
		t.Errorf("Excerpt cap leaked the password")
	}
}

// Scheme-less userinfo before a scheme in the same token or value is stripped too.
func TestRedactorUserinfoBeforeScheme(t *testing.T) {
	cases := map[string]string{
		`["admin:pw@db","http://x"]`:      `db","http://x"]`,
		`admin:pw@db,http://u:p@h/y?k=1`:  `db,http://h/y`,
		`["http://x","admin:pw@db"]`:      `["http://db"]`,
		`mailto:ops@example.com,http://x`: `example.com,http://x`, // over-strip accepted
	}
	for in, want := range cases {
		if got := NewRedactor().Excerpt(in); got != want {
			t.Errorf("Excerpt(%q) = %q, want %q", in, got, want)
		}
		if got := NewRedactor().URL(in); strings.Contains(got, "pw") || strings.Contains(got, "admin") {
			t.Errorf("URL(%q) = %q", in, got)
		}
	}
}
