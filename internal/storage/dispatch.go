package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Dispatch facts of one member (migration 016, spec 012): the base
// references of its C# and Python types and its calls on interface, abstract
// and outside types. Each code run replaces them whole.

// DispatchFactsVersion names what the stored facts mean. A member with
// another version, or none, stores them again on its next code run, changed
// files or not, and until then no dispatch is certain (FR-019).
const DispatchFactsVersion = "1"

// TypeBase is one base reference (type_bases).
type TypeBase struct {
	SourceID int64
	Language string
	Name     string
	BaseIDs  []int64
	Targets  []string
	Guessed  bool
}

// DispatchCall is one call for dispatch (dispatch_calls).
type DispatchCall struct {
	SourceType     string // "symbol" | "file"
	SourceID       int64
	Language       string
	Name           string
	Line           int
	TypeIDs        []int64
	Targets        []string
	Types          int
	NameCandidates []int64
}

// DispatchFacts is everything one code run stores.
type DispatchFacts struct {
	Version string
	Bases   []TypeBase
	Calls   []DispatchCall
	// Explicit is, by symbol id, the interface a C# member implements
	// explicitly (symbols.explicit_interface).
	Explicit map[int64]string
	// Reexports replace the member's Python re-exports, unless
	// KeepReexports: the data step then stores them (without those of
	// excluded files).
	Reexports     []PythonReexport
	KeepReexports bool
}

// DispatchMeta describes the stored facts. Token changes with every write.
type DispatchMeta struct {
	Version string
	Token   int64
}

// ReplaceDispatchFacts replaces the member's dispatch facts in one
// transaction.
func (db *DB) ReplaceDispatchFacts(ctx context.Context, f DispatchFacts) error {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: replace dispatch facts: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	for _, q := range []string{`DELETE FROM type_bases`, `DELETE FROM dispatch_calls`} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return fmt.Errorf("storage: replace dispatch facts: %w", err)
		}
	}
	bases := func(i int) ([]any, error) {
		b := f.Bases[i]
		return []any{b.SourceID, b.Language, b.Name, notNil(b.BaseIDs), notNil(b.Targets), b.Guessed}, nil
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"type_bases"},
		[]string{"source_id", "language", "name", "base_ids", "targets", "guessed"},
		pgx.CopyFromSlice(len(f.Bases), bases)); err != nil {
		return fmt.Errorf("storage: replace dispatch facts: copy bases: %w", err)
	}
	calls := func(i int) ([]any, error) {
		c := f.Calls[i]
		return []any{c.SourceType, c.SourceID, c.Language, c.Name, c.Line, notNil(c.TypeIDs), notNil(c.Targets), c.Types, notNil(c.NameCandidates)}, nil
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"dispatch_calls"},
		[]string{"source_type", "source_id", "language", "name", "line", "type_ids", "targets", "types", "name_candidates"},
		pgx.CopyFromSlice(len(f.Calls), calls)); err != nil {
		return fmt.Errorf("storage: replace dispatch facts: copy calls: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE symbols SET explicit_interface = NULL WHERE explicit_interface IS NOT NULL`); err != nil {
		return fmt.Errorf("storage: replace dispatch facts: reset explicit: %w", err)
	}
	if len(f.Explicit) > 0 {
		ids, names := make([]int64, 0, len(f.Explicit)), make([]string, 0, len(f.Explicit))
		for id, name := range f.Explicit {
			ids, names = append(ids, id), append(names, name)
		}
		if _, err := tx.Exec(ctx, `UPDATE symbols s SET explicit_interface = x.name
			FROM unnest($1::bigint[], $2::text[]) AS x(id, name) WHERE s.id = x.id`, ids, names); err != nil {
			return fmt.Errorf("storage: replace dispatch facts: explicit: %w", err)
		}
	}
	if !f.KeepReexports {
		if err := replaceReexports(ctx, tx, f.Reexports); err != nil {
			return fmt.Errorf("storage: replace dispatch facts: %w", err)
		}
	}
	// The clock keeps the token new when the tables are recreated; the
	// maximum keeps it new when the clock steps back.
	if _, err := tx.Exec(ctx, `
		INSERT INTO dispatch_meta (id, version, token)
		VALUES (1, $1, (extract(epoch FROM clock_timestamp()) * 1000000)::bigint)
		ON CONFLICT (id) DO UPDATE SET version = EXCLUDED.version,
			token = GREATEST(EXCLUDED.token, dispatch_meta.token + 1)`, f.Version); err != nil {
		return fmt.Errorf("storage: replace dispatch facts: meta: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: replace dispatch facts: commit: %w", err)
	}
	return nil
}

