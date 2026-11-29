package retrieval

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/hman-pro/projectlens/internal/rerank"
	"github.com/hman-pro/projectlens/internal/storage"
)

// rankSearchResults applies rerank scoring adjustments to SearchResult copies
// and returns them sorted by final score descending. It bridges between
// retrieval.SearchResult and rerank.Result to avoid an import cycle.
func rankSearchResults(results []SearchResult, query string, isTestQuery bool) []SearchResult {
	if len(results) == 0 {
		return results
	}

	// Convert to rerank.Result with an encoded original index in the Score
	// field's fractional bits. Instead, we use a parallel index approach:
	// rank the rerank.Results, then match each ranked result back to its
	// original SearchResult by finding which original has the same
	// (SymbolName, FilePath, PackageName, original score).

	// Step 1: Build rerank input and remember original scores.
	rr := make([]rerank.Result, len(results))
	origScores := make([]float64, len(results))
	for i, r := range results {
		origScores[i] = r.Score
		rr[i] = rerank.Result{
			SymbolName:  r.SymbolName,
			PackageName: r.PackageName,
			FilePath:    r.FilePath,
			Score:       r.Score,
		}
	}

	ranked := rerank.Rank(rr, query, isTestQuery)

	// Step 2: For each ranked result, find the original SearchResult.
	// We mark used indices to handle duplicates correctly.
	used := make([]bool, len(results))
	out := make([]SearchResult, len(ranked))

	for i, rRes := range ranked {
		// Compute what the original score must have been:
		// We can't easily reverse the adjustment, so instead match on the
		// non-score fields and pick the best unused match.
		for j, orig := range results {
			if used[j] {
				continue
			}
			if orig.SymbolName == rRes.SymbolName &&
				orig.FilePath == rRes.FilePath &&
				orig.PackageName == rRes.PackageName {
				out[i] = orig
				out[i].Score = rRes.Score
				used[j] = true
				break
			}
		}
	}

	return out
}

// QueryType classifies the intent behind a user query.
type QueryType string

const (
	// ExactSymbol indicates the query is a single identifier: an exported Go
	// name ("ReserveInventory"), a snake_case name ("build_rows") or a dotted
	// name ("Widget.Save", "reports.service.build_rows").
	ExactSymbol QueryType = "exact_symbol"
	// ImplementationSearch indicates a general natural-language query.
	ImplementationSearch QueryType = "implementation_search"
	// PackageOverview indicates the query asks about a package.
	PackageOverview QueryType = "package_overview"
	// DependencyTrace indicates the query asks about callers/callees/dependencies.
	DependencyTrace QueryType = "dependency_trace"
)

// Router orchestrates retrieval by classifying queries and dispatching to the
// appropriate search backends (lexical, semantic, graph).
type Router struct {
	db       *storage.DB
	embedder QueryEmbedder
}

// QueryResult holds the classified query type, ranked results, and any
// non-fatal warnings. Warnings carries backend issues (e.g. semantic
// search degraded to lexical-only because the embedder was
// unavailable). MCP handlers surface these as a Degradation block.
type QueryResult struct {
	QueryType QueryType      `json:"query_type"`
	Results   []SearchResult `json:"results"`
	Warnings  []string       `json:"warnings,omitempty"`
}

// NewRouter creates a Router with the given database and embedder.
func NewRouter(db *storage.DB, embedder QueryEmbedder) *Router {
	return &Router{db: db, embedder: embedder}
}

// dependencyPatterns are phrases that indicate a dependency trace query.
var dependencyPatterns = []string{
	"what calls",
	"callers of",
	"depends on",
	"what uses",
	"who calls",
}

// goIdentifierPattern matches a single CamelCase Go identifier that starts
// with an uppercase letter (exported symbol).
var goIdentifierPattern = regexp.MustCompile(`^[A-Z][a-zA-Z0-9]*$`)

// identPattern matches one identifier segment in any indexed language:
// letters, digits and underscores, not starting with a digit, with at least
// one letter or digit.
var identPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// isIdentSegment reports whether s is one identifier segment.
func isIdentSegment(s string) bool {
	return identPattern.MatchString(s) && strings.Trim(s, "_") != ""
}

