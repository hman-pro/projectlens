package storage

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// EdgeRecord maps to a row in the edges table.
type EdgeRecord struct {
	ID              int64    `json:"id"`
	SourceType      string   `json:"source_type"`
	SourceID        int64    `json:"source_id"`
	TargetType      string   `json:"target_type"`
	TargetID        int64    `json:"target_id"`
	EdgeType        string   `json:"edge_type"`
	Properties      *[]byte  `json:"properties,omitempty"`
	Confidence      *float32 `json:"confidence,omitempty"`
	Provenance      string   `json:"provenance,omitempty"`
	ConfidenceClass string   `json:"confidence_class,omitempty"`
}

// nullableString returns nil for an empty string so that the column is
// inserted as SQL NULL rather than an empty literal. Used by edge writers
// that may legitimately leave provenance/confidence_class unset.
func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// EdgeResult is returned by graph traversal queries and includes the related
// symbol information via a JOIN.
type EdgeResult struct {
	EdgeID          int64  `json:"edge_id"`
	EdgeType        string `json:"edge_type"`
	SymbolID        int64  `json:"symbol_id"`
	SymbolName      string `json:"symbol_name"`
	SymbolKind      string `json:"symbol_kind"`
	PackageName     string `json:"package_name"`
	FilePath        string `json:"file_path"`
	LineStart       int    `json:"line_start"`
	LineEnd         int    `json:"line_end"`
	Provenance      string `json:"provenance,omitempty"`
	ConfidenceClass string `json:"confidence_class,omitempty"`
	Language        string `json:"language,omitempty"` // the related symbol's language
	ScipSymbol      string `json:"scip_symbol,omitempty"`
}

// InsertEdges batch-inserts edge records with ON CONFLICT DO NOTHING.
// Inserts are batched to stay within PostgreSQL's 65535 parameter limit.
func (db *DB) InsertEdges(ctx context.Context, edges []EdgeRecord) error {
	return insertEdges(ctx, db.Pool, edges)
}

func insertEdges(ctx context.Context, q querier, edges []EdgeRecord) error {
	if len(edges) == 0 {
		return nil
	}

	// Deduplicate edges within the input to avoid "ON CONFLICT DO UPDATE
	// command cannot affect row a second time" errors.
	seen := make(map[string]int) // key → index in deduped slice
	deduped := make([]EdgeRecord, 0, len(edges))
	for _, e := range edges {
		key := fmt.Sprintf("%s:%d:%s:%d:%s", e.SourceType, e.SourceID, e.TargetType, e.TargetID, e.EdgeType)
		if _, ok := seen[key]; !ok {
			seen[key] = len(deduped)
			deduped = append(deduped, e)
		}
	}
	edges = deduped

	const cols = 9
	const maxBatch = 65535 / cols // 7281 edges per batch

	for start := 0; start < len(edges); start += maxBatch {
		end := start + maxBatch
		if end > len(edges) {
			end = len(edges)
		}
		batch := edges[start:end]

		valueStrings := make([]string, 0, len(batch))
		args := make([]any, 0, len(batch)*cols)

		for i, e := range batch {
			base := i * cols
			valueStrings = append(valueStrings, fmt.Sprintf(
				"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d)",
				base+1, base+2, base+3, base+4, base+5, base+6, base+7, base+8, base+9,
			))
			args = append(args,
				e.SourceType, e.SourceID, e.TargetType, e.TargetID, e.EdgeType,
				e.Properties, e.Confidence, nullableString(e.Provenance), nullableString(e.ConfidenceClass),
			)
		}

		query := fmt.Sprintf(`
			INSERT INTO edges (source_type, source_id, target_type, target_id, edge_type, properties, confidence, provenance, confidence_class)
			VALUES %s
			ON CONFLICT (source_type, source_id, target_type, target_id, edge_type) DO UPDATE SET
				properties = EXCLUDED.properties,
				confidence = EXCLUDED.confidence,
				provenance = EXCLUDED.provenance,
				confidence_class = EXCLUDED.confidence_class
		`, strings.Join(valueStrings, ", "))

		_, err := q.Exec(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("storage: insert edges: %w", err)
		}
	}
	return nil
}

