//go:build integration

// Integration tests for the MCP handlers. Each test indexes the
// testdata/smoke-repo fixture into its own scratch schema (dropped when the
// test ends) and calls the handlers directly, so it asserts concrete values
// from a known corpus. Embeddings come from stubEmbedder; no embedding
// service is contacted.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/history"
	"github.com/hman-pro/projectlens/internal/indexer"
	"github.com/hman-pro/projectlens/internal/providers/identity"
	"github.com/hman-pro/projectlens/internal/retrieval"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// fixtureCommits is how many commits handlersServer adds on top of the
// fixture commit; each touches widget/widget.go and main.go.
const fixtureCommits = 3

// fixtureOpts picks what handlersServer wires in. embedder puts stubEmbedder
// in both the indexer and the server; repoPath gives the server the fixture
// repo path (symbol-level git history needs it).
type fixtureOpts struct {
	embedder bool
	repoPath bool
}

// handlersServer copies the smoke fixture into a temp git repo, adds
// fixtureCommits commits that change widget/widget.go and main.go together,
// indexes code and history into a scratch schema, and returns a one-member
// test server over it.
func handlersServer(t *testing.T, opts fixtureOpts) *testServer {
	t.Helper()
	ctx := context.Background()
	db := testdb.Scratch(t, "mcp_handlers")

	repo := copySmokeRepo(t)
	for i := 1; i <= fixtureCommits; i++ {
		appendLine(t, filepath.Join(repo, "widget", "widget.go"), fmt.Sprintf("// Widget revision %d.", i))
		appendLine(t, filepath.Join(repo, "main.go"), fmt.Sprintf("// main revision %d.", i))
		fixtureGit(t, repo, "commit", "-q", "-am", fmt.Sprintf("revision %d", i))
	}

	var queryEmbedder retrieval.QueryEmbedder
	var idx *indexer.Indexer
	if opts.embedder {
		queryEmbedder = stubEmbedder{}
		idx = indexer.New(db, stubEmbedder{}, nil, repo, classifier.DefaultConfig(), indexer.Options{})
	} else {
		idx = indexer.New(db, nil, nil, repo, classifier.DefaultConfig(), indexer.Options{})
	}
	if _, err := idx.Run(ctx, true); err != nil {
		t.Fatalf("index fixture: %v", err)
	}
	if _, err := history.IndexHistory(ctx, db, repo, history.Config{
		WindowMonths:         12,
		MinCommitsPerFile:    1,
		CouplingMinCoChanges: 2,
		CouplingMaxFiles:     20,
		FullReindex:          true,
	}); err != nil {
		t.Fatalf("index fixture history: %v", err)
	}

	repoPath := ""
	if opts.repoPath {
		repoPath = repo
	}
	return newTestServer(db, queryEmbedder, repoPath)
}

// appendLine appends line to the file at path.
func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		f.Close()
		t.Fatalf("append to %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
}

// stubEmbedder returns a deterministic 1024-dim vector for any input, so no
// embedding service is needed. The first slot is 1.0, the rest 0; every
// query therefore matches every stored embedding exactly under cosine
// similarity.
type stubEmbedder struct{}

func (stubEmbedder) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		v := make([]float32, 1024)
		v[0] = 1.0
		out[i] = v
	}
	return out, nil
}

func (stubEmbedder) EmbedIdentity() identity.ProviderIdentity {
	return identity.ProviderIdentity{Vendor: "stub", Model: "stub", Dimensions: 1024}
}

func makeRequest(args map[string]interface{}) mcp.CallToolRequest {
	return mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Arguments: args,
		},
	}
}

// --- find_symbol ---

func TestIntegration_FindSymbol_ExactMatch(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	p, res := call[FindSymbolPayload](t, srv.handleFindSymbol, map[string]any{"name": "Widget"})
	if !containsHit(p.Hits, "go", "Widget") {
		t.Errorf("hits %v lack go Widget", hitNames(p.Hits))
	}
	if text := extractText(t, res); !strings.Contains(text, "Widget") {
		t.Errorf("text lacks Widget: %s", text)
	}
}