// isSnakeIdentifier reports whether s is a snake_case identifier
// ("save_widget", "_private_helper", "__init__"). A plain lowercase word
// ("handler") is not one: it reads as natural language.
func isSnakeIdentifier(s string) bool {
	return isIdentSegment(s) && strings.Contains(s, "_")
}

// isDottedIdentifier reports whether s is two or more identifier segments
// joined by single dots ("Widget.Save", "reports.service.build_rows").
func isDottedIdentifier(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts {
		if !isIdentSegment(p) {
			return false
		}
	}
	return true
}

// fileExtensions are last dot-segments that mark a dotted query as a file
// name ("main.go", "index.yaml") rather than a qualified symbol.
var fileExtensions = map[string]bool{
	"go": true, "cs": true, "py": true, "pyi": true, "yaml": true, "yml": true,
	"json": true, "md": true, "sql": true, "toml": true, "txt": true, "mod": true,
	"sum": true, "csproj": true, "sln": true,
}

// isFileName reports whether s is a dotted identifier whose last segment is
// a common file extension.
func isFileName(s string) bool {
	_, last, ok := splitQualified(s)
	return ok && fileExtensions[last]
}

// isSymbolIdentifier reports whether s looks like a symbol name in any
// indexed language: an exported Go identifier, a snake_case identifier, or a
// dotted identifier.
func isSymbolIdentifier(s string) bool {
	return isGoIdentifier(s) || isSnakeIdentifier(s) || isDottedIdentifier(s)
}

// splitQualified splits a dotted identifier into its qualifier and its last
// segment, which is what the symbols table stores as the name:
// "Widget.Save" → ("Widget", "Save"). ok is false for anything else.
func splitQualified(s string) (qualifier, name string, ok bool) {
	if !isDottedIdentifier(s) {
		return "", "", false
	}
	i := strings.LastIndex(s, ".")
	return s[:i], s[i+1:], true
}

// ClassifyQuery determines the QueryType for a given query string using
// heuristic rules.
func ClassifyQuery(query string) QueryType {
	if query == "" {
		return ImplementationSearch
	}

	queryLower := strings.ToLower(query)

	// Check dependency trace patterns first.
	for _, pattern := range dependencyPatterns {
		if strings.Contains(queryLower, pattern) {
			return DependencyTrace
		}
	}

	// Package overview: contains "package" keyword or looks like a path.
	if strings.Contains(queryLower, "package") {
		return PackageOverview
	}
	// If the query (or a token in it) contains '/', treat as package path.
	for _, word := range strings.Fields(query) {
		if strings.Contains(word, "/") {
			return PackageOverview
		}
	}

	// Exact symbol: a single identifier in any indexed language (exported
	// Go name, snake_case, or dotted). A file name ("main.go") keeps the
	// semantic + lexical route.
	trimmed := strings.TrimSpace(query)
	if !strings.Contains(trimmed, " ") && isSymbolIdentifier(trimmed) && !isFileName(trimmed) {
		return ExactSymbol
	}

	return ImplementationSearch
}

// isGoIdentifier checks whether s looks like a Go exported identifier:
// starts with uppercase letter, followed by letters and digits.
func isGoIdentifier(s string) bool {
	if s == "" {
		return false
	}
	if !unicode.IsUpper(rune(s[0])) {
		return false
	}
	return goIdentifierPattern.MatchString(s)
}

// Query classifies the query, dispatches retrieval, ranks, and returns top-K
// results. language ("go", "csharp", "python") restricts every backend to
// that language; "" searches all languages.
func (r *Router) Query(ctx context.Context, query, language string, topK int) (*QueryResult, error) {
	qtype := ClassifyQuery(query)
	isTestQuery := strings.Contains(strings.ToLower(query), "test")

	var results []SearchResult
	var warnings []string
	var err error

	switch qtype {
	case ExactSymbol:
		results, err = r.queryExactSymbol(ctx, query, language, topK)
	case ImplementationSearch:
		results, warnings, err = r.queryImplementation(ctx, query, language, topK)
	case PackageOverview:
		results, err = r.queryPackageOverview(ctx, query, language, topK)
	case DependencyTrace:
		results, err = r.queryDependencyTrace(ctx, query, language, topK)
	default:
		results, warnings, err = r.queryImplementation(ctx, query, language, topK)
	}

	if err != nil {
		return nil, fmt.Errorf("retrieval: router query (%s): %w", qtype, err)
	}

	ranked := rankSearchResults(results, query, isTestQuery)

	if len(ranked) > topK {
		ranked = ranked[:topK]
	}

	return &QueryResult{
		QueryType: qtype,
		Results:   ranked,
		Warnings:  warnings,
	}, nil
}

