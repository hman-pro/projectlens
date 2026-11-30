//go:build integration

package indexer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/gitenv"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/migrations"
)

// Integration tests for the multi-language code stage (T020, T041). Each
// test copies testdata/smoke-repo into a temp git repo and indexes it into a
// throwaway schema that is dropped afterwards; no existing schema is read or
// written. Embedding and summarization are off (nil providers).

const (
	csBilling = "csharp services/billing/Billing.csproj Acme.Billing . "
	pyReports = "python services/reports reports.service . "
)

// scratchIndexDB migrates a fresh schema and returns a pool pinned to it.
func scratchIndexDB(t *testing.T, prefix string) *storage.DB {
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
	schema := fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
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
	return db
}

// gitEnv is a hermetic environment for fixture git commands.
func gitEnv() []string {
	return append(gitenv.ScrubStrict(os.Environ()),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// commitAll stages every change in dir (including deletions) and commits.
func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
}

// fixtureRepo copies testdata/smoke-repo into a temp git repo, adds the
// build-output files that must be excluded (README-fixture.md), applies
// mutate (may be nil) and commits.
func fixtureRepo(t *testing.T, mutate func(dir string)) string {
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
	for rel, body := range map[string]string{
		"services/billing/bin/Debug/Gen.cs": "namespace Acme.Billing; public class GenFromBin { }\n",
		"services/billing/obj/X.cs":         "namespace Acme.Billing; public class FromObj { }\n",
		"services/reports/.venv/lib/x.py":   "def from_venv():\n    pass\n",
	} {
		writeFile(t, filepath.Join(dst, rel), body)
	}
	if mutate != nil {
		mutate(dst)
	}
	runGit(t, dst, "init", "-q", "-b", "main")
	commitAll(t, dst, "fixture")
	return dst
}

func removeAll(t *testing.T, dir string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		if err := os.RemoveAll(filepath.Join(dir, rel)); err != nil {
			t.Fatalf("remove %s: %v", rel, err)
		}
	}
}

func runIndexer(t *testing.T, db *storage.DB, repo string, full bool) *Stats {
	t.Helper()
	stats, err := New(db, nil, nil, repo, classifier.DefaultConfig(), Options{}).Run(context.Background(), full)
	if err != nil {
		t.Fatalf("Run(full=%v): %v", full, err)
	}
	return stats
}

// queryStrings runs a query whose rows are one text column each and returns
// them sorted byte-wise, independent of the database collation.
func queryStrings(t *testing.T, db *storage.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.Pool.Query(context.Background(), query, args...)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	sort.Strings(out)
	return out
}

// edgeRows renders every symbol→symbol edge as
// "src|dst|type|provenance|class|confidence|properties" with SCIP endpoints.
func edgeRows(t *testing.T, db *storage.DB, where string) []string {
	t.Helper()
	return queryStrings(t, db, `
		SELECT concat_ws('|', ss.scip_symbol, ts.scip_symbol, e.edge_type,
		       COALESCE(e.provenance, ''), COALESCE(e.confidence_class, ''),
		       COALESCE(round(e.confidence::numeric, 4)::text, ''),
		       COALESCE(e.properties::text, ''))
		FROM edges e
		JOIN symbols ss ON e.source_type = 'symbol' AND ss.id = e.source_id
		JOIN symbols ts ON e.target_type = 'symbol' AND ts.id = e.target_id
		WHERE `+where+`
		ORDER BY 1`)
}

// syntaxEdges returns "src -> dst type class n step" for provenance syntax.
func syntaxEdges(t *testing.T, db *storage.DB) []string {
	t.Helper()
	return queryStrings(t, db, `
		SELECT ss.scip_symbol || ' -> ' || ts.scip_symbol || ' ' || e.edge_type || ' ' ||
		       e.confidence_class || ' ' || (e.properties->>'candidates') || ' ' || (e.properties->>'narrowed_by')
		FROM edges e
		JOIN symbols ss ON ss.id = e.source_id
		JOIN symbols ts ON ts.id = e.target_id
		WHERE e.provenance = 'syntax'
		ORDER BY 1`)
}

// edgesFrom filters syntaxEdges to one source SCIP and an edge type.
func edgesFrom(all []string, src, edgeType string) []string {
	out := []string{}
	for _, e := range all {
		if strings.HasPrefix(e, src+" -> ") && strings.Contains(e, " "+edgeType+" ") {
			out = append(out, strings.TrimPrefix(e, src+" -> "))
		}
	}
	sort.Strings(out) // byte order, independent of the database collation
	return out
}

func codeLanguages(t *testing.T, db *storage.DB) map[string]any {
	t.Helper()
	runs, err := db.GetLatestRunsByStage(context.Background())
	if err != nil {
		t.Fatalf("latest runs: %v", err)
	}
	run, ok := runs["code"]
	if !ok {
		t.Fatalf("no code run recorded")
	}
	if run.Status != "completed" {
		t.Fatalf("code run status = %q (%s), want completed", run.Status, run.ErrorText)
	}
	langs, _ := run.Metrics["languages"].(map[string]any)
	return langs
}

func langStatus(t *testing.T, langs map[string]any, lang string) map[string]any {
	t.Helper()
	st, ok := langs[lang].(map[string]any)
	if !ok {
		t.Fatalf("metrics.languages.%s missing: %v", lang, langs)
	}
	return st
}

