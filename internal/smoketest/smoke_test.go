//go:build smoke

package smoketest

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/hman-pro/projectlens/internal/mcpserver"
	"github.com/hman-pro/projectlens/internal/workspace"
)

func TestFixtureRepo_ThreeCommits(t *testing.T) {
	dir := buildFixtureRepo(t)
	count, err := gitOutput(dir, "rev-list", "--count", "HEAD")
	if err != nil {
		t.Fatalf("rev-list: %v", err)
	}
	if got := strings.TrimSpace(string(count)); got != "3" {
		t.Fatalf("commit count = %q, want 3", got)
	}
	status, err := gitOutput(dir, "status", "--porcelain")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if s := strings.TrimSpace(string(status)); s != "" {
		t.Fatalf("work tree not clean: %q", s)
	}
	tracked, err := gitOutput(dir, "ls-files")
	if err != nil {
		t.Fatalf("ls-files: %v", err)
	}
	for rel := range junkFiles {
		if !slices.Contains(strings.Split(string(tracked), "\n"), rel) {
			t.Errorf("junk file %s is not committed", rel)
		}
	}
	for _, f := range []string{"widget/widget.go", "main.go", "services/billing/InvoiceService.cs", "services/reports/reports/service.py"} {
		log, err := gitOutput(dir, "rev-list", "--count", "HEAD", "--", f)
		if err != nil {
			t.Fatalf("rev-list %s: %v", f, err)
		}
		if got := strings.TrimSpace(string(log)); got != "3" {
			t.Errorf("%s changed in %s commits, want 3", f, got)
		}
	}
}

// gitOutput runs git in dir with the scrubbed subprocess environment.
func gitOutput(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = subprocEnv()
	return cmd.Output()
}