// GetCallers returns symbols that call the given symbol: incoming
// edge_type = 'calls' edges. Hierarchy and import edges are not calls
// (research R7); GetBases, GetDerived and GetImplementors report those.
func (db *DB) GetCallers(ctx context.Context, symbolID int64) ([]EdgeResult, error) {
	const query = `
		SELECT e.id, e.edge_type, s.id, s.name, s.kind, s.package_name,
		       f.path, s.line_start, s.line_end,
		       COALESCE(e.provenance, ''), COALESCE(e.confidence_class, ''),
		       s.language, COALESCE(s.scip_symbol, '')
		FROM edges e
		JOIN symbols s ON s.id = e.source_id
		JOIN files f ON f.id = s.file_id
		WHERE e.target_type = 'symbol' AND e.target_id = $1
		  AND e.source_type = 'symbol'
		  AND e.edge_type = 'calls'
		ORDER BY s.name
	`
	return db.scanEdgeResults(ctx, query, symbolID)
}

// GetCallees returns symbols that the given symbol calls: outgoing
// edge_type = 'calls' edges (research R7).
func (db *DB) GetCallees(ctx context.Context, symbolID int64) ([]EdgeResult, error) {
	const query = `
		SELECT e.id, e.edge_type, s.id, s.name, s.kind, s.package_name,
		       f.path, s.line_start, s.line_end,
		       COALESCE(e.provenance, ''), COALESCE(e.confidence_class, ''),
		       s.language, COALESCE(s.scip_symbol, '')
		FROM edges e
		JOIN symbols s ON s.id = e.target_id
		JOIN files f ON f.id = s.file_id
		WHERE e.source_type = 'symbol' AND e.source_id = $1
		  AND e.target_type = 'symbol'
		  AND e.edge_type = 'calls'
		ORDER BY s.name
	`
	return db.scanEdgeResults(ctx, query, symbolID)
}

// CallLevel is one level of a walk over calls.
type CallLevel struct {
	// Near are each asked symbol's callers (or callees) over stored calls
	// edges of any trust, by name and id, as GetCallers and GetCallees.
	Near map[int64][]EdgeResult
	// Dispatch are the dispatch calls that may add to them: those of the
	// asked names (callers), or made by the asked symbols (callees). Only
	// symbol sources, and Caller is not read: most calls of a common name
	// turn out to be of another type.
	Dispatch []DispatchCallRow
	// Current: the member's dispatch facts are of this build's version.
	Current bool
}

