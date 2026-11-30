//go:build integration

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/gitenv"
	"github.com/hman-pro/projectlens/internal/indexer"
	"github.com/hman-pro/projectlens/internal/retrieval"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/migrations"
	"github.com/mark3labs/mcp-go/mcp"
)

// Multi-language MCP tests (T021/T030, MCP half of T045). Each run copies
// testdata/smoke-repo into a temp git repo, indexes it into a throwaway
// schema (dropped afterwards) and calls the handlers directly. No existing
// schema is read or written. Embedding and summarization are off.

// multilangServer indexes the smoke fixture into a scratch schema and returns
// a one-member test server over it.
func multilangServer(t *testing.T) *testServer {
	t.Helper()
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("PROJECTLENS_DATABASE_URL not set")
	}
	ctx := context.Background()
	root, err := storage.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect root: %v", err)
	}
	schema := fmt.Sprintf("ml_mcp_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(schema)+" CASCADE")
		root.Close()
	})
	if err := root.MigrateInSchema(ctx, migrations.FS, schema); err != nil {
		t.Fatalf("migrate %s: %v", schema, err)
	}
	db, err := storage.ConnectScoped(ctx, url, schema, storage.PoolOptions{})
	if err != nil {
		t.Fatalf("connect scoped %s: %v", schema, err)
	}
	t.Cleanup(db.Close)

	repo := copySmokeRepo(t)
	if _, err := indexer.New(db, nil, nil, repo, classifier.DefaultConfig(), indexer.Options{}).Run(ctx, true); err != nil {
		t.Fatalf("index fixture: %v", err)
	}
	return newTestServer(db, nil, "")
}