// TestIndexer_Polyglot is T020 + T041 on the full fixture: C# and Python
// rows are stored with language, SCIP id, export flag, package and roles;
// excluded paths are absent; syntax edges carry honest trust labels and
// never cross a project; metrics carry a per-language breakdown.
func TestIndexer_Polyglot(t *testing.T) {
	db := scratchIndexDB(t, "ix_poly")
	ctx := context.Background()
	repo := fixtureRepo(t, nil)
	runIndexer(t, db, repo, true)

	// Files: languages and package names; excluded paths absent.
	files := queryStrings(t, db, `SELECT path || '|' || language || '|' || package_name FROM files ORDER BY path`)
	wantFiles := []string{
		"main.go|go|main",
		"services/billing/Broken.cs|csharp|Acme.Billing",
		"services/billing/IRepo.cs|csharp|Acme.Billing",
		"services/billing/Invoice.cs|csharp|Acme.Billing",
		"services/billing/InvoiceService.cs|csharp|Acme.Billing",
		"services/billing/Ledger.Posting.cs|csharp|Acme.Billing",
		"services/billing/Ledger.cs|csharp|Acme.Billing",
		"services/billing/Notifiers.cs|csharp|Acme.Billing",
		"services/billing/Repos.cs|csharp|Acme.Billing",
		"services/billing/ServiceBase.cs|csharp|Acme.Billing",
		"services/billing/Views.cs|csharp|Acme.Billing",
		"services/notify/notify/__init__.py|python|notify",
		"services/notify/notify/send.py|python|notify.send",
		"services/reports/reports/__init__.py|python|reports",
		"services/reports/reports/service.py|python|reports.service",
		"services/reports/reports/util.py|python|reports.util",
		"widget/widget.go|go|widget",
	}
	if !reflect.DeepEqual(files, wantFiles) {
		t.Errorf("files =\n%s\nwant\n%s", strings.Join(files, "\n"), strings.Join(wantFiles, "\n"))
	}
	for _, name := range []string{"GenFromBin", "FromObj", "from_venv", "GeneratedBillingApiClient", "InvoiceServiceTests"} {
		if got := queryStrings(t, db, `SELECT name FROM symbols WHERE name = $1`, name); len(got) != 0 {
			t.Errorf("excluded symbol %s was indexed", name)
		}
	}

	// Symbols: "scip|package|exported|roles" for a sample of each language.
	symRows := queryStrings(t, db, `
		SELECT s.scip_symbol || '|' || s.language || '|' || s.package_name || '|' || s.exported || '|' || s.roles || '|' || f.path
		FROM symbols s JOIN files f ON f.id = s.file_id ORDER BY 1`)
	for _, want := range []string{
		csBilling + "InvoiceService#Charge(Invoice).|csharp|Acme.Billing|true|1|services/billing/InvoiceService.cs",
		csBilling + "InvoiceService#Charge(Invoice,decimal).|csharp|Acme.Billing|true|1|services/billing/InvoiceService.cs",
		csBilling + "InvoiceService#PickView(string).|csharp|Acme.Billing|false|1|services/billing/InvoiceService.cs",
		csBilling + "IRepo#|csharp|Acme.Billing|true|1|services/billing/IRepo.cs",
		// Partial Ledger: the byte-wise first path is canonical.
		csBilling + "Ledger#|csharp|Acme.Billing|true|1|services/billing/Ledger.Posting.cs",
		csBilling + "Ledger#|csharp|Acme.Billing|true|0|services/billing/Ledger.cs",
		csBilling + "RefundPolicy#|csharp|Acme.Billing|true|1|services/billing/Broken.cs",
		pyReports + "make_report().|python|reports.service|true|1|services/reports/reports/service.py",
		pyReports + "SalesReport#|python|reports.service|true|1|services/reports/reports/service.py",
		pyReports + "BaseReport#|python|reports.service|false|1|services/reports/reports/service.py",
		pyReports + "_private_helper().|python|reports.service|false|1|services/reports/reports/service.py",
		"python services/reports reports.util . save().|python|reports.util|true|1|services/reports/reports/util.py",
		"go . widget . NewWidget|go|widget|true|1|widget/widget.go",
		"go . widget . SQLStore.Save()|go|widget|true|1|widget/widget.go",
	} {
		if !contains(symRows, want) {
			t.Errorf("missing symbol row %q", want)
		}
	}

	// Syntax edges (T041).
	edges := syntaxEdges(t, db)
	if got := edgesFrom(edges, csBilling+"InvoiceService#Charge(Invoice).", "calls"); !contains(got, csBilling+"ServiceBase#ComputeTax(decimal). calls inferred 1 class") {
		t.Errorf("ComputeTax caller edges = %v", got)
	}
	render := []string{}
	for _, e := range edgesFrom(edges, csBilling+"InvoiceService#Publish(Invoice,string).", "calls") {
		if strings.Contains(e, "#Render(") {
			render = append(render, e)
		}
	}
	wantRender := []string{
		csBilling + "InvoiceHtmlView#Render(Invoice). calls ambiguous 2 module",
		csBilling + "InvoicePdfView#Render(Invoice). calls ambiguous 2 module",
	}
	if !reflect.DeepEqual(render, wantRender) {
		t.Errorf("Render edges = %v, want %v", render, wantRender)
	}
	for _, e := range edges {
		if strings.Contains(e, "#Notify(") {
			t.Errorf("Notify (6 candidates > cap 5) produced edge %q", e)
		}
	}
	if got := edgesFrom(edges, pyReports+"make_report().", "calls"); !contains(got, "python services/reports reports.util . save(). calls inferred 1 import") {
		t.Errorf("make_report save edge missing: %v", got)
	}
	if got := edgesFrom(edges, csBilling+"SqlRepo#", "implements"); !reflect.DeepEqual(got, []string{csBilling + "IRepo# implements inferred 1 module"}) {
		t.Errorf("SqlRepo implements = %v", got)
	}
	if got := edgesFrom(edges, pyReports+"SalesReport#", "inherits"); !reflect.DeepEqual(got, []string{pyReports + "BaseReport# inherits inferred 1 file"}) {
		t.Errorf("SalesReport inherits = %v", got)
	}
	// Never across projects or languages.
	if cross := queryStrings(t, db, `
		SELECT sf.path || ' -> ' || tf.path FROM edges e
		JOIN symbols ss ON ss.id = e.source_id JOIN files sf ON sf.id = ss.file_id
		JOIN symbols ts ON ts.id = e.target_id JOIN files tf ON tf.id = ts.file_id
		WHERE e.source_type = 'symbol' AND e.target_type = 'symbol'
		  AND (ss.language <> ts.language
		    OR (sf.path LIKE 'services/reports/%' AND tf.path NOT LIKE 'services/reports/%')
		    OR (sf.path LIKE 'services/notify/%' AND tf.path NOT LIKE 'services/notify/%'))`); len(cross) != 0 {
		t.Errorf("edges cross a project or language: %v", cross)
	}
	// Every syntax edge row carries confidence 0.8/n.
	if bad := queryStrings(t, db, `
		SELECT id::text FROM edges WHERE provenance = 'syntax'
		  AND abs(confidence - 0.8 / (properties->>'candidates')::int) > 0.0001`); len(bad) != 0 {
		t.Errorf("syntax edges with wrong confidence: %v", bad)
	}

	// Per-language metrics (T027).
	langs := codeLanguages(t, db)
	for lang, files := range map[string]float64{"go": 2, "csharp": 10, "python": 5} {
		st := langStatus(t, langs, lang)
		if st["files"] != files || st["status"] != "ok" {
			t.Errorf("languages.%s = %v, want files %v status ok", lang, st, files)
		}
		if st["symbols"].(float64) <= 0 || st["edges"].(float64) <= 0 {
			t.Errorf("languages.%s = %v, want symbols and edges > 0", lang, st)
		}
		if _, ok := st["reason"]; ok {
			t.Errorf("languages.%s has a reason while ok: %v", lang, st)
		}
	}
	nSyntax := len(queryStrings(t, db, `SELECT id::text FROM edges WHERE provenance = 'syntax'`))
	gotSyntax := langStatus(t, langs, "csharp")["edges"].(float64) + langStatus(t, langs, "python")["edges"].(float64)
	if int(gotSyntax) != nSyntax {
		t.Errorf("csharp+python edges metric = %v, stored syntax edges = %d", gotSyntax, nSyntax)
	}

	// SC-004: a second full run gives identical (language, scip) sets and
	// identical edges.
	symsBefore := queryStrings(t, db, `SELECT language || ' ' || scip_symbol || ' ' || roles FROM symbols ORDER BY 1`)
	edgesBefore := edgeRows(t, db, "true")
	runIndexer(t, db, repo, true)
	if got := queryStrings(t, db, `SELECT language || ' ' || scip_symbol || ' ' || roles FROM symbols ORDER BY 1`); !reflect.DeepEqual(got, symsBefore) {
		t.Errorf("second full run changed symbols:\n%s", diffLines(symsBefore, got))
	}
	if got := edgeRows(t, db, "true"); !reflect.DeepEqual(got, edgesBefore) {
		t.Errorf("second full run changed edges:\n%s", diffLines(edgesBefore, got))
	}

	// An incremental run with nothing changed is a no-op.
	stats := runIndexer(t, db, repo, false)
	if stats.FilesProcessed != 0 {
		t.Errorf("unchanged incremental run processed %d files", stats.FilesProcessed)
	}
	_ = ctx
}

