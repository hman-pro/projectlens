package storage

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// SymbolRecord maps to a row in the symbols table.
type SymbolRecord struct {
	ID          int64     `json:"id"`
	FileID      int64     `json:"file_id"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	PackageName string    `json:"package_name"`
	Receiver    *string   `json:"receiver,omitempty"`
	Signature   string    `json:"signature"`
	DocComment  *string   `json:"doc_comment,omitempty"`
	LineStart   int       `json:"line_start"`
	LineEnd     int       `json:"line_end"`
	Checksum    string    `json:"checksum"`
	IndexedAt   time.Time `json:"indexed_at"`
	ScipSymbol  *string   `json:"scip_symbol,omitempty"`
	Roles       int       `json:"roles"`
	// Language is "go", "csharp" or "python". Empty is stored as "go".
	Language string `json:"language"`
	// Exported is the language's own export rule, computed by the parser or
	// extractor. Readers use it instead of inspecting the name's case.
	Exported bool `json:"exported"`
	// Abstract marks a member with no body to dispatch to (symbols.abstract;
	// spec 005 research R6). Write-only here: the data-link queries read it,
	// so it is never marshalled (symbol reads leave it false).
	Abstract bool `json:"-"`
	// ExplicitInterface is the interface a C# member implements explicitly
	// (symbols.explicit_interface; spec 012). Write-only here, like Abstract.
	ExplicitInterface string `json:"-"`
}

// symbolColumns is the SELECT list scanSymbols expects, in order.
const symbolColumns = `id, file_id, name, kind, package_name, receiver, signature,
		       doc_comment, line_start, line_end, checksum, indexed_at,
		       scip_symbol, roles, language, exported`

// InsertSymbols batch-inserts the provided symbol records using a multi-row INSERT.
// Inserts are batched to stay within PostgreSQL's 65535 parameter limit.
func (db *DB) InsertSymbols(ctx context.Context, symbols []SymbolRecord) error {
	if len(symbols) == 0 {
		return nil
	}

	const cols = 16               // number of columns per row
	const maxBatch = 65535 / cols // 4095 symbols per batch

	for start := 0; start < len(symbols); start += maxBatch {
		end := start + maxBatch
		if end > len(symbols) {
			end = len(symbols)
		}
		batch := symbols[start:end]

		valueStrings := make([]string, 0, len(batch))
		args := make([]any, 0, len(batch)*cols)

		for i, s := range batch {
			base := i * cols
			valueStrings = append(valueStrings, fmt.Sprintf(
				"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d)",
				base+1, base+2, base+3, base+4, base+5,
				base+6, base+7, base+8, base+9, base+10,
				base+11, base+12, base+13, base+14, base+15,
				base+16,
			))
			lang := s.Language
			if lang == "" {
				lang = "go"
			}
			args = append(args,
				s.FileID, s.Name, s.Kind, s.PackageName, s.Receiver,
				s.Signature, s.DocComment, s.LineStart, s.LineEnd, s.Checksum,
				s.ScipSymbol, s.Roles, lang, s.Exported, s.Abstract,
				nullIfEmpty(s.ExplicitInterface),
			)
		}

		query := fmt.Sprintf(`
			INSERT INTO symbols (file_id, name, kind, package_name, receiver, signature, doc_comment, line_start, line_end, checksum, scip_symbol, roles, language, exported, abstract, explicit_interface)
			VALUES %s
		`, strings.Join(valueStrings, ", "))

		_, err := db.Pool.Exec(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("storage: insert symbols: %w", err)
		}
	}
	return nil
}

// GetSymbolByName returns the definition symbols (roles <> 0) matching name
// in the given language, lowest id first. An empty language matches every
// language. The id order keeps Go edge matching (first candidate in the
// package wins) deterministic across runs (SC-005).
func (db *DB) GetSymbolByName(ctx context.Context, language, name string) ([]SymbolRecord, error) {
	const query = `
		SELECT ` + symbolColumns + `
		FROM symbols
		WHERE name = $1 AND roles <> 0 AND ($2 = '' OR language = $2)
		ORDER BY id
	`
	return db.scanSymbols(ctx, query, name, language)
}

// GetSymbolsByFileID returns all symbols belonging to the given file.
func (db *DB) GetSymbolsByFileID(ctx context.Context, fileID int64) ([]SymbolRecord, error) {
	const query = `
		SELECT ` + symbolColumns + `
		FROM symbols WHERE file_id = $1 ORDER BY line_start
	`
	return db.scanSymbols(ctx, query, fileID)
}

// packageOrder sorts package listings by name within a language and, when
// several languages share a package name (language ""), puts Go rows first,
// so callers that pass no language see the pre-feature Go view at the top.
const packageOrder = `ORDER BY (language = 'go') DESC, language, name`

// GetSymbolsByPackage returns all definition symbols (roles <> 0) in the
// given package of language ("" = any language, Go first).
func (db *DB) GetSymbolsByPackage(ctx context.Context, language, packageName string) ([]SymbolRecord, error) {
	const query = `
		SELECT ` + symbolColumns + `
		FROM symbols
		WHERE package_name = $1 AND roles <> 0 AND ($2 = '' OR language = $2)
		` + packageOrder
	return db.scanSymbols(ctx, query, packageName, language)
}

// GetExportedSymbolsByPackageLimited returns up to `limit` exported
// definition symbols in the given package of language ("" = any language,
// Go first). Exported is the stored per-language flag (symbols.exported).
// Filtering in SQL avoids the trap where a post-fetch cap truncates
// exported names hidden behind many unexported ones in the result set.
func (db *DB) GetExportedSymbolsByPackageLimited(ctx context.Context, language, packageName string, limit int) ([]SymbolRecord, error) {
	if limit <= 0 {
		limit = 500
	}
	const query = `
		SELECT ` + symbolColumns + `
		FROM symbols
		WHERE package_name = $1 AND exported AND roles <> 0 AND ($3 = '' OR language = $3)
		` + packageOrder + ` LIMIT $2`
	return db.scanSymbols(ctx, query, packageName, limit, language)
}

// CountSymbolsByPackage returns the exported definition-symbol count for a
// package of language ("" = any language), matching
// GetExportedSymbolsByPackageLimited's filter. Used by callers that surface
// a truncation flag alongside a capped result list.
func (db *DB) CountSymbolsByPackage(ctx context.Context, language, packageName string) (int, error) {
	var n int
	err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM symbols
		 WHERE package_name = $1 AND exported AND roles <> 0 AND ($2 = '' OR language = $2)`,
		packageName, language).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("storage: count exported symbols by package: %w", err)
	}
	return n, nil
}

