package httpeval

import (
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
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
		"-----BEGIN RSA PRIVATE KEY-----\nMIIabc\n-----END RSA PRIVATE KEY-----": "[REDACTED]\n\n",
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
		// An '@' after the first '/', '?' or '#' past "://" is ambiguous: the
		// host cannot be told apart, so the value fails closed (FR-009).
		"http://a:b@x/p@q?z=1":          "[REDACTED]",
		"http://x/p@q":                  "[REDACTED]",
		"http://user:pa/ss@host/v1":     "[REDACTED]",
		"http://user:pa?ss@host/v1":     "[REDACTED]",
		"http://user:pa#ss@host/v1?k=v": "[REDACTED]",
		"http://catalog-api/items/{id}": "http://catalog-api/items/{id}",
		"user@example.com":              "user@example.com",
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
	if got != "k := `[REDACTED]\n\n" || r.Counts().ExcerptRedactions != 1 {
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

// oneRule is the shared userinfo/query table; every case must come out with no
// credential text. url, when set, is URL()'s result where it differs from
// Excerpt's (Excerpt gives back trailing punctuation after "[REDACTED]").
var oneRule = []struct{ in, want, url string }{
	{"https://ghp_abcdef0123456789@github.com/org/repo", "https://github.com/org/repo", ""},
	// A later URL with userinfo in the same token puts an '@' after the first
	// URL's '/': ambiguous, the whole token fails closed (FR-009).
	{"urls = ['http://a/x','http://u:p@b/y']", "urls = [REDACTED]'", ""},
	{"f(http://a/x)+g(http://u:p@b/y)", "[REDACTED]", ""},
	{"[http://a/x](http://u:p@b/y)", "[REDACTED]", ""},
	{`"http://a/x,http://u:p@b/y"`, `[REDACTED]"`, "[REDACTED]"},
	{"http://a/x;http://u:p@b/y", "[REDACTED]", ""},
	// A password holding '/', '?' or '#' makes its '@' ambiguous: fails closed (FR-009).
	{"http://user:pa/ss@host/v1", "[REDACTED]", ""},
	{"http://user:pa?ss@host/v1", "[REDACTED]", ""},
	{"http://user:pa#ss@host/v1?k=v", "[REDACTED]", ""},
	{"postgres://u:p'w@db/x", "postgres://db/x", ""},
	{"postgres://u:p)w@db/x", "postgres://db/x", ""},
	{"postgres://u:p]w@db/x", "postgres://db/x", ""},
	{`dsn := "postgres://u:p'w@db/x"`, `dsn := "postgres://db/x"`, ""},
	{"admin:pa/ss@db.internal", "db.internal", ""},
	{"admin:Ab/cd+ef==@db.internal:5432", "db.internal:5432", ""},
	// A '?' or '#' before the '@' that the userinfo rule cuts at makes that '@'
	// ambiguous (it may sit in a query): fails closed (FR-009).
	{"admin:pa#ss@db.internal", "[REDACTED]", ""},
	{"admin:pa?ss@db.internal", "[REDACTED]", ""},
	{"admin:s3cret@db.internal", "db.internal", ""},
	{"https://onlyuser@host/x", "https://host/x", ""},
	{"mail ops@example.com", "mail ops@example.com", ""},
	{"http://catalog-api/items/{id}", "http://catalog-api/items/{id}", ""},
	{"http://host:8080/api?email=a@b.com", "[REDACTED]", ""}, // '@' in the query is ambiguous: fails closed (FR-009)
	{"http://h/items/{id}?k={k}", "http://h/items/{id}", ""},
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
		want := c.want
		if c.url != "" {
			want = c.url
		}
		r := NewRedactor()
		if got := r.URL(c.in); got != want {
			t.Errorf("URL(%q) = %q, want %q", c.in, got, want)
		}
		if (c.in != want) != (r.Counts().URLsStripped == 1) {
			t.Errorf("URL(%q) count = %d", c.in, r.Counts().URLsStripped)
		}
	}
}

// Round 4: the query rule leaves no parameter text, whatever separators it holds.
func TestRedactorQueryLeaks(t *testing.T) {
	cases := []struct{ in, url, excerpt string }{
		{"https://api.example.com/x?fields=a,b&api_key=SECRET", "https://api.example.com/x", "https://api.example.com/x"},
		{"https://h/x?ids=1,2,3&sig=SECRET#f", "https://h/x", "https://h/x"}, // round 5: query deletes to the token end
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
	// The embedded "://" puts a '/' before the '@': ambiguous, fails closed (FR-009).
	if got := NewRedactor().URL("http://u:p://x@host/v"); got != "[REDACTED]" {
		t.Errorf("URL embedded scheme = %q", got)
	}
	if got := NewRedactor().Excerpt("http://u:p://x@host/v"); got != "[REDACTED]" {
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
		"http://a/x,http://u:p@b/y":         "[REDACTED]", // ambiguous '@' fails closed (FR-009)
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

// Round 5 gaps A (fragments) and B (relative and scheme-less queries in Excerpt).
var round5Leaks = []struct {
	in, url, excerpt string
	userinfo         bool // a wrapper's opening quote goes with the userinfo, so wrappers are checked for leaks only
}{
	{in: "https://app/cb#access_token=SECRET", url: "https://app/cb", excerpt: "https://app/cb"},
	{in: "https://app.example.com/?v=2#/callback?code=SECRET", url: "https://app.example.com/", excerpt: "https://app.example.com/"},
	{in: `http.Get(base + "/orders?api_key=SECRET")`, url: `http.Get(base + "/orders`, excerpt: `http.Get(base + "/orders")`},
	{in: `GetAsync("/api/login?next=https://app/&api_key=SECRET")`, url: `GetAsync("/api/login`, excerpt: `GetAsync("/api/login")`},
	{in: "db.internal/x?token=S", url: "db.internal/x", excerpt: "db.internal/x"},
	{in: "//h/x?token=S", url: "//h/x", excerpt: "//h/x"},
	// '?' before the cut '@': ambiguous, fails closed (FR-009).
	{in: "admin:pa?ss@db.internal/x?token=S", url: "[REDACTED]", excerpt: "[REDACTED]", userinfo: true},
	{in: `https:\/\/u:pw@h\/x?token=S`, url: `h\/x`, excerpt: `h\/x`, userinfo: true},
}

func leaksRound5(s string) bool {
	for _, bad := range []string{"SECRET", "code=", "access_token=", "api_key=", "token=", "=S", "admin", "pw@", "pa?ss"} {
		if strings.Contains(s, bad) {
			return true
		}
	}
	return false
}

func TestRedactorRound5Leaks(t *testing.T) {
	for _, c := range round5Leaks {
		r := NewRedactor()
		if got := r.URL(c.in); got != c.url || leaksRound5(got) || r.Counts().URLsStripped != 1 {
			t.Errorf("URL(%q) = %q (%+v), want %q", c.in, got, r.Counts(), c.url)
		}
		for _, w := range []string{"%s", "'%s'", `"%s"`, "[%s]", "(%s)", `get("%s")`, "x = '%s',"} {
			in := strings.Replace(w, "%s", c.in, 1)
			want := strings.Replace(w, "%s", c.excerpt, 1)
			got := NewRedactor().Excerpt(in)
			if leaksRound5(got) || (!c.userinfo && got != want) {
				t.Errorf("Excerpt(%q) = %q, want %q", in, got, want)
			}
		}
	}
}

func TestRedactorInterpolationKeepsPath(t *testing.T) {
	cases := map[string]string{
		`f"{base}/items?id={item_id}"`:       `f"{base}/items"`,
		`$"{b}/x?id={id}"`:                   `$"{b}/x"`,
		`"%s/orders?id=%d"`:                  `"%s/orders"`,
		`url = f"{base}/items?id={item_id}"`: `url = f"{base}/items"`,
		`fmt.Sprintf("%s/orders?id=%d", b)`:  `fmt.Sprintf("%s/orders", b)`,
	}
	for in, want := range cases {
		r := NewRedactor()
		if got := r.Excerpt(in); got != want || r.Counts().URLsStripped != 1 {
			t.Errorf("Excerpt(%q) = %q (%+v), want %q", in, got, r.Counts(), want)
		}
	}
}

func TestRedactorQueryShapedMustNotChange(t *testing.T) {
	for _, in := range []string{
		"x?.Foo()", "var n = x?.Foo();", "a ? b : c", "x ?? y", "cond?a:b", "#include <stdio.h>",
		"# comment", "color: \"#fff\"", `get("/items/{id}")`, "http://catalog-api/items/{id}",
		"ops@example.com", "mail ops@example.com",
	} {
		r := NewRedactor()
		if got := r.Excerpt(in); got != in || r.Counts() != (RedactionCounts{}) {
			t.Errorf("Excerpt(%q) = %q (%+v)", in, got, r.Counts())
		}
	}
}

func TestRedactorFragments(t *testing.T) {
	r := NewRedactor()
	if got := r.URL("https://h/x#frag"); got != "https://h/x" || r.Counts().URLsStripped != 1 {
		t.Errorf("URL fragment = %q (%+v)", got, r.Counts())
	}
	// Excerpt drops a fragment after "://" too (strips more than the query-shaped rule).
	if got := NewRedactor().Excerpt(`get("https://h/x#SECRET")`); got != `get("https://h/x")` {
		t.Errorf("Excerpt fragment = %q", got)
	}
	if got := NewRedactor().Excerpt(`nav("/app#access_token=SECRET&x=1")`); got != `nav("/app")` {
		t.Errorf("Excerpt relative fragment = %q", got)
	}
}

func TestRedactorIdempotent(t *testing.T) {
	var ins []string
	for _, c := range oneRule {
		ins = append(ins, c.in)
	}
	for _, c := range round5Leaks {
		ins = append(ins, c.in, `get("`+c.in+`")`)
	}
	ins = append(ins, schemelessPasswords...)
	ins = append(ins,
		"https://h/x?ids=1,2,3&sig=SECRET#f", "['https://a/x?k=SECRET','https://b/y']",
		`f"{base}/items?id={item_id}"`, "x?.Foo() Bearer abc.def", "-----BEGIN PRIVATE KEY-----\nabc",
		`k = "`+strings.Repeat("a1b2c3d4", 5)+`"`, `["admin:pw@db","http://x"]`, "x?a=b?c=d#e=f",
		strings.Repeat("a ", 40000)+"http://u:p@h/x?k=1",
	)
	for _, in := range ins {
		if once := NewRedactor().Excerpt(in); NewRedactor().Excerpt(once) != once {
			t.Errorf("Excerpt not idempotent on %q: %q -> %q", in, once, NewRedactor().Excerpt(once))
		}
		if once := NewRedactor().URL(in); NewRedactor().URL(once) != once {
			t.Errorf("URL not idempotent on %q: %q -> %q", in, once, NewRedactor().URL(once))
		}
	}
}

func TestRedactorQueryShapedLinearTime(t *testing.T) {
	const mb = 1 << 20
	// The ruling's adversarial inputs, through the whole URL and Excerpt.
	for name, in := range map[string]string{
		"?a=": strings.Repeat("?a=", mb/3),
		"#a=": strings.Repeat("#a=", mb/3),
	} {
		for _, f := range []struct {
			kind string
			fn   func(string) string
		}{{"URL", NewRedactor().URL}, {"Excerpt", NewRedactor().Excerpt}} {
			start := time.Now()
			out := f.fn(in)
			d := time.Since(start)
			t.Logf("%s(%q x N, %d bytes) took %v", f.kind, name, len(in), d)
			if d > 100*time.Millisecond {
				t.Errorf("%s(%q x N) took %v", f.kind, name, d)
			}
			if out != "" {
				t.Errorf("%s(%q x N) kept %d bytes", f.kind, name, len(out))
			}
		}
	}
	// Near-miss shapes the query-shaped scan must not rescan. Timed on the
	// token rule alone: the rest of Excerpt is the unchanged mask regexps,
	// which -race slows past 100 ms on 1 MB of kept text. The bound is generous
	// for -race and slow CI (tens of ms here); a rescan would take seconds.
	for name, in := range map[string]string{
		"?a= ":  strings.Repeat("?a= ", mb/4),
		"#a ":   strings.Repeat("#a ", mb/3),
		"?a":    strings.Repeat("?a", mb/2),
		"?.":    strings.Repeat("?.", mb/2),
		"?a.":   strings.Repeat("?a.", mb/3),
		"url?a": strings.Repeat("http://h/?a=#", mb/13),
	} {
		start := time.Now()
		out, _, _ := stripTokens(in)
		d := time.Since(start)
		t.Logf("stripTokens(%q x N, %d bytes) took %v", name, len(in), d)
		if d > 500*time.Millisecond {
			t.Errorf("stripTokens(%q x N) took %v", name, d)
		}
		if strings.Contains(out, "a=") {
			t.Errorf("stripTokens(%q x N) kept a query", name)
		}
	}
}

// Ruling item 1: an '@' after the first '/', '?' or '#' that follows "://"
// makes the host ambiguous. URL() returns "[REDACTED]" (one strip); Excerpt
// replaces the whole token with "[REDACTED]" plus the give-back (one excerpt
// redaction, no strip). Nothing after the '@' survives.
var ambiguousAtShapes = []string{
	"http://u:p#ss@h/x?e=a@WXYZ",
	"https://h/x;sig=ab@cd?q=1",
	"http://h/x?email=a@corp.com",
	"http://user:pa/ss@host/v1",
	"http://user:pa?ss@host/v1",
	"http://user:pa#ss@host/v1",
	"amqp://u:p@ss#w0rd@mq:5672/",
	"http://a/x,http://u:p@b/y",
}

func TestRedactorAmbiguousAt(t *testing.T) {
	leaks := []string{"WXYZ", "cd", "corp.com", "host", "mq", "b/y", "ss", "sig", "email"}
	for _, in := range ambiguousAtShapes {
		r := NewRedactor()
		if got := r.URL(in); got != "[REDACTED]" || r.Counts() != (RedactionCounts{URLsStripped: 1}) {
			t.Errorf("URL(%q) = %q (%+v), want [REDACTED] and one strip", in, got, r.Counts())
		}
		for _, w := range []string{"%s", "'%s'", `"%s"`, "[%s]", "(%s)", `get("%s")`, "x = '%s',"} {
			tok := strings.Replace(w, "%s", in, 1)
			if strings.HasPrefix(tok, "x = ") {
				tok = tok[len("x = "):]
			}
			want := strings.Replace(w, "%s", in, 1)
			want = want[:len(want)-len(tok)] + "[REDACTED]" + giveBack(tok)
			r := NewRedactor()
			got := r.Excerpt(strings.Replace(w, "%s", in, 1))
			if got != want || r.Counts() != (RedactionCounts{ExcerptRedactions: 1}) {
				t.Errorf("Excerpt(%q) = %q (%+v), want %q and one excerpt redaction", tok, got, r.Counts(), want)
			}
			for _, bad := range leaks {
				if strings.Contains(got, bad) {
					t.Errorf("Excerpt(%q) = %q leaks %q", tok, got, bad)
				}
			}
		}
	}
	// Exact give-back on the common wrappers.
	for in, want := range map[string]string{
		`get("http://h/x?email=a@corp.com")`:         `[REDACTED]"`,
		`x = 'http://h/x?email=a@corp.com', y`:       `x = [REDACTED]', y`,
		`call(http://u:p#ss@h/x?e=a@WXYZ) next`:      `[REDACTED] next`,
		"a http://h/x?email=a@corp.com b http://h/y": "a [REDACTED] b http://h/y",
	} {
		if got := NewRedactor().Excerpt(in); got != want {
			t.Errorf("Excerpt(%q) = %q, want %q", in, got, want)
		}
	}
}

// Userinfo whose '@'s all precede the first '/', '?' or '#' keeps today's rule.
func TestRedactorUnambiguousAtKept(t *testing.T) {
	for in, want := range map[string]string{
		"http://u:p@h/x":                 "http://h/x",
		"redis://:p@ss@cache:6379/0":     "redis://cache:6379/0",
		"https://ghp_x@github.com/o/r":   "https://github.com/o/r",
		"postgres://u:pw@db/x?sslmode=a": "postgres://db/x",
	} {
		r := NewRedactor()
		if got := r.URL(in); got != want || r.Counts() != (RedactionCounts{URLsStripped: 1}) {
			t.Errorf("URL(%q) = %q (%+v), want %q", in, got, r.Counts(), want)
		}
		r = NewRedactor()
		if got := r.Excerpt(in); got != want || r.Counts() != (RedactionCounts{URLsStripped: 1}) {
			t.Errorf("Excerpt(%q) = %q (%+v), want %q", in, got, r.Counts(), want)
		}
	}
}

func TestRedactorAmbiguousAtIdempotent(t *testing.T) {
	for _, in := range ambiguousAtShapes {
		for _, s := range []string{in, `get("` + in + `")`, "[" + in + "]"} {
			once := NewRedactor().Excerpt(s)
			r := NewRedactor()
			if twice := r.Excerpt(once); twice != once || r.Counts() != (RedactionCounts{}) {
				t.Errorf("Excerpt not idempotent on %q: %q -> %q (%+v)", s, once, twice, r.Counts())
			}
			if once := NewRedactor().URL(s); NewRedactor().URL(once) != once {
				t.Errorf("URL not idempotent on %q", s)
			}
		}
	}
}

func TestRedactorAmbiguousAtLinearTime(t *testing.T) {
	const mb = 1 << 20
	for name, in := range map[string]string{
		"one token /@":  "http://h" + strings.Repeat("/@", mb/2),
		"one token @/":  "http://h/" + strings.Repeat("@/", mb/2),
		"scheme /@ run": strings.Repeat("http://a/@", mb/10),
	} {
		for _, f := range []struct {
			kind string
			fn   func(string) string
		}{{"URL", NewRedactor().URL}, {"Excerpt", NewRedactor().Excerpt}} {
			start := time.Now()
			out := f.fn(in)
			d := time.Since(start)
			t.Logf("%s(%s, %d bytes) took %v", f.kind, name, len(in), d)
			// Generous for -race and slow CI; a rescan per '@' would take minutes.
			if d > time.Second {
				t.Errorf("%s(%s) took %v", f.kind, name, d)
			}
			if strings.Contains(out, "@") {
				t.Errorf("%s(%s) kept an '@'", f.kind, name)
			}
		}
	}
	// Many ambiguous tokens, timed on the token rule alone: the rest of Excerpt
	// is the unchanged mask regexps, which -race slows near a second on 1 MB of
	// output whatever the tokens hold.
	in := strings.Repeat("http://h/@ ", mb/11)
	start := time.Now()
	out, n, amb := stripTokens(in)
	d := time.Since(start)
	t.Logf("stripTokens(http://h/@ x N, %d bytes) took %v", len(in), d)
	if d > 500*time.Millisecond {
		t.Errorf("stripTokens(http://h/@ x N) took %v", d)
	}
	if strings.Contains(out, "@") || n != 0 || amb != mb/11 {
		t.Errorf("stripTokens(http://h/@ x N): kept '@' %v, strips %d, ambiguous %d", strings.Contains(out, "@"), n, amb)
	}
}

// Fix round 1: whenever the userinfo rule would cut at an '@' (scheme-less
// with a ':' before it, before "://", or after it) and a '?' or '#' precedes
// that '@', the '@' may sit in a query: the value or token fails closed like
// ambiguousAt. Before this, the cut removed the '?' and the query survived.
var queryBeforeCutShapes = []string{
	"h:1/cb?e=a@b&token=SECRET",
	"localhost:8080/cb?email=a@corp.com&api_key=SECRET&next=http://x/",
	"//u:p@h/x?e=a@WXYZ",
	"/login?next=x&user=a:b@evil",
	"http:/h/x?e=a@b",
	`http:\\u:p@h/x?e=a@b`,
	"api:8080/v1/users?email=a@corp.com",
	"u:p@h?next=http://x/y?t=a@b",
	"admin:pa#ss@db.internal",
}

func TestRedactorQueryBeforeCutAt(t *testing.T) {
	leaks := []string{"SECRET", "token", "api_key", "corp.com", "WXYZ", "evil", "user", "email", "next", "pa#ss"}
	for _, in := range queryBeforeCutShapes {
		r := NewRedactor()
		if got := r.URL(in); got != "[REDACTED]" || r.Counts() != (RedactionCounts{URLsStripped: 1}) {
			t.Errorf("URL(%q) = %q (%+v), want [REDACTED] and one strip", in, got, r.Counts())
		}
		for _, w := range []string{"%s", "'%s'", `"%s"`, "[%s]", "(%s)", `get("%s")`} {
			tok := strings.Replace(w, "%s", in, 1)
			r := NewRedactor()
			got := r.Excerpt(tok)
			if want := "[REDACTED]" + giveBack(tok); got != want || r.Counts() != (RedactionCounts{ExcerptRedactions: 1}) {
				t.Errorf("Excerpt(%q) = %q (%+v), want %q and one excerpt redaction", tok, got, r.Counts(), want)
			}
			for _, bad := range leaks {
				if strings.Contains(got, bad) {
					t.Errorf("Excerpt(%q) = %q leaks %q", tok, got, bad)
				}
			}
		}
		if once := NewRedactor().Excerpt(in); NewRedactor().Excerpt(once) != once {
			t.Errorf("Excerpt not idempotent on %q", in)
		}
	}
	// No cut, no change: '?' or '#' before an '@' that the userinfo rule keeps.
	for _, in := range []string{
		`user?.Name+"@"+d`, `x = user?.Email ?? "ops@example.com";`, "h/x#a@b", "ops@example.com",
	} {
		r := NewRedactor()
		if got := r.Excerpt(in); got != in || r.Counts() != (RedactionCounts{}) {
			t.Errorf("Excerpt(%q) = %q (%+v), want unchanged", in, got, r.Counts())
		}
	}
	// A '?' after the cut '@' is an ordinary query: today's rule.
	if got := NewRedactor().URL("mailto:a@b.com?subject=hi&body=SECRET"); got != "b.com" {
		t.Errorf("URL(mailto) = %q", got)
	}
}

func TestRedactorQueryBeforeCutAtLinearTime(t *testing.T) {
	const mb = 1 << 20
	for name, in := range map[string]string{
		"a:?@": "a:" + strings.Repeat("?@", mb/2),
		"?a:@": strings.Repeat("?a:@", mb/4),
	} {
		for _, f := range []struct {
			kind string
			fn   func(string) string
		}{{"URL", NewRedactor().URL}, {"Excerpt", NewRedactor().Excerpt}} {
			start := time.Now()
			out := f.fn(in)
			d := time.Since(start)
			t.Logf("%s(%s, %d bytes) took %v", f.kind, name, len(in), d)
			if d > time.Second {
				t.Errorf("%s(%s) took %v", f.kind, name, d)
			}
			if out != "[REDACTED]" {
				t.Errorf("%s(%s) = %d bytes, want [REDACTED]", f.kind, name, len(out))
			}
		}
	}
}

// U9b ruling: a quoted string literal is one Excerpt token, so whitespace
// (any Unicode space) inside '…', "…" or `…` does not end a query cut or hide
// userinfo. Quote state resets at every line break; \' and \" do not close.
func TestRedactorQuotedLiteralOneToken(t *testing.T) {
	const nbsp = " "
	cases := map[string]string{
		`get("http://h/x?a=1 &token=SECRET")`:            `get("http://h/x")`,
		`get("http://h/x?a=1` + nbsp + `&token=SECRET")`: `get("http://h/x")`,
		`get("http://h/x?a=1 token=SECRET")`:             `get("http://h/x")`,
		`get("http://h/x?a=1` + nbsp + `?token=SECRET")`: `get("http://h/x")`,
		`get('http://h/x?a=1 &token=SECRET')`:            `get('http://h/x')`,
		"get(`http://h/x?a=1 &token=SECRET`)":            "get(`http://h/x`)",
		`get("http://u:p w@h/x")`:                        `get("http://h/x")`,
		`get("http://u:p` + nbsp + `w@h/x")`:             `get("http://h/x")`,
		`x = f"http://h/x?a={a} &token=SECRET"`:          `x = f"http://h/x"`,
		`get("http://h/x?a=\" b&token=SECRET")`:          `get("http://h/x")`, // \" does not close
		`get('http://h/x?a=\' b&token=SECRET')`:          `get('http://h/x')`,
		`a("http://h/x?q=1 b c`:                          `a("http://h/x`, // unclosed: merges the rest of the line
		"x = 'it\ny = \"http://h/x?a=1 z\"":              "x = 'it\ny = \"http://h/x\"",
		`k("http://h/x?a=1 b") + c d`:                    `k("http://h/x") + c d`,
		// A run of three identical quotes is one opener, closed by three.
		`u = """http://h/x?a=1 &token=SECRET"""`:      `u = """http://h/x"""`,
		`u = f'''http://h/x?a={a} &token=SECRET'''`:   `u = f'''http://h/x'''`,
		`var s = """http://h/x?a=1 &token=SECRET""";`: `var s = """http://h/x""";`,
	}
	for in, want := range cases {
		r := NewRedactor()
		got := r.Excerpt(in)
		if got != want || r.Counts() != (RedactionCounts{URLsStripped: 1}) {
			t.Errorf("Excerpt(%q) = %q (%+v), want %q and one strip", in, got, r.Counts(), want)
		}
		if strings.Contains(got, "SECRET") || strings.Contains(got, "u:p") {
			t.Errorf("Excerpt(%q) = %q leaks", in, got)
		}
	}
	// Outside a literal whitespace still splits; an apostrophe inside a word
	// opens nothing.
	for in, want := range map[string]string{
		"http://h/x?a=1 b":                  "http://h/x b",
		"// don't use http://h/x?a=1 here":  "// don't use http://h/x here",
		`log.info("user?:" + u + "@" + h)`:  `log.info("user?:" + u + "@" + h)`,
		`fmt.Sprintf("%s/orders?id=%d", b)`: `fmt.Sprintf("%s/orders", b)`,
		`s := "a b" + "c d"`:                `s := "a b" + "c d"`,
	} {
		if got := NewRedactor().Excerpt(in); got != want {
			t.Errorf("Excerpt(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactorQuotedLiteralIdempotent(t *testing.T) {
	for _, in := range []string{
		`get("http://h/x?a=1 &token=SECRET") + "c d"`,
		`"http://h/x?e=a@b" "http://g/y" "mail ops@example.com"`,
		`a("u:p w@h/") + b("http://x/y") + c("z@w")`,
		`x := "admin:pw@b" + "c d" + "http://u:p@h/y"`,
		`h := "admin:pw@db" ; t := "x y"`,
		`["http://h/x?e=a@b", 'c d', "http://u:p@g/z"]`,
		"a(\"http://h/x?q=1 b c\nd = 'e f' \"g\"",
		`get("http://u:p w@h/x?e=a@b") "x" 'y z'`,
		`"-----BEGIN PRIVATE KEY-----` + "\nabc\n" + `-----END PRIVATE KEY-----" + "a b"`,
	} {
		once := NewRedactor().Excerpt(in)
		r := NewRedactor()
		if twice := r.Excerpt(once); twice != once || r.Counts() != (RedactionCounts{}) {
			t.Errorf("Excerpt not idempotent on %q: %q -> %q (%+v)", in, once, twice, r.Counts())
		}
	}
}

func TestRedactorQuotedLiteralLinearTime(t *testing.T) {
	const mb = 1 << 20
	for name, in := range map[string]string{
		"quoted literals":     strings.Repeat(`get("http://h/x?a=1 &t=S") `, mb/28),
		"unclosed quote/line": strings.Repeat("a \"http://h/x?q=1 b c\n", mb/22),
		"one long literal":    `"` + strings.Repeat("a ", mb/2) + `"`,
		"escapes":             `"` + strings.Repeat(`\" `, mb/3),
		"quote runs":          strings.Repeat(`(" `, mb/3),
		"triple quotes":       strings.Repeat(`"""a `, mb/5),
		"unclosed triple":     `"""` + strings.Repeat("a ", mb/2),
	} {
		start := time.Now()
		out, _, _ := stripTokens(in)
		d := time.Since(start)
		t.Logf("stripTokens(%s, %d bytes) took %v", name, len(in), d)
		if d > 500*time.Millisecond {
			t.Errorf("stripTokens(%s) took %v", name, d)
		}
		if strings.Contains(out, "t=S") || strings.Contains(out, "q=1") {
			t.Errorf("stripTokens(%s) kept a query", name)
		}
	}
	// Password-dense input: one mask every 15 to 32 bytes, each a regexp
	// submatch. About 50 ms without -race; -race instruments the regexp
	// engine and slows it near a second, so the bound here is 2 s.
	for name, in := range map[string]string{
		"password literals":  strings.Repeat(`c("Server=h;Password=p@ss w;x") `, mb/32),
		"password key = val": strings.Repeat(`password = "x" `, mb/15),
	} {
		start := time.Now()
		out, _, red := stripTokens(in)
		d := time.Since(start)
		t.Logf("stripTokens(%s, %d bytes) took %v", name, len(in), d)
		if d > 2*time.Second {
			t.Errorf("stripTokens(%s) took %v", name, d)
		}
		if strings.Contains(out, "p@ss") || strings.Contains(out, `"x"`) || red == 0 {
			t.Errorf("stripTokens(%s) kept a password (%d masked)", name, red)
		}
	}
}

// U9b: connection-string passwords are masked in excerpts, before the
// userinfo rule can cut inside them.
func TestRedactorConnectionStringPassword(t *testing.T) {
	cases := map[string]string{
		`Server=h;Password=x@y?z`:                         `Server=h;Password=[REDACTED]`,
		`c := "Server=tcp:db,1433;Password=p@ssw0rd;x=1"`: `c := "Server=tcp:db,1433;Password=[REDACTED];x=1"`,
		`dsn = "Host=h;PWD = s3cret"`:                     `dsn = "Host=h;PWD=[REDACTED]"`,
		`u = 'host=h pw=abc'`:                             `u = 'host=h pw=[REDACTED]'`,
		"DB_PASSWORD=s3cret":                              "DB_PASSWORD=[REDACTED]",
		"db_pwd=s3cret":                                   "db_pwd=[REDACTED]",
		"Password=[x]s3cret":                              "Password=[REDACTED]", // only exactly [REDACTED] is skipped
		// A quoted value keeps its delimiters; only its content goes.
		`c = "Server=h;Password='s3cret'"`:   `c = "Server=h;Password='[REDACTED]'"`,
		`c = "Server=h;Password=\"s3cret\""`: `c = "Server=h;Password=\"[REDACTED]\""`,
		`connect(Password="s3cret", Host=h)`: `connect(Password="[REDACTED]", Host=h)`,
		`connect(password="p\"w0rd")`:        `connect(password="[REDACTED]")`, // escapes honoured
		// key = value across tokens outside a literal.
		`password = "s3cret"`: `password = "[REDACTED]"`,
		`PWD = s3cret`:        `PWD = [REDACTED]`,
		`PWD= s3cret;`:        `PWD= [REDACTED];`,
		`PWD =s3cret`:         `PWD =[REDACTED]`,
	}
	for in, want := range cases {
		r := NewRedactor()
		got := r.Excerpt(in)
		if got != want || r.Counts() != (RedactionCounts{ExcerptRedactions: 1}) {
			t.Errorf("Excerpt(%q) = %q (%+v), want %q and one excerpt redaction", in, got, r.Counts(), want)
		}
		for _, bad := range []string{"x@y", "y?z", "ssw0rd", "s3cret", "abc", "w0rd", "[x]"} {
			if strings.Contains(got, bad) {
				t.Errorf("Excerpt(%q) = %q leaks %q", in, got, bad)
			}
		}
		r = NewRedactor()
		if twice := r.Excerpt(got); twice != got || r.Counts() != (RedactionCounts{}) {
			t.Errorf("second pass on %q: %q (%+v), want unchanged and nothing counted", got, twice, r.Counts())
		}
	}
	for _, in := range []string{
		"pwd := os.Getwd()", "password_hint = form.hint", "if password == confirm {",
		`password := r.FormValue("password")`, "oldpwd=x", "passwords = load()",
		"Password=[REDACTED]", `Password="[REDACTED]"`, `Password='[REDACTED]'`, `x = "Password=\"[REDACTED]\""`,
	} {
		r := NewRedactor()
		if got := r.Excerpt(in); got != in || r.Counts() != (RedactionCounts{}) {
			t.Errorf("Excerpt(%q) = %q (%+v), want unchanged", in, got, r.Counts())
		}
	}
}

// U9b round 3: the password mask never moves or removes a quote, so it cannot
// re-pair the literals after it and bring back a whitespace query leak.
func TestRedactorPasswordMaskKeepsLiterals(t *testing.T) {
	for _, in := range []string{
		`x = "Password=\"abc" + "http://h/x?a=1 &token=SECRET"`,
		`var cs = "Server=h;Password=\"" + pw + "\";"; var u = "http://h/x?a=1 &token=SECRET";`,
		`cs = "Server=h;Password='" + pw + "';" + "http://h/x?a=1 &token=SECRET"`,
		`cs = "Server=h;Password=\"" + pw + "\"; Url=http://h/x?a=1 &token=SECRET"`,
		`cs = "Server=h;Password="+pw+";Url="+"http://h/x?a=1 &token=SECRET"`,
		`cs = "Password=" + "http://h/x?a=1 &token=SECRET"`,
		`cs = "Password=\"s3cret\"" + "http://h/x?a=1 &token=SECRET"`,
	} {
		got := NewRedactor().Excerpt(in)
		for _, bad := range []string{"SECRET", "token=", "a=1"} {
			if strings.Contains(got, bad) {
				t.Errorf("Excerpt(%q) = %q leaks %q", in, got, bad)
			}
		}
		r := NewRedactor()
		if twice := r.Excerpt(got); twice != got || r.Counts() != (RedactionCounts{}) {
			t.Errorf("second pass on %q: %q (%+v)", got, twice, r.Counts())
		}
	}
}

// U9b round 2 ruling (a): a quoted literal whose content starts with '?', '&'
// or ';' and a query-shaped name and '=' is query text on its own (string
// concatenation, implicit concatenation): its content goes, one strip per token.
func TestRedactorQueryLiteral(t *testing.T) {
	cases := []struct {
		in, want string
		strips   int
	}{
		{`u := base + "?a=1" + "&api_key=SECRET"`, `u := base + "" + ""`, 2},
		{`url = ("http://h/x?a=1" "&token=SECRET")`, `url = ("http://h/x" "")`, 2},
		{"url = (\"http://h/x?a=1\"\n       \"&token=SECRET\")", "url = (\"http://h/x\"\n       \"\")", 2},
		{`q = ';token=SECRET' + 'x'`, `q = '' + 'x'`, 1},
		{"q = `&k[0]=SECRET`", "q = ``", 1},
		{`f("&token=SECRET")`, `f("")`, 1},
		{`u = "&token=SECRET`, `u = "`, 1}, // unclosed: its content runs to the line end
	}
	for _, c := range cases {
		r := NewRedactor()
		got := r.Excerpt(c.in)
		if got != c.want || r.Counts() != (RedactionCounts{URLsStripped: c.strips}) {
			t.Errorf("Excerpt(%q) = %q (%+v), want %q and %d strips", c.in, got, r.Counts(), c.want, c.strips)
		}
		r = NewRedactor()
		if twice := r.Excerpt(got); twice != got || r.Counts() != (RedactionCounts{}) {
			t.Errorf("second pass on %q: %q (%+v)", got, twice, r.Counts())
		}
	}
	for _, in := range []string{
		`"&"`, `";"`, `"; "`, `"?"`, `"a&b=c"`, `strings.Join(xs, "; ")`, `x = "&&"`, `s = "& b=c"`,
	} {
		r := NewRedactor()
		if got := r.Excerpt(in); got != in || r.Counts() != (RedactionCounts{}) {
			t.Errorf("Excerpt(%q) = %q (%+v), want unchanged", in, got, r.Counts())
		}
	}
}

// U9b round 4 ruling: a password value that no quoted or bare form covers
// fails closed up to the next ';', whitespace or the token end; every quote
// (and the backslashes escaping it) stays, so the literals around it pair as
// before and a URL later on the line is still stripped.
func TestRedactorPasswordFailsClosed(t *testing.T) {
	cases := map[string]string{
		`x = "Password=\"p\\\"w0rd\""`: `x = "Password=\"[REDACTED]\""`,
		`x = 'Password=\'p\\\'w0rd\''`: `x = 'Password=\'[REDACTED]\''`,
		`Password='p\'w0rd'`:           `Password='[REDACTED]'`,
		"Password=`s3cret`":            "Password=`[REDACTED]`",
		`x = "Password=\"abc" + "y"`:   `x = "Password=\"[REDACTED]" + "y"`,
		`Password="abc`:                `Password="[REDACTED]`,
		`Password=ab"c;x`:              `Password=[REDACTED]"[REDACTED];x`,
		`connect(password=a\"bc, h)`:   `connect(password=[REDACTED]\"[REDACTED] h)`,
		`pw = "abc`:                    `pw = "[REDACTED]`,
	}
	for in, want := range cases {
		r := NewRedactor()
		got := r.Excerpt(in)
		if got != want || r.Counts() != (RedactionCounts{ExcerptRedactions: 1}) {
			t.Errorf("Excerpt(%q) = %q (%+v), want %q and one excerpt redaction", in, got, r.Counts(), want)
		}
		for _, bad := range []string{"w0rd", "s3cret", "abc", "bc"} {
			if strings.Contains(got, bad) {
				t.Errorf("Excerpt(%q) = %q leaks %q", in, got, bad)
			}
		}
		r = NewRedactor()
		if twice := r.Excerpt(got); twice != got || r.Counts() != (RedactionCounts{}) {
			t.Errorf("second pass on %q: %q (%+v)", got, twice, r.Counts())
		}
	}
	// The URL after a malformed value on the same line is still stripped.
	got := NewRedactor().Excerpt(`x = "Password=\"abc" + "http://h/x?a=1 &token=SECRET"`)
	if got != `x = "Password=\"[REDACTED]" + "http://h/x"` {
		t.Errorf("malformed value then URL = %q", got)
	}
}

// U9b round 4 follow-ons from the reviewer's fuzz: query text uncovered by the
// userinfo cut is emptied in the same pass, and the look-back sees the
// previous token's result too, so a second pass changes and counts nothing.
func TestRedactorRound4FuzzShapes(t *testing.T) {
	for _, in := range []string{
		`'u:p@"&token=S?a=1`,
		`'u:p@"&token=S` + "`" + `"""`,
		`+PW?a=1 = )`,
		"\"[REDACTED]((&=u:p@`&token=S[\n&token=S",
		"@\n\\\"\"[;\"u:p@`&token=S ",
	} {
		once := NewRedactor().Excerpt(in)
		r := NewRedactor()
		if twice := r.Excerpt(once); twice != once || r.Counts() != (RedactionCounts{}) {
			t.Errorf("Excerpt not idempotent on %q: %q -> %q (%+v)", in, once, twice, r.Counts())
		}
		// Only the first line: a bare `&token=S` starting a line is no query.
		if first, _, _ := strings.Cut(once, "\n"); strings.Contains(first, "token=S") {
			t.Errorf("Excerpt(%q) = %q keeps a query", in, once)
		}
	}
}

// fuzzPlanted finds a planted password in a fuzz input: a key (password, pwd
// or pw, no letter or digit before it), spaces, "=", spaces, an optional
// opening \", \', ", ' or backtick, then a unique marker ZQ<n>Q. The R6
// out-of-scope shapes plant nothing: a key after a letter or digit (oldpwd=x)
// fails the first group, a ':'-style key has no "=", and a value in a separate
// literal or after a space inside quotes does not start with the marker.
var fuzzPlanted = regexp.MustCompile("(?i)(?:^|[^a-z0-9])(?:password|pwd|pw)[ \\t]*=[ \\t]*(?:\\\\?[\"'`])?(ZQ[0-9]+Q)")

// TestRedactorFuzz runs seeded random fragment strings through Excerpt. Each
// "V" fragment becomes a unique marker; every marker planted as a password
// value must be gone from the output, and a second pass must change and
// count nothing.
func TestRedactorFuzz(t *testing.T) {
	frags := []string{"Password", "pwd", "PW", "pw=", "Password=\"", "_", "=", " = ", "\"", "'", "`", "\\",
		"\\\"", "\\'", " ", "\t", "\n", "x", "V", "V", "V", "[REDACTED]", "[", "]", ";", "http://", "h/x",
		"?a=1", "&token=S", "@", ":", "u:p@", "(", ")", "+", "#", "\"\"\"", "?", "&", ",",
		// A quoted value holding a space or ';' before another key, starting a
		// line so its quotes pair as written: every marker in it must go.
		"\nPassword=\"V V;w Password=\"V", "\nPassword=\"V;V Password=\"V", "\npw='V V;pwd='V",
		"\nPassword=\"V w\\Password=\"V", "\nx = \"Password=\\\"V V Pwd=\\\"V"}
	rng := rand.New(rand.NewPCG(1, 99))
	planted, leaked, bad := 0, 0, 0
	for it := 0; it < 8000 && bad < 10; it++ {
		var b strings.Builder
		var must []string // markers inside a line-starting quoted-value fragment
		m := 0
		for k := rng.IntN(16) + 1; k > 0; k-- {
			f := frags[rng.IntN(len(frags))]
			for strings.Contains(f, "V") {
				m++
				mark := "ZQ" + strconv.Itoa(m) + "Q"
				if strings.HasPrefix(f, "\n") {
					must = append(must, mark)
				}
				f = strings.Replace(f, "V", mark, 1)
			}
			b.WriteString(f)
		}
		in := b.String()
		once := NewRedactor().Excerpt(in)
		r := NewRedactor()
		if twice := r.Excerpt(once); twice != once || r.Counts() != (RedactionCounts{}) {
			t.Errorf("not idempotent: %q -> %q -> %q (%+v)", in, once, twice, r.Counts())
			bad++
		}
		marks := must
		for _, mm := range fuzzPlanted.FindAllStringSubmatch(in, -1) {
			if !slices.Contains(marks, mm[1]) {
				marks = append(marks, mm[1])
			}
		}
		for _, mark := range marks {
			planted++
			if strings.Contains(once, mark) {
				leaked++
				t.Errorf("planted password %s survived: %q -> %q", mark, in, once)
				bad++
			}
		}
	}
	t.Logf("planted %d, leaked %d", planted, leaked)
	if planted < 300 {
		t.Errorf("only %d passwords planted: the generator no longer exercises the mask", planted)
	}
}

// U9b round 5: a quoted value that holds another password key and "=" fails
// closed up to that key, which then gets its own turn, so the earlier value
// cannot close on the later key's opening quote.
func TestRedactorQuotedValueHoldingKey(t *testing.T) {
	cases := map[string]string{
		`Password="x;Password="s3cret`:     `Password="[REDACTED]Password="[REDACTED]`,
		`Password="x Password="s3cret"`:    `Password="[REDACTED]Password="[REDACTED]"`,
		`pw='a;pwd='s3cret'`:               `pw='[REDACTED]pwd='[REDACTED]'`,
		"Password=`x;pw=`s3cret`":          "Password=`[REDACTED]pw=`[REDACTED]`",
		`x = "Password=\"a;pw=\"s3cret\""`: `x = "Password=\"[REDACTED]pw=\"[REDACTED]\""`,
	}
	for in, want := range cases {
		r := NewRedactor()
		got := r.Excerpt(in)
		if got != want || r.Counts() != (RedactionCounts{ExcerptRedactions: 2}) {
			t.Errorf("Excerpt(%q) = %q (%+v), want %q and two excerpt redactions", in, got, r.Counts(), want)
		}
		r = NewRedactor()
		if twice := r.Excerpt(got); twice != got || r.Counts() != (RedactionCounts{}) {
			t.Errorf("second pass on %q: %q (%+v)", got, twice, r.Counts())
		}
	}
}

// U9b past-cap fix: a quoted value that holds another key is masked from its
// start up to that key, across whitespace and ';', so no tail of it survives.
func TestRedactorQuotedValueTailBeforeKey(t *testing.T) {
	cases := map[string]string{
		`Password="p;w Password="s3cret"`:         `Password="[REDACTED]Password="[REDACTED]"`,
		`Password="p w;Password="s3cret"`:         `Password="[REDACTED]Password="[REDACTED]"`,
		`Password="p;w\Password="s3cret"`:         `Password="[REDACTED]Password="[REDACTED]"`,
		`x = "Password=\"p w Pwd=\"s3cret\""`:     `x = "Password=\"[REDACTED]Pwd=\"[REDACTED]\""`,
		`x = "Password=\"p w \"Pwd=\"s3cret\"\""`: `x = "Password=\"[REDACTED]\"Pwd=\"[REDACTED]\"\""`,
	}
	for in, want := range cases {
		r := NewRedactor()
		got := r.Excerpt(in)
		if got != want || r.Counts() != (RedactionCounts{ExcerptRedactions: 2}) {
			t.Errorf("Excerpt(%q) = %q (%+v), want %q and two excerpt redactions", in, got, r.Counts(), want)
		}
		for _, bad := range []string{"p;w", "p w", ";w", " w", "w\\", "s3cret"} {
			if strings.Contains(got, bad) {
				t.Errorf("Excerpt(%q) = %q keeps %q", in, got, bad)
			}
		}
		r = NewRedactor()
		if twice := r.Excerpt(got); twice != got || r.Counts() != (RedactionCounts{}) {
			t.Errorf("second pass on %q: %q (%+v)", got, twice, r.Counts())
		}
	}
}

// A masked private key keeps its newlines, so excerpt line numbers after it
// stay right (evidence is scored by line).
func TestRedactorPrivateKeyKeepsLines(t *testing.T) {
	in := "def f():\n    k = \"\"\"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBg\nkgkqhkiG9w0B\n-----END PRIVATE KEY-----\"\"\"\n    return requests.get(URL)"
	r := NewRedactor()
	got := r.Excerpt(in)
	if strings.Count(got, "\n") != strings.Count(in, "\n") {
		t.Errorf("lines %d → %d:\n%s", strings.Count(in, "\n")+1, strings.Count(got, "\n")+1, got)
	}
	if strings.Contains(got, "MIIEvQ") || strings.Contains(got, "kgkqhk") || r.Counts().ExcerptRedactions != 1 {
		t.Errorf("got %q, %+v", got, r.Counts())
	}
	if lines := strings.Split(got, "\n"); len(lines) != 6 || lines[5] != "    return requests.get(URL)" {
		t.Errorf("lines %q, want the return line last of 6", lines)
	}
	if again := NewRedactor().Excerpt(got); again != got {
		t.Errorf("not idempotent: %q → %q", got, again)
	}
}