// queryExactSymbol runs lexical search only for exact symbol queries.
func (r *Router) queryExactSymbol(ctx context.Context, query, language string, topK int) ([]SearchResult, error) {
	return LexicalSearch(ctx, r.db, query, language, topK)
}

// queryImplementation runs lexical and semantic search in parallel and
// merges. Failure modes:
//   - both fail: returns the lexical error (semantic is auxiliary).
//   - lexical succeeds, semantic fails: returns lexical results with a
//     warning describing the semantic-side error, so callers can surface
//     "degraded to lexical-only" to the agent.
//   - lexical fails, semantic succeeds: returns semantic results with a
//     warning about the missing lexical hits.
//   - no embedder configured: lexical-only with an explicit
//     "no embedder configured — semantic search skipped" warning so
//     callers can flag this in the Degradation block.
func (r *Router) queryImplementation(ctx context.Context, query, language string, topK int) ([]SearchResult, []string, error) {
	type sideResult struct {
		results []SearchResult
		err     error
	}

	var (
		lexCh = make(chan sideResult, 1)
		semCh chan sideResult
		wg    sync.WaitGroup
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		res, err := LexicalSearch(ctx, r.db, query, language, topK)
		lexCh <- sideResult{results: res, err: err}
	}()

	if r.embedder != nil {
		semCh = make(chan sideResult, 1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := SemanticSearch(ctx, r.db, r.embedder, query, language, topK)
			semCh <- sideResult{results: res, err: err}
		}()
	}

	wg.Wait()
	lex := <-lexCh
	var sem sideResult
	if semCh != nil {
		sem = <-semCh
	}

	switch {
	case lex.err != nil && (semCh == nil || sem.err != nil):
		return nil, nil, lex.err
	case lex.err != nil:
		merged := deduplicateBySymbolID(sem.results)
		sort.Slice(merged, func(i, j int) bool { return merged[i].Score > merged[j].Score })
		return merged, []string{fmt.Sprintf("lexical search unavailable: %v", lex.err)}, nil
	case semCh != nil && sem.err != nil:
		merged := deduplicateBySymbolID(lex.results)
		sort.Slice(merged, func(i, j int) bool { return merged[i].Score > merged[j].Score })
		return merged, []string{fmt.Sprintf("semantic search unavailable: %v", sem.err)}, nil
	}

	var all []SearchResult
	var warnings []string
	all = append(all, lex.results...)
	if semCh != nil {
		all = append(all, sem.results...)
	} else {
		warnings = append(warnings, "no embedder configured — semantic search skipped")
	}
	sort.Strings(warnings)

	merged := deduplicateBySymbolID(all)
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].Score > merged[j].Score
	})

	return merged, warnings, nil
}

// queryPackageOverview runs lexical search for the package and includes
// the package summary if available.
func (r *Router) queryPackageOverview(ctx context.Context, query, language string, topK int) ([]SearchResult, error) {
	// Extract the package path from the query.
	pkg := extractQueryPackage(query)
	if pkg == "" {
		// Fall back to using the query itself.
		pkg = query
	}

	results, err := LexicalSearch(ctx, r.db, pkg, language, topK)
	if err != nil {
		return nil, err
	}

	// Try to get the package summary. This is informational; we don't fail
	// the whole query if it's not found.
	summary, _ := r.db.GetSummaryByPackage(ctx, language, pkg)
	if summary != nil {
		// Insert a synthetic result for the summary.
		results = append(results, SearchResult{
			SymbolName:  pkg,
			Kind:        "package_summary",
			PackageName: pkg,
			Language:    summary.Language,
			DocComment:  summary.SummaryText,
			Score:       8.0,
			Source:      "summary",
		})
	}

	return results, nil
}