// ResolvePackageName maps a user-facing package input to its canonical
// stored form within language ("" = any language). Resolution order, all
// deterministic:
//
//  1. Exact match against `package_name`.
//  2. Last segment of the input, split on that language's separator and
//     looked up only among that language's rows:
//     - '/' for Go import paths ("core/supplierfunding" → Go
//     "supplierfunding");
//     - '.' for C# namespaces and Python modules ("reports.util" →
//     C#/Python "util"), only when the input has no '/'.
//     With language "" both apply, each to its own languages, so a dotted
//     name never resolves to a Go package and a slashed one never to a
//     Python module.
//
// No fuzzy / suffix matching: ambiguous resolutions ("funding" vs
// "supplierfunding") are an MCP correctness hazard. Returns ("", nil)
// when nothing matches; only real storage/query errors propagate.
func (db *DB) ResolvePackageName(ctx context.Context, language, input string) (string, error) {
	if input == "" {
		return "", nil
	}
	var exactLangs []string
	if language != "" {
		exactLangs = []string{language}
	}
	found, err := db.lookupPackageName(ctx, exactLangs, input)
	if err != nil || found != "" {
		return found, err
	}

	if language == "" || language == "go" {
		if i := strings.LastIndex(input, "/"); i >= 0 && i < len(input)-1 {
			return db.lookupPackageName(ctx, []string{"go"}, input[i+1:])
		}
	}
	if language == "" || language == "csharp" || language == "python" {
		if strings.Contains(input, "/") {
			return "", nil
		}
		if i := strings.LastIndex(input, "."); i >= 0 && i < len(input)-1 {
			dotLangs := []string{"csharp", "python"}
			if language != "" {
				dotLangs = []string{language}
			}
			return db.lookupPackageName(ctx, dotLangs, input[i+1:])
		}
	}
	return "", nil
}