// TestIndexer_GoRowsUnchanged is SC-005/FR-026 on the fixture: the Go rows
// of the mixed fixture equal those of the same fixture with every C# and
// Python file removed.
func TestIndexer_GoRowsUnchanged(t *testing.T) {
	goOnly := scratchIndexDB(t, "ix_goonly")
	mixed := scratchIndexDB(t, "ix_mixed")
	runIndexer(t, goOnly, fixtureRepo(t, func(dir string) { removeAll(t, dir, "services") }), true)
	runIndexer(t, mixed, fixtureRepo(t, nil), true)

	queries := map[string]string{
		"files": `SELECT concat_ws('|', path, package_name, checksum, language, is_generated, is_test, line_count, heuristic_summary)
			FROM files WHERE language = 'go' ORDER BY 1`,
		"symbols": `SELECT concat_ws('|', f.path, s.scip_symbol, s.name, s.kind, s.package_name, s.receiver, s.signature,
			s.doc_comment, s.line_start, s.line_end, s.checksum, s.roles, s.exported, s.language)
			FROM symbols s JOIN files f ON f.id = s.file_id WHERE s.language = 'go' ORDER BY 1`,
		"chunks": `SELECT concat_ws('|', s.scip_symbol, c.token_count, c.source_type, c.content)
			FROM chunks c JOIN symbols s ON s.id = c.symbol_id WHERE s.language = 'go' ORDER BY 1`,
	}
	for name, q := range queries {
		a, b := queryStrings(t, goOnly, q), queryStrings(t, mixed, q)
		if len(a) == 0 {
			t.Errorf("%s: Go-only baseline is empty", name)
		}
		if !reflect.DeepEqual(a, b) {
			t.Errorf("Go %s differ between Go-only and mixed fixture:\n%s", name, diffLines(a, b))
		}
	}
	goEdges := "ss.language = 'go' OR ts.language = 'go'"
	a, b := edgeRows(t, goOnly, goEdges), edgeRows(t, mixed, goEdges)
	if len(a) == 0 {
		t.Errorf("Go-only baseline has no edges")
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("Go edges differ between Go-only and mixed fixture:\n%s", diffLines(a, b))
	}
}

