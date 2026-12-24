package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// OutboundCall is one call a member's code makes to code that may live in
// another repository (outbound_calls). Plain storage type: the indexer maps
// the resolver's facts to it.
type OutboundCall struct {
	SourceType      string // "symbol" | "file"
	SourceID        int64
	Language        string
	Name            string
	Line            int
	Mode            string // "qualified" | "member"
	Targets         []string
	LocalCandidates int
	// BoundTypes is the number of types the call's receiver is bound to,
	// when two or more (outbound_calls.bound_types, T027); 0 otherwise.
	BoundTypes int
	// Declared marks a qualified row typed by a declaration
	// (outbound_calls.declared, spec 005 research R7).
	Declared bool
}

// PythonReexport is one Python package re-export (python_reexports).
type PythonReexport struct {
	Module, Name, TargetModule, TargetName, FilePath string
	Line                                             int
}

// OutboundCallRow is a stored outbound call with its caller's display data
// (symbol fields are empty for a file source).
type OutboundCallRow struct {
	OutboundCall
	SymbolName string
	SymbolKind string
	Receiver   string
	Scip       string
	Package    string
	FilePath   string
}

// DefinitionRow is a symbol with the display data the data-link join needs.
type DefinitionRow struct {
	ID       int64
	Scip     string
	Name     string
	Receiver string
	Package  string
	Kind     string
	FilePath string
	Excluded bool // symbols.data_excluded
	// Exported is the language's export rule (symbols.exported): for Python,
	// a literal __all__ decides it, which limits wildcard re-exports.
	Exported  bool
	LineStart int
	// Abstract is symbols.abstract: the member has no body to dispatch to.
	Abstract bool
}

// CallEdgeRow is one inferred syntax call edge between symbols. Other is the
// end of the edge that was not asked for: the caller in CallersOf, the callee
// in CalleesOf.
type CallEdgeRow struct {
	SourceID int64
	TargetID int64
	Line     int // properties.line, 0 when absent
	// ConfidenceClass is the edge's confidence class (inferred, ambiguous,
	// ...).
	ConfidenceClass string
	Other           DefinitionRow
}

// dataLinksCopyChunk bounds the rows sent per COPY so a huge member does not build one
// giant slice of driver values.
const dataLinksCopyChunk = 10000