func TestIntegration_FindSymbol_NotFound(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})
	ctx := context.Background()

	result, err := srv.handleFindSymbol(ctx, makeRequest(map[string]interface{}{
		"name": "ZzzNonExistentSymbol999",
	}))
	if err != nil {
		t.Fatalf("handleFindSymbol error: %v", err)
	}

	text := extractText(t, result)
	if !strings.Contains(text, "No symbols found") {
		t.Errorf("expected 'No symbols found', got: %s", text)
	}
}

func TestIntegration_FindSymbol_MissingArg(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})
	ctx := context.Background()

	result, err := srv.handleFindSymbol(ctx, makeRequest(map[string]interface{}{}))
	if err != nil {
		t.Fatalf("handleFindSymbol error: %v", err)
	}

	text := extractText(t, result)
	if !strings.Contains(text, "missing") {
		t.Errorf("expected error about missing arg, got: %s", text)
	}
}

func TestIntegration_FindSymbol_StructuredShape(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	p, _ := call[FindSymbolPayload](t, srv.handleFindSymbol, map[string]any{"name": "Widget"})
	if p.Query != "Widget" {
		t.Errorf("Query=%q, want %q", p.Query, "Widget")
	}
	if len(p.Hits) == 0 {
		t.Fatal("no hits for Widget")
	}
	h := p.Hits[0]
	if h.Name != "Widget" || h.Evidence.FilePath != "widget/widget.go" || h.Evidence.LineStart == 0 {
		t.Errorf("top hit = %+v, want Widget in widget/widget.go with a line span", h)
	}
}

// --- search_code ---

func TestIntegration_SearchGoContext_Lexical(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{embedder: true})

	p, _ := call[SearchCodePayload](t, srv.handleSearchCode, map[string]any{"query": "Widget"})
	found := false
	for _, h := range p.Hits {
		if h.Evidence.FilePath == "widget/widget.go" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("no hit in widget/widget.go: %v", hitNames(p.Hits))
	}
}

func TestIntegration_SearchGoContext_Semantic(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{embedder: true})

	// stubEmbedder gives every text the same vector, so any query matches
	// every embedded chunk; this checks the semantic path runs undegraded.
	p, _ := call[SearchCodePayload](t, srv.handleSearchCode, map[string]any{"query": "how are widgets stored"})
	if p.Degradation.Degraded {
		t.Errorf("Degradation = %+v, want undegraded with an embedder", p.Degradation)
	}
	if len(p.Hits) == 0 {
		t.Error("expected semantic hits")
	}
}

func TestIntegration_SearchGoContext_StructuredDegraded(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	payload, _ := call[SearchCodePayload](t, srv.handleSearchCode, map[string]any{"query": "how are widgets stored"})
	if !payload.Degradation.Degraded {
		t.Errorf("expected Degradation.Degraded=true when embedder missing, got %+v", payload.Degradation)
	}
	if payload.Degradation.Fallback == "" {
		t.Error("expected Degradation.Fallback to be non-empty")
	}
	if !strings.Contains(payload.Degradation.Reason, "no embedder configured") {
		t.Errorf("Degradation.Reason missing expected text, got: %q", payload.Degradation.Reason)
	}
}

// --- get_symbol_context ---

func TestIntegration_GetSymbolContext(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	p, res := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"name": "Store"})
	if p.Target.Name != "Store" || p.Target.Evidence.FilePath != "widget/widget.go" {
		t.Errorf("Target = %+v, want Store in widget/widget.go", p.Target)
	}
	if !containsHit(p.Implementors, "go", "SQLStore") {
		t.Errorf("implementors %v lack SQLStore", hitNames(p.Implementors))
	}
	if text := extractText(t, res); !strings.Contains(text, "Symbol:") {
		t.Errorf("unexpected result format: %s", truncateForLog(text))
	}
}

