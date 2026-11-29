package retrieval

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// pingingEmbedder mocks an embedder that exposes a Ping method.
type pingingEmbedder struct {
	name    string
	pingErr error
}

func (p *pingingEmbedder) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	vecs := make([][]float32, len(texts))
	for i := range vecs {
		vecs[i] = make([]float32, 1024)
	}
	return vecs, nil
}

func (p *pingingEmbedder) Ping(ctx context.Context) error { return p.pingErr }
func (p *pingingEmbedder) ProviderName() string           { return p.name }

// embedOnlyEmbedder mocks an embedder without a Ping method; the
// router falls back to EmbedQuery for the probe.
type embedOnlyEmbedder struct {
	name     string
	embedErr error
}

func (e *embedOnlyEmbedder) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	if e.embedErr != nil {
		return nil, e.embedErr
	}
	vecs := make([][]float32, len(texts))
	for i := range vecs {
		vecs[i] = make([]float32, 1024)
	}
	return vecs, nil
}

func (e *embedOnlyEmbedder) ProviderName() string { return e.name }

func TestProbeEmbedder_NilEmbedder(t *testing.T) {
	r := NewRouter(nil, nil)
	provider, ok, err := r.ProbeEmbedder(context.Background())
	if provider != "" {
		t.Errorf("provider=%q, want empty", provider)
	}
	if ok {
		t.Error("ok=true, want false when no embedder configured")
	}
	if err != nil {
		t.Errorf("err=%v, want nil", err)
	}
}

func TestProbeEmbedder_PingSuccess(t *testing.T) {
	r := NewRouter(nil, &pingingEmbedder{name: "ollama"})
	provider, ok, err := r.ProbeEmbedder(context.Background())
	if provider != "ollama" {
		t.Errorf("provider=%q, want %q", provider, "ollama")
	}
	if !ok {
		t.Error("ok=false, want true")
	}
	if err != nil {
		t.Errorf("err=%v, want nil", err)
	}
}

func TestProbeEmbedder_PingFailure(t *testing.T) {
	pingErr := fmt.Errorf("dial tcp: connection refused")
	r := NewRouter(nil, &pingingEmbedder{name: "ollama", pingErr: pingErr})
	provider, ok, err := r.ProbeEmbedder(context.Background())
	if provider != "ollama" {
		t.Errorf("provider=%q, want %q", provider, "ollama")
	}
	if !ok {
		t.Error("ok=false, want true when ping ran and failed")
	}
	if err == nil {
		t.Fatal("err=nil, want non-nil from ping failure")
	}
	if !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("err message lost context, got %v", err)
	}
}

func TestProbeEmbedder_EmbedQueryFallback(t *testing.T) {
	r := NewRouter(nil, &embedOnlyEmbedder{name: "stub"})
	provider, ok, err := r.ProbeEmbedder(context.Background())
	if provider != "stub" {
		t.Errorf("provider=%q, want %q", provider, "stub")
	}
	if !ok {
		t.Error("ok=false, want true after fallback embed succeeded")
	}
	if err != nil {
		t.Errorf("err=%v, want nil", err)
	}
}

func TestProbeEmbedder_EmbedQueryFallbackError(t *testing.T) {
	embedErr := fmt.Errorf("connection refused")
	r := NewRouter(nil, &embedOnlyEmbedder{name: "stub", embedErr: embedErr})
	provider, ok, err := r.ProbeEmbedder(context.Background())
	if provider != "stub" {
		t.Errorf("provider=%q, want %q", provider, "stub")
	}
	if !ok {
		t.Error("ok=false, want true when EmbedQuery ran and failed")
	}
	if err == nil {
		t.Fatal("err=nil, want non-nil from EmbedQuery failure")
	}
}

func TestQueryImplementation_NoEmbedderWarning(t *testing.T) {
	// No DB is needed because LexicalSearch is replaced via mock? The
	// router still calls into storage directly. Skip running this test
	// if you can't set up the DB; otherwise verify with a real DB.
	t.Skip("requires real DB; see TestIntegration_SearchGoContext_StructuredDegraded for the integration coverage")
}

func TestClassifyQuery_ExactSymbol(t *testing.T) {
	tests := []struct {
		query string
		want  QueryType
	}{
		{"ReserveInventory", ExactSymbol},
		{"Handler", ExactSymbol},
		{"NewRouter", ExactSymbol},
		{"DB", ExactSymbol},
	}
	for _, tt := range tests {
		got := ClassifyQuery(tt.query)
		if got != tt.want {
			t.Errorf("ClassifyQuery(%q) = %q, want %q", tt.query, got, tt.want)
		}
	}
}

func TestClassifyQuery_ImplementationSearch(t *testing.T) {
	tests := []struct {
		query string
		want  QueryType
	}{
		{"how does inventory reservation work", ImplementationSearch},
		{"find handler for requests", ImplementationSearch},
		{"search for error handling", ImplementationSearch},
	}
	for _, tt := range tests {
		got := ClassifyQuery(tt.query)
		if got != tt.want {
			t.Errorf("ClassifyQuery(%q) = %q, want %q", tt.query, got, tt.want)
		}
	}
}