// ReplaceDataLinks replaces the member's outbound calls and Python
// re-exports and the data_excluded flags in one transaction.
func (db *DB) ReplaceDataLinks(ctx context.Context, outbound []OutboundCall, reexports []PythonReexport, excludedSymbolIDs []int64) error {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: replace data links: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := tx.Exec(ctx, `DELETE FROM outbound_calls`); err != nil {
		return fmt.Errorf("storage: replace data links: delete outbound calls: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE symbols SET data_excluded = false WHERE data_excluded`); err != nil {
		return fmt.Errorf("storage: replace data links: reset excluded: %w", err)
	}

	for start := 0; start < len(outbound); start += dataLinksCopyChunk {
		end := min(start+dataLinksCopyChunk, len(outbound))
		rows := make([][]any, 0, end-start)
		for _, o := range outbound[start:end] {
			targets := o.Targets
			if targets == nil {
				targets = []string{}
			}
			rows = append(rows, []any{o.SourceType, o.SourceID, o.Language, o.Name, o.Line, o.Mode, targets, o.LocalCandidates, o.BoundTypes, o.Declared})
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"outbound_calls"},
			[]string{"source_type", "source_id", "language", "name", "line", "mode", "targets", "local_candidates", "bound_types", "declared"},
			pgx.CopyFromRows(rows)); err != nil {
			return fmt.Errorf("storage: replace data links: copy outbound calls: %w", err)
		}
	}

	if err := replaceReexports(ctx, tx, reexports); err != nil {
		return fmt.Errorf("storage: replace data links: %w", err)
	}
	// Readers cache the re-exports with the dispatch facts, by this token.
	if _, err := tx.Exec(ctx, `UPDATE dispatch_meta SET token = token + 1`); err != nil {
		return fmt.Errorf("storage: replace data links: token: %w", err)
	}

	if len(excludedSymbolIDs) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE symbols SET data_excluded = true WHERE id = ANY($1)`, excludedSymbolIDs); err != nil {
			return fmt.Errorf("storage: replace data links: set excluded: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: replace data links: commit: %w", err)
	}
	return nil
}

// replaceReexports replaces the member's Python re-exports. The table is
// UNIQUE on the first four fields; the first of any duplicate is kept so COPY
// cannot fail on a repeated re-export.
func replaceReexports(ctx context.Context, tx pgx.Tx, reexports []PythonReexport) error {
	if _, err := tx.Exec(ctx, `DELETE FROM python_reexports`); err != nil {
		return fmt.Errorf("delete re-exports: %w", err)
	}
	seen := make(map[[4]string]bool, len(reexports))
	rows := make([][]any, 0, len(reexports))
	for _, r := range reexports {
		k := [4]string{r.Module, r.Name, r.TargetModule, r.TargetName}
		if seen[k] {
			continue
		}
		seen[k] = true
		rows = append(rows, []any{r.Module, r.Name, r.TargetModule, r.TargetName, r.FilePath, r.Line})
	}
	if len(rows) == 0 {
		return nil
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"python_reexports"},
		[]string{"module", "name", "target_module", "target_name", "file_path", "line"},
		pgx.CopyFromRows(rows)); err != nil {
		return fmt.Errorf("copy re-exports: %w", err)
	}
	return nil
}

// ClearDataLinks removes every outbound call, resets the data_excluded
// flags, and reports whether any of them existed. The re-exports stay: every
// workspace stores them for dispatch (spec 012).
func (db *DB) ClearDataLinks(ctx context.Context) (bool, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("storage: clear data links: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	had := false
	for _, q := range []string{
		`DELETE FROM outbound_calls`,
		`UPDATE symbols SET data_excluded = false WHERE data_excluded`,
	} {
		tag, err := tx.Exec(ctx, q)
		if err != nil {
			return false, fmt.Errorf("storage: clear data links: %w", err)
		}
		if tag.RowsAffected() > 0 {
			had = true
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("storage: clear data links: commit: %w", err)
	}
	return had, nil
}

// OutboundCallsByNames returns the stored outbound calls of the language
// whose name is in names, ordered by file path, line and id.
func (db *DB) OutboundCallsByNames(ctx context.Context, lang string, names []string) ([]OutboundCallRow, error) {
	if len(names) == 0 {
		return nil, nil
	}
	return db.outboundCalls(ctx, "outbound calls by names", `o.language = $1 AND o.name = ANY($2)`, lang, names)
}

// QualifiedOutboundCalls returns every stored outbound call of the language
// in qualified mode, whatever its name, plus the member-mode rows sharing a
// site (source, line, name) with a declared qualified row (spec 005 R7),
// ordered by file path, line and id. The workspace overview counts the
// qualified calls that match no definition (spec 004 research R7); a declared
// row is counted only when no member-mode row shares its site.
func (db *DB) QualifiedOutboundCalls(ctx context.Context, lang string) ([]OutboundCallRow, error) {
	return db.outboundCalls(ctx, "qualified outbound calls", `o.language = $1 AND (o.mode = 'qualified' OR (o.mode = 'member' AND EXISTS (
		SELECT 1 FROM outbound_calls d
		WHERE d.mode = 'qualified' AND d.declared AND d.language = o.language AND d.source_type = o.source_type
		  AND d.source_id = o.source_id AND d.line = o.line AND d.name = o.name)))`, lang)
}

// outboundCalls reads the outbound calls the condition selects, symbol and
// file sources alike, with the caller's display data.
func (db *DB) outboundCalls(ctx context.Context, what, where string, args ...any) ([]OutboundCallRow, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT o.source_type, o.source_id, o.language, o.name, o.line, o.mode, o.targets, o.local_candidates, o.bound_types, o.declared,
		       COALESCE(s.name, ''), COALESCE(s.kind, ''), COALESCE(s.receiver, ''),
		       COALESCE(s.scip_symbol, ''), COALESCE(s.package_name, ''), f.path
		FROM outbound_calls o
		LEFT JOIN symbols s ON o.source_type = 'symbol' AND s.id = o.source_id
		JOIN files f ON f.id = CASE o.source_type WHEN 'symbol' THEN s.file_id WHEN 'file' THEN o.source_id END
		WHERE `+where+`
		ORDER BY f.path COLLATE "C", o.line, o.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: %s: %w", what, err)
	}
	defer rows.Close()
	var out []OutboundCallRow
	for rows.Next() {
		var r OutboundCallRow
		if err := rows.Scan(&r.SourceType, &r.SourceID, &r.Language, &r.Name, &r.Line, &r.Mode, &r.Targets, &r.LocalCandidates, &r.BoundTypes, &r.Declared,
			&r.SymbolName, &r.SymbolKind, &r.Receiver, &r.Scip, &r.Package, &r.FilePath); err != nil {
			return nil, fmt.Errorf("storage: %s: scan: %w", what, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: %s: %w", what, err)
	}
	return out, nil
}

// OutboundCallsBySources returns the outbound calls whose caller is one of
// the symbols, ordered by file path, line (the forward walk of
// get_symbol_context, spec 004 research R8). File-level calls are not
// included: they have no symbol to answer for.
func (db *DB) OutboundCallsBySources(ctx context.Context, symbolIDs []int64) ([]OutboundCallRow, error) {
	if len(symbolIDs) == 0 {
		return nil, nil
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT o.source_type, o.source_id, o.language, o.name, o.line, o.mode, o.targets, o.local_candidates, o.bound_types, o.declared,
		       s.name, s.kind, COALESCE(s.receiver, ''), COALESCE(s.scip_symbol, ''), COALESCE(s.package_name, ''), f.path
		FROM outbound_calls o
		JOIN symbols s ON s.id = o.source_id
		JOIN files f ON f.id = s.file_id
		WHERE o.source_type = 'symbol' AND o.source_id = ANY($1)
		ORDER BY f.path COLLATE "C", o.line, o.id`, symbolIDs)
	if err != nil {
		return nil, fmt.Errorf("storage: outbound calls by sources: %w", err)
	}
	defer rows.Close()
	var out []OutboundCallRow
	for rows.Next() {
		var r OutboundCallRow
		if err := rows.Scan(&r.SourceType, &r.SourceID, &r.Language, &r.Name, &r.Line, &r.Mode, &r.Targets, &r.LocalCandidates, &r.BoundTypes, &r.Declared,
			&r.SymbolName, &r.SymbolKind, &r.Receiver, &r.Scip, &r.Package, &r.FilePath); err != nil {
			return nil, fmt.Errorf("storage: outbound calls by sources: scan: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: outbound calls by sources: %w", err)
	}
	return out, nil
}