func TestIntegration_GetSymbolContext_StructuredShape(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	p, _ := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"name": "Widget"})
	if p.Target.Evidence.FilePath != "widget/widget.go" {
		t.Errorf("Target.Evidence.FilePath = %q, want widget/widget.go (target %+v)", p.Target.Evidence.FilePath, p.Target)
	}
}

func TestIntegration_GetSymbolContext_ProvenanceAndTrust(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	// main calls NewWidget, so NewWidget has at least one caller edge.
	payload, _ := call[SymbolContextPayload](t, srv.handleGetSymbolContext, map[string]any{"name": "NewWidget"})
	if !containsHit(payload.Callers, "go", "main") {
		t.Fatalf("callers %v lack main", hitNames(payload.Callers))
	}

	// Every graph-derived hit carries provenance and confidence_class.
	for _, group := range [][]SymbolHit{payload.Callers, payload.Callees, payload.Implementors, payload.Bases, payload.Derived} {
		for _, h := range group {
			if h.Provenance == "" || h.ConfidenceClass == "" {
				t.Errorf("graph hit missing provenance/class: %+v", h)
			}
		}
	}

	if payload.Trust == nil {
		t.Fatal("expected Trust to be set when edges are present")
	}
	if payload.Trust.WorstClass != "extracted" && payload.Trust.WorstClass != "inferred" && payload.Trust.WorstClass != "ambiguous" {
		t.Errorf("unexpected Trust.WorstClass: %q", payload.Trust.WorstClass)
	}
}

// --- get_package_summary ---

func TestIntegration_GetPackageSummary(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})
	ctx := context.Background()

	result, err := srv.handleGetPackageSummary(ctx, makeRequest(map[string]interface{}{
		"package_name": "widget",
	}))
	if err != nil {
		t.Fatalf("handleGetPackageSummary error: %v", err)
	}

	text := extractText(t, result)
	if !strings.Contains(text, "Package:") || !strings.Contains(text, "widget") {
		t.Errorf("expected 'Package:' and widget in result, got: %s", truncateForLog(text))
	}
}

func TestIntegration_GetPackageSummary_NotFound(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})
	ctx := context.Background()

	result, err := srv.handleGetPackageSummary(ctx, makeRequest(map[string]interface{}{
		"package_name": "zzznonexistent",
	}))
	if err != nil {
		t.Fatalf("handleGetPackageSummary error: %v", err)
	}

	text := extractText(t, result)
	if !strings.Contains(text, "No") {
		t.Errorf("expected a not-found message, got: %s", truncateForLog(text))
	}
}

func TestIntegration_GetPackageSummary_StructuredShape(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	payload, _ := call[PackageSummaryListPayload](t, srv.handleGetPackageSummary, map[string]any{"package_name": "widget"})
	if payload.PackageName != "widget" {
		t.Errorf("PackageName = %q, want widget", payload.PackageName)
	}
	if pkg := onlyPackage(t, payload); pkg.PackageName != "widget" {
		t.Errorf("package = %+v, want widget", pkg)
	}
}

// --- index_status ---

func TestIntegration_IndexStatus(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})
	ctx := context.Background()

	result, err := srv.handleIndexStatus(ctx, makeRequest(map[string]interface{}{}))
	if err != nil {
		t.Fatalf("handleIndexStatus error: %v", err)
	}

	text := extractText(t, result)
	if !strings.Contains(text, "Status") {
		t.Errorf("expected status info, got: %s", truncateForLog(text))
	}
	if !strings.Contains(text, " ready ") {
		t.Errorf("expected the member to be ready, got: %s", truncateForLog(text))
	}
}

func TestIntegration_IndexStatus_StructuredProviders(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{embedder: true})

	payload, _ := call[IndexStatusPayload](t, srv.handleIndexStatus, map[string]any{})
	if len(payload.Providers) == 0 {
		t.Fatal("expected at least one ProviderHealth entry")
	}
	for _, p := range payload.Providers {
		switch p.State {
		case "reachable", "configured", "not_configured", "error", "disabled":
		default:
			t.Fatalf("ProviderHealth.State=%q not in {reachable,configured,not_configured,error,disabled}", p.State)
		}
	}
}