func TestClassifyQuery_PackageOverview(t *testing.T) {
	tests := []struct {
		query string
		want  QueryType
	}{
		{"what does pkg/temporal do", PackageOverview},
		{"package storage", PackageOverview},
		{"service/graphql", PackageOverview},
		{"internal/retrieval", PackageOverview},
	}
	for _, tt := range tests {
		got := ClassifyQuery(tt.query)
		if got != tt.want {
			t.Errorf("ClassifyQuery(%q) = %q, want %q", tt.query, got, tt.want)
		}
	}
}

func TestClassifyQuery_DependencyTrace(t *testing.T) {
	tests := []struct {
		query string
		want  QueryType
	}{
		{"what calls ProcessPayment", DependencyTrace},
		{"callers of HandleRequest", DependencyTrace},
		{"depends on DatabaseService", DependencyTrace},
		{"what uses Logger", DependencyTrace},
		{"who calls ProcessOrder", DependencyTrace},
	}
	for _, tt := range tests {
		got := ClassifyQuery(tt.query)
		if got != tt.want {
			t.Errorf("ClassifyQuery(%q) = %q, want %q", tt.query, got, tt.want)
		}
	}
}

func TestClassifyQuery_EdgeCases(t *testing.T) {
	tests := []struct {
		query string
		want  QueryType
	}{
		// Empty string defaults to implementation search.
		{"", ImplementationSearch},
		// Lowercase single word is not a Go symbol (no uppercase start).
		{"handler", ImplementationSearch},
		// Single lowercase word.
		{"foo", ImplementationSearch},
		// Number prefix.
		{"123abc", ImplementationSearch},
	}
	for _, tt := range tests {
		got := ClassifyQuery(tt.query)
		if got != tt.want {
			t.Errorf("ClassifyQuery(%q) = %q, want %q", tt.query, got, tt.want)
		}
	}
}

// TestClassifyQuery_MultiLanguageIdentifiers: snake_case and dotted
// identifiers route to exact-symbol lookup like Go identifiers
// (contracts/mcp-tools.md § search_go_context).
func TestClassifyQuery_MultiLanguageIdentifiers(t *testing.T) {
	tests := []struct {
		query string
		want  QueryType
	}{
		{"save_widget", ExactSymbol},
		{"build_rows", ExactSymbol},
		{"_private_helper", ExactSymbol},
		{"__init__", ExactSymbol},
		{"tax_due2", ExactSymbol},
		{"Widget.Save", ExactSymbol},
		{"reports.service.build_rows", ExactSymbol},
		{"InvoiceService.Charge", ExactSymbol},
		{"self.rows", ExactSymbol},
		// Still natural language or not an identifier.
		{"save widget", ImplementationSearch},
		{"build_rows for reports", ImplementationSearch},
		{"Widget.", ImplementationSearch},
		{".Save", ImplementationSearch},
		{"Widget..Save", ImplementationSearch},
		{"9lives", ImplementationSearch},
		{"_", ImplementationSearch},
		{"save-widget", ImplementationSearch},
		// Path-like stays a package overview.
		{"core/funding_store", PackageOverview},
	}
	for _, tt := range tests {
		if got := ClassifyQuery(tt.query); got != tt.want {
			t.Errorf("ClassifyQuery(%q) = %q, want %q", tt.query, got, tt.want)
		}
	}
}

// TestClassifyQuery_FileNames: a dotted query whose last segment is a common
// file extension is a file name, not a qualified symbol, so it keeps the
// pre-feature routing (semantic + lexical) instead of exact-symbol lookup.
func TestClassifyQuery_FileNames(t *testing.T) {
	tests := []struct {
		query string
		want  QueryType
	}{
		{"main.go", ImplementationSearch},
		{"index.yaml", ImplementationSearch},
		{"compose.yml", ImplementationSearch},
		{"InvoiceService.cs", ImplementationSearch},
		{"service.py", ImplementationSearch},
		{"stubs.pyi", ImplementationSearch},
		{"config.json", ImplementationSearch},
		{"README.md", ImplementationSearch},
		{"schema.sql", ImplementationSearch},
		{"pyproject.toml", ImplementationSearch},
		{"requirements.txt", ImplementationSearch},
		{"go.mod", ImplementationSearch},
		{"go.sum", ImplementationSearch},
		{"Billing.csproj", ImplementationSearch},
		{"Acme.sln", ImplementationSearch},
		// Qualified symbols still route to exact-symbol lookup.
		{"Widget.Save", ExactSymbol},
		{"reports.service", ExactSymbol},
		{"reports.service.build_rows", ExactSymbol},
	}
	for _, tt := range tests {
		if got := ClassifyQuery(tt.query); got != tt.want {
			t.Errorf("ClassifyQuery(%q) = %q, want %q", tt.query, got, tt.want)
		}
	}
}

// TestSplitQualified splits a dotted identifier into its qualifier and the
// final name segment, which is what the symbols table stores as name.
func TestSplitQualified(t *testing.T) {
	tests := []struct {
		in, qual, name string
		ok             bool
	}{
		{"Widget.Save", "Widget", "Save", true},
		{"reports.service.build_rows", "reports.service", "build_rows", true},
		{"Save", "", "", false},
		{"save_widget", "", "", false},
		{"Widget.", "", "", false},
		{"a b.c", "", "", false},
	}
	for _, tt := range tests {
		qual, name, ok := splitQualified(tt.in)
		if qual != tt.qual || name != tt.name || ok != tt.ok {
			t.Errorf("splitQualified(%q) = (%q, %q, %v), want (%q, %q, %v)", tt.in, qual, name, ok, tt.qual, tt.name, tt.ok)
		}
	}
}