// TestIndexer_NoGo checks FR-002: with every Go file removed the run still
// completes, and Go is absent from the per-language metrics.
func TestIndexer_NoGo(t *testing.T) {
	db := scratchIndexDB(t, "ix_nogo")
	repo := fixtureRepo(t, func(dir string) { removeAll(t, dir, "main.go", "widget", "go.mod") })
	runIndexer(t, db, repo, true)

	langs := codeLanguages(t, db)
	if _, ok := langs["go"]; ok {
		t.Errorf("languages has go for a repo without Go: %v", langs)
	}
	if st := langStatus(t, langs, "csharp"); st["status"] != "ok" {
		t.Errorf("csharp status = %v", st)
	}
	if got := queryStrings(t, db, `SELECT DISTINCT language FROM symbols ORDER BY 1`); !reflect.DeepEqual(got, []string{"csharp", "python"}) {
		t.Errorf("symbol languages = %v", got)
	}
	if n := len(syntaxEdges(t, db)); n == 0 {
		t.Error("no syntax edges without Go")
	}
}

// TestIndexer_BrokenGoDegradesOnlyGo checks FR-003: a Go file that fails to
// load marks only the Go stage degraded, with a reason; C# and Python are
// indexed and resolved as usual and the run completes.
func TestIndexer_BrokenGoDegradesOnlyGo(t *testing.T) {
	db := scratchIndexDB(t, "ix_brokengo")
	repo := fixtureRepo(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "widget", "broken.go"), "package widget\n\nfunc Broken( {\n")
	})
	runIndexer(t, db, repo, true)

	langs := codeLanguages(t, db)
	goSt := langStatus(t, langs, "go")
	if goSt["status"] != "degraded" || goSt["reason"] == nil || goSt["reason"] == "" {
		t.Errorf("languages.go = %v, want degraded with a reason", goSt)
	}
	for _, lang := range []string{"csharp", "python"} {
		if st := langStatus(t, langs, lang); st["status"] != "ok" || st["symbols"].(float64) <= 0 {
			t.Errorf("languages.%s = %v, want ok with symbols", lang, st)
		}
	}
	if n := len(syntaxEdges(t, db)); n == 0 {
		t.Error("no syntax edges with a broken Go file")
	}
	// Go files whose symbols could not be read are not recorded as indexed,
	// so the next run retries them.
	if got := queryStrings(t, db, `SELECT path FROM files WHERE language = 'go'`); len(got) != 0 {
		t.Errorf("Go files stored despite the failed Go parse: %v", got)
	}
}

// TestIndexer_NoSupportedFiles checks T027: a repo with no Go, C# or Python
// file completes with an explicit outcome instead of a silent success.
func TestIndexer_NoSupportedFiles(t *testing.T) {
	db := scratchIndexDB(t, "ix_empty")
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "README.md"), "# nothing to index\n")
	runGit(t, repo, "init", "-q", "-b", "main")
	commitAll(t, repo, "readme")

	stats := runIndexer(t, db, repo, true)
	if stats.Outcome != OutcomeNoSupportedFiles {
		t.Errorf("Outcome = %q, want %q", stats.Outcome, OutcomeNoSupportedFiles)
	}
	runs, err := db.GetLatestRunsByStage(context.Background())
	if err != nil {
		t.Fatalf("latest runs: %v", err)
	}
	run, ok := runs["code"]
	if !ok || run.Status != "completed" || run.Metrics["outcome"] != OutcomeNoSupportedFiles {
		t.Errorf("code run = %+v, want completed with outcome %q", run, OutcomeNoSupportedFiles)
	}
}