// --- get_change_history ---

func TestIntegration_GetChangeHistory_ByFile(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	p, _ := call[ChangeHistoryPayload](t, srv.handleGetChangeHistory, map[string]any{"name": "widget/widget.go", "limit": 5})
	if p.TargetKind != "file" {
		t.Errorf("TargetKind = %q, want file", p.TargetKind)
	}
	if len(p.Records) < 1+fixtureCommits {
		t.Errorf("records = %d, want at least %d: %+v", len(p.Records), 1+fixtureCommits, p.Records)
	}
}

func TestIntegration_GetChangeHistory_BySymbol(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{repoPath: true})

	// Each fixture commit's widget.go hunk mentions Widget, so all of them
	// count toward the symbol's git history.
	p, _ := call[ChangeHistoryPayload](t, srv.handleGetChangeHistory, map[string]any{"name": "Widget", "limit": 5})
	if p.TargetKind != "symbol" || p.Target != "Widget" {
		t.Errorf("target = %q (%s), want symbol Widget", p.Target, p.TargetKind)
	}
	if len(p.Records) < 1+fixtureCommits {
		t.Errorf("records = %d, want at least %d: %+v", len(p.Records), 1+fixtureCommits, p.Records)
	}
}

// TestIntegration_GetChangeHistory_BySymbol_NoRepoPath verifies the fallback
// message when the server has no repoPath and symbol_history has no rows for
// the target symbol. The message should direct the user to configure
// repoPath (symbol-level git history needs the on-disk repo) and must NOT
// suggest running 'lens index-history' (which only populates file_history,
// not symbol_history).
func TestIntegration_GetChangeHistory_BySymbol_NoRepoPath(t *testing.T) {
	// symbol_history is never populated by any indexer stage, so this
	// exercises the fallback branch of handleGetChangeHistory.
	srv := handlersServer(t, fixtureOpts{})

	p, res := call[ChangeHistoryPayload](t, srv.handleGetChangeHistory, map[string]any{"name": "Widget", "limit": 5})
	if p.TargetKind != "symbol" || p.Evidence == nil || p.Evidence.FilePath != "widget/widget.go" {
		t.Errorf("payload = %+v, want symbol Widget in widget/widget.go", p)
	}
	if len(p.Records) != 0 {
		t.Errorf("records = %+v, want none without a repo path", p.Records)
	}
	text := extractText(t, res)
	if !strings.Contains(text, "repository path") {
		t.Errorf("expected fallback message to mention the repository path, got: %s", text)
	}
	if strings.Contains(text, "index-history") {
		t.Errorf("fallback message should not mention 'index-history' (misleading for symbol history), got: %s", text)
	}
}

func TestIntegration_GetChangeHistory_Structured(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	p, _ := call[ChangeHistoryPayload](t, srv.handleGetChangeHistory, map[string]any{"name": "widget/widget.go", "limit": 5})
	if p.Target != "widget/widget.go" || p.TargetKind != "file" {
		t.Errorf("target = %q (%s), want file widget/widget.go", p.Target, p.TargetKind)
	}
	if len(p.Records) < 1+fixtureCommits {
		t.Errorf("records = %d, want at least %d", len(p.Records), 1+fixtureCommits)
	}
	for _, r := range p.Records {
		if r.Hash == "" || r.Author != "test" {
			t.Errorf("record %+v, want a hash and author test", r)
		}
	}
}

// --- get_coupling ---

// coupledTo returns the coupling entry for path, or nil.
func coupledTo(p CouplingPayload, path string) *CouplingEntry {
	for i := range p.Coupled {
		if p.Coupled[i].FilePath == path {
			return &p.Coupled[i]
		}
	}
	return nil
}

func TestIntegration_GetCoupling(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	p, res := call[CouplingPayload](t, srv.handleGetCoupling, map[string]any{"name": "widget/widget.go", "min_strength": 0.2})
	if coupledTo(p, "main.go") == nil {
		t.Errorf("coupled %+v lacks main.go", p.Coupled)
	}
	if text := extractText(t, res); !strings.Contains(text, "main.go") {
		t.Errorf("text lacks main.go: %s", text)
	}
}