// TestSmoke_FullLoop indexes the multi-language fixture as a one-member
// workspace and checks every tool against it (SC-007: a one-repository
// workspace answers as the single-repository index did).
func TestSmoke_FullLoop(t *testing.T) {
	ollama := NewFakeOllama(1024)
	defer ollama.Close()
	db := freshDatabase(t)
	repo := buildFixtureRepo(t)
	cfg := writeConfig(t, ollama.URL)
	reg := writeRegistry(t, t.TempDir(), map[string]any{
		"workspaces": []any{map[string]any{
			"slug": "smoke1", "config_path": cfg,
			"repos": []any{map[string]any{"slug": "fixture", "path": repo}},
		}},
	})
	env := smokeEnv(ollama.URL, db, reg)
	const schema = "ws_smoke1__fixture"

	runLens(t, env, "migrate", "--registry", reg, "--db", db)
	out := runLens(t, env, "index-all", "--registry", reg, "--db", db)
	if n := ollama.EmbedCalls(); n < 1 {
		t.Fatalf("fake Ollama served %d /api/embed calls during index-all, want >= 1 (is lens routing embeddings elsewhere?)", n)
	}
	for _, bad := range []string{"embedding failed", "datastore indexing failed", "history indexing failed"} {
		if strings.Contains(out, bad) {
			t.Errorf("index-all output contains %q:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "fixture: succeeded\n") {
		t.Errorf("index-all output lacks %q:\n%s", "fixture: succeeded", out)
	}

	ctx := context.Background()
	c := mcpClient(t, startMCP(t, reg, env)+"/smoke1/fixture/mcp")

	tools, err := c.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	wantTools := []string{"find_symbol", "get_change_history", "get_coupling", "get_package_summary",
		"get_symbol_context", "get_table_context", "index_status", "save_knowledge", "search_code", "search_knowledge"}
	if strings.Join(names, ",") != strings.Join(wantTools, ",") {
		t.Fatalf("tools = %v, want %v", names, wantTools)
	}

	st := callTool[mcpserver.IndexStatusPayload](t, c, "index_status", nil)
	if st.Workspace != "smoke1" || st.Home != "fixture" || len(st.Members) != 1 || st.Members[0].Repo != "fixture" {
		t.Fatalf("index_status = workspace %q home %q members %+v, want smoke1/fixture with one member", st.Workspace, st.Home, st.Members)
	}
	ms := st.Members[0]
	if ms.State != "ready" || ms.Stale == nil || *ms.Stale {
		t.Errorf("index_status member = state %q stale %v, want ready and fresh", ms.State, ms.Stale)
	}
	for _, s := range []string{"code", "datastore", "history", "embed"} {
		if got := ms.Stages[s].Status; got != "completed" {
			t.Errorf("stage %s status = %q, want completed (%+v)", s, got, ms.Stages[s])
		}
	}
	if ms.Head == "" || ms.IndexedCommit != ms.Head {
		t.Errorf("index_status head %q indexed_commit %q, want equal and non-empty", ms.Head, ms.IndexedCommit)
	}
	var embedderOK, summarizerSeen bool
	for _, p := range st.Providers {
		if p.Role == "embedder" && p.State == "reachable" {
			embedderOK = true
		}
		if p.Role == "summarizer" {
			summarizerSeen = true
			if p.State != "disabled" {
				t.Errorf("summarizer state = %q, want disabled", p.State)
			}
		}
		if p.Error != "" {
			t.Errorf("provider %s/%s error: %s", p.Role, p.Provider, p.Error)
		}
	}

	if !embedderOK {
		t.Errorf("no reachable embedder provider in %+v", st.Providers)
	}
	if !summarizerSeen {
		t.Errorf("no summarizer provider in %+v", st.Providers)
	}

	fs := callTool[mcpserver.FindSymbolPayload](t, c, "find_symbol", map[string]any{"name": "NewWidget"})
	if fs.Total < 1 || len(fs.Hits) < 1 {
		t.Fatalf("find_symbol NewWidget: %+v", fs)
	}
	if got := fs.Hits[0].Evidence.FilePath; got != "widget/widget.go" {
		t.Errorf("find_symbol file = %q, want widget/widget.go", got)
	}
	for _, h := range fs.Hits {
		if h.Repo != "fixture" {
			t.Errorf("find_symbol hit %s repo = %q, want fixture", h.Name, h.Repo)
		}
		if h.ScipSymbol == "" {
			t.Errorf("find_symbol hit %s has no scip_symbol", h.Name)
		}
	}

	sg := callTool[mcpserver.SearchCodePayload](t, c, "search_code", map[string]any{"query": "save a widget"})
	if sg.Degradation.Degraded {
		t.Errorf("search_code degraded: %+v", sg.Degradation)
	}
	if sg.Total < 1 {
		t.Errorf("search_code total = %d, want >= 1", sg.Total)
	}

	sc := callTool[mcpserver.SymbolContextPayload](t, c, "get_symbol_context", map[string]any{"name": "NewWidget"})
	if sc.NotFound {
		t.Fatalf("get_symbol_context NewWidget not found")
	}
	if sc.Target.ScipSymbol == "" {
		t.Errorf("NewWidget target has no scip_symbol: %+v", sc.Target)
	}
	if !hasHit(sc.Callers, "main") {
		t.Errorf("NewWidget callers = %+v, want one named main", sc.Callers)
	}
	si := callTool[mcpserver.SymbolContextPayload](t, c, "get_symbol_context", map[string]any{"name": "Store"})
	if !hasHit(si.Implementors, "SQLStore") {
		t.Errorf("Store implementors = %+v, want SQLStore", si.Implementors)
	}

	pl := callTool[mcpserver.PackageSummaryListPayload](t, c, "get_package_summary", map[string]any{"package_name": "widget"})
	if len(pl.Packages) != 1 || pl.Packages[0].PackageName != "widget" {
		t.Errorf("packages = %+v, want one named widget", pl.Packages)
	}

	tc := callTool[mcpserver.TableContextPayload](t, c, "get_table_context", map[string]any{"table_name": "widgets"})
	if tc.NotFound {
		t.Fatalf("get_table_context widgets not found")
	}
	hasPK := false
	for _, col := range tc.Columns {
		if col.Name == "id" && col.IsPrimaryKey {
			hasPK = true
		}
	}
	if !hasPK {
		t.Errorf("widgets columns = %+v, want primary key id", tc.Columns)
	}
	if !hasEdge(tc.WrittenBy, "Save") {
		t.Errorf("widgets written_by = %+v, want Save", tc.WrittenBy)
	}
	if !hasEdge(tc.ReadBy, "Load") {
		t.Errorf("widgets read_by = %+v, want Load", tc.ReadBy)
	}

	ch := callTool[mcpserver.ChangeHistoryPayload](t, c, "get_change_history", map[string]any{"name": "widget/widget.go"})
	if len(ch.Records) != 3 {
		t.Errorf("change history records = %d, want 3 (%+v)", len(ch.Records), ch)
	}

	cp := callTool[mcpserver.CouplingPayload](t, c, "get_coupling", map[string]any{"name": "widget/widget.go"})
	coupled := false
	for _, e := range cp.Coupled {
		if e.FilePath == "main.go" {
			coupled = true
		}
	}
	if !coupled {
		t.Errorf("coupling = %+v, want main.go", cp)
	}

	sk := callTool[mcpserver.SaveKnowledgePayload](t, c, "save_knowledge", map[string]any{
		"category": "lesson", "title": "smoke: widgets", "body": "Widgets are saved via SQLStore.",
		"anchors": []map[string]string{{"type": "symbol", "ref": "NewWidget"}},
	})
	if sk.ID <= 0 || !sk.Embedded || sk.AnchorsResolved != 1 {
		t.Errorf("save_knowledge = %+v, want id>0, embedded, 1 anchor resolved", sk)
	}

	kq := callTool[mcpserver.SearchKnowledgePayload](t, c, "search_knowledge",
		map[string]any{"anchor_type": "symbol", "anchor_ref": "NewWidget"})
	found := false
	for _, e := range kq.Entries {
		if e.Title == "smoke: widgets" {
			found = true
		}
	}
	if !found {
		t.Errorf("search_knowledge entries = %+v, want smoke: widgets", kq.Entries)
	}

	// C# and Python (spec 001, quickstart §3).
	t.Run("multilang discovery", func(t *testing.T) { checkMultiLangDiscovery(t, c, db, schema, ms) })
	t.Run("multilang calls", func(t *testing.T) { checkMultiLangCalls(t, c) })
	t.Run("multilang hierarchy", func(t *testing.T) { checkMultiLangHierarchy(t, c) })
	t.Run("multilang history and knowledge", func(t *testing.T) { checkMultiLangHistoryKnowledge(t, c, db, schema) })
}

// checkMultiLangDiscovery covers US1: per-language index status, language
// filters on find_symbol / search_code / get_package_summary, and the
// exclusion of build output, generated code and tests.
func checkMultiLangDiscovery(t *testing.T, c *client.Client, db, schema string, st workspace.MemberStatus) {
	for _, lang := range []string{"go", "csharp", "python"} {
		ls, ok := st.Languages[lang]
		if !ok {
			t.Errorf("index_status languages lacks %s: %+v", lang, st.Languages)
			continue
		}
		if ls.Status != "ok" || ls.Files == 0 || ls.Symbols == 0 {
			t.Errorf("index_status languages[%s] = %+v, want status ok with files and symbols > 0", lang, ls)
		}
	}
	for _, lang := range []string{"csharp", "python"} {
		if st.Languages[lang].Edges == 0 {
			t.Errorf("index_status languages[%s].edges = 0, want > 0", lang)
		}
	}

	cs := callTool[mcpserver.FindSymbolPayload](t, c, "find_symbol", map[string]any{"name": "InvoiceService", "language": "csharp"})
	if cs.Language != "csharp" || cs.Total < 1 || len(cs.Hits) < 1 {
		t.Fatalf("find_symbol InvoiceService csharp = %+v", cs)
	}
	for _, h := range cs.Hits {
		if h.Language != "csharp" || h.PackageName != "Acme.Billing" {
			t.Errorf("find_symbol InvoiceService csharp hit %s: language %q package %q, want csharp Acme.Billing", h.Name, h.Language, h.PackageName)
		}
	}
	if top := cs.Hits[0]; top.Name != "InvoiceService" || top.Kind != "class" || top.Evidence.FilePath != "services/billing/InvoiceService.cs" {
		t.Errorf("find_symbol InvoiceService csharp top hit = %+v, want the class in services/billing/InvoiceService.cs", top)
	}
	if none := callTool[mcpserver.FindSymbolPayload](t, c, "find_symbol", map[string]any{"name": "InvoiceService", "language": "python"}); none.Total != 0 {
		t.Errorf("find_symbol InvoiceService python = %v, want no hits", hitLabels(none.Hits))
	}

	py := callTool[mcpserver.FindSymbolPayload](t, c, "find_symbol", map[string]any{"name": "charge", "language": "python"})
	if !hasLangHit(py.Hits, "python", "charge") {
		t.Errorf("find_symbol charge python = %v, want python charge", hitLabels(py.Hits))
	}
	for _, h := range py.Hits {
		if h.Language != "python" {
			t.Errorf("find_symbol charge python leaked %s:%s", h.Language, h.Name)
		}
	}

	if rp := callTool[mcpserver.FindSymbolPayload](t, c, "find_symbol", map[string]any{"name": "RefundPolicy", "language": "csharp"}); !hasLangHit(rp.Hits, "csharp", "RefundPolicy") {
		t.Errorf("find_symbol RefundPolicy = %v, want the class Broken.cs still yields", hitLabels(rp.Hits))
	}

	for _, q := range []struct{ query, lang, want string }{
		{"invoice charging", "csharp", ""},
		{"build_rows", "python", "build_rows"},
	} {
		sg := callTool[mcpserver.SearchCodePayload](t, c, "search_code", map[string]any{"query": q.query, "language": q.lang})
		if sg.Degradation.Degraded {
			t.Errorf("search_code %q %s degraded: %+v", q.query, q.lang, sg.Degradation)
		}
		if sg.Language != q.lang || sg.Total < 1 {
			t.Errorf("search_code %q %s: language %q total %d, want >= 1 hit", q.query, q.lang, sg.Language, sg.Total)
		}
		for _, h := range sg.Hits {
			if h.Language != q.lang {
				t.Errorf("search_code %q %s leaked %s:%s", q.query, q.lang, h.Language, h.Name)
			}
		}
		if q.want != "" && !hasLangHit(sg.Hits, q.lang, q.want) {
			t.Errorf("search_code %q %s = %v, want %s", q.query, q.lang, hitLabels(sg.Hits), q.want)
		}
	}

	ns := firstPackage(callTool[mcpserver.PackageSummaryListPayload](t, c, "get_package_summary", map[string]any{"package_name": "Acme.Billing", "language": "csharp"}))
	if ns.PackageName != "Acme.Billing" || ns.Language != "csharp" || !exportsName(ns.ExportedSymbols, "InvoiceService") {
		t.Errorf("get_package_summary Acme.Billing = %+v, want InvoiceService exported", ns)
	}
	mod := firstPackage(callTool[mcpserver.PackageSummaryListPayload](t, c, "get_package_summary", map[string]any{"package_name": "reports.service"}))
	if mod.PackageName != "reports.service" || !exportsName(mod.ExportedSymbols, "make_report") || !exportsName(mod.ExportedSymbols, "SalesReport") {
		t.Errorf("get_package_summary reports.service = %+v, want make_report and SalesReport exported", mod)
	}
	for _, hidden := range []string{"_private_helper", "BaseReport", "build_rows"} {
		if exportsName(mod.ExportedSymbols, hidden) {
			t.Errorf("get_package_summary reports.service exports %s; __all__ lists only SalesReport and make_report: %v", hidden, mod.ExportedSymbols)
		}
	}

	paths := queryStrings(t, db, "SELECT path FROM "+table(schema, "files")+" ORDER BY path")
	for _, want := range []string{"services/billing/InvoiceService.cs", "services/billing/Broken.cs", "services/reports/reports/service.py", "services/notify/notify/send.py"} {
		if !slices.Contains(paths, want) {
			t.Errorf("files lacks %s: %v", want, paths)
		}
	}
	excluded := []string{"/bin/", "/obj/", "/.venv/", "_pb2.py", ".g.cs", "/tests/", "billing.Tests/"}
	for _, p := range paths {
		for _, bad := range excluded {
			if strings.Contains("/"+p, bad) {
				t.Errorf("files contains excluded path %s (matches %q)", p, bad)
			}
		}
	}
	for _, name := range []string{"BinDebugArtifact", "ObjArtifact", "venv_only_helper", "GeneratedBillingApiClient", "InvoiceServiceTests", "test_build_rows_drops_zero_amounts"} {
		if fs := callTool[mcpserver.FindSymbolPayload](t, c, "find_symbol", map[string]any{"name": name}); fs.Total != 0 {
			t.Errorf("find_symbol %s (defined only in an excluded file) = %v, want no hits", name, hitLabels(fs.Hits))
		}
	}
}

// checkMultiLangCalls covers US2: syntax call edges are inferred for one
// candidate, ambiguous for 2..cap, absent over the cap, and never cross projects.
func checkMultiLangCalls(t *testing.T, c *client.Client) {
	tax := symbolContext(t, c, "ComputeTax", "csharp")
	if !hasTrustedHit(tax.Callers, "Charge", "syntax", "inferred") {
		t.Errorf("ComputeTax callers = %v, want Charge with syntax/inferred", trustLabels(tax.Callers))
	}

	pub := symbolContext(t, c, "Publish", "csharp")
	var renders []mcpserver.SymbolHit
	for _, h := range pub.Callees {
		switch h.Name {
		case "Render":
			renders = append(renders, h)
		case "Notify":
			t.Errorf("Publish has a Notify callee %+v; 6 candidates exceed the cap of 5", h)
		}
	}
	if len(renders) != 2 {
		t.Errorf("Publish Render callees = %v, want exactly 2", trustLabels(renders))
	}
	for _, h := range renders {
		if h.Provenance != "syntax" || h.ConfidenceClass != "ambiguous" || h.Evidence.FilePath != "services/billing/Views.cs" {
			t.Errorf("Publish Render callee %+v, want syntax/ambiguous in services/billing/Views.cs", h)
		}
	}
	if len(renders) == 2 && renders[0].Evidence.LineStart == renders[1].Evidence.LineStart {
		t.Errorf("Publish Render callees are the same symbol twice: %+v", renders)
	}
	if pub.Trust == nil || pub.Trust.WorstClass != "ambiguous" {
		t.Errorf("Publish trust = %+v, want worst_class ambiguous", pub.Trust)
	}

	mk := symbolContext(t, c, "make_report", "python")
	wantCallees := map[string]string{"save": "services/reports/reports/util.py", "build_rows": "services/reports/reports/service.py"}
	for name, file := range wantCallees {
		found := false
		for _, h := range mk.Callees {
			if h.Name == name && h.Evidence.FilePath == file && h.Provenance == "syntax" && h.ConfidenceClass == "inferred" {
				found = true
			}
		}
		if !found {
			t.Errorf("make_report callees = %v, want %s in %s with syntax/inferred", trustLabels(mk.Callees), name, file)
		}
	}
	for _, h := range mk.Callees {
		if strings.HasPrefix(h.Evidence.FilePath, "services/notify/") {
			t.Errorf("make_report callee %s resolves into another project: %s", h.Name, h.Evidence.FilePath)
		}
	}
}

// checkMultiLangHierarchy covers US3: implementors, bases and derived types.
func checkMultiLangHierarchy(t *testing.T, c *client.Client) {
	repo := symbolContext(t, c, "IRepo", "csharp")
	if got := names(repo.Implementors); strings.Join(got, ",") != "MemRepo,SqlRepo" {
		t.Errorf("IRepo implementors = %v, want MemRepo and SqlRepo", got)
	}
	base := symbolContext(t, c, "ServiceBase", "csharp")
	if got := names(base.Derived); strings.Join(got, ",") != "InvoiceService" {
		t.Errorf("ServiceBase derived = %v, want InvoiceService", got)
	}
	svc := symbolContext(t, c, "InvoiceService", "csharp")
	if !slices.Contains(names(svc.Bases), "ServiceBase") {
		t.Errorf("InvoiceService bases = %v, want ServiceBase", names(svc.Bases))
	}
	report := symbolContext(t, c, "BaseReport", "python")
	if got := names(report.Derived); strings.Join(got, ",") != "SalesReport,TaxReport" {
		t.Errorf("BaseReport derived = %v, want SalesReport and TaxReport", got)
	}
	for _, group := range [][]mcpserver.SymbolHit{repo.Implementors, base.Derived, svc.Bases, report.Derived} {
		for _, h := range group {
			if h.Provenance != "syntax" || h.ConfidenceClass == "" {
				t.Errorf("hierarchy hit %s trust = %q/%q, want syntax with a confidence class", h.Name, h.Provenance, h.ConfidenceClass)
			}
		}
	}
}

// checkMultiLangHistoryKnowledge covers US4: history and coupling on .cs and
// .py paths, and knowledge anchored to C# and Python SCIP ids.
func checkMultiLangHistoryKnowledge(t *testing.T, c *client.Client, db, schema string) {
	csFile, pyFile := "services/billing/InvoiceService.cs", "services/reports/reports/service.py"
	for file, partner := range map[string]string{csFile: pyFile, pyFile: csFile} {
		ch := callTool[mcpserver.ChangeHistoryPayload](t, c, "get_change_history", map[string]any{"name": file})
		if ch.TargetKind != "file" || len(ch.Records) != 3 {
			t.Errorf("get_change_history %s: kind %q, %d records, want file with 3 (%+v)", file, ch.TargetKind, len(ch.Records), ch)
		}
		cp := callTool[mcpserver.CouplingPayload](t, c, "get_coupling", map[string]any{"name": file})
		var coupled []string
		for _, e := range cp.Coupled {
			coupled = append(coupled, e.FilePath)
		}
		if cp.NotFound || !slices.Contains(coupled, partner) || !slices.Contains(coupled, "widget/widget.go") {
			t.Errorf("get_coupling %s = %v (not_found=%v), want %s and widget/widget.go", file, coupled, cp.NotFound, partner)
		}
	}

	// Check the SCIP ids the index actually produced before anchoring to them.
	const csScip = "csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#Charge(Invoice)."
	chargeScips := queryStrings(t, db, `SELECT s.scip_symbol FROM `+table(schema, "symbols")+` s JOIN `+table(schema, "files")+` f ON f.id = s.file_id
		WHERE s.name = 'Charge' AND f.path = $1 AND s.roles <> 0 ORDER BY 1`, csFile)
	if !slices.Contains(chargeScips, csScip) {
		t.Fatalf("Charge scip_symbols = %v, want %q", chargeScips, csScip)
	}
	pyScip := symbolContext(t, c, "make_report", "python").Target.ScipSymbol
	if pyScip != "python services/reports reports.service . make_report()." {
		t.Fatalf("make_report scip_symbol = %q, want %q", pyScip, "python services/reports reports.service . make_report().")
	}

	for i, scip := range []string{csScip, pyScip} {
		title := fmt.Sprintf("smoke: multilang anchor %d", i)
		sk := callTool[mcpserver.SaveKnowledgePayload](t, c, "save_knowledge", map[string]any{
			"category": "lesson", "title": title, "body": "Anchored to " + scip,
			"anchors": []map[string]string{{"type": "symbol", "ref": scip}},
		})
		if sk.ID <= 0 || sk.AnchorsResolved != 1 || len(sk.AnchorsUnresolved) != 0 {
			t.Errorf("save_knowledge anchored to %q = %+v, want 1 anchor resolved", scip, sk)
		}
		kq := callTool[mcpserver.SearchKnowledgePayload](t, c, "search_knowledge",
			map[string]any{"anchor_type": "symbol", "anchor_ref": scip})
		found := false
		for _, e := range kq.Entries {
			if e.ID == sk.ID && e.Title == title {
				found = true
			}
		}
		if !found {
			t.Errorf("search_knowledge anchor %q = %+v, want entry %d %q", scip, kq.Entries, sk.ID, title)
		}
	}
}

// symbolContext calls get_symbol_context and checks it resolved to a symbol
// named name in lang.
func symbolContext(t *testing.T, c *client.Client, name, lang string) mcpserver.SymbolContextPayload {
	t.Helper()
	sc := callTool[mcpserver.SymbolContextPayload](t, c, "get_symbol_context", map[string]any{"name": name})
	if sc.Ambiguous {
		// A C# class and its constructor share a name: resolve to the one
		// non-constructor candidate in this language by its exact id.
		var scips []string
		for _, h := range sc.Candidates {
			if h.Name == name && h.Language == lang && h.Kind != "constructor" {
				scips = append(scips, h.ScipSymbol)
			}
		}
		if len(scips) != 1 {
			t.Fatalf("get_symbol_context %s ambiguous: %d non-constructor %s candidates in %+v", name, len(scips), lang, sc.Candidates)
		}
		sc = callTool[mcpserver.SymbolContextPayload](t, c, "get_symbol_context", map[string]any{"scip_symbol": scips[0]})
	}
	if sc.NotFound || sc.Target.Name != name || sc.Target.Language != lang {
		t.Fatalf("get_symbol_context %s: not_found=%v target=%+v, want a %s symbol", name, sc.NotFound, sc.Target, lang)
	}
	return sc
}

func hasLangHit(hits []mcpserver.SymbolHit, lang, name string) bool {
	for _, h := range hits {
		if h.Language == lang && h.Name == name {
			return true
		}
	}
	return false
}

func hasTrustedHit(hits []mcpserver.SymbolHit, name, provenance, class string) bool {
	for _, h := range hits {
		if h.Name == name && h.Provenance == provenance && h.ConfidenceClass == class {
			return true
		}
	}
	return false
}

// names returns the sorted hit names.
func names(hits []mcpserver.SymbolHit) []string {
	out := []string{}
	for _, h := range hits {
		out = append(out, h.Name)
	}
	sort.Strings(out)
	return out
}

func hitLabels(hits []mcpserver.SymbolHit) []string {
	out := []string{}
	for _, h := range hits {
		out = append(out, h.Language+":"+h.Kind+":"+h.Name+"@"+h.Evidence.FilePath)
	}
	return out
}

func trustLabels(hits []mcpserver.SymbolHit) []string {
	out := []string{}
	for _, h := range hits {
		out = append(out, fmt.Sprintf("%s@%s:%d(%s/%s)", h.Name, h.Evidence.FilePath, h.Evidence.LineStart, h.Provenance, h.ConfidenceClass))
	}
	return out
}

// exportsName reports whether an exported_symbols entry declares name. Entries
// are signatures such as "class SalesReport(BaseReport)", so name must follow
// the start or whitespace and end at the end, whitespace, "(", "<" or ":".
func exportsName(items []string, name string) bool {
	re := regexp.MustCompile(`(^|\s)` + regexp.QuoteMeta(name) + `($|[\s(<:])`)
	for _, s := range items {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

func hasHit(hits []mcpserver.SymbolHit, name string) bool {
	for _, h := range hits {
		if h.Name == name {
			return true
		}
	}
	return false
}

// hasEdge reports whether any hit's symbol name is name or ends in ".name".
func hasEdge(hits []mcpserver.TableEdgeHit, name string) bool {
	for _, h := range hits {
		if h.Name == name || strings.HasSuffix(h.Name, "."+name) {
			return true
		}
	}
	return false
}

// firstPackage returns a summary's first package, or the zero value.
func firstPackage(p mcpserver.PackageSummaryListPayload) mcpserver.PackageSummary {
	if len(p.Packages) == 0 {
		return mcpserver.PackageSummary{}
	}
	return p.Packages[0]
}
