package httpeval

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/gitenv"
)

func writeFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitRun(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@example.com", "-c", "user.name=t"}, args...)...)
	cmd.Env = append(gitenv.ScrubStrict(os.Environ()), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestReadConfig(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "config/app.yaml", "service:\n  name: storefront\n  base_url: http://catalog-api/v1\n  api_key: abc\n  hosts:\n    - billing-api\n")
	writeFile(t, root, "appsettings.json", "{\n  \"Services\": {\n    \"OrdersUrl\": \"http://orders:8080\"\n  },\n  \"ConnectionStrings\": {\n    \"Password\": \"x\"\n  }\n}\n")
	writeFile(t, root, "svc.toml", "[client]\nendpoint = \"http://invoices/api\"\ntoken = \"t\"\n")
	writeFile(t, root, "vendor/dep.yaml", "base_url: http://vendor-host\n")
	writeFile(t, root, ".env", "BASE_URL=http://env-host\n")
	writeFile(t, root, ".env.yaml", "base_url: http://envyaml-host\n")
	gitRun(t, root, "add", "-A")
	gitRun(t, root, "add", "-f", "vendor/dep.yaml", ".env", ".env.yaml")
	writeFile(t, root, "local.yaml", "base_url: http://local-host\n") // untracked

	vals, dropped, err := ReadConfig(context.Background(), "storefront", root, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ConfigValue{}
	for _, v := range vals {
		got[v.Key] = v
	}
	want := map[string]struct {
		file, value string
		line        int
	}{
		"service.base_url":   {"config/app.yaml", "http://catalog-api/v1", 3},
		"service.hosts[0]":   {"config/app.yaml", "billing-api", 6},
		"Services.OrdersUrl": {"appsettings.json", "http://orders:8080", 3},
		"client.endpoint":    {"svc.toml", "http://invoices/api", 2},
	}
	if len(got) != len(want) {
		t.Fatalf("values = %+v", vals)
	}
	for k, w := range want {
		v, ok := got[k]
		if !ok || v.File != w.file || v.Value != w.value || v.Line != w.line || v.Member != "storefront" {
			t.Errorf("%s = %+v, want %+v", k, v, w)
		}
	}
	if dropped != 3 {
		t.Errorf("dropped = %d, want 3 (api_key, Password, token)", dropped)
	}

	plain := t.TempDir()
	writeFile(t, plain, "a.yaml", "base_url: http://x\n")
	vals, dropped, err = ReadConfig(context.Background(), "m", plain, nil)
	if !errors.Is(err, ErrNotWorkTree) || len(vals) != 0 || dropped != 0 {
		t.Fatalf("non-git = %+v, %d, %v", vals, dropped, err)
	}
}

func readKeys(t *testing.T, root string) (map[string]ConfigValue, int) {
	t.Helper()
	vals, dropped, err := ReadConfig(context.Background(), "m", root, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ConfigValue{}
	for _, v := range vals {
		got[v.Key] = v
	}
	return got, dropped
}

func TestReadConfigSkipsSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "untracked-target.yaml", "a_url: http://secret-host\n")
	writeFile(t, outside, "o.yaml", "b_url: http://outside-host\n")
	if err := os.Symlink("untracked-target.yaml", filepath.Join(root, "link1.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "o.yaml"), filepath.Join(root, "link2.yaml")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "real.yaml", "real_url: http://real-host\n")
	gitRun(t, root, "add", "link1.yaml", "link2.yaml", "real.yaml")
	got, _ := readKeys(t, root)
	if len(got) != 1 || got["real_url"].File != "real.yaml" {
		t.Fatalf("got %+v", got)
	}
}

func TestReadConfigGitFailureIsWrapped(t *testing.T) {
	_, _, err := ReadConfig(context.Background(), "m", filepath.Join(t.TempDir(), "missing"), nil)
	if err == nil || errors.Is(err, ErrNotWorkTree) {
		t.Fatalf("err = %v, want a non-sentinel error", err)
	}
}

func TestReadConfigKeyAnchoringAndCredentialValues(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "a.yaml", "Database:\n  Host: \"Server=db;User Id=sa;Password=x\"\n  Name: plain\n  Ghost: http://ghost\n"+
		"svc:\n  OrdersUrl: http://orders\n  base_url: http://b\n  token_url: \"x\"\n"+
		"auth:\n  endpoint: \"Bearer abc.def-123 and eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig_-x\"\n"+
		"net:\n  address: \"https://u:pw@h/p?k=1\"\n  cs_host: \"Server=a;AccountKey=zzz\"\n  pw_host: \"Server=a;Passwd=b\"\n  db_host: \"admin:s3cret@db.internal\"\n")
	gitRun(t, root, "add", "-A")
	got, dropped := readKeys(t, root)
	for _, k := range []string{"svc.OrdersUrl", "svc.base_url", "auth.endpoint", "net.address"} {
		if _, ok := got[k]; !ok {
			t.Errorf("missing %s in %+v", k, got)
		}
	}
	for _, k := range []string{"Database.Host", "Database.Name", "Database.Ghost", "net.cs_host", "net.pw_host"} {
		if _, ok := got[k]; ok {
			t.Errorf("kept %s", k)
		}
	}
	// Database.Host, net.cs_host, net.pw_host (credential values) + svc.token_url (secret key).
	if dropped != 4 {
		t.Errorf("dropped = %d, want 4", dropped)
	}
	if v := got["auth.endpoint"].Value; v != "[REDACTED] and [REDACTED]" {
		t.Errorf("auth.endpoint = %q", v)
	}
	if v := got["net.db_host"].Value; v != "db.internal" {
		t.Errorf("net.db_host = %q", v)
	}
	if v := got["net.address"].Value; v != "https://h/p" {
		t.Errorf("net.address = %q", v)
	}
}

func TestReadConfigCommentedJSON(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "appsettings.json", "{\n  // services\n  /* block\n  comment */\n  \"Services\": {\n    \"CatalogUrl\": \"http://catalog-api//v1\" // trailing\n  }\n}\n")
	gitRun(t, root, "add", "-A")
	got, _ := readKeys(t, root)
	v, ok := got["Services.CatalogUrl"]
	if !ok || v.Value != "http://catalog-api//v1" || v.Line != 6 {
		t.Fatalf("got %+v", got)
	}
}

func TestReadConfigSharedRedactorCounts(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "a.yaml", "db:\n  Host: \"admin:s3cret@db.internal\"\n  base_url: \"https://u:p@h/x?k=1\"\n")
	gitRun(t, root, "add", "-A")
	red := NewRedactor()
	if _, _, err := ReadConfig(context.Background(), "m", root, red); err != nil {
		t.Fatal(err)
	}
	if red.Counts().URLsStripped != 2 {
		t.Fatalf("counts = %+v", red.Counts())
	}
}