// notNil makes a nil slice an empty one: the array columns are NOT NULL.
func notNil[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}

// DispatchMeta returns the stored facts' version and token; ok is false when
// no code run has stored any.
func (db *DB) DispatchMeta(ctx context.Context) (m DispatchMeta, ok bool, err error) {
	err = db.Pool.QueryRow(ctx, `SELECT version, token FROM dispatch_meta WHERE id = 1`).Scan(&m.Version, &m.Token)
	if errors.Is(err, pgx.ErrNoRows) || isUndefinedTable(err) { // no run yet, or not even migration 016
		return DispatchMeta{}, false, nil
	}
	if err != nil {
		return DispatchMeta{}, false, fmt.Errorf("storage: dispatch meta: %w", err)
	}
	return m, true, nil
}

// HasDispatchLanguages reports whether the member has a C# or Python symbol.
func (db *DB) HasDispatchLanguages(ctx context.Context) (bool, error) {
	var ok bool
	if err := db.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM symbols WHERE language IN ('csharp', 'python'))`).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: dispatch languages: %w", err)
	}
	return ok, nil
}

// TypeDefinitions returns the C# and Python type definitions (roles <> 0).
func (db *DB) TypeDefinitions(ctx context.Context) ([]SymbolRecord, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, language, COALESCE(scip_symbol, ''), package_name, receiver, name, kind
		FROM symbols
		WHERE language IN ('csharp', 'python') AND roles <> 0
		  AND kind IN ('class', 'struct', 'record', 'interface')
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("storage: type definitions: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (SymbolRecord, error) {
		var s SymbolRecord
		var scip string
		err := r.Scan(&s.ID, &s.Language, &scip, &s.PackageName, &s.Receiver, &s.Name, &s.Kind)
		s.ScipSymbol = &scip
		return s, err
	})
	if err != nil {
		return nil, fmt.Errorf("storage: type definitions: %w", err)
	}
	return out, nil
}

// TypeBases returns every stored base reference, none before migration 016.
func (db *DB) TypeBases(ctx context.Context) ([]TypeBase, error) {
	rows, err := db.Pool.Query(ctx, `SELECT source_id, language, name, base_ids, targets, guessed FROM type_bases ORDER BY id`)
	if isUndefinedTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: type bases: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (TypeBase, error) {
		var b TypeBase
		err := r.Scan(&b.SourceID, &b.Language, &b.Name, &b.BaseIDs, &b.Targets, &b.Guessed)
		return b, err
	})
	if isUndefinedTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: type bases: %w", err)
	}
	return out, nil
}

// DispatchCallRow is a stored dispatch call with its caller (only FilePath
// is set for a file source).
type DispatchCallRow struct {
	DispatchCall
	Caller DefinitionRow
}

// DispatchCallsByNames returns the language's dispatch calls of the names,
// by caller file, line and id.
func (db *DB) DispatchCallsByNames(ctx context.Context, lang string, names []string) ([]DispatchCallRow, error) {
	if len(names) == 0 {
		return nil, nil
	}
	return db.dispatchCalls(ctx, "by names", `c.language = $1 AND c.name = ANY($2)`, lang, names)
}

// DispatchCallsBySources returns the dispatch calls made by the symbols.
func (db *DB) DispatchCallsBySources(ctx context.Context, symbolIDs []int64) ([]DispatchCallRow, error) {
	if len(symbolIDs) == 0 {
		return nil, nil
	}
	return db.dispatchCalls(ctx, "by sources", `c.source_type = 'symbol' AND c.source_id = ANY($1)`, symbolIDs)
}

// dispatchCalls runs the query with a constant SQL filter. A member without
// migration 016 has no dispatch calls.
func (db *DB) dispatchCalls(ctx context.Context, what, where string, args ...any) ([]DispatchCallRow, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT c.source_type, c.source_id, c.language, c.name, c.line, c.type_ids, c.targets, c.types, c.name_candidates,
		       COALESCE(s.id, 0), COALESCE(s.scip_symbol, ''), COALESCE(s.name, ''), COALESCE(s.receiver, ''),
		       COALESCE(s.package_name, ''), COALESCE(s.kind, ''), COALESCE(f.path, ''), COALESCE(s.data_excluded, false),
		       COALESCE(s.exported, false), COALESCE(s.line_start, 0), COALESCE(s.abstract, false)
		FROM dispatch_calls c
		LEFT JOIN symbols s ON c.source_type = 'symbol' AND s.id = c.source_id
		LEFT JOIN files f ON f.id = CASE WHEN c.source_type = 'file' THEN c.source_id ELSE s.file_id END
		WHERE `+where+` AND f.id IS NOT NULL
		ORDER BY f.path COLLATE "C", c.line, c.id`, args...)
	if isUndefinedTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: dispatch calls %s: %w", what, err)
	}
	defer rows.Close()
	var out []DispatchCallRow
	for rows.Next() {
		var c DispatchCallRow
		if err := scanDefinition(rows, &c.Caller, &c.SourceType, &c.SourceID, &c.Language, &c.Name, &c.Line,
			&c.TypeIDs, &c.Targets, &c.Types, &c.NameCandidates); err != nil {
			return nil, fmt.Errorf("storage: dispatch calls %s: scan: %w", what, err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); isUndefinedTable(err) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("storage: dispatch calls %s: %w", what, err)
	}
	return out, nil
}

