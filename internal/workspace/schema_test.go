package workspace

import (
	"strings"
	"testing"
)

func TestSchemaNames(t *testing.T) {
	if got := CatalogSchemaName("my-ws"); got != "ws_my_ws" {
		t.Fatalf("catalog = %q", got)
	}
	if got := MemberSchemaName("my-ws", "api-v2"); got != "ws_my_ws__api_v2" {
		t.Fatalf("member = %q", got)
	}
	// A leading digit is safe because of the ws_ prefix.
	if got := CatalogSchemaName("1st"); got != "ws_1st" {
		t.Fatalf("catalog = %q", got)
	}
}

func TestWorkspaceCatalogSchemaOverride(t *testing.T) {
	ws := &Workspace{Slug: "a-b"}
	if got := ws.CatalogSchema(); got != "ws_a_b" {
		t.Fatalf("derived = %q", got)
	}
	ws.StorageSchema = "custom_cat"
	if got := ws.CatalogSchema(); got != "custom_cat" {
		t.Fatalf("explicit = %q", got)
	}
}

func TestCheckSchemaName(t *testing.T) {
	if err := CheckSchemaName("ws_ok"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, CheckSchemaName("public"), "reserved")
	mustContain(t, CheckSchemaName("Bad-Name"), "invalid")
	long := "ws_" + strings.Repeat("a", 61) // 64 bytes
	mustContain(t, CheckSchemaName(long), "63", long)
	if err := CheckSchemaName("ws_" + strings.Repeat("a", 60)); err != nil { // 63 bytes
		t.Fatal(err)
	}
}

func TestSanitizeSlug(t *testing.T) {
	cases := map[string]string{
		"MyRepo":      "myrepo",
		"my repo.git": "my-repo-git",
		"--Foo__":     "foo",
		"_x_":         "x",
		"a/b":         "a-b",
	}
	for in, want := range cases {
		got, err := SanitizeSlug(in)
		if err != nil || got != want {
			t.Fatalf("SanitizeSlug(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "...", "-_-"} {
		if _, err := SanitizeSlug(in); err == nil || !strings.Contains(err.Error(), "slug") {
			t.Fatalf("SanitizeSlug(%q) should ask for an explicit slug, got %v", in, err)
		}
	}
}

func TestCheckRepoSlug(t *testing.T) {
	if err := CheckRepoSlug("api"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, CheckRepoSlug("mcp"), "reserved")
	mustContain(t, CheckRepoSlug("workspace"), "reserved")
	mustContain(t, CheckRepoSlug("home"), "reserved")
	mustContain(t, CheckRepoSlug("a__b"), "__")
	mustContain(t, CheckRepoSlug("Bad"), "slug")
}

// TestSlugSchemaFormRejectsDoubleUnderscore: "-" maps to "_" in the schema
// name, so "a--b" and "a-_b" would produce the ws_<w>__<r> separator too.
func TestSlugSchemaFormRejectsDoubleUnderscore(t *testing.T) {
	for _, slug := range []string{"a--b", "a-_b", "a_-b"} {
		mustContain(t, CheckWorkspaceSlug(slug), "__")
		mustContain(t, CheckRepoSlug(slug), "__")
	}
	for _, slug := range []string{"a-b", "a_b", "a-b_c"} {
		if err := CheckRepoSlug(slug); err != nil {
			t.Errorf("CheckRepoSlug(%q) = %v", slug, err)
		}
	}
	if _, err := SanitizeSlug("my--repo"); err == nil || !strings.Contains(err.Error(), "set `slug:` explicitly") {
		t.Errorf("SanitizeSlug(my--repo) = %v", err)
	}
}