func TestReadConfigSymlinkedParentDir(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "cfg/a.yaml", "base_url: http://inside\n")
	writeFile(t, root, "ok/b.yaml", "b_url: http://ok-host\n")
	gitRun(t, root, "add", "-A")
	writeFile(t, outside, "a.yaml", "base_url: http://outside-host\n")
	if err := os.RemoveAll(filepath.Join(root, "cfg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "cfg")); err != nil {
		t.Fatal(err)
	}
	got, _ := readKeys(t, root)
	if _, ok := got["base_url"]; ok || len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
}

func TestReadConfigSchemelessAndTokenUserinfo(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "a.yaml", "db:\n  host: \"admin:Ab/cd+ef==@db.internal:5432\"\n  address: \"admin:pa#ss@db.internal\"\n  gh_url: https://ghp_x@github.com/o/r\n  cred_url: \"Server=a;Credential=b\"\n")
	gitRun(t, root, "add", "-A")
	got, dropped := readKeys(t, root)
	// db.address has a '#' before the '@' its userinfo cut falls on: an
	// ambiguous '@', dropped (FR-009).
	want := map[string]string{"db.host": "db.internal:5432", "db.gh_url": "https://github.com/o/r"}
	for k, w := range want {
		if got[k].Value != w {
			t.Errorf("%s = %q, want %q", k, got[k].Value, w)
		}
	}
	if v, ok := got["db.address"]; ok {
		t.Errorf("db.address kept as %q, want it dropped", v.Value)
	}
	if _, ok := got["db.cred_url"]; ok || dropped != 2 {
		t.Errorf("credential value kept or not counted: dropped=%d", dropped)
	}
}