// CallLevel reads one level of a walk in one round trip. names are the asked
// symbols' names by language, for the languages that dispatch.
func (db *DB) CallLevel(ctx context.Context, symbolIDs []int64, names map[string][]string, callers bool) (CallLevel, error) {
	out := CallLevel{Near: map[int64][]EdgeResult{}}
	if len(symbolIDs) == 0 {
		return out, nil
	}
	ask, other := "source", "target"
	if callers {
		ask, other = other, ask
	}
	batch := &pgx.Batch{}
	batch.Queue(fmt.Sprintf(`
		SELECT e.%[1]s_id, e.id, e.edge_type, s.id, s.name, s.kind, s.package_name,
		       f.path, s.line_start, s.line_end,
		       COALESCE(e.provenance, ''), COALESCE(e.confidence_class, ''),
		       s.language, COALESCE(s.scip_symbol, '')
		FROM edges e
		JOIN symbols s ON s.id = e.%[2]s_id
		JOIN files f ON f.id = s.file_id
		WHERE e.%[1]s_type = 'symbol' AND e.%[1]s_id = ANY($1)
		  AND e.%[2]s_type = 'symbol'
		  AND e.edge_type = 'calls'
		ORDER BY s.name, s.id`, ask, other), symbolIDs).Query(func(rows pgx.Rows) error {
		for rows.Next() {
			var asked int64
			var r EdgeResult
			if err := rows.Scan(&asked, &r.EdgeID, &r.EdgeType, &r.SymbolID, &r.SymbolName, &r.SymbolKind, &r.PackageName,
				&r.FilePath, &r.LineStart, &r.LineEnd, &r.Provenance, &r.ConfidenceClass, &r.Language, &r.ScipSymbol); err != nil {
				return err
			}
			out.Near[asked] = append(out.Near[asked], r)
		}
		return rows.Err()
	})
	const dispatchCalls = `
		SELECT source_type, source_id, language, name, line, type_ids, targets, types, name_candidates
		FROM dispatch_calls WHERE source_type = 'symbol' AND `
	scan := func(rows pgx.Rows) error {
		for rows.Next() {
			var c DispatchCallRow
			if err := rows.Scan(&c.SourceType, &c.SourceID, &c.Language, &c.Name, &c.Line, &c.TypeIDs, &c.Targets, &c.Types, &c.NameCandidates); err != nil {
				return err
			}
			out.Dispatch = append(out.Dispatch, c)
		}
		return rows.Err()
	}
	if len(names) > 0 {
		batch.Queue(`SELECT version FROM dispatch_meta WHERE id = 1`).Query(func(rows pgx.Rows) error {
			version, err := pgx.CollectRows(rows, pgx.RowTo[string])
			out.Current = len(version) == 1 && version[0] == DispatchFactsVersion
			return err
		})
	}
	switch {
	case len(names) == 0:
	case callers:
		for _, lang := range slices.Sorted(maps.Keys(names)) {
			batch.Queue(dispatchCalls+`language = $1 AND name = ANY($2) ORDER BY id`, lang, names[lang]).Query(scan)
		}
	default:
		batch.Queue(dispatchCalls+`source_id = ANY($1) ORDER BY id`, symbolIDs).Query(scan)
	}
	err := db.Pool.SendBatch(ctx, batch).Close()
	if isUndefinedTable(err) && len(names) > 0 {
		return db.CallLevel(ctx, symbolIDs, nil, callers) // no migration 016 yet: the edges alone
	}
	if err != nil {
		return out, fmt.Errorf("storage: call level: %w", err)
	}
	return out, nil
}

// GetImplementors returns symbols that implement the given symbol: the
// sources of incoming edge_type = 'implements' edges. It makes no
// assumption about the target's kind (a Go or C# interface, or any other
// symbol an implements edge points at).
func (db *DB) GetImplementors(ctx context.Context, symbolID int64) ([]EdgeResult, error) {
	const query = `
		SELECT e.id, e.edge_type, s.id, s.name, s.kind, s.package_name,
		       f.path, s.line_start, s.line_end,
		       COALESCE(e.provenance, ''), COALESCE(e.confidence_class, ''),
		       s.language, COALESCE(s.scip_symbol, '')
		FROM edges e
		JOIN symbols s ON s.id = e.source_id
		JOIN files f ON f.id = s.file_id
		WHERE e.target_type = 'symbol' AND e.target_id = $1
		  AND e.source_type = 'symbol'
		  AND e.edge_type = 'implements'
		ORDER BY s.name
	`
	return db.scanEdgeResults(ctx, query, symbolID)
}

// GetBases returns the symbol's direct base types: the targets of its
// outgoing 'inherits' and 'implements' edges (US3). Each row carries the
// edge type, so callers can tell a base class from an interface.
func (db *DB) GetBases(ctx context.Context, symbolID int64) ([]EdgeResult, error) {
	const query = `
		SELECT e.id, e.edge_type, s.id, s.name, s.kind, s.package_name,
		       f.path, s.line_start, s.line_end,
		       COALESCE(e.provenance, ''), COALESCE(e.confidence_class, ''),
		       s.language, COALESCE(s.scip_symbol, '')
		FROM edges e
		JOIN symbols s ON s.id = e.target_id
		JOIN files f ON f.id = s.file_id
		WHERE e.source_type = 'symbol' AND e.source_id = $1
		  AND e.target_type = 'symbol'
		  AND e.edge_type IN ('inherits', 'implements')
		ORDER BY s.name, e.edge_type
	`
	return db.scanEdgeResults(ctx, query, symbolID)
}

