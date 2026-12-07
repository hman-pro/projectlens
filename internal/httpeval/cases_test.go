package httpeval

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeCases(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cases.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadCasesRoundTrip(t *testing.T) {
	p := writeCases(t, `# comment
workspace: http-demo
seed: 42
extra: ignored
cases:
  # shortlist comment
  - caller: storefront:shop/billing_client.py:18
    expect: billing-api:Controllers/InvoicesController.cs:22
    tags: [wrapper]
  - caller: storefront:shop/x.py:3
    expect: none
`)
	cf, err := LoadCases(p)
	if err != nil {
		t.Fatal(err)
	}
	seed := int64(42)
	want := CaseFile{Workspace: "http-demo", Seed: &seed, Cases: []Case{
		{Caller: "storefront:shop/billing_client.py:18", Expect: "billing-api:Controllers/InvoicesController.cs:22", Tags: []string{"wrapper"}},
		{Caller: "storefront:shop/x.py:3", Expect: "none"},
	}}
	if !reflect.DeepEqual(cf, want) {
		t.Fatalf("got %+v, want %+v", cf, want)
	}
}

func TestLoadCasesNoSeed(t *testing.T) {
	cf, err := LoadCases(writeCases(t, "cases:\n  - caller: a:b:1\n    expect: none\n"))
	if err != nil || cf.Seed != nil {
		t.Fatalf("err=%v seed=%v", err, cf.Seed)
	}
}

func TestLoadCasesEmptyExpect(t *testing.T) {
	for _, body := range []string{
		"cases:\n  - caller: storefront:shop/a.py:9\n    expect:\n",
		"cases:\n  - caller: storefront:shop/a.py:9\n",
	} {
		_, err := LoadCases(writeCases(t, body))
		if err == nil || !strings.Contains(err.Error(), "storefront:shop/a.py:9") {
			t.Fatalf("want error naming caller, got %v", err)
		}
	}
}

func TestLoadCasesMissingFile(t *testing.T) {
	if _, err := LoadCases(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatal("want error")
	}
}