// MethodRow is a method definition with what dispatch needs of it.
type MethodRow struct {
	DefinitionRow
	Language  string
	Signature string
	Explicit  string // symbols.explicit_interface
	LineEnd   int
}

// MethodsByNames returns the language's method definitions of the names.
func (db *DB) MethodsByNames(ctx context.Context, lang string, names []string) ([]MethodRow, error) {
	if len(names) == 0 {
		return nil, nil
	}
	return db.methods(ctx, "by names", `s.language = $1 AND s.name = ANY($2) AND s.kind = 'method' AND s.roles <> 0`, lang, names)
}

// MethodsByIDs returns the symbols of the ids, whatever their kind.
func (db *DB) MethodsByIDs(ctx context.Context, ids []int64) ([]MethodRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return db.methods(ctx, "by ids", `s.id = ANY($1)`, ids)
}

// methods runs the query with a constant SQL filter. A member without
// migration 016 answers with no explicit interfaces.
func (db *DB) methods(ctx context.Context, what, where string, args ...any) ([]MethodRow, error) {
	out, err := db.methodRows(ctx, `COALESCE(s.explicit_interface, '')`, where, args)
	if isUndefinedColumn(err) {
		out, err = db.methodRows(ctx, `''`, where, args)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: methods %s: %w", what, err)
	}
	return out, nil
}

func (db *DB) methodRows(ctx context.Context, explicit, where string, args []any) ([]MethodRow, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT s.language, s.signature, `+explicit+`, s.line_end, `+definitionColumns+`
		FROM symbols s
		JOIN files f ON f.id = s.file_id
		WHERE `+where+`
		ORDER BY f.path COLLATE "C", s.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MethodRow
	for rows.Next() {
		var m MethodRow
		if err := scanDefinition(rows, &m.DefinitionRow, &m.Language, &m.Signature, &m.Explicit, &m.LineEnd); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