func TestIntegration_GetCoupling_Structured(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	p, _ := call[CouplingPayload](t, srv.handleGetCoupling, map[string]any{"name": "widget/widget.go"})
	if p.Target != "widget/widget.go" || p.NotFound {
		t.Errorf("target = %q (not found %v), want widget/widget.go", p.Target, p.NotFound)
	}
	c := coupledTo(p, "main.go")
	if c == nil {
		t.Fatalf("coupled %+v lacks main.go", p.Coupled)
	}
	if c.Strength != 1 {
		t.Errorf("main.go strength = %v, want 1 (every change to one changed the other)", c.Strength)
	}
}

func TestIntegration_GetCoupling_TrustAndProvenance(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	payload, _ := call[CouplingPayload](t, srv.handleGetCoupling, map[string]any{"name": "widget/widget.go", "min_strength": 0.0})
	if coupledTo(payload, "main.go") == nil {
		t.Fatalf("coupled %+v lacks main.go", payload.Coupled)
	}
	for _, c := range payload.Coupled {
		if c.Provenance != "history" {
			t.Errorf("expected provenance=history on co_changes entry, got %+v", c)
		}
		if c.ConfidenceClass == "" {
			t.Errorf("coupling entry missing confidence class: %+v", c)
		}
	}
	if payload.Trust == nil {
		t.Fatal("expected Trust to be set when coupling entries are present")
	}
	if payload.Trust.WorstClass != "inferred" {
		t.Errorf("Trust.WorstClass = %q, want inferred (the co_changes writer's class)", payload.Trust.WorstClass)
	}
}

// --- save_knowledge (source field roundtrip) ---

// saveKnowledge calls save_knowledge and decodes its JSON text payload.
func saveKnowledge(t *testing.T, srv *testServer, args map[string]interface{}) SaveKnowledgePayload {
	t.Helper()
	res, err := srv.handleSaveKnowledge(context.Background(), makeRequest(args))
	if err != nil {
		t.Fatalf("handleSaveKnowledge: %v", err)
	}
	text := extractText(t, res)
	if res.IsError {
		t.Fatalf("save_knowledge error: %s", text)
	}
	var p SaveKnowledgePayload
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		t.Fatalf("unmarshal save response %q: %v", text, err)
	}
	return p
}

// TestIntegration_SaveKnowledge_SourceExplicit asserts that an explicit
// `source: "codex"` argument is persisted verbatim — verifies the MCP tool
// is vendor-neutral after the agent-portability refactor.
func TestIntegration_SaveKnowledge_SourceExplicit(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{embedder: true})
	ctx := context.Background()

	resp := saveKnowledge(t, srv, map[string]interface{}{
		"category": "lesson",
		"title":    "save-knowledge-source-codex",
		"body":     "Vendor-neutral source param test.",
		"source":   "codex",
	})

	var got string
	if err := srv.db.Pool.QueryRow(ctx,
		`SELECT source FROM knowledge_entries WHERE id = $1`, resp.ID).Scan(&got); err != nil {
		t.Fatalf("read back source: %v", err)
	}
	if got != "codex" {
		t.Errorf("source: got %q, want %q", got, "codex")
	}
}

// TestIntegration_SaveKnowledge_SourceDefault asserts that omitting `source`
// stores the vendor-neutral default "agent" (not the historical "claude").
func TestIntegration_SaveKnowledge_SourceDefault(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{embedder: true})
	ctx := context.Background()

	resp := saveKnowledge(t, srv, map[string]interface{}{
		"category": "lesson",
		"title":    "save-knowledge-source-default",
		"body":     "Default source test.",
	})

	var got string
	if err := srv.db.Pool.QueryRow(ctx,
		`SELECT source FROM knowledge_entries WHERE id = $1`, resp.ID).Scan(&got); err != nil {
		t.Fatalf("read back source: %v", err)
	}
	if got != "agent" {
		t.Errorf("source default: got %q, want %q", got, "agent")
	}
}

