package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// HTTPFactsMeta is the singleton http_facts_meta row: when and from which
// commit a member's HTTP facts were extracted.
type HTTPFactsMeta struct {
	CommitSHA, ExtractorVersion string
	ExtractedAt                 time.Time
	Metrics                     json.RawMessage
}

// HTTPEndpointRow is one http_endpoints row. Identity is the member-less
// endpoint key; Methods is sorted and empty means any method. HandlerScip is
// "" when unresolved (stored NULL).
type HTTPEndpointRow struct {
	Identity                                                       string
	Methods                                                        []string
	Language, Template, Norm, ShownTemplate, ShownHandler, Handler string
	HandlerScip, FilePath                                          string
	Line                                                           int
}

// HTTPCallRow is one http_calls row; Caller is the prepared caller as JSON.
// SymbolScip is "" for top-level code (stored NULL).
type HTTPCallRow struct {
	FilePath                                          string
	Line                                              int
	SymbolName, SymbolScip, Language, Method, URLExpr string
	Caller                                            json.RawMessage
}

// HTTPConfigRow is one http_config_values row.
type HTTPConfigRow struct {
	FilePath   string
	Line       int
	Key, Value string
}

// HTTPFacts is everything the facts step stores for one member.
type HTTPFacts struct {
	Meta      HTTPFactsMeta
	Endpoints []HTTPEndpointRow
	Calls     []HTTPCallRow
	Config    []HTTPConfigRow
}