// queryDependencyTrace finds the symbol via lexical search, then retrieves
// callers and callees from the graph.
func (r *Router) queryDependencyTrace(ctx context.Context, query, language string, topK int) ([]SearchResult, error) {
	// Extract the symbol name from the dependency query.
	symbolName := extractSymbolFromDependencyQuery(query)
	if symbolName == "" {
		return nil, fmt.Errorf("could not extract symbol name from dependency query: %q", query)
	}

	// Find the symbol via lexical search.
	lexResults, err := LexicalSearch(ctx, r.db, symbolName, language, 5)
	if err != nil {
		return nil, err
	}
	if len(lexResults) == 0 {
		return nil, nil
	}

	// Use the top result's symbol ID for graph traversal.
	symbolID := lexResults[0].SymbolID

	var all []SearchResult

	// Get callers (depth 2).
	callers, err := GetCallers(ctx, r.db, symbolID, 2)
	if err != nil {
		return nil, fmt.Errorf("get callers: %w", err)
	}
	all = append(all, callers...)

	// Get callees (depth 2).
	callees, err := GetCallees(ctx, r.db, symbolID, 2)
	if err != nil {
		return nil, fmt.Errorf("get callees: %w", err)
	}
	all = append(all, callees...)

	// Include the symbol itself.
	all = append(all, lexResults[0])

	return all, nil
}

// extractQueryPackage extracts a package-like path from a query.
// It looks for tokens containing '/' or the word after "package".
func extractQueryPackage(query string) string {
	words := strings.Fields(query)
	for i, w := range words {
		if strings.Contains(w, "/") {
			return w
		}
		if strings.ToLower(w) == "package" && i+1 < len(words) {
			return words[i+1]
		}
	}
	return ""
}

// ProbeEmbedder reports whether the configured embedder is reachable.
// The returned provider string is the embedder's ProviderName() when
// available, or "" otherwise. ok==true means the embedder responded
// to a cheap probe. err is non-nil only when a probe ran and failed.
// When no embedder is configured the function returns ("", false, nil).
func (r *Router) ProbeEmbedder(ctx context.Context) (string, bool, error) {
	if r == nil || r.embedder == nil {
		return "", false, nil
	}

	provider := ""
	if n, ok := r.embedder.(interface{ ProviderName() string }); ok {
		provider = n.ProviderName()
	}

	if pinger, ok := r.embedder.(interface {
		Ping(ctx context.Context) error
	}); ok {
		if err := pinger.Ping(ctx); err != nil {
			return provider, true, err
		}
		return provider, true, nil
	}

	// Fall back to a real embed call.
	if _, err := r.EmbedQuery(ctx, "ping"); err != nil {
		return provider, true, err
	}
	return provider, true, nil
}

// EmbedQuery embeds a single query string via the configured embedder and
// returns its 1024-dim float32 vector. Returns an error if no embedder is
// configured or the embedder returns no vectors.
func (r *Router) EmbedQuery(ctx context.Context, q string) ([]float32, error) {
	if r.embedder == nil {
		return nil, fmt.Errorf("retrieval: no embedder configured")
	}
	out, err := r.embedder.EmbedBatch(ctx, []string{q})
	if err != nil {
		return nil, fmt.Errorf("retrieval: embed query: %w", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("retrieval: empty embedding")
	}
	return out[0], nil
}

// extractSymbolFromDependencyQuery extracts the symbol name from a dependency
// trace query like "what calls ProcessPayment" or "callers of HandleRequest".
func extractSymbolFromDependencyQuery(query string) string {
	queryLower := strings.ToLower(query)

	// Try to match known patterns and extract the symbol after them.
	for _, pattern := range dependencyPatterns {
		idx := strings.Index(queryLower, pattern)
		if idx >= 0 {
			after := strings.TrimSpace(query[idx+len(pattern):])
			words := strings.Fields(after)
			if len(words) > 0 {
				return words[0]
			}
		}
	}

	// Fallback: return the last word if it looks like a symbol.
	words := strings.Fields(query)
	if len(words) > 0 {
		last := words[len(words)-1]
		if isSymbolIdentifier(last) {
			return last
		}
	}

	return ""
}
