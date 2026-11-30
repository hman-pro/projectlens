package retrieval

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/hman-pro/projectlens/internal/storage"
)

// SearchResult represents a single retrieval result that can originate from
// lexical, semantic, or graph-based search.
type SearchResult struct {
	SymbolID     int64   `json:"symbol_id"`
	SymbolName   string  `json:"symbol_name"`
	ScipSymbol   string  `json:"scip_symbol,omitempty"`
	Kind         string  `json:"kind"`
	PackageName  string  `json:"package_name"`
	Language     string  `json:"language,omitempty"` // "go", "csharp", "python"; empty for non-code hits
	FilePath     string  `json:"file_path"`
	LineStart    int     `json:"line_start"`
	LineEnd      int     `json:"line_end"`
	Signature    string  `json:"signature"`
	DocComment   string  `json:"doc_comment"`
	Score        float64 `json:"score"`
	Source       string  `json:"source"`       // "lexical", "semantic", "graph"
	Relationship string  `json:"relationship"` // e.g., "caller", "callee", "implements" — empty for non-graph
	SourceType   string  `json:"source_type"`  // "code", "confluence", "jira", "migration"
	SourceURI    string  `json:"source_uri,omitempty"`
	// Provenance and ConfidenceClass are populated on graph-derived results
	// (Source == "graph"). They identify the edge that produced this hit.
	// Empty for lexical/semantic results.
	Provenance      string `json:"provenance,omitempty"`
	ConfidenceClass string `json:"confidence_class,omitempty"`
}

// LexicalSearch runs parallel queries against the symbols table:
//  1. Exact match on name (case-insensitive) — score 10.0
//  2. Prefix match on name (ILIKE query%) — score 5.0
//  3. Path/package contains the query string — score 3.0
//  4. For a dotted identifier ("Widget.Save", "reports.service.build_rows"):
//     the last segment as the name, qualified by its enclosing type
//     (receiver) or package — score 10.0
//
// language ("go", "csharp", "python") restricts results to that language;
// "" matches every language. Only definition symbols (roles <> 0) are
// returned, so a C# partial type appears once. Results are deduplicated by
// symbol ID (keeping the highest score), sorted by score descending, and
// limited to topK.
func LexicalSearch(ctx context.Context, db *storage.DB, query, language string, topK int) ([]SearchResult, error) {
	if query == "" {
		return nil, fmt.Errorf("retrieval: lexical search: query must not be empty")
	}
	if topK <= 0 {
		return nil, fmt.Errorf("retrieval: lexical search: topK must be positive")
	}

	type queryResult struct {
		results []SearchResult
		err     error
	}

	searches := []func() ([]SearchResult, error){
		func() ([]SearchResult, error) { return lexicalExactMatch(ctx, db, query, language) },
		func() ([]SearchResult, error) { return lexicalPrefixMatch(ctx, db, query, language) },
		func() ([]SearchResult, error) { return lexicalPathPackageMatch(ctx, db, query, language) },
	}
	if qual, name, ok := splitQualified(query); ok {
		searches = append(searches, func() ([]SearchResult, error) {
			return lexicalQualifiedMatch(ctx, db, qual, name, language)
		})
	}

	var wg sync.WaitGroup
	ch := make(chan queryResult, len(searches))
	for _, search := range searches {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results, err := search()
			ch <- queryResult{results: results, err: err}
		}()
	}
	wg.Wait()
	close(ch)

	var all []SearchResult
	for qr := range ch {
		if qr.err != nil {
			return nil, qr.err
		}
		all = append(all, qr.results...)
	}

	merged := deduplicateBySymbolID(all)
	sortLexical(merged)

	if len(merged) > topK {
		merged = merged[:topK]
	}
	return merged, nil
}