// --- save_knowledge synchronous-embed ---

// TestIntegration_SaveKnowledge_EmbedsSynchronously asserts that
// handleSaveKnowledge writes an embeddings row when an embedder is configured
// (Embedded:true), and that handleSearchKnowledge then finds the entry via
// the vector path on the same body.
func TestIntegration_SaveKnowledge_EmbedsSynchronously(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{embedder: true})
	ctx := context.Background()

	body := "Synchronous embed verification body."

	// 1. save_knowledge with the stub embedder configured.
	resp := saveKnowledge(t, srv, map[string]interface{}{
		"category": "lesson",
		"title":    "save-knowledge-embed title",
		"body":     body,
	})
	if !resp.Embedded {
		t.Fatalf("expected Embedded:true, got %+v", resp)
	}
	if resp.ID == 0 {
		t.Fatalf("expected non-zero entry id, got %+v", resp)
	}

	// 2. embeddings row exists for the entry's paired chunk.
	var embCount int
	if err := srv.db.Pool.QueryRow(ctx, `
        SELECT count(*) FROM embeddings e
        JOIN chunks c ON c.id = e.chunk_id
        WHERE c.source_uri = $1`, fmt.Sprintf("knowledge:%d", resp.ID),
	).Scan(&embCount); err != nil {
		t.Fatalf("count embeddings: %v", err)
	}
	if embCount != 1 {
		t.Fatalf("expected 1 embedding row for entry %d, got %d", resp.ID, embCount)
	}

	// 3. search_knowledge on the same body hits the entry via the vector path.
	searchRes, err := srv.handleSearchKnowledge(ctx, makeRequest(map[string]interface{}{
		"query": body,
		"limit": 5,
	}))
	if err != nil {
		t.Fatalf("handleSearchKnowledge: %v", err)
	}
	got := extractText(t, searchRes)
	if !strings.Contains(got, fmt.Sprintf("#%d", resp.ID)) {
		t.Fatalf("expected search hit on entry #%d in:\n%s", resp.ID, got)
	}
	if !strings.Contains(got, "[vector]") && !strings.Contains(got, "[both]") {
		t.Fatalf("expected match_via=vector|both for entry #%d in:\n%s", resp.ID, got)
	}
}

// TestIntegration_SaveKnowledge_NoEmbedderReturnsFalse asserts that without an
// embedder configured, save_knowledge still persists the entry but reports
// Embedded:false rather than failing.
func TestIntegration_SaveKnowledge_NoEmbedderReturnsFalse(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{})

	resp := saveKnowledge(t, srv, map[string]interface{}{
		"category": "lesson",
		"title":    "save-knowledge-noembed title",
		"body":     "Body for no-embedder path",
	})
	if resp.ID == 0 {
		t.Fatalf("expected entry to be persisted (id != 0), got: %+v", resp)
	}
	if resp.Embedded {
		t.Fatalf("expected Embedded:false when no embedder configured, got: %+v", resp)
	}
}

// --- save_knowledge dedup + anchor-reason behavior ---