// GetDerived returns the types that directly inherit from the given symbol:
// the sources of its incoming 'inherits' edges (US3). Implementations of an
// interface are reported by GetImplementors instead.
func (db *DB) GetDerived(ctx context.Context, symbolID int64) ([]EdgeResult, error) {
	const query = `
		SELECT e.id, e.edge_type, s.id, s.name, s.kind, s.package_name,
		       f.path, s.line_start, s.line_end,
		       COALESCE(e.provenance, ''), COALESCE(e.confidence_class, ''),
		       s.language, COALESCE(s.scip_symbol, '')
		FROM edges e
		JOIN symbols s ON s.id = e.source_id
		JOIN files f ON f.id = s.file_id
		WHERE e.target_type = 'symbol' AND e.target_id = $1
		  AND e.source_type = 'symbol'
		  AND e.edge_type = 'inherits'
		ORDER BY s.name
	`
	return db.scanEdgeResults(ctx, query, symbolID)
}

// GetEdgesTargetingDatastoreTable returns symbols that read or write a given datastore table.
func (db *DB) GetEdgesTargetingDatastoreTable(ctx context.Context, tableID int64, edgeType string) ([]EdgeResult, error) {
	const query = `
		SELECT e.id, e.edge_type, s.id, s.name, s.kind, s.package_name,
		       f.path, s.line_start, s.line_end,
		       COALESCE(e.provenance, ''), COALESCE(e.confidence_class, ''),
		       s.language, COALESCE(s.scip_symbol, '')
		FROM edges e
		JOIN symbols s ON s.id = e.source_id
		JOIN files f ON f.id = s.file_id
		WHERE e.target_type = 'datastore_table' AND e.target_id = $1
		  AND e.source_type = 'symbol'
		  AND e.edge_type = $2
		ORDER BY s.name
	`
	return db.scanEdgeResults(ctx, query, tableID, edgeType)
}