// TestIndexer_IncrementalReresolves is FR-027 (T041): after an incremental
// run, edges equal those of a full run over the same tree. A second
// build_rows in reports turns the inferred make_report → build_rows edge
// ambiguous; a new Post on another Acme.Billing class turns the unchanged
// InvoiceService.cs's Charge → Post edge ambiguous; deleting Views.cs drops
// every edge of its symbols. Deleting the canonical part of the partial
// Ledger promotes the remaining, unchanged part, and a new part that sorts
// first demotes it again.
func TestIndexer_IncrementalReresolves(t *testing.T) {
	db := scratchIndexDB(t, "ix_incr")
	repo := fixtureRepo(t, nil)
	runIndexer(t, db, repo, true)

	charge := csBilling + "InvoiceService#Charge(Invoice,decimal)."
	before := syntaxEdges(t, db)
	if got := edgesFrom(before, pyReports+"make_report().", "calls"); !contains(got, pyReports+"build_rows(). calls inferred 1 file") {
		t.Fatalf("baseline make_report → build_rows not inferred: %v", got)
	}
	if got := edgesFrom(before, charge, "calls"); !contains(got, csBilling+"Ledger#Post(Invoice,decimal). calls inferred 1 module") {
		t.Fatalf("baseline Charge → Post not inferred: %v", got)
	}

	// Step 1: change service.py, add a C# file, delete Views.cs.
	f, err := os.OpenFile(filepath.Join(repo, "services/reports/reports/service.py"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n\ndef build_rows(data):\n    return list(data.items())\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	writeFile(t, filepath.Join(repo, "services/billing/Journal.cs"),
		"namespace Acme.Billing;\n\npublic class Journal\n{\n    public decimal Post(Invoice invoice, decimal amount) => amount;\n}\n")
	removeAll(t, repo, "services/billing/Views.cs")
	commitAll(t, repo, "step 1")
	runIndexer(t, db, repo, false)

	after := syntaxEdges(t, db)
	wantRows := []string{
		pyReports + "build_rows(). calls ambiguous 2 file",
		pyReports + "build_rows().[2] calls ambiguous 2 file",
	}
	var gotRows []string
	for _, e := range edgesFrom(after, pyReports+"make_report().", "calls") {
		if strings.Contains(e, "build_rows") {
			gotRows = append(gotRows, e)
		}
	}
	if !reflect.DeepEqual(gotRows, wantRows) {
		t.Errorf("make_report → build_rows after change = %v, want %v", gotRows, wantRows)
	}
	var gotPost []string
	for _, e := range edgesFrom(after, charge, "calls") {
		if strings.Contains(e, "#Post(") {
			gotPost = append(gotPost, e)
		}
	}
	wantPost := []string{
		csBilling + "Journal#Post(Invoice,decimal). calls ambiguous 2 module",
		csBilling + "Ledger#Post(Invoice,decimal). calls ambiguous 2 module",
	}
	if !reflect.DeepEqual(gotPost, wantPost) {
		t.Errorf("unchanged Charge → Post after change = %v, want %v", gotPost, wantPost)
	}
	for _, e := range after {
		if strings.Contains(e, "InvoicePdfView") || strings.Contains(e, "InvoiceHtmlView") {
			t.Errorf("edge of a deleted symbol survived: %q", e)
		}
	}
	assertNoOrphanEdges(t, db)
	assertMatchesFullRun(t, db, repo)

	// Step 2: delete the canonical Ledger part; the unchanged Ledger.cs part
	// becomes canonical.
	removeAll(t, repo, "services/billing/Ledger.Posting.cs")
	commitAll(t, repo, "step 2")
	runIndexer(t, db, repo, false)
	if got := queryStrings(t, db, `
		SELECT f.path || '|' || s.roles FROM symbols s JOIN files f ON f.id = s.file_id
		WHERE s.scip_symbol = $1`, csBilling+"Ledger#"); !reflect.DeepEqual(got, []string{"services/billing/Ledger.cs|1"}) {
		t.Errorf("Ledger# rows after deleting the canonical part = %v", got)
	}
	assertNoOrphanEdges(t, db)
	assertMatchesFullRun(t, db, repo)

	// Step 3: a new part that sorts first takes over; the unchanged
	// Ledger.cs part is demoted.
	writeFile(t, filepath.Join(repo, "services/billing/Ledger.Audit.cs"),
		"namespace Acme.Billing;\n\npublic partial class Ledger\n{\n    public void Audit() { }\n}\n")
	commitAll(t, repo, "step 3")
	runIndexer(t, db, repo, false)
	if got := queryStrings(t, db, `
		SELECT f.path || '|' || s.roles FROM symbols s JOIN files f ON f.id = s.file_id
		WHERE s.scip_symbol = $1`, csBilling+"Ledger#"); !reflect.DeepEqual(got, []string{"services/billing/Ledger.Audit.cs|1", "services/billing/Ledger.cs|0"}) {
		t.Errorf("Ledger# rows after adding a first-sorting part = %v", got)
	}
	assertNoOrphanEdges(t, db)
	assertMatchesFullRun(t, db, repo)
}

// assertNoOrphanEdges fails when a non-knowledge edge points at a symbol
// that no longer exists.
func assertNoOrphanEdges(t *testing.T, db *storage.DB) {
	t.Helper()
	if got := queryStrings(t, db, `
		SELECT e.id::text FROM edges e
		WHERE (e.source_type = 'symbol' AND NOT EXISTS (SELECT 1 FROM symbols s WHERE s.id = e.source_id))
		   OR (e.target_type = 'symbol' AND NOT EXISTS (SELECT 1 FROM symbols s WHERE s.id = e.target_id))`); len(got) != 0 {
		t.Errorf("orphan edges: %v", got)
	}
}

// assertMatchesFullRun indexes repo from scratch into a second schema and
// compares symbols and edges with db's.
func assertMatchesFullRun(t *testing.T, db *storage.DB, repo string) {
	t.Helper()
	fresh := scratchIndexDB(t, "ix_fresh")
	runIndexer(t, fresh, repo, true)
	symQ := `SELECT f.path || ' ' || s.language || ' ' || s.scip_symbol || ' ' || s.roles || ' ' || s.exported
		FROM symbols s JOIN files f ON f.id = s.file_id ORDER BY 1`
	if a, b := queryStrings(t, fresh, symQ), queryStrings(t, db, symQ); !reflect.DeepEqual(a, b) {
		t.Errorf("incremental symbols differ from a full run:\n%s", diffLines(a, b))
	}
	if a, b := edgeRows(t, fresh, "true"), edgeRows(t, db, "true"); !reflect.DeepEqual(a, b) {
		t.Errorf("incremental edges differ from a full run:\n%s", diffLines(a, b))
	}
}

func contains(xs []string, x string) bool {
	for _, s := range xs {
		if s == x {
			return true
		}
	}
	return false
}

// diffLines lists lines only in want (-) or only in got (+).
func diffLines(want, got []string) string {
	in := func(xs []string) map[string]bool {
		m := map[string]bool{}
		for _, x := range xs {
			m[x] = true
		}
		return m
	}
	w, g := in(want), in(got)
	var out []string
	for _, x := range want {
		if !g[x] {
			out = append(out, "- "+x)
		}
	}
	for _, x := range got {
		if !w[x] {
			out = append(out, "+ "+x)
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		return "(same lines, different order or multiplicity)"
	}
	return strings.Join(out, "\n")
}

// tempRepo writes files (repo-relative path → body) into a new temp git repo
// and commits them.
func tempRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range files {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(rel)), body)
	}
	runGit(t, dir, "init", "-q", "-b", "main")
	commitAll(t, dir, "fixture")
	return dir
}