// sortLexical orders lexical results by score (highest first). Ties put a
// constructor after the type it shares its name with (a C# class and its
// constructor are both exact matches), then sort by file path, line and id,
// so equal-score results are deterministic.
func sortLexical(rs []SearchResult) {
	ctorRank := func(r SearchResult) int {
		if r.Kind == "constructor" {
			return 1
		}
		return 0
	}
	sort.Slice(rs, func(i, j int) bool {
		a, b := rs[i], rs[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if ra, rb := ctorRank(a), ctorRank(b); ra != rb {
			return ra < rb
		}
		if a.FilePath != b.FilePath {
			return a.FilePath < b.FilePath
		}
		if a.LineStart != b.LineStart {
			return a.LineStart < b.LineStart
		}
		return a.SymbolID < b.SymbolID
	})
}

// lexicalSelect is the shared SELECT ... FROM ... WHERE prefix of the
// lexical queries. $1 is the language filter ("" = any language); only
// definition symbols (roles <> 0) are returned.
const lexicalSelect = `
		SELECT s.id, s.name, s.kind, s.package_name, s.language, f.path,
		       s.line_start, s.line_end, s.signature, s.doc_comment,
		       COALESCE(s.scip_symbol, '')
		FROM symbols s
		JOIN files f ON f.id = s.file_id
		WHERE s.roles <> 0 AND ($1 = '' OR s.language = $1)
`

// lexicalExactMatch finds symbols whose name matches the query exactly (case-insensitive).
func lexicalExactMatch(ctx context.Context, db *storage.DB, query, language string) ([]SearchResult, error) {
	const q = lexicalSelect + ` AND LOWER(s.name) = LOWER($2)`
	return scanLexicalRows(ctx, db, q, 10.0, language, query)
}

// likeEscaper escapes the LIKE metacharacters of user input, for patterns
// used with ESCAPE '\'.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// escapeLike makes s match literally inside a LIKE/ILIKE pattern: "_private"
// must not match "xprivate".
func escapeLike(s string) string {
	return likeEscaper.Replace(s)
}

// lexicalPrefixMatch finds symbols whose name starts with the query (case-insensitive).
func lexicalPrefixMatch(ctx context.Context, db *storage.DB, query, language string) ([]SearchResult, error) {
	const q = lexicalSelect + ` AND s.name ILIKE $2 ESCAPE '\'`
	pattern := escapeLike(query) + "%"
	return scanLexicalRows(ctx, db, q, 5.0, language, pattern)
}

// lexicalPathPackageMatch finds symbols where the file path or package name
// contains the query string (case-insensitive).
func lexicalPathPackageMatch(ctx context.Context, db *storage.DB, query, language string) ([]SearchResult, error) {
	const q = lexicalSelect + ` AND (f.path ILIKE $2 ESCAPE '\' OR s.package_name ILIKE $2 ESCAPE '\')`
	pattern := "%" + escapeLike(query) + "%"
	return scanLexicalRows(ctx, db, q, 3.0, language, pattern)
}

// lexicalQualifiedMatch finds symbols named name (case-insensitive) whose
// qualifier matches qual: the enclosing type chain stored in receiver (a Go
// receiver like "*Widget", a C#/Python "Outer.Inner"), or the package
// (C# namespace, Python module, Go package), in full or by its last
// segments. "Widget.Save" finds the Save method of Widget;
// "reports.service.build_rows" finds build_rows in module reports.service.
// $4 is qual escaped for the suffix LIKE patterns.
func lexicalQualifiedMatch(ctx context.Context, db *storage.DB, qual, name, language string) ([]SearchResult, error) {
	const q = lexicalSelect + ` AND LOWER(s.name) = LOWER($2)
		  AND (LOWER(LTRIM(COALESCE(s.receiver, ''), '*')) = LOWER($3)
		       OR LOWER(COALESCE(s.receiver, '')) LIKE '%.' || LOWER($4) ESCAPE '\'
		       OR LOWER(s.package_name) = LOWER($3)
		       OR LOWER(s.package_name) LIKE '%.' || LOWER($4) ESCAPE '\'
		       OR LOWER(s.package_name) LIKE '%/' || LOWER($4) ESCAPE '\')`
	return scanLexicalRows(ctx, db, q, 10.0, language, name, qual, escapeLike(qual))
}

// scanLexicalRows executes a query and scans into SearchResult with the given score.
func scanLexicalRows(ctx context.Context, db *storage.DB, query string, score float64, args ...any) ([]SearchResult, error) {
	rows, err := db.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("retrieval: lexical query: %w", err)
	}
	defer rows.Close()

	var results []SearchResult
	for rows.Next() {
		var r SearchResult
		var docComment *string
		if err := rows.Scan(
			&r.SymbolID, &r.SymbolName, &r.Kind, &r.PackageName, &r.Language, &r.FilePath,
			&r.LineStart, &r.LineEnd, &r.Signature, &docComment, &r.ScipSymbol,
		); err != nil {
			return nil, fmt.Errorf("retrieval: lexical scan: %w", err)
		}
		if docComment != nil {
			r.DocComment = *docComment
		}
		r.Score = score
		r.Source = "lexical"
		r.SourceType = "code"
		results = append(results, r)
	}
	return results, rows.Err()
}

// deduplicateBySymbolID merges results, keeping the highest score per symbol ID.
func deduplicateBySymbolID(results []SearchResult) []SearchResult {
	best := make(map[int64]SearchResult)
	for _, r := range results {
		if existing, ok := best[r.SymbolID]; !ok || r.Score > existing.Score {
			best[r.SymbolID] = r
		}
	}
	out := make([]SearchResult, 0, len(best))
	for _, r := range best {
		out = append(out, r)
	}
	return out
}

// symbolRecordToSearchResult converts a storage.SymbolRecord to a SearchResult.
// The filePath must be supplied separately since SymbolRecord does not include it.
func symbolRecordToSearchResult(s storage.SymbolRecord, filePath string, score float64, source, relationship string) SearchResult {
	var doc string
	if s.DocComment != nil {
		doc = *s.DocComment
	}
	return SearchResult{
		SymbolID:     s.ID,
		SymbolName:   s.Name,
		Kind:         s.Kind,
		PackageName:  s.PackageName,
		Language:     s.Language,
		FilePath:     filePath,
		LineStart:    s.LineStart,
		LineEnd:      s.LineEnd,
		Signature:    s.Signature,
		DocComment:   doc,
		Score:        score,
		Source:       source,
		Relationship: relationship,
		SourceType:   "code",
		ScipSymbol:   deref(s.ScipSymbol),
	}
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