// copySmokeRepo copies testdata/smoke-repo into a committed temp git repo.
func copySmokeRepo(t *testing.T) string {
	t.Helper()
	src, err := filepath.Abs("../../testdata/smoke-repo")
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy fixture: %v", err)
	}
	env := append(gitenv.ScrubStrict(os.Environ()),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "fixture"}} {
		cmd := exec.Command("git", append([]string{"-C", dst}, args...)...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	return dst
}

// call invokes a handler and decodes its structured payload into T.
func call[T any](t *testing.T, h func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any) (T, *mcp.CallToolResult) {
	t.Helper()
	var payload T
	res, err := h(context.Background(), makeRequest(args))
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if res.IsError {
		t.Fatalf("tool error for %v: %s", args, extractText(t, res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode payload: %v\n%s", err, raw)
	}
	return payload, res
}

// hitNames renders hits as sorted "language:kind:name".
func hitNames(hits []SymbolHit) []string {
	out := []string{}
	for _, h := range hits {
		out = append(out, h.Language+":"+h.Kind+":"+h.Name)
	}
	sort.Strings(out)
	return out
}

func containsHit(hits []SymbolHit, lang, name string) bool {
	for _, h := range hits {
		if h.Language == lang && h.Name == name {
			return true
		}
	}
	return false
}

func TestIntegration_MultiLanguageTools(t *testing.T) {
	srv := multilangServer(t)

	t.Run("find_symbol language filter", func(t *testing.T) {
		p, _ := call[FindSymbolPayload](t, srv.handleFindSymbol, map[string]any{"name": "InvoiceService", "language": "csharp"})
		if p.Language != "csharp" {
			t.Errorf("payload language = %q, want csharp", p.Language)
		}
		if len(p.Hits) == 0 {
			t.Fatal("no hits for InvoiceService in csharp")
		}
		for _, h := range p.Hits {
			if h.Language != "csharp" {
				t.Errorf("hit %s has language %q, want csharp", h.Name, h.Language)
			}
		}
		if !containsHit(p.Hits, "csharp", "InvoiceService") {
			t.Errorf("hits %v lack csharp InvoiceService", hitNames(p.Hits))
		}
		if p.Hits[0].Kind != "class" {
			t.Errorf("top hit %+v, want the class before its constructor", p.Hits[0])
		}

		none, _ := call[FindSymbolPayload](t, srv.handleFindSymbol, map[string]any{"name": "InvoiceService", "language": "python"})
		if none.Total != 0 {
			t.Errorf("python filter returned %v", hitNames(none.Hits))
		}

		py, _ := call[FindSymbolPayload](t, srv.handleFindSymbol, map[string]any{"name": "build_rows"})
		if !containsHit(py.Hits, "python", "build_rows") || py.Language != "" {
			t.Errorf("build_rows hits %v (payload language %q)", hitNames(py.Hits), py.Language)
		}

		goHits, _ := call[FindSymbolPayload](t, srv.handleFindSymbol, map[string]any{"name": "NewWidget"})
		if !containsHit(goHits.Hits, "go", "NewWidget") {
			t.Errorf("Go hits must carry language go: %v", hitNames(goHits.Hits))
		}
	})

	t.Run("find_symbol kind class", func(t *testing.T) {
		p, _ := call[FindSymbolPayload](t, srv.handleFindSymbol, map[string]any{"name": "BaseReport", "kind": "class"})
		if !containsHit(p.Hits, "python", "BaseReport") {
			t.Errorf("hits %v lack python class BaseReport", hitNames(p.Hits))
		}
		for _, h := range p.Hits {
			if h.Kind != "class" {
				t.Errorf("kind filter leaked %s %s", h.Kind, h.Name)
			}
		}
	})

	t.Run("find_symbol dotted names", func(t *testing.T) {
		cases := []struct{ query, lang, name string }{
			{"SQLStore.Save", "go", "Save"},
			{"InvoiceService.Charge", "csharp", "Charge"},
			{"reports.service.build_rows", "python", "build_rows"},
			{"SalesReport.total", "python", "total"},
		}
		for _, c := range cases {
			p, _ := call[FindSymbolPayload](t, srv.handleFindSymbol, map[string]any{"name": c.query})
			if len(p.Hits) == 0 || p.Hits[0].Language != c.lang || p.Hits[0].Name != c.name {
				t.Errorf("find_symbol %q: hits %v, want top %s %s", c.query, hitNames(p.Hits), c.lang, c.name)
			}
		}
	})

	t.Run("unsupported language is a tool error", func(t *testing.T) {
		res, err := srv.handleFindSymbol(context.Background(), makeRequest(map[string]any{"name": "X", "language": "rust"}))
		if err != nil || !res.IsError {
			t.Errorf("want tool error, got %+v, %v", res, err)
		}
	})

	t.Run("search_code language filter and snake_case routing", func(t *testing.T) {
		p, _ := call[SearchCodePayload](t, srv.handleSearchCode, map[string]any{"query": "build_rows", "language": "python"})
		if p.QueryType != string(retrieval.ExactSymbol) {
			t.Errorf("query_type = %q, want exact_symbol", p.QueryType)
		}
		if p.Language != "python" || !containsHit(p.Hits, "python", "build_rows") {
			t.Errorf("payload language %q, hits %v", p.Language, hitNames(p.Hits))
		}
		for _, h := range p.Hits {
			if h.Language != "python" {
				t.Errorf("language filter leaked %s:%s", h.Language, h.Name)
			}
		}

		goOnly, _ := call[SearchCodePayload](t, srv.handleSearchCode, map[string]any{"query": "build_rows", "language": "go"})
		if containsHit(goOnly.Hits, "python", "build_rows") {
			t.Errorf("go filter returned python hits: %v", hitNames(goOnly.Hits))
		}

		dotted, _ := call[SearchCodePayload](t, srv.handleSearchCode, map[string]any{"query": "Widget.Save"})
		if dotted.QueryType != string(retrieval.ExactSymbol) {
			t.Errorf("Widget.Save query_type = %q, want exact_symbol", dotted.QueryType)
		}
	})

	t.Run("get_symbol_context hierarchy", func(t *testing.T) {
		repo, _ := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"name": "IRepo"})
		if got := hitNames(repo.Implementors); strings.Join(got, ",") != "csharp:class:MemRepo,csharp:class:SqlRepo" {
			t.Errorf("IRepo implementors = %v, want MemRepo and SqlRepo", got)
		}
		for _, h := range repo.Implementors {
			if h.Provenance != "syntax" || (h.ConfidenceClass != "inferred" && h.ConfidenceClass != "ambiguous") {
				t.Errorf("implementor %s trust = %s/%s", h.Name, h.Provenance, h.ConfidenceClass)
			}
		}
		for _, h := range repo.Callers {
			if h.Name == "SqlRepo" || h.Name == "MemRepo" {
				t.Errorf("implementor %s leaked into callers", h.Name)
			}
		}
		if repo.Trust == nil || repo.Trust.WorstClass == "" {
			t.Errorf("IRepo trust missing: %+v", repo.Trust)
		}
		if repo.Target.ScipSymbol != "csharp services/billing/Billing.csproj Acme.Billing . IRepo#" {
			t.Errorf("IRepo scip_symbol = %q", repo.Target.ScipSymbol)
		}

		// A C# class and its constructor share a name, so the bare name is
		// ambiguous; the class candidate's scip_symbol resolves it exactly.
		classByName := func(name string) SymbolContextPayload {
			t.Helper()
			amb, _ := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"name": name})
			var scip string
			for _, c := range amb.Candidates {
				if c.Kind == "class" {
					scip = c.ScipSymbol
				}
			}
			if !amb.Ambiguous || scip == "" {
				t.Fatalf("%s = %+v, want ambiguous with a class candidate", name, amb)
			}
			p, _ := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"scip_symbol": scip})
			return p
		}

		base := classByName("ServiceBase")
		if !containsHit(base.Derived, "csharp", "InvoiceService") {
			t.Errorf("ServiceBase derived = %v, want InvoiceService", hitNames(base.Derived))
		}

		svc := classByName("InvoiceService")
		if svc.Target.Kind != "class" {
			t.Errorf("InvoiceService target kind = %q, want class", svc.Target.Kind)
		}
		if !containsHit(svc.Bases, "csharp", "ServiceBase") {
			t.Errorf("InvoiceService bases = %v, want ServiceBase", hitNames(svc.Bases))
		}
		if svc.Trust == nil || svc.Trust.WorstClass == "" {
			t.Errorf("trust must cover bases: %+v", svc.Trust)
		}

		report, _ := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"name": "BaseReport"})
		if got := hitNames(report.Derived); strings.Join(got, ",") != "python:class:SalesReport,python:class:TaxReport" {
			t.Errorf("BaseReport derived = %v, want SalesReport and TaxReport", got)
		}
		sales, _ := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"name": "SalesReport"})
		if !containsHit(sales.Bases, "python", "BaseReport") {
			t.Errorf("SalesReport bases = %v, want BaseReport", hitNames(sales.Bases))
		}
	})

	t.Run("get_package_summary namespace and module", func(t *testing.T) {
		csList, _ := call[PackageSummaryListPayload](t, srv.handleGetPackageSummary, map[string]any{"package_name": "Acme.Billing", "language": "csharp"})
		cs := onlyPackage(t, csList)
		if cs.PackageName != "Acme.Billing" || cs.Language != "csharp" {
			t.Errorf("payload = %+v", cs)
		}
		if !anyContains(cs.ExportedSymbols, "InvoiceService") {
			t.Errorf("Acme.Billing exported = %v, want InvoiceService", cs.ExportedSymbols)
		}

		pyList, _ := call[PackageSummaryListPayload](t, srv.handleGetPackageSummary, map[string]any{"package_name": "reports.service"})
		py := onlyPackage(t, pyList)
		if py.PackageName != "reports.service" || py.Language != "" {
			t.Errorf("payload = %+v", py)
		}
		if !anyContains(py.ExportedSymbols, "make_report") || anyContains(py.ExportedSymbols, "_private_helper") {
			t.Errorf("reports.service exported = %v", py.ExportedSymbols)
		}

		wrongList, _ := call[PackageSummaryListPayload](t, srv.handleGetPackageSummary, map[string]any{"package_name": "Acme.Billing", "language": "python"})
		var wrong PackageSummary
		if len(wrongList.Packages) > 0 {
			wrong = wrongList.Packages[0]
		}
		if len(wrong.ExportedSymbols) != 0 {
			t.Errorf("python filter returned C# exports: %v", wrong.ExportedSymbols)
		}
	})

	t.Run("index_status languages", func(t *testing.T) {
		st, res := call[IndexStatusPayload](t, srv.handleIndexStatus, nil)
		if len(st.Members) != 1 {
			t.Fatalf("members = %+v", st.Members)
		}
		p := st.Members[0]
		for _, lang := range []string{"go", "csharp", "python"} {
			ls, ok := p.Languages[lang]
			if !ok {
				t.Errorf("languages lacks %s: %+v", lang, p.Languages)
				continue
			}
			if ls.Files == 0 || ls.Symbols == 0 || ls.Status == "" {
				t.Errorf("languages[%s] = %+v", lang, ls)
			}
		}
		if text := extractText(t, res); !strings.Contains(text, "Languages:") || !strings.Contains(text, "  csharp: status=") {
			t.Errorf("text output lacks the languages block:\n%s", text)
		}
	})
}

func anyContains(items []string, sub string) bool {
	for _, s := range items {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