// TestIndexer_SameModuleInTwoProjects is FR-011 across projects: svc/a and
// svc/b each hold app/main.py where run() calls load(). The project key in
// the SCIP manager slot keeps the ids distinct, so both edges are stored
// (inferred) and none is dropped as a shared id.
func TestIndexer_SameModuleInTwoProjects(t *testing.T) {
	db := scratchIndexDB(t, "ix_twoproj")
	src := "def load():\n    return 1\n\n\ndef run():\n    return load()\n"
	repo := tempRepo(t, map[string]string{
		"svc/a/pyproject.toml": "[project]\nname = \"a\"\n",
		"svc/a/app/main.py":    src,
		"svc/b/pyproject.toml": "[project]\nname = \"b\"\n",
		"svc/b/app/main.py":    src,
	})
	runIndexer(t, db, repo, true)

	want := []string{
		"python svc/a app.main . run(). -> python svc/a app.main . load(). calls inferred 1 file",
		"python svc/b app.main . run(). -> python svc/b app.main . load(). calls inferred 1 file",
	}
	if got := syntaxEdges(t, db); !reflect.DeepEqual(got, want) {
		t.Errorf("syntax edges =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if st := langStatus(t, codeLanguages(t, db), "python"); st["dropped_edges"] != nil {
		t.Errorf("languages.python = %v, want no dropped_edges", st)
	}
}

// TestIndexer_DroppedEdgesAreCounted: app.py and app/__init__.py in one
// project both map to module app, so both declare python . app . helper().
// Edges touching that shared id are dropped, and the drop is visible as
// metrics.languages.python.dropped_edges.
func TestIndexer_DroppedEdgesAreCounted(t *testing.T) {
	db := scratchIndexDB(t, "ix_dropped")
	repo := tempRepo(t, map[string]string{
		"app.py":          "def helper():\n    return 1\n",
		"app/__init__.py": "def helper():\n    return 2\n",
		"caller.py":       "from app import helper\n\n\ndef go():\n    return helper()\n",
	})
	runIndexer(t, db, repo, true)

	st := langStatus(t, codeLanguages(t, db), "python")
	if n, _ := st["dropped_edges"].(float64); n < 1 {
		t.Errorf("languages.python = %v, want dropped_edges >= 1", st)
	}
}

// TestIndexer_MarkerChangeRestoresFiles is FR-027 for project markers:
// removing services/reports/pyproject.toml changes the module paths and SCIP
// ids of every reports file without changing any checksum. An incremental
// run must re-store those files, so packages, symbols and edges match a
// fresh full run; adding the marker back restores the original rows.
func TestIndexer_MarkerChangeRestoresFiles(t *testing.T) {
	db := scratchIndexDB(t, "ix_marker")
	repo := fixtureRepo(t, nil)
	runIndexer(t, db, repo, true)

	marker := filepath.Join(repo, "services/reports/pyproject.toml")
	body, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	pkgOf := func(path string) []string {
		return queryStrings(t, db, `SELECT package_name FROM files WHERE path = $1`, path)
	}
	const service = "services/reports/reports/service.py"
	edgeCount := func(d *storage.DB) int {
		return len(queryStrings(t, d, `SELECT id::text FROM edges`))
	}

	removeAll(t, repo, "services/reports/pyproject.toml")
	commitAll(t, repo, "drop reports marker")
	runIndexer(t, db, repo, false)
	if got := pkgOf(service); !reflect.DeepEqual(got, []string{"services.reports.reports.service"}) {
		t.Errorf("service.py package after removing the marker = %v", got)
	}
	if got := queryStrings(t, db, `SELECT scip_symbol FROM symbols WHERE name = 'make_report'`); !reflect.DeepEqual(got, []string{"python . services.reports.reports.service . make_report()."}) {
		t.Errorf("make_report scip after removing the marker = %v", got)
	}
	fresh := scratchIndexDB(t, "ix_marker_fresh")
	runIndexer(t, fresh, repo, true)
	if a, b := edgeCount(fresh), edgeCount(db); a != b {
		t.Errorf("edge count after marker removal = %d, fresh full run = %d", b, a)
	}
	assertNoOrphanEdges(t, db)
	assertMatchesFullRun(t, db, repo)

	writeFile(t, marker, string(body))
	commitAll(t, repo, "restore reports marker")
	runIndexer(t, db, repo, false)
	if got := pkgOf(service); !reflect.DeepEqual(got, []string{"reports.service"}) {
		t.Errorf("service.py package after restoring the marker = %v", got)
	}
	if got := queryStrings(t, db, `SELECT scip_symbol FROM symbols WHERE name = 'make_report'`); !reflect.DeepEqual(got, []string{pyReports + "make_report()."}) {
		t.Errorf("make_report scip after restoring the marker = %v", got)
	}
	assertNoOrphanEdges(t, db)
	assertMatchesFullRun(t, db, repo)
}

// failingExtractor wraps a real extractor and fails Extract for one path.
type failingExtractor struct {
	syntax.Extractor
	failPath string
}

func (f failingExtractor) Extract(fc syntax.FileContext, src []byte) (syntax.FileResult, error) {
	if fc.RelPath == f.failPath {
		return syntax.FileResult{}, errors.New("simulated extraction failure")
	}
	return f.Extractor.Extract(fc, src)
}

// failPythonExtraction makes the Python extractor fail for rel until the
// test ends.
func failPythonExtraction(t *testing.T, rel string) {
	t.Helper()
	orig := pythonExtractor
	pythonExtractor = func() (syntax.Extractor, error) {
		ex, err := orig()
		if err != nil {
			return nil, err
		}
		return failingExtractor{Extractor: ex, failPath: rel}, nil
	}
	t.Cleanup(func() { pythonExtractor = orig })
}

// TestIndexer_FailedExtractionIsNotRecorded is FR-027/FR-028: a C#/Python
// file whose extraction fails does not get its new checksum stored (a new
// file gets no row; a changed file keeps its previous row), its language is
// degraded with a reason, and the next good run retries it.
func TestIndexer_FailedExtractionIsNotRecorded(t *testing.T) {
	const util = "services/reports/reports/util.py"
	checksumOf := func(db *storage.DB) []string {
		return queryStrings(t, db, `SELECT checksum FROM files WHERE path = $1`, util)
	}

	t.Run("new file", func(t *testing.T) {
		db := scratchIndexDB(t, "ix_failnew")
		repo := fixtureRepo(t, nil)
		failPythonExtraction(t, util)
		runIndexer(t, db, repo, true)
		if got := checksumOf(db); len(got) != 0 {
			t.Errorf("util.py stored despite failed extraction: %v", got)
		}
		st := langStatus(t, codeLanguages(t, db), "python")
		if st["status"] != "degraded" || st["reason"] == nil || st["reason"] == "" {
			t.Errorf("languages.python = %v, want degraded with a reason", st)
		}
	})

	t.Run("changed file keeps its previous row", func(t *testing.T) {
		db := scratchIndexDB(t, "ix_failchg")
		repo := fixtureRepo(t, nil)
		runIndexer(t, db, repo, true)
		before := checksumOf(db)
		if len(before) != 1 {
			t.Fatalf("baseline util.py rows = %v", before)
		}
		f, err := os.OpenFile(filepath.Join(repo, util), os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("\n\ndef extra():\n    return 3\n"); err != nil {
			t.Fatal(err)
		}
		f.Close()
		commitAll(t, repo, "change util")

		restore := pythonExtractor
		failPythonExtraction(t, util)
		runIndexer(t, db, repo, false)
		if got := checksumOf(db); !reflect.DeepEqual(got, before) {
			t.Errorf("util.py checksum after failed extraction = %v, want unchanged %v", got, before)
		}
		if got := queryStrings(t, db, `SELECT s.name FROM symbols s JOIN files f ON f.id = s.file_id
			WHERE f.path = $1 AND s.name = 'save'`, util); len(got) != 1 {
			t.Errorf("util.py previous symbols lost: save rows = %v", got)
		}

		pythonExtractor = restore
		runIndexer(t, db, repo, false)
		if got := checksumOf(db); reflect.DeepEqual(got, before) || len(got) != 1 {
			t.Errorf("util.py not retried: checksum %v (before %v)", got, before)
		}
		if got := queryStrings(t, db, `SELECT s.name FROM symbols s JOIN files f ON f.id = s.file_id
			WHERE f.path = $1 AND s.name = 'extra'`, util); len(got) != 1 {
			t.Errorf("util.py new symbol extra rows = %v", got)
		}
		if st := langStatus(t, codeLanguages(t, db), "python"); st["status"] != "ok" {
			t.Errorf("languages.python after retry = %v, want ok", st)
		}
		assertMatchesFullRun(t, db, repo)
	})
}

// TestIndexer_UnhealthyPreviousRunIsNotSkipped is FR-027/FR-028: with no
// file changed, an incremental run normally records a no-op. When the latest
// code run did not complete, or a language in it was not ok, the run goes
// through the pipeline instead, which re-resolves every edge and records the
// languages as ok again.
func TestIndexer_UnhealthyPreviousRunIsNotSkipped(t *testing.T) {
	cases := map[string]string{
		"degraded language": `UPDATE index_runs SET metrics = jsonb_set(metrics, '{languages,csharp,status}', '"degraded"')
			WHERE id = (SELECT max(id) FROM index_runs WHERE stage = 'code')`,
		"interrupted run": `UPDATE index_runs SET status = 'failed'
			WHERE id = (SELECT max(id) FROM index_runs WHERE stage = 'code')`,
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			db := scratchIndexDB(t, "ix_unhealthy")
			repo := fixtureRepo(t, nil)
			runIndexer(t, db, repo, true)
			want := edgeRows(t, db, "true")

			// Simulate what the unhealthy run left behind: missing syntax edges.
			if _, err := db.Pool.Exec(context.Background(), damage); err != nil {
				t.Fatalf("damage run: %v", err)
			}
			if _, err := db.DeleteEdgesByProvenance(context.Background(), "syntax"); err != nil {
				t.Fatalf("delete syntax edges: %v", err)
			}

			stats := runIndexer(t, db, repo, false)
			if stats.EdgesCreated == 0 {
				t.Errorf("incremental run after an unhealthy run took the no-op path (no edges created)")
			}
			if got := edgeRows(t, db, "true"); !reflect.DeepEqual(got, want) {
				t.Errorf("edges not repaired:\n%s", diffLines(want, got))
			}
			langs := codeLanguages(t, db)
			for _, lang := range []string{"go", "csharp", "python"} {
				if st := langStatus(t, langs, lang); st["status"] != "ok" {
					t.Errorf("languages.%s = %v, want ok", lang, st)
				}
			}

			// Healthy again: the next unchanged run is a no-op.
			if stats := runIndexer(t, db, repo, false); stats.EdgesCreated != 0 || stats.FilesProcessed != 0 {
				t.Errorf("run after repair = %+v, want a no-op", stats)
			}
		})
	}
}