func TestReadConfigRound4Shapes(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	body := "svc:\n  orders_url: \"https://o/x?a=1;sig=SECRET\"\n  hosts:\n"
	for _, p := range schemelessPasswords {
		body += "    - \"" + p + "\"\n"
	}
	writeFile(t, root, "a.yaml", body)
	gitRun(t, root, "add", "-A")
	got, dropped := readKeys(t, root)
	if v := got["svc.orders_url"].Value; v != "https://o/x" {
		t.Errorf("orders_url = %q", v)
	}
	for i, p := range schemelessPasswords {
		k := "svc.hosts[" + strconv.Itoa(i) + "]"
		if v := got[k].Value; v != "db.internal" || !noCreds(v) {
			t.Errorf("%s (%q) = %q", k, p, v)
		}
	}
	if dropped != 0 || len(got) != 1+len(schemelessPasswords) {
		t.Errorf("dropped = %d, got %+v", dropped, got)
	}
}

// Round 5 gap C: masks run before the 8192-byte cap, so a quoted literal
// straddling the cap is masked whole, never cut to a partial prefix.
func TestReadConfigMasksBeforeCap(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	lit := strings.Repeat("Zx9Q", 10) // 40 base64 characters
	prefix := "https://o/" + strings.Repeat("p", 8160) + " '"
	if start := len(prefix); start >= 8192 || start+len(lit) <= 8192 {
		t.Fatalf("literal does not straddle the cap: starts at %d", start)
	}
	// base_url holds two URLs, the second with userinfo after the first one's
	// '/': an ambiguous '@', so it is dropped (FR-009). alt_url changes under
	// both the URL rule and the token rule and still counts one strip.
	body := "svc:\n  orders_url: \"" + prefix + lit + "'\"\n  base_url: \"https://u:p@h/x?k=1 http://v:w@g/y?k=2\"\n" +
		"  alt_url: \"https://u:p@h/x?k=1 http://g/y?k=2\"\n"
	writeFile(t, root, "a.yaml", body)
	gitRun(t, root, "add", "-A")
	red := NewRedactor()
	vals, dropped, err := ReadConfig(context.Background(), "m", root, red)
	if err != nil {
		t.Fatal(err)
	}
	if dropped != 1 {
		t.Errorf("dropped = %d, want 1 (the ambiguous base_url)", dropped)
	}
	got := map[string]string{}
	for _, v := range vals {
		got[v.Key] = v.Value
	}
	if v := got["svc.orders_url"]; v != prefix+"[REDACTED]'" || strings.Contains(v, "Zx9Q") {
		t.Errorf("orders_url = ...%q", v[max(0, len(v)-60):])
	}
	if v, ok := got["svc.base_url"]; ok {
		t.Errorf("base_url kept as %q, want it dropped", v)
	}
	if v := got["svc.alt_url"]; v != "https://h/x" {
		t.Errorf("alt_url = %q", v)
	}
	// One URL strip per changed value, one mask per literal: no double counting.
	if c := red.Counts(); c.URLsStripped != 1 || c.ExcerptRedactions != 1 {
		t.Errorf("counts = %+v", c)
	}
}

// A URL whose credentials sit only in userinfo or query is kept stripped; a
// value still credential-shaped after stripping is dropped. One strip counts.
func TestReadConfigCredentialCheckAfterStripping(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "a.yaml", "svc:\n  url: http://user:pass@catalog-api:8080/v1?token=abc123\n  conn_url: \"Server=db;Password=x\"\n")
	gitRun(t, root, "add", "-A")
	red := NewRedactor()
	vals, dropped, err := ReadConfig(context.Background(), "m", root, red)
	if err != nil {
		t.Fatal(err)
	}
	if len(vals) != 1 || vals[0].Key != "svc.url" || vals[0].Value != "http://catalog-api:8080/v1" {
		t.Errorf("vals = %+v, want svc.url kept stripped", vals)
	}
	if dropped != 1 {
		t.Errorf("dropped = %d, want 1 (the connection string)", dropped)
	}
	if n := red.Counts().URLsStripped; n != 1 {
		t.Errorf("URLsStripped = %d, want 1", n)
	}
}