// DeleteEdgesByType removes all edges matching (source_type, target_type, edge_type).
// Used by the incremental history indexer to clear stale coupling edges before
// recomputing them from the current window.
// This is an unscoped delete: it removes every matching row across the table.
// Returns the number of rows removed.
func (db *DB) DeleteEdgesByType(ctx context.Context, sourceType, targetType, edgeType string) (int64, error) {
	const query = `
		DELETE FROM edges
		WHERE source_type = $1 AND target_type = $2 AND edge_type = $3
	`
	tag, err := db.Pool.Exec(ctx, query, sourceType, targetType, edgeType)
	if err != nil {
		return 0, fmt.Errorf("storage: delete edges by type: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteEdgesBySymbolID removes all edges where the given symbol is either
// source or target.
func (db *DB) DeleteEdgesBySymbolID(ctx context.Context, symbolID int64) error {
	const query = `
		DELETE FROM edges
		WHERE (source_type = 'symbol' AND source_id = $1)
		   OR (target_type = 'symbol' AND target_id = $1)
	`
	_, err := db.Pool.Exec(ctx, query, symbolID)
	if err != nil {
		return fmt.Errorf("storage: delete edges by symbol id: %w", err)
	}
	return nil
}

// CouplingResult represents a co-change coupling edge with the coupled
// file path. Provenance + ConfidenceClass carry the trust class of the
// underlying edge row (typically history/inferred).
type CouplingResult struct {
	FilePath        string  `json:"file_path"`
	Strength        float32 `json:"strength"`
	Provenance      string  `json:"provenance,omitempty"`
	ConfidenceClass string  `json:"confidence_class,omitempty"`
}

// GetCouplingEdges returns files that co-change with the given file.
func (db *DB) GetCouplingEdges(ctx context.Context, fileID int64, minStrength float32) ([]CouplingResult, error) {
	const query = `
		SELECT f.path,
		       COALESCE(e.confidence, 0) as strength,
		       COALESCE(e.provenance, '') AS provenance,
		       COALESCE(e.confidence_class, '') AS confidence_class
		FROM edges e
		JOIN files f ON f.id = CASE
			WHEN e.source_id = $1 AND e.source_type = 'file' THEN e.target_id
			WHEN e.target_id = $1 AND e.target_type = 'file' THEN e.source_id
		END
		WHERE e.edge_type = 'co_changes'
		  AND ((e.source_type = 'file' AND e.source_id = $1) OR (e.target_type = 'file' AND e.target_id = $1))
		  AND COALESCE(e.confidence, 0) >= $2
		ORDER BY strength DESC
	`
	rows, err := db.Pool.Query(ctx, query, fileID, minStrength)
	if err != nil {
		return nil, fmt.Errorf("storage: get coupling edges: %w", err)
	}
	defer rows.Close()

	var results []CouplingResult
	for rows.Next() {
		var r CouplingResult
		if err := rows.Scan(&r.FilePath, &r.Strength, &r.Provenance, &r.ConfidenceClass); err != nil {
			return nil, fmt.Errorf("storage: scan coupling result: %w", err)
		}
		results = append(results, r)
	}
	return results, rows.Err()
}

// BackfillProvenance fills (provenance, confidence_class) on rows where
// either column is NULL. COALESCE preserves any already-set value so the
// operation is partial-field repair, not blanket overwrite. Returns the
// number of rows touched. Used by `lens index-backfill-provenance`
// to apply per-type defaults to edges written before migration 006 and
// to repair partial rows left by older/broken writers.
func (db *DB) BackfillProvenance(ctx context.Context, edgeType, provenance, class string) (int64, error) {
	const query = `
		UPDATE edges
		SET provenance = COALESCE(provenance, $2),
		    confidence_class = COALESCE(confidence_class, $3)
		WHERE edge_type = $1
		  AND (provenance IS NULL OR confidence_class IS NULL)
	`
	tag, err := db.Pool.Exec(ctx, query, edgeType, provenance, class)
	if err != nil {
		return 0, fmt.Errorf("storage: backfill provenance %s: %w", edgeType, err)
	}
	return tag.RowsAffected(), nil
}

// scanEdgeResults is a helper that scans rows into EdgeResult slices.
func (db *DB) scanEdgeResults(ctx context.Context, query string, args ...any) ([]EdgeResult, error) {
	rows, err := db.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: query edges: %w", err)
	}
	defer rows.Close()

	var results []EdgeResult
	for rows.Next() {
		var r EdgeResult
		if err := rows.Scan(
			&r.EdgeID, &r.EdgeType, &r.SymbolID, &r.SymbolName,
			&r.SymbolKind, &r.PackageName, &r.FilePath,
			&r.LineStart, &r.LineEnd,
			&r.Provenance, &r.ConfidenceClass, &r.Language, &r.ScipSymbol,
		); err != nil {
			return nil, fmt.Errorf("storage: scan edge result: %w", err)
		}
		results = append(results, r)
	}
	return results, rows.Err()
}

// DeleteOrphanSymbolEdges deletes every edge whose symbol-typed source or
// target id no longer exists in symbols. The edges table is polymorphic (no
// FKs), so deleting a file's symbols leaves such rows behind; this also cleans
// orphans left by older databases (data-model.md § Lifecycle step 3).
//
// Knowledge anchors (provenance 'knowledge' or edge type 'knowledge_about')
// are never deleted: saved knowledge keeps its dangling anchor, as before,
// until a re-anchoring feature exists. Returns the number of edges deleted.
func (db *DB) DeleteOrphanSymbolEdges(ctx context.Context) (int64, error) {
	const query = `
		DELETE FROM edges e
		WHERE e.provenance IS DISTINCT FROM 'knowledge'
		  AND e.edge_type <> 'knowledge_about'
		  AND ((e.source_type = 'symbol'
		        AND NOT EXISTS (SELECT 1 FROM symbols s WHERE s.id = e.source_id))
		    OR (e.target_type = 'symbol'
		        AND NOT EXISTS (SELECT 1 FROM symbols s WHERE s.id = e.target_id)))
	`
	tag, err := db.Pool.Exec(ctx, query)
	if err != nil {
		return 0, fmt.Errorf("storage: delete orphan symbol edges: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteEdgesByProvenance deletes every edge with the given provenance and
// returns the number deleted. The code stage replaces all 'syntax' edges on
// each run (data-model.md § Lifecycle step 4). An empty provenance is
// rejected so a caller bug cannot wipe NULL-provenance rows.
func (db *DB) DeleteEdgesByProvenance(ctx context.Context, provenance string) (int64, error) {
	if provenance == "" {
		return 0, fmt.Errorf("storage: delete edges by provenance: empty provenance")
	}
	tag, err := db.Pool.Exec(ctx, `DELETE FROM edges WHERE provenance = $1`, provenance)
	if err != nil {
		return 0, fmt.Errorf("storage: delete edges by provenance: %w", err)
	}
	return tag.RowsAffected(), nil
}

// LanguageCount is one language's stored totals: definition symbols
// (roles <> 0) and symbol→symbol edges whose source symbol is in that
// language.
type LanguageCount struct {
	Symbols int `json:"symbols"`
	Edges   int `json:"edges"`
}

// CountByLanguage returns the stored totals per language, for the code
// stage's metrics.languages (FR-028). Languages with neither symbols nor
// edges are absent.
func (db *DB) CountByLanguage(ctx context.Context) (map[string]LanguageCount, error) {
	out := make(map[string]LanguageCount)
	queries := []struct {
		sql string
		set func(c *LanguageCount, n int)
	}{
		{`SELECT language, COUNT(*) FROM symbols WHERE roles <> 0 GROUP BY language`,
			func(c *LanguageCount, n int) { c.Symbols = n }},
		{`SELECT s.language, COUNT(*) FROM edges e
		  JOIN symbols s ON s.id = e.source_id
		  WHERE e.source_type = 'symbol' AND e.target_type = 'symbol'
		  GROUP BY s.language`,
			func(c *LanguageCount, n int) { c.Edges = n }},
	}
	for _, q := range queries {
		rows, err := db.Pool.Query(ctx, q.sql)
		if err != nil {
			return nil, fmt.Errorf("storage: count by language: %w", err)
		}
		for rows.Next() {
			var lang string
			var n int
			if err := rows.Scan(&lang, &n); err != nil {
				rows.Close()
				return nil, fmt.Errorf("storage: count by language: scan: %w", err)
			}
			c := out[lang]
			q.set(&c, n)
			out[lang] = c
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("storage: count by language: %w", err)
		}
	}
	return out, nil
}

// CallSitesInto returns every calls edge into the given symbols, whatever its
// provenance or confidence class (Go callgraph, C#/Python syntax inferred and
// ambiguous), plus the calls through an interface whose name match reaches
// them (dispatch_calls.name_candidates, spec 012 research R5): those have no
// edge, and an HTTP wrapper called only through its interface must keep its
// callers. Other is the caller; Line is properties.line, 0 when absent.
func (db *DB) CallSitesInto(ctx context.Context, ids []int64) ([]CallEdgeRow, error) {
	out, err := db.callEdgesWhere(ctx, "call sites into", "e.target_id", "e.source_id", "", ids)
	if err != nil || len(ids) == 0 {
		return out, err
	}
	type pair struct{ source, target int64 }
	seen := map[pair]bool{}
	for _, r := range out {
		seen[pair{r.SourceID, r.TargetID}] = true
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT c.source_id, t.id, min(c.line),
		       CASE WHEN bool_or(cardinality(c.name_candidates) = 1) THEN 'inferred' ELSE 'ambiguous' END, `+definitionColumns+`
		FROM dispatch_calls c
		CROSS JOIN LATERAL unnest(c.name_candidates) AS t(id)
		JOIN symbols s ON s.id = c.source_id
		JOIN files f ON f.id = s.file_id
		WHERE c.source_type = 'symbol' AND c.name_candidates && $1 AND t.id = ANY($1)
		GROUP BY c.source_id, t.id, s.id, f.path
		ORDER BY f.path COLLATE "C", s.id, t.id`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: call sites into: name candidates: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c CallEdgeRow
		if err := scanDefinition(rows, &c.Other, &c.SourceID, &c.TargetID, &c.Line, &c.ConfidenceClass); err != nil {
			return nil, fmt.Errorf("storage: call sites into: name candidates: scan: %w", err)
		}
		if !seen[pair{c.SourceID, c.TargetID}] {
			out = append(out, c)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: call sites into: name candidates: %w", err)
	}
	return out, nil
}