// PythonReexports returns every stored re-export, ordered by module, name,
// target module and target name.
func (db *DB) PythonReexports(ctx context.Context) ([]PythonReexport, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT module, name, target_module, target_name, file_path, line
		FROM python_reexports
		ORDER BY module COLLATE "C", name COLLATE "C", target_module COLLATE "C", target_name COLLATE "C"`)
	if err != nil {
		return nil, fmt.Errorf("storage: python re-exports: %w", err)
	}
	defer rows.Close()
	var out []PythonReexport
	for rows.Next() {
		var r PythonReexport
		if err := rows.Scan(&r.Module, &r.Name, &r.TargetModule, &r.TargetName, &r.FilePath, &r.Line); err != nil {
			return nil, fmt.Errorf("storage: python re-exports: scan: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: python re-exports: %w", err)
	}
	return out, nil
}

const definitionColumns = `s.id, COALESCE(s.scip_symbol, ''), s.name, COALESCE(s.receiver, ''),
	       s.package_name, s.kind, f.path, s.data_excluded, s.exported, s.line_start, s.abstract`

func scanDefinition(row pgx.Rows, d *DefinitionRow, extra ...any) error {
	dest := []any{&d.ID, &d.Scip, &d.Name, &d.Receiver, &d.Package, &d.Kind, &d.FilePath, &d.Excluded, &d.Exported, &d.LineStart, &d.Abstract}
	return row.Scan(append(extra, dest...)...)
}

// DefinitionsByNames returns the definition symbols (roles <> 0) of the
// language whose name is in names, ordered by file path and id.
func (db *DB) DefinitionsByNames(ctx context.Context, lang string, names []string) ([]DefinitionRow, error) {
	if len(names) == 0 {
		return nil, nil
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT `+definitionColumns+`
		FROM symbols s
		JOIN files f ON f.id = s.file_id
		WHERE s.language = $1 AND s.name = ANY($2) AND s.roles <> 0
		ORDER BY f.path COLLATE "C", s.id`, lang, names)
	if err != nil {
		return nil, fmt.Errorf("storage: definitions by names: %w", err)
	}
	defer rows.Close()
	var out []DefinitionRow
	for rows.Next() {
		var d DefinitionRow
		if err := scanDefinition(rows, &d); err != nil {
			return nil, fmt.Errorf("storage: definitions by names: scan: %w", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: definitions by names: %w", err)
	}
	return out, nil
}

// DefinedPackages returns the distinct non-empty package names of the
// language's symbols, sorted.
func (db *DB) DefinedPackages(ctx context.Context, lang string) ([]string, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT package_name FROM symbols
		WHERE language = $1 AND package_name <> ''
		GROUP BY package_name
		ORDER BY package_name`, lang)
	if err != nil {
		return nil, fmt.Errorf("storage: defined packages: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, fmt.Errorf("storage: defined packages: scan: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: defined packages: %w", err)
	}
	return out, nil
}

// CallersOf returns the inferred syntax call edges into the given symbols,
// except calls to a declared interface or abstract method (spec 012): what
// those run is worked out by dispatch, a default body included.
// Other is the caller.
func (db *DB) CallersOf(ctx context.Context, symbolIDs []int64) ([]CallEdgeRow, error) {
	return db.callEdges(ctx, "callers of", "e.target_id", "e.source_id", symbolIDs)
}

// CalleesOf returns the inferred syntax call edges out of the given symbols,
// with CallersOf's exception;
// Other is the callee.
func (db *DB) CalleesOf(ctx context.Context, symbolIDs []int64) ([]CallEdgeRow, error) {
	return db.callEdges(ctx, "callees of", "e.source_id", "e.target_id", symbolIDs)
}

func (db *DB) callEdges(ctx context.Context, what, askCol, otherCol string, ids []int64) ([]CallEdgeRow, error) {
	return db.callEdgesWhere(ctx, what, askCol, otherCol, `e.provenance = 'syntax' AND e.confidence_class = 'inferred'
		  AND e.properties->>'narrowed_by' IS DISTINCT FROM 'declared'`, ids)
}

// callEdgesWhere runs the call-edge query with a caller-supplied trust filter
// (a constant SQL fragment, never user input; empty means any trust).
func (db *DB) callEdgesWhere(ctx context.Context, what, askCol, otherCol, trust string, ids []int64) ([]CallEdgeRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT e.source_id, e.target_id, COALESCE((e.properties->>'line')::int, 0), COALESCE(e.confidence_class, ''), `+definitionColumns+`
		FROM edges e
		JOIN symbols s ON s.id = `+otherCol+`
		JOIN files f ON f.id = s.file_id
		WHERE e.edge_type = 'calls' `+andTrust(trust)+`
		  AND e.source_type = 'symbol' AND e.target_type = 'symbol'
		  AND `+askCol+` = ANY($1)
		ORDER BY f.path COLLATE "C", s.id, e.source_id, e.target_id`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: %s: %w", what, err)
	}
	defer rows.Close()
	var out []CallEdgeRow
	for rows.Next() {
		var c CallEdgeRow
		if err := scanDefinition(rows, &c.Other, &c.SourceID, &c.TargetID, &c.Line, &c.ConfidenceClass); err != nil {
			return nil, fmt.Errorf("storage: %s: scan: %w", what, err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: %s: %w", what, err)
	}
	return out, nil
}

func andTrust(trust string) string {
	if trust == "" {
		return ""
	}
	return "AND " + trust
}