// A password containing '@' must not leave a tail behind: the credential check
// sees the raw value minus only the stripped query/fragment tail.
func TestReadConfigAtSignPasswordsDropped(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "a.yaml", "db:\n"+
		"  a_url: \"Server=tcp:db,1433;User ID=u;Password=p@ssw0rd\"\n"+
		"  b_url: \"sqlserver://db:1433;user=u;password=se@cret;database=x\"\n"+
		"  c_url: \"mongodb://db/x;password=a@bcdef\"\n"+
		"  d_url: \"host:1?password=p@ss\"\n"+
		"  e_url: \"jdbc:postgresql://h/db?user=u&password=s\"\n"+
		"  f_url: \"http://h/x#frag?token=abc\"\n"+
		"  g_url: http://user:pass@catalog-api:8080/v1?token=abc123\n")
	gitRun(t, root, "add", "-A")
	vals, dropped, err := ReadConfig(context.Background(), "m", root, NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	if dropped != 4 {
		t.Errorf("dropped = %d, want 4", dropped)
	}
	want := map[string]string{"db.e_url": "jdbc:postgresql://h/db", "db.f_url": "http://h/x", "db.g_url": "http://catalog-api:8080/v1"}
	if len(vals) != len(want) {
		t.Errorf("kept %+v, want %v", vals, want)
	}
	for _, v := range vals {
		if want[v.Key] != v.Value {
			t.Errorf("%s = %q, want %q", v.Key, v.Value, want[v.Key])
		}
		for _, frag := range []string{"ssw0rd", "cret", "bcdef", "ss"} {
			if strings.Contains(v.Value, frag) {
				t.Errorf("%s keeps password fragment %q: %q", v.Key, frag, v.Value)
			}
		}
	}
}

// Cloud and signed-URL credential keywords in a connection string drop the
// value; ordinary base_url= and path= text does not.
func TestReadConfigMoreCredentialKeywords(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "a.yaml", "s:\n"+
		"  a_url: \"s3://bucket;region=x;secret_access_key=AbC123\"\n"+
		"  b_url: \"s3://bucket;access_key=AKIAFIXTURE\"\n"+
		"  c_url: \"Endpoint=h;AccessKey=AbC123\"\n"+
		"  d_url: \"Server=db;Uid=u;Pw=AbC123\"\n"+
		"  e_url: \"https://h/x;sig=AbC123\"\n"+
		"  f_url: \"https://h/x;Signature=AbC123\"\n"+
		"  g_url: \"Host=h;Auth=AbC123\"\n"+
		"  h_url: \"Host=h;Authorization = AbC123\"\n"+
		"  i_url: \"Host=h;base_url=http://h/x\"\n"+
		"  j_url: \"Host=h;path=/api/items\"\n"+
		"  k_url: \"Host=h;Key=AbC123\"\n"+
		"  l_url: \"Host=h;key = AbC123\"\n")
	gitRun(t, root, "add", "-A")
	vals, dropped, err := ReadConfig(context.Background(), "m", root, NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	if dropped != 10 {
		t.Errorf("dropped = %d, want 10", dropped)
	}
	want := map[string]string{"s.i_url": "Host=h;base_url=http://h/x", "s.j_url": "Host=h;path=/api/items"}
	if len(vals) != len(want) {
		t.Errorf("kept %+v, want %v", vals, want)
	}
	for _, v := range vals {
		if want[v.Key] != v.Value {
			t.Errorf("%s = %q, want %q", v.Key, v.Value, want[v.Key])
		}
		if strings.Contains(v.Value, "AbC123") || strings.Contains(v.Value, "AKIA") {
			t.Errorf("%s keeps a credential: %q", v.Key, v.Value)
		}
	}
}