// TestIntegration_SaveKnowledge_DedupShortCircuits asserts that a second
// save_knowledge with identical (source, title, body) inside the dedup
// window returns the existing entry id with Deduped:true and writes no new
// row.
func TestIntegration_SaveKnowledge_DedupShortCircuits(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{embedder: true})
	ctx := context.Background()

	args := map[string]interface{}{
		"category": "lesson",
		"title":    "dedup-handler title",
		"body":     "Identical body for dedup verification.",
		"source":   "test-dedup-handler",
	}

	first := saveKnowledge(t, srv, args)
	if first.ID == 0 || first.Deduped {
		t.Fatalf("first call should insert fresh, got %+v", first)
	}

	second := saveKnowledge(t, srv, args)
	if !second.Deduped {
		t.Fatalf("expected Deduped:true on retry, got %+v", second)
	}
	if second.ID != first.ID {
		t.Fatalf("expected dedup to reuse id %d, got %d", first.ID, second.ID)
	}

	var rowCount int
	if err := srv.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM knowledge_entries WHERE title = $1`, args["title"]).Scan(&rowCount); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if rowCount != 1 {
		t.Fatalf("expected dedup to keep row count at 1, got %d", rowCount)
	}
}

// TestIntegration_SaveKnowledge_DedupReportsOriginalEmbedded asserts that a
// dedup hit reports the original entry's true embedding state. When the
// first save ran without an embedder, the retry must NOT claim Embedded:true
// — agents read that flag to decide whether to wait for index-embed.
func TestIntegration_SaveKnowledge_DedupReportsOriginalEmbedded(t *testing.T) {
	// No embedder wired: first save records embedded:false. Retry must
	// preserve that.
	srv := handlersServer(t, fixtureOpts{})

	args := map[string]interface{}{
		"category": "lesson",
		"title":    "dedup-embed-state title",
		"body":     "Original was not embedded.",
		"source":   "test-dedup-embed",
	}

	first := saveKnowledge(t, srv, args)
	if first.Embedded {
		t.Fatalf("precondition: expected Embedded:false without embedder, got %+v", first)
	}

	second := saveKnowledge(t, srv, args)
	if !second.Deduped {
		t.Fatalf("expected Deduped:true on retry, got %+v", second)
	}
	if second.Embedded {
		t.Fatalf("dedup must not claim Embedded:true when original was not embedded, got %+v", second)
	}
}

// TestIntegration_SaveKnowledge_DifferentCategoryBypassesDedup asserts that
// a retry with the same source+title+body but a different category creates
// a new entry — re-classification is a real edit, not a retry.
func TestIntegration_SaveKnowledge_DifferentCategoryBypassesDedup(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{embedder: true})

	mkArgs := func(cat string) map[string]interface{} {
		return map[string]interface{}{
			"category": cat,
			"title":    "dedup-cat title",
			"body":     "Same prose, different category on retry.",
			"source":   "test-dedup-cat",
		}
	}

	first := saveKnowledge(t, srv, mkArgs("lesson"))
	if first.Deduped {
		t.Fatalf("first call must not dedup, got %+v", first)
	}

	second := saveKnowledge(t, srv, mkArgs("convention"))
	if second.Deduped {
		t.Fatalf("different category must bypass dedup, got %+v", second)
	}
	if second.ID == first.ID {
		t.Fatalf("expected separate ids, got %d twice", first.ID)
	}
}

// TestIntegration_SaveKnowledge_BadCategoryValidates asserts that a retry
// with a malformed category returns the validation error from
// KnowledgeEntry.Validate instead of being absorbed by the dedup
// short-circuit on an otherwise matching (source, title, body).
func TestIntegration_SaveKnowledge_BadCategoryValidates(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{embedder: true})
	ctx := context.Background()

	// Seed an entry with a valid category so the (source,title,body) tuple
	// would dedup if validation ran after dedup.
	saveKnowledge(t, srv, map[string]interface{}{
		"category": "lesson",
		"title":    "dedup-bad-cat title",
		"body":     "shared body",
		"source":   "test-dedup-bad-cat",
	})

	res, err := srv.handleSaveKnowledge(ctx, makeRequest(map[string]interface{}{
		"category": "not-a-real-category",
		"title":    "dedup-bad-cat title",
		"body":     "shared body",
		"source":   "test-dedup-bad-cat",
	}))
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected validation error, got success: %s", extractText(t, res))
	}
	if got := extractText(t, res); !strings.Contains(got, "category") {
		t.Fatalf("expected category validation in error text, got %q", got)
	}
}

// TestIntegration_SaveKnowledge_ConcurrentDedup asserts that the
// advisory-lock-protected critical section makes two parallel identical
// save_knowledge calls serialize: exactly one row is written and the loser
// reports Deduped:true.
func TestIntegration_SaveKnowledge_ConcurrentDedup(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{embedder: true})
	ctx := context.Background()

	args := map[string]interface{}{
		"category": "lesson",
		"title":    "dedup-concurrent title",
		"body":     "Parallel identical save serialization test.",
		"source":   "test-dedup-concurrent",
	}

	type outcome struct {
		payload SaveKnowledgePayload
		err     error
	}
	const n = 4
	results := make(chan outcome, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func() {
			<-start
			res, err := srv.handleSaveKnowledge(ctx, makeRequest(args))
			if err != nil {
				results <- outcome{err: err}
				return
			}
			// No t.Fatal here: this is not the test goroutine, and a Fatal would
			// leave the receive loop below waiting forever.
			if res == nil || len(res.Content) == 0 {
				results <- outcome{err: errors.New("empty result")}
				return
			}
			tc, ok := res.Content[0].(mcp.TextContent)
			if !ok {
				results <- outcome{err: fmt.Errorf("expected TextContent, got %T", res.Content[0])}
				return
			}
			var p SaveKnowledgePayload
			if err := json.Unmarshal([]byte(tc.Text), &p); err != nil {
				results <- outcome{err: err}
				return
			}
			results <- outcome{payload: p}
		}()
	}
	close(start)

	dedupCount := 0
	insertCount := 0
	var winnerID int64
	for i := 0; i < n; i++ {
		o := <-results
		if o.err != nil {
			t.Fatalf("goroutine: %v", o.err)
		}
		if o.payload.Deduped {
			dedupCount++
		} else {
			insertCount++
			winnerID = o.payload.ID
		}
		if o.payload.ID == 0 {
			t.Fatalf("zero id in response: %+v", o.payload)
		}
	}
	if insertCount != 1 {
		t.Fatalf("expected exactly 1 inserter, got %d (deduped=%d)", insertCount, dedupCount)
	}
	if dedupCount != n-1 {
		t.Fatalf("expected %d deduped responses, got %d", n-1, dedupCount)
	}

	// DB must show exactly one row.
	var rowCount int
	if err := srv.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM knowledge_entries WHERE title = $1`, args["title"]).Scan(&rowCount); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rowCount != 1 {
		t.Fatalf("expected 1 row after concurrent saves, got %d (winner=%d)", rowCount, winnerID)
	}
}

