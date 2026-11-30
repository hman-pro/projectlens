package retrieval

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/storage"
)

// SymbolRef identifies a symbol the way a caller knows it. Scip, when set,
// is the only lookup. Otherwise Name is an unqualified or dotted ("Q.N")
// name, and FilePath (repo-relative) keeps only candidates declared there.
type SymbolRef struct {
	Name, FilePath, Scip string
}

// ResolveSymbol returns every definition matching ref, sorted by file path
// then line start, with no cap. The caller decides what zero, one or several
// candidates mean; it never picks among several here.
//
// Lookup order, stopping at the first stage that finds rows:
//  1. Scip: a definition whose scip_symbol equals it.
//  2. A dotted name "Q.N" as a qualified name (N qualified by receiver or
//     package Q), case-sensitive then case-insensitive.
//  3. Definitions named exactly Name, case-sensitive.
//  4. The same, case-insensitive.
//
// FilePath filters the winning stage's rows; a stage whose rows the filter
// empties does not fall through to the next stage.
func ResolveSymbol(ctx context.Context, db *storage.DB, ref SymbolRef) ([]SearchResult, error) {
	if ref.Name == "" && ref.Scip == "" {
		return nil, fmt.Errorf("retrieval: resolve symbol: name or scip_symbol is required")
	}

	ref.Name = normalizeSymbolName(ref.Name)

	var stages []func() ([]SearchResult, error)
	if ref.Scip != "" {
		stages = append(stages, func() ([]SearchResult, error) {
			return scanLexicalRows(ctx, db, lexicalSelect+` AND s.scip_symbol = $2`, 10.0, "", ref.Scip)
		})
	} else {
		if qual, name, ok := splitQualified(ref.Name); ok {
			for _, fold := range []bool{false, true} {
				stages = append(stages, func() ([]SearchResult, error) {
					return qualifiedMatch(ctx, db, qual, name, "", fold)
				})
			}
		}
		stages = append(stages,
			func() ([]SearchResult, error) {
				return scanLexicalRows(ctx, db, lexicalSelect+` AND s.name = $2`, 10.0, "", ref.Name)
			},
			func() ([]SearchResult, error) {
				return scanLexicalRows(ctx, db, lexicalSelect+` AND LOWER(s.name) = LOWER($2)`, 10.0, "", ref.Name)
			},
		)
	}

	for _, stage := range stages {
		rs, err := stage()
		if err != nil {
			return nil, fmt.Errorf("retrieval: resolve symbol: %w", err)
		}
		if len(rs) == 0 {
			continue
		}
		if ref.FilePath != "" {
			kept := rs[:0]
			for _, r := range rs {
				if r.FilePath == ref.FilePath {
					kept = append(kept, r)
				}
			}
			rs = kept
		}
		rs = dropOwnConstructors(rs)
		sort.Slice(rs, func(i, j int) bool {
			a, b := rs[i], rs[j]
			if a.FilePath != b.FilePath {
				return a.FilePath < b.FilePath
			}
			if a.LineStart != b.LineStart {
				return a.LineStart < b.LineStart
			}
			return a.SymbolID < b.SymbolID
		})
		return rs, nil
	}
	return nil, nil
}

// normalizeSymbolName rewrites the Go spellings of a method reference to the
// plain "Recv.Name" form: a trailing "()" is dropped, a leading "(*T)" or
// "(T)" qualifier becomes "T", and a leading "*" is dropped.
func normalizeSymbolName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimSuffix(name, "()")
	if strings.HasPrefix(name, "(") {
		if i := strings.Index(name, ")"); i > 0 {
			name = name[1:i] + name[i+1:]
		}
	}
	return strings.TrimPrefix(name, "*")
}

// dropOwnConstructors collapses the C# class-plus-constructor pair: when the
// set is exactly one non-constructor symbol T and constructors whose SCIP id
// starts with T's, a class and its own constructors share a name, so the
// name means T. Any other mix is returned unchanged.
func dropOwnConstructors(rs []SearchResult) []SearchResult {
	if len(rs) < 2 {
		return rs
	}
	var typ *SearchResult
	for i := range rs {
		if rs[i].Kind == "constructor" {
			continue
		}
		if typ != nil {
			return rs
		}
		typ = &rs[i]
	}
	if typ == nil || typ.ScipSymbol == "" {
		return rs
	}
	for _, r := range rs {
		if r.Kind == "constructor" && !strings.HasPrefix(r.ScipSymbol, typ.ScipSymbol) {
			return rs
		}
	}
	return []SearchResult{*typ}
}

// qualifiedMatch is the single receiver/package rule behind both
// lexicalQualifiedMatch (fold=true) and ResolveSymbol, with case folding
// switchable and language restricting results ("" = any): name N whose receiver (a leading "*" ignored,
// or a trailing ".Q" of a nested type) or package (equal to, or ending in
// ".Q" or "/Q") is Q.
func qualifiedMatch(ctx context.Context, db *storage.DB, qual, name, language string, fold bool) ([]SearchResult, error) {
	col := func(c string) string {
		if fold {
			return "LOWER(" + c + ")"
		}
		return c
	}
	q := lexicalSelect + ` AND ` + col("s.name") + ` = ` + col("$2") + `
		  AND (` + col("LTRIM(COALESCE(s.receiver, ''), '*')") + ` = ` + col("$3") + `
		       OR ` + col("COALESCE(s.receiver, '')") + ` LIKE '%.' || ` + col("$4") + ` ESCAPE '\'
		       OR ` + col("s.package_name") + ` = ` + col("$3") + `
		       OR ` + col("s.package_name") + ` LIKE '%.' || ` + col("$4") + ` ESCAPE '\'
		       OR ` + col("s.package_name") + ` LIKE '%/' || ` + col("$4") + ` ESCAPE '\')`
	return scanLexicalRows(ctx, db, q, 10.0, language, name, qual, escapeLike(qual))
}