// TestIndexer_GoEdgesExact: Go edges are matched to definition rows by exact
// SCIP id (declared name, receiver, directory). Same-named run() in two
// directories, a generic receiver, and value/pointer receivers of one method
// name each land on the right row; imports edges are not stored.
func TestIndexer_GoEdgesExact(t *testing.T) {
	db := scratchIndexDB(t, "ix_goexact")
	const mainSrc = "package main\n\nfunc main() { run() }\n\nfunc run() {}\n"
	repo := tempRepo(t, map[string]string{
		"go.mod": "module example.com/x\n\ngo 1.26\n",
		"a/a.go": `package a

type Cache[K comparable, V any] struct{ m map[K]V }

func (c *Cache[K, V]) Get(k K) V { return c.m[k] }

type Validator interface{ Validate() error }

type E struct{}

func (E) Validate() error { return nil }

type F struct{}

func (*F) Validate() error { return nil }

func Run() {
	c := &Cache[string, int]{m: map[string]int{}}
	_ = c.Get("x")
	_ = E{}.Validate()
	_ = (&F{}).Validate()
	func() { Helper() }()
}

func Helper() {}

func ViaIface(v Validator) { _ = v.Validate() }

type Outer struct{ E }

func UseOuter() { _ = Outer{}.Validate() }
`,
		"cmd/one/main.go": mainSrc,
		"cmd/two/main.go": mainSrc,
	})
	runIndexer(t, db, repo, true)

	want := []string{
		"go . a . E|go . a . Validator|implements|parser|extracted||",
		"go . a . F|go . a . Validator|implements|parser|extracted||",
		"go . a . Outer|go . a . Validator|implements|parser|extracted||",
		"go . a . Run|go . a . *Cache[K, V].Get()|calls|callgraph|inferred||",
		"go . a . Run|go . a . *F.Validate()|calls|callgraph|inferred||",
		"go . a . Run|go . a . E.Validate()|calls|callgraph|inferred||",
		"go . a . UseOuter|go . a . E.Validate()|calls|callgraph|inferred||",
		"go . a . ViaIface|go . a . *F.Validate()|calls|callgraph|inferred||",
		"go . a . ViaIface|go . a . E.Validate()|calls|callgraph|inferred||",
		"go . cmd/one . main|go . cmd/one . run|calls|callgraph|inferred||",
		"go . cmd/two . main|go . cmd/two . run|calls|callgraph|inferred||",
	}
	if got := edgeRows(t, db, "ss.language = 'go'"); !reflect.DeepEqual(got, want) {
		t.Errorf("go edges differ:\n%s", diffLines(want, got))
	}
}