// TestIntegration_SaveKnowledge_AnchorReasonsSurfaced asserts that an
// unresolved short-name anchor surfaces as "type:ref (reason)" in
// AnchorsUnresolved so the agent sees why it failed instead of retrying
// blindly.
func TestIntegration_SaveKnowledge_AnchorReasonsSurfaced(t *testing.T) {
	srv := handlersServer(t, fixtureOpts{embedder: true})

	missingRef := "ZzzNoSuchSymbol"
	payload := saveKnowledge(t, srv, map[string]interface{}{
		"category": "lesson",
		"title":    "anchor-reason title",
		"body":     "Anchor reason surfacing test.",
		"source":   "test-anchor-reason",
		"anchors": []interface{}{
			map[string]interface{}{"type": "symbol", "ref": missingRef},
		},
	})
	if len(payload.AnchorsUnresolved) != 1 {
		t.Fatalf("expected exactly 1 unresolved anchor, got %+v", payload.AnchorsUnresolved)
	}
	got := payload.AnchorsUnresolved[0]
	if !strings.Contains(got, "symbol:"+missingRef) {
		t.Errorf("expected ref in unresolved entry, got %q", got)
	}
	if !strings.Contains(got, "not found") {
		t.Errorf("expected reason 'not found' in unresolved entry, got %q", got)
	}
}

// --- helpers ---

func extractText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if result == nil {
		t.Fatal("nil result")
	}
	if len(result.Content) == 0 {
		t.Fatal("empty content")
	}
	textContent, ok := result.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", result.Content[0])
	}
	return textContent.Text
}

func truncateForLog(s string) string {
	if len(s) > 500 {
		return s[:500] + "\n   ... (truncated)"
	}
	return s
}