// lookupPackageName finds a definition symbol's package_name equal to name
// among the given languages (empty = any language).
func (db *DB) lookupPackageName(ctx context.Context, languages []string, name string) (string, error) {
	if languages == nil {
		languages = []string{}
	}
	var found string
	err := db.Pool.QueryRow(ctx,
		`SELECT package_name FROM symbols
		 WHERE package_name = $1 AND roles <> 0
		   AND (cardinality($2::text[]) = 0 OR language = ANY($2::text[]))
		 LIMIT 1`,
		name, languages).Scan(&found)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("storage: lookup package name: %w", err)
	}
	return found, nil
}

// DeleteSymbolsByFileID removes all symbols belonging to a file.
func (db *DB) DeleteSymbolsByFileID(ctx context.Context, fileID int64) error {
	_, err := db.Pool.Exec(ctx, "DELETE FROM symbols WHERE file_id = $1", fileID)
	if err != nil {
		return fmt.Errorf("storage: delete symbols by file id: %w", err)
	}
	return nil
}

// PackageKey identifies a summary unit: a Go package, C# namespace or
// Python module within its language. A Go package and a Python module may
// share a short name, so the language is part of the key.
type PackageKey struct {
	Language string `json:"language"`
	Package  string `json:"package"`
}

// GetDistinctPackageNames returns every (language, package) pair that has a
// definition symbol (roles <> 0), ordered by language then package.
func (db *DB) GetDistinctPackageNames(ctx context.Context) ([]PackageKey, error) {
	const query = `
		SELECT DISTINCT language, package_name FROM symbols
		WHERE roles <> 0
		ORDER BY language, package_name`
	return db.scanPackageKeys(ctx, query, "get distinct package names")
}

// scanPackageKeys runs a two-column (language, package_name) query.
func (db *DB) scanPackageKeys(ctx context.Context, query, what string) ([]PackageKey, error) {
	rows, err := db.Pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("storage: %s: %w", what, err)
	}
	defer rows.Close()
	var keys []PackageKey
	for rows.Next() {
		var k PackageKey
		if err := rows.Scan(&k.Language, &k.Package); err != nil {
			return nil, fmt.Errorf("storage: %s: scan: %w", what, err)
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: %s: %w", what, err)
	}
	return keys, nil
}

// GetSymbolIDsByLanguage maps scip_symbol → symbol id for the definition
// rows (roles = 1) of one language; rows without a SCIP id are skipped. The
// syntax resolver uses it to turn SCIP-addressed edges into symbol ids. SCIP
// ids are unique per language among roles = 1 rows (FR-011); should two rows
// still share one, the lowest id wins so the result is deterministic.
func (db *DB) GetSymbolIDsByLanguage(ctx context.Context, language string) (map[string]int64, error) {
	rows, err := db.Pool.Query(ctx,
		`SELECT scip_symbol, MIN(id) FROM symbols
		 WHERE language = $1 AND roles = 1 AND scip_symbol IS NOT NULL
		 GROUP BY scip_symbol`, language)
	if err != nil {
		return nil, fmt.Errorf("storage: symbol ids by language: %w", err)
	}
	defer rows.Close()
	out := make(map[string]int64)
	for rows.Next() {
		var scip string
		var id int64
		if err := rows.Scan(&scip, &id); err != nil {
			return nil, fmt.Errorf("storage: symbol ids by language: scan: %w", err)
		}
		out[scip] = id
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: symbol ids by language: %w", err)
	}
	return out, nil
}

