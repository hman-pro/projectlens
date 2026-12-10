//go:build integration

package httpeval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func TestLoadCorpus(t *testing.T) {
	ctx := context.Background()
	db := testdb.Scratch(t, "he005")
	root := t.TempDir()

	client := "class Api:\n    def fetch(self, path):\n        return self.client.get(path)\n"
	svc := "def list_items(api):\n    return api.fetch(\"/items\")\n"
	edited := "def a():\n    pass\n"
	gone := "def b():\n    pass\n"
	testFile := "def test_x():\n    pass\n"
	for name, body := range map[string]string{"client.py": client, "svc.py": svc, "edited.py": edited, "test_x.py": testFile,
		"config.yaml": "api:\n  base_url: http://catalog-api:8080/v1\n  api_key: k\n"} {
		writeFile(t, root, name, body)
	}
	gitRun(t, root, "init", "-q")
	gitRun(t, root, "add", "-A")

	ids := map[string]int64{}
	for _, f := range []struct {
		path, body string
		test       bool
	}{{"client.py", client, false}, {"svc.py", svc, false}, {"edited.py", edited, false}, {"gone.py", gone, false}, {"test_x.py", testFile, true}} {
		id, err := db.UpsertFile(ctx, &storage.FileRecord{Path: f.path, Checksum: sum(f.body), Language: "python", IsTest: f.test, CommitSHA: "s"})
		if err != nil {
			t.Fatal(err)
		}
		ids[f.path] = id
	}
	if err := db.InsertSymbols(ctx, []storage.SymbolRecord{
		{FileID: ids["client.py"], Name: "fetch", Kind: "method", Signature: "def fetch(self, path)", LineStart: 2, LineEnd: 3, Checksum: "1", Roles: 1, Language: "python", ScipSymbol: ptr("scip fetch")},
		{FileID: ids["svc.py"], Name: "list_items", Kind: "func", Signature: "def list_items(api)", LineStart: 1, LineEnd: 2, Checksum: "2", Roles: 1, Language: "python", ScipSymbol: ptr("scip list_items")},
	}); err != nil {
		t.Fatal(err)
	}
	var fetch, list int64
	for name, dst := range map[string]*int64{"fetch": &fetch, "list_items": &list} {
		if err := db.Pool.QueryRow(ctx, `SELECT id FROM symbols WHERE name = $1`, name).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	half := float32(0.5)
	props := []byte(`{"line": 2}`)
	if err := db.InsertEdges(ctx, []storage.EdgeRecord{{SourceType: "symbol", SourceID: list, TargetType: "symbol", TargetID: fetch,
		EdgeType: "calls", Confidence: &half, Provenance: "syntax", ConfidenceClass: "inferred", Properties: &props}}); err != nil {
		t.Fatal(err)
	}
	// Edit one file on disk after "indexing"; gone.py never exists on disk.
	writeFile(t, root, "edited.py", edited+"# changed\n")

	// A second member with no HTTP code and no git work tree.
	empty := testdb.Scratch(t, "he005b")
	emptyRoot := t.TempDir()

	red := NewRedactor()
	c, err := LoadCorpus(ctx, []MemberSource{{Slug: "storefront", Root: root, DB: db}, {Slug: "billing-api", Root: emptyRoot, DB: empty}}, red)
	if err != nil {
		t.Fatal(err)
	}
	if c.Redactor != red {
		t.Error("corpus must keep the caller's redactor")
	}
	if c.Stats.FilesSkippedChanged != 1 || c.Stats.FilesSkippedMissing != 1 {
		t.Errorf("stats = %+v", c.Stats)
	}
	var paths []string
	for _, f := range c.Files {
		paths = append(paths, f.Member+":"+f.Path)
		if f.Member == "storefront" && f.Path == "client.py" && (len(f.Lines) != 3 || len(f.Symbols) != 1 || f.Symbols[0].ID != fetch) {
			t.Errorf("client file = %+v", f)
		}
	}
	if f, ok := c.file("storefront", "client.py"); !ok || len(f.Symbols) != 1 || f.Symbols[0].Scip != "scip fetch" {
		t.Errorf("client symbols must carry their SCIP id: %+v", f.Symbols)
	}
	if len(paths) != 2 || paths[0] != "storefront:client.py" || paths[1] != "storefront:svc.py" {
		t.Errorf("files = %v", paths)
	}
	if len(c.Config) != 1 || c.Config[0].Member != "storefront" || c.Config[0].Value != "http://catalog-api:8080/v1" || c.Stats.ConfigDropped != 1 {
		t.Errorf("config = %+v dropped=%d", c.Config, c.Stats.ConfigDropped)
	}
	if len(c.Warnings) != 1 {
		t.Errorf("warnings = %v (want one for the non-git member)", c.Warnings)
	}
	sites := c.CallersOf("storefront", fetch)
	if len(sites) != 1 || sites[0].Caller.Name != "list_items" || sites[0].File != "svc.py" || sites[0].Line != 2 {
		t.Fatalf("sites = %+v", sites)
	}
	f, _ := c.file("storefront", "client.py")
	got := BuildCallers(c, ExtractCalls(f))
	if len(got) != 1 || got[0].URLExpr != `"/items"` || got[0].Wrapper == nil || got[0].Symbol != "list_items" {
		t.Fatalf("callers = %+v", got)
	}
	if got[0].SymbolScip != "scip list_items" || got[0].Wrapper.SymbolScip != "scip fetch" {
		t.Errorf("caller scip = %q, wrapper scip = %q", got[0].SymbolScip, got[0].Wrapper.SymbolScip)
	}

	// A member checkout that is a missing member root fails cleanly.
	if _, err := LoadCorpus(ctx, []MemberSource{{Slug: "x", Root: filepath.Join(root, "nope"), DB: db}}, nil); err == nil {
		t.Error("missing root must fail")
	}
}

func ptr(s string) *string { return &s }