// nullIfEmpty maps "" to a SQL NULL.
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ReplaceHTTPFacts replaces the member's whole HTTP fact set in one
// transaction: all four tables are emptied and refilled, and the meta row is
// upserted, so a reader sees the old facts or the new, never a mix.
func (db *DB) ReplaceHTTPFacts(ctx context.Context, f HTTPFacts) error {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: replace http facts: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, tbl := range []string{"http_endpoints", "http_calls", "http_config_values"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+tbl); err != nil {
			return fmt.Errorf("storage: replace http facts: delete %s: %w", tbl, err)
		}
	}

	erows := make([][]any, 0, len(f.Endpoints))
	for _, e := range f.Endpoints {
		erows = append(erows, []any{e.Identity, e.Language, nonNilStrings(e.Methods), e.Template, e.Norm,
			e.ShownTemplate, e.ShownHandler, e.Handler, nullIfEmpty(e.HandlerScip), e.FilePath, e.Line})
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"http_endpoints"},
		[]string{"identity", "language", "methods", "template", "norm", "shown_template", "shown_handler", "handler", "handler_scip", "file_path", "line"},
		pgx.CopyFromRows(erows)); err != nil {
		return fmt.Errorf("storage: replace http facts: copy endpoints: %w", err)
	}

	crows := make([][]any, 0, len(f.Calls))
	for _, c := range f.Calls {
		crows = append(crows, []any{c.FilePath, c.Line, c.SymbolName, nullIfEmpty(c.SymbolScip), c.Language, c.Method, c.URLExpr, []byte(c.Caller)})
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"http_calls"},
		[]string{"file_path", "line", "symbol_name", "symbol_scip", "language", "method", "url_expr", "caller"},
		pgx.CopyFromRows(crows)); err != nil {
		return fmt.Errorf("storage: replace http facts: copy calls: %w", err)
	}

	vrows := make([][]any, 0, len(f.Config))
	for _, v := range f.Config {
		vrows = append(vrows, []any{v.FilePath, v.Line, v.Key, v.Value})
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"http_config_values"},
		[]string{"file_path", "line", "key", "value"}, pgx.CopyFromRows(vrows)); err != nil {
		return fmt.Errorf("storage: replace http facts: copy config: %w", err)
	}

	metrics := []byte(f.Meta.Metrics)
	if len(metrics) == 0 {
		metrics = []byte("{}")
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO http_facts_meta (id, commit_sha, extractor_version, extracted_at, metrics)
		VALUES (1, $1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET commit_sha = EXCLUDED.commit_sha,
			extractor_version = EXCLUDED.extractor_version,
			extracted_at = EXCLUDED.extracted_at, metrics = EXCLUDED.metrics`,
		f.Meta.CommitSHA, f.Meta.ExtractorVersion, f.Meta.ExtractedAt, metrics); err != nil {
		return fmt.Errorf("storage: replace http facts: meta: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: replace http facts: commit: %w", err)
	}
	return nil
}

// HTTPFactsMeta returns the member's facts meta row; ok is false when the
// member has no HTTP facts.
func (db *DB) HTTPFactsMeta(ctx context.Context) (HTTPFactsMeta, bool, error) {
	return queryHTTPFactsMeta(ctx, db.Pool)
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func queryHTTPFactsMeta(ctx context.Context, q rowQuerier) (HTTPFactsMeta, bool, error) {
	var m HTTPFactsMeta
	var metrics []byte
	err := q.QueryRow(ctx, `SELECT commit_sha, extractor_version, extracted_at, metrics FROM http_facts_meta WHERE id = 1`).
		Scan(&m.CommitSHA, &m.ExtractorVersion, &m.ExtractedAt, &metrics)
	if errors.Is(err, pgx.ErrNoRows) {
		return HTTPFactsMeta{}, false, nil
	}
	if err != nil {
		return HTTPFactsMeta{}, false, fmt.Errorf("storage: http facts meta: %w", err)
	}
	m.Metrics = metrics
	return m, true, nil
}

// LoadHTTPFacts reads the member's whole fact set from one snapshot; ok is
// false when there is no meta row, or when the member's schema has no fact
// tables yet (migration 015 not applied): such a member has no facts, which
// the link step reports, rather than failing the workspace (FR-016a).
func (db *DB) LoadHTTPFacts(ctx context.Context) (HTTPFacts, bool, error) {
	f, ok, err := db.loadHTTPFacts(ctx)
	if isUndefinedTable(err) {
		return HTTPFacts{}, false, nil
	}
	return f, ok, err
}

func (db *DB) loadHTTPFacts(ctx context.Context) (HTTPFacts, bool, error) {
	tx, err := db.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return HTTPFacts{}, false, fmt.Errorf("storage: load http facts: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var f HTTPFacts
	meta, ok, err := queryHTTPFactsMeta(ctx, tx)
	if err != nil || !ok {
		return HTTPFacts{}, false, err
	}
	f.Meta = meta

	rows, err := tx.Query(ctx, `
		SELECT identity, language, methods, template, norm, shown_template, shown_handler, handler, handler_scip, file_path, line
		FROM http_endpoints ORDER BY identity`)
	if err != nil {
		return HTTPFacts{}, false, fmt.Errorf("storage: load http facts: endpoints: %w", err)
	}
	for rows.Next() {
		var e HTTPEndpointRow
		var scip *string
		if err := rows.Scan(&e.Identity, &e.Language, &e.Methods, &e.Template, &e.Norm, &e.ShownTemplate,
			&e.ShownHandler, &e.Handler, &scip, &e.FilePath, &e.Line); err != nil {
			rows.Close()
			return HTTPFacts{}, false, fmt.Errorf("storage: load http facts: scan endpoint: %w", err)
		}
		e.HandlerScip = derefString(scip)
		f.Endpoints = append(f.Endpoints, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return HTTPFacts{}, false, fmt.Errorf("storage: load http facts: endpoints: %w", err)
	}

	rows, err = tx.Query(ctx, `
		SELECT file_path, line, symbol_name, symbol_scip, language, method, url_expr, caller
		FROM http_calls ORDER BY id`)
	if err != nil {
		return HTTPFacts{}, false, fmt.Errorf("storage: load http facts: calls: %w", err)
	}
	for rows.Next() {
		var c HTTPCallRow
		var scip *string
		var caller []byte
		if err := rows.Scan(&c.FilePath, &c.Line, &c.SymbolName, &scip, &c.Language, &c.Method, &c.URLExpr, &caller); err != nil {
			rows.Close()
			return HTTPFacts{}, false, fmt.Errorf("storage: load http facts: scan call: %w", err)
		}
		c.SymbolScip = derefString(scip)
		c.Caller = caller
		f.Calls = append(f.Calls, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return HTTPFacts{}, false, fmt.Errorf("storage: load http facts: calls: %w", err)
	}

	rows, err = tx.Query(ctx, `SELECT file_path, line, key, value FROM http_config_values ORDER BY id`)
	if err != nil {
		return HTTPFacts{}, false, fmt.Errorf("storage: load http facts: config: %w", err)
	}
	for rows.Next() {
		var v HTTPConfigRow
		if err := rows.Scan(&v.FilePath, &v.Line, &v.Key, &v.Value); err != nil {
			rows.Close()
			return HTTPFacts{}, false, fmt.Errorf("storage: load http facts: scan config: %w", err)
		}
		f.Config = append(f.Config, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return HTTPFacts{}, false, fmt.Errorf("storage: load http facts: config: %w", err)
	}
	return f, true, nil
}