// PartialSiblingPaths returns, sorted, the paths of the other files that
// hold a part of a C# type declared in one of paths: files with a C# type
// symbol (class, struct, record, interface) whose scip_symbol equals one
// declared in paths, in any role. The input paths themselves are excluded.
// The indexer uses it to re-store every part file of a partial type when a
// part file changes or is deleted, so canonical ownership (roles) is
// recomputed (data-model.md § Lifecycle step 2). Call it before the stored
// rows of deleted files are removed.
func (db *DB) PartialSiblingPaths(ctx context.Context, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	const query = `
		SELECT DISTINCT f2.path
		FROM files f1
		JOIN symbols s1 ON s1.file_id = f1.id
		JOIN symbols s2 ON s2.scip_symbol = s1.scip_symbol AND s2.language = s1.language
		JOIN files f2 ON f2.id = s2.file_id
		WHERE f1.path = ANY($1)
		  AND s1.language = 'csharp'
		  AND s1.kind IN ('class', 'struct', 'record', 'interface')
		  AND s2.kind = s1.kind
		  AND f2.path <> ALL($1)
		ORDER BY f2.path`
	rows, err := db.Pool.Query(ctx, query, paths)
	if err != nil {
		return nil, fmt.Errorf("storage: partial sibling paths: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, fmt.Errorf("storage: partial sibling paths: scan: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: partial sibling paths: %w", err)
	}
	return out, nil
}

// FileScips is a stored file's package name and its sorted (byte-wise)
// roles = 1 SCIP ids.
type FileScips struct {
	Package string
	Scips   []string
}

// GetScipsByFilePaths returns, for each of paths that has a files row, its
// package name and roles = 1 SCIP ids. The indexer compares this with a fresh
// parse to re-store files whose identifiers changed without a checksum change
// (a project marker added, moved or removed; FR-027).
func (db *DB) GetScipsByFilePaths(ctx context.Context, paths []string) (map[string]FileScips, error) {
	out := make(map[string]FileScips)
	if len(paths) == 0 {
		return out, nil
	}
	const query = `
		SELECT f.path, f.package_name,
		       COALESCE(array_agg(s.scip_symbol) FILTER (WHERE s.roles = 1 AND s.scip_symbol IS NOT NULL), '{}')
		FROM files f
		LEFT JOIN symbols s ON s.file_id = f.id
		WHERE f.path = ANY($1)
		GROUP BY f.id, f.path, f.package_name`
	rows, err := db.Pool.Query(ctx, query, paths)
	if err != nil {
		return nil, fmt.Errorf("storage: scips by file paths: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var fs FileScips
		if err := rows.Scan(&path, &fs.Package, &fs.Scips); err != nil {
			return nil, fmt.Errorf("storage: scips by file paths: scan: %w", err)
		}
		sort.Strings(fs.Scips)
		out[path] = fs
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: scips by file paths: %w", err)
	}
	return out, nil
}

// scanSymbols is a helper that executes a query and scans rows into SymbolRecord slices.
func (db *DB) scanSymbols(ctx context.Context, query string, args ...any) ([]SymbolRecord, error) {
	rows, err := db.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: query symbols: %w", err)
	}
	defer rows.Close()

	var symbols []SymbolRecord
	for rows.Next() {
		var s SymbolRecord
		if err := rows.Scan(
			&s.ID, &s.FileID, &s.Name, &s.Kind, &s.PackageName,
			&s.Receiver, &s.Signature, &s.DocComment,
			&s.LineStart, &s.LineEnd, &s.Checksum, &s.IndexedAt,
			&s.ScipSymbol, &s.Roles, &s.Language, &s.Exported,
		); err != nil {
			return nil, fmt.Errorf("storage: scan symbol: %w", err)
		}
		symbols = append(symbols, s)
	}
	return symbols, rows.Err()
}