// Ruling item 1: a value with an '@' after the first '/', '?' or '#' past
// "://" is dropped and counted in config_dropped, never kept as [REDACTED].
func TestReadConfigAmbiguousAtDropped(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "a.yaml", "s:\n"+
		"  a_url: \"http://u:p#ss@h/x?e=a@WXYZ\"\n"+
		"  b_url: \"http://h/x?email=a@corp.com\"\n"+
		"  c_url: \"http://user:pa/ss@host/v1\"\n"+
		"  d_url: \"amqp://u:p@ss#w0rd@mq:5672/\"\n"+
		"  e_url: \"redis://:p@ss@cache:6379/0\"\n"+
		"  f_url: \"http://u:p@billing-api/x\"\n")
	gitRun(t, root, "add", "-A")
	red := NewRedactor()
	vals, dropped, err := ReadConfig(context.Background(), "m", root, red)
	if err != nil {
		t.Fatal(err)
	}
	if dropped != 4 {
		t.Errorf("dropped = %d, want 4", dropped)
	}
	want := map[string]string{"s.e_url": "redis://cache:6379/0", "s.f_url": "http://billing-api/x"}
	if len(vals) != len(want) {
		t.Errorf("kept %+v, want %v", vals, want)
	}
	for _, v := range vals {
		if want[v.Key] != v.Value {
			t.Errorf("%s = %q, want %q", v.Key, v.Value, want[v.Key])
		}
	}
	if c := red.Counts(); c != (RedactionCounts{URLsStripped: 2}) {
		t.Errorf("counts = %+v, want 2 strips (the kept values only)", c)
	}
}

// Fix round 1: a query before the '@' the userinfo rule would cut at drops the
// value; the tail after that '@' (b&code=…, WXYZ, corp.com&state=…) never stays.
func TestReadConfigQueryBeforeCutAtDropped(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "a.yaml", "s:\n"+
		"  a_url: \"h:1/cb?e=a@b&code=XYZSECRET\"\n"+
		"  b_url: \"//u:p@h/x?e=a@WXYZ\"\n"+
		"  c_url: \"localhost:8080/cb?email=a@corp.com&state=QSECRET&next=http://x/\"\n"+
		"  d_url: \"/login?next=x&user=a:b@evil\"\n"+
		"  e_url: \"http:/h/x?e=a@b\"\n"+
		"  f_url: \"admin:pw@db.internal/x?e=a\"\n")
	gitRun(t, root, "add", "-A")
	red := NewRedactor()
	vals, dropped, err := ReadConfig(context.Background(), "m", root, red)
	if err != nil {
		t.Fatal(err)
	}
	if dropped != 5 {
		t.Errorf("dropped = %d, want 5", dropped)
	}
	if len(vals) != 1 || vals[0].Key != "s.f_url" || vals[0].Value != "db.internal/x" {
		t.Errorf("kept %+v, want only s.f_url = db.internal/x", vals)
	}
	if c := red.Counts(); c != (RedactionCounts{URLsStripped: 1}) {
		t.Errorf("counts = %+v, want one strip", c)
	}
}

// TestReadConfigBaseKeys: a key path whose last segment is base, ends in
// _base or -base, or ends in a camel-case Base names a URL base and is kept;
// a segment merely ending in "base" (database) is not.
func TestReadConfigBaseKeys(t *testing.T) {
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	writeFile(t, root, "a.yaml", "svc:\n  base: http://a\n  api_base: http://b\n  ApiBase: http://c\n  orders-base: http://d\n"+
		"  BASE: http://e\n  database: http://f\n  Database: http://g\n  DataBase: http://h\n  baseline: http://i\n"+
		"  base_name: http://j\n")
	gitRun(t, root, "add", "-A")
	got, _ := readKeys(t, root)
	for _, k := range []string{"svc.base", "svc.api_base", "svc.ApiBase", "svc.orders-base", "svc.BASE"} {
		if _, ok := got[k]; !ok {
			t.Errorf("missing %s in %+v", k, got)
		}
	}
	for _, k := range []string{"svc.database", "svc.Database", "svc.DataBase", "svc.baseline", "svc.base_name"} {
		if _, ok := got[k]; ok {
			t.Errorf("kept %s", k)
		}
	}
}