// TestIndexer_GoEdgesReplacedEachRun: a stale Go calls or imports edge left by
// an older build does not survive an incremental run, even though the files it
// touches are unchanged; the Go edge set is rebuilt exactly.
func TestIndexer_GoEdgesReplacedEachRun(t *testing.T) {
	db := scratchIndexDB(t, "ix_goreplace")
	repo := tempRepo(t, map[string]string{
		"go.mod": "module example.com/x\n\ngo 1.26\n",
		"a/a.go": "package a\n\nfunc One() {}\n\nfunc Two() { One() }\n\nfunc Three() {}\n",
		"b/b.go": "package b\n\nfunc B() {}\n",
		"c/c.go": "package c\n\nfunc C() {}\n",
	})
	runIndexer(t, db, repo, true)
	want := edgeRows(t, db, "ss.language = 'go'")
	if len(want) != 1 {
		t.Fatalf("baseline go edges = %v, want exactly Two->One", want)
	}

	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO edges (source_type, source_id, target_type, target_id, edge_type, provenance, confidence_class)
		 SELECT 'symbol', s.id, 'symbol', t.id, 'calls', 'callgraph', 'inferred'
		 FROM symbols s, symbols t WHERE s.scip_symbol = 'go . a . Three' AND t.scip_symbol = 'go . a . One'`,
		`INSERT INTO edges (source_type, source_id, target_type, target_id, edge_type, provenance, confidence_class)
		 SELECT 'symbol', s.id, 'symbol', t.id, 'imports', 'parser', 'extracted'
		 FROM symbols s, symbols t WHERE s.scip_symbol = 'go . a . Two' AND t.scip_symbol = 'go . b . B'`,
	} {
		if tag, err := db.Pool.Exec(ctx, q); err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("insert stale edge: rows=%d err=%v", tag.RowsAffected(), err)
		}
	}
	if got := edgeRows(t, db, "ss.language = 'go'"); len(got) != 3 {
		t.Fatalf("setup: go edges = %v, want 3", got)
	}

	// Change an unrelated file so the incremental run is not skipped.
	if err := os.WriteFile(filepath.Join(repo, "c/c.go"),
		[]byte("package c\n\nfunc C() {}\n\nfunc D() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runIndexer(t, db, repo, false)

	if got := edgeRows(t, db, "ss.language = 'go'"); !reflect.DeepEqual(got, want) {
		t.Errorf("go edges after incremental run differ:\n%s", diffLines(want, got))
	}
}
