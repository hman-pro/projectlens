package storage

import (
	"context"
	"errors"
	"fmt"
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

	const cols = 14               // number of columns per row
	const maxBatch = 65535 / cols // 4681 symbols per batch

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
				"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d)",
				base+1, base+2, base+3, base+4, base+5,
				base+6, base+7, base+8, base+9, base+10,
				base+11, base+12, base+13, base+14,
			))
			lang := s.Language
			if lang == "" {
				lang = "go"
			}
			args = append(args,
				s.FileID, s.Name, s.Kind, s.PackageName, s.Receiver,
				s.Signature, s.DocComment, s.LineStart, s.LineEnd, s.Checksum,
				s.ScipSymbol, s.Roles, lang, s.Exported,
			)
		}

		query := fmt.Sprintf(`
			INSERT INTO symbols (file_id, name, kind, package_name, receiver, signature, doc_comment, line_start, line_end, checksum, scip_symbol, roles, language, exported)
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
// in the given language. An empty language matches every language.
func (db *DB) GetSymbolByName(ctx context.Context, language, name string) ([]SymbolRecord, error) {
	const query = `
		SELECT ` + symbolColumns + `
		FROM symbols
		WHERE name = $1 AND roles <> 0 AND ($2 = '' OR language = $2)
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

// GetSymbolsByPackage returns all definition symbols (roles <> 0) in the
// given package.
func (db *DB) GetSymbolsByPackage(ctx context.Context, packageName string) ([]SymbolRecord, error) {
	const query = `
		SELECT ` + symbolColumns + `
		FROM symbols WHERE package_name = $1 AND roles <> 0 ORDER BY name
	`
	return db.scanSymbols(ctx, query, packageName)
}

// GetExportedSymbolsByPackageLimited returns up to `limit` exported
// definition symbols in the given package. Exported is the stored per-language
// flag (symbols.exported). Filtering in SQL avoids the trap where a
// post-fetch cap truncates exported names hidden behind many unexported
// ones in the result set.
func (db *DB) GetExportedSymbolsByPackageLimited(ctx context.Context, packageName string, limit int) ([]SymbolRecord, error) {
	if limit <= 0 {
		limit = 500
	}
	const query = `
		SELECT ` + symbolColumns + `
		FROM symbols
		WHERE package_name = $1 AND exported AND roles <> 0
		ORDER BY name LIMIT $2
	`
	return db.scanSymbols(ctx, query, packageName, limit)
}

// CountSymbolsByPackage returns the exported definition-symbol count for a
// package, matching GetExportedSymbolsByPackageLimited's filter. Used by
// callers that surface a truncation flag alongside a capped result list.
func (db *DB) CountSymbolsByPackage(ctx context.Context, packageName string) (int, error) {
	var n int
	err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM symbols WHERE package_name = $1 AND exported AND roles <> 0`,
		packageName).Scan(&n)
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

// GetDistinctPackageNames returns all unique package names from the symbols table.
func (db *DB) GetDistinctPackageNames(ctx context.Context) ([]string, error) {
	const query = `SELECT DISTINCT package_name FROM symbols ORDER BY package_name`
	rows, err := db.Pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("storage: get distinct package names: %w", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("storage: scan package name: %w", err)
		}
		names = append(names, name)
	}
	return names, rows.Err()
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
