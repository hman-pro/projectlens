package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// httpRunsKept is how many http_link_runs rows a replace keeps.
const httpRunsKept = 20

// HTTPLinkEndpointRow is one http_link_endpoints row. Identity is
// "<member>|<norm>|<handler>"; HandlerScip "" is stored NULL.
type HTTPLinkEndpointRow struct {
	Identity, Repo, Language          string
	Methods                           []string
	Norm, ShownTemplate, ShownHandler string
	HandlerScip, FilePath             string
	Line                              int
	FactsCommit                       string
	// Template is the raw route template (matching only); "" is stored NULL
	// and read back "", for rows written before c003.
	Template string
}

// HTTPLinkCallRow is one http_link_calls row. Empty strings in the nullable
// text columns are stored NULL; Confidence nil is NULL. Candidates are
// endpoint identities in rank order.
type HTTPLinkCallRow struct {
	Repo, FilePath                          string
	Line                                    int
	SymbolName, SymbolScip                  string
	Language, Method, URLExpr               string
	Outcome                                 string
	EndpointIdentity, ExternalHost          string
	Provenance, ConfidenceClass             string
	Confidence                              *float64
	Model, ModelDigest, ModelNote, Evidence string
	FactsCommit                             string
	DecidedAt                               time.Time
	Candidates                              []string
	// PathState (resolved, several, partial, unresolved), PathSource
	// (parameter, local, field, call_result, unknown), PathSourceName and
	// PlacedRepo are the path facts of c003 and c004. "" is stored NULL; on
	// read a NULL state is "unresolved" and a NULL source "unknown" (rows
	// from before c003).
	PathState, PathSource, PathSourceName, PlacedRepo string
	// PathPatterns: one pattern for an open or single-value call, every pattern
	// of a closed set. PathValues is the closed set's value count (0 stored
	// NULL); PathOpenReason why an open call is open ("" stored NULL).
	PathPatterns   []string
	PathValues     int
	PathOpenReason string
	// Rank is the 1-based candidate rank, set only by HTTPUnresolvedForEndpoint.
	Rank int
	// ID is the row id, set only by HTTPLinkCallsByRepo (read-side only).
	ID int64
	// ListsEndpoint is whether the call's candidates include the endpoint
	// asked about; set only by NotRuledOutCandidates (read-side only).
	ListsEndpoint bool
}

// HTTPDecisionRow is one http_link_decisions cache row. UsedAt is set by the
// replace and read back by LookupHTTPDecisions.
type HTTPDecisionRow struct {
	Key, Choice        string
	Score              float64
	Model, ModelDigest string
	Material           string
	DecidedAt, UsedAt  time.Time
}

// HTTPLinkRun is one http_link_runs row.
type HTTPLinkRun struct {
	ID                     int64
	StartedAt, CompletedAt time.Time
	Trigger, Status        string
	Summary                json.RawMessage
}

// HTTPLinkSet is one link step's output: replaced whole, except Decisions,
// which are the cache rows used this run (upserted). PruneDecisions deletes
// every other cache row; set it only when the run looked up every call's
// key (the model was available), so a run with the model off or down keeps
// the cache (Ruling R-l).
type HTTPLinkSet struct {
	Endpoints      []HTTPLinkEndpointRow
	Calls          []HTTPLinkCallRow
	Decisions      []HTTPDecisionRow
	PruneDecisions bool
}

// ReplaceHTTPLinks replaces the workspace's link set in one transaction and
// records the run, returning its id (also stored as summary.run_id; the
// summary must be a JSON object or null). The decision cache is upserted with
// the used rows and, with PruneDecisions, pruned of the rest; only the latest
// 20 runs are kept.
func (db *DB) ReplaceHTTPLinks(ctx context.Context, set HTTPLinkSet, run HTTPLinkRun) (int64, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("storage: replace http links: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Candidates go with their calls (ON DELETE CASCADE).
	for _, tbl := range []string{"http_link_endpoints", "http_link_calls"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+tbl); err != nil {
			return 0, fmt.Errorf("storage: replace http links: delete %s: %w", tbl, err)
		}
	}

	erows := make([][]any, 0, len(set.Endpoints))
	for _, e := range set.Endpoints {
		erows = append(erows, []any{e.Identity, e.Repo, e.Language, nonNilStrings(e.Methods), e.Norm,
			e.ShownTemplate, e.ShownHandler, nullIfEmpty(e.HandlerScip), e.FilePath, e.Line, e.FactsCommit, nullIfEmpty(e.Template)})
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"http_link_endpoints"},
		[]string{"identity", "repo", "language", "methods", "norm", "shown_template", "shown_handler", "handler_scip", "file_path", "line", "facts_commit", "template"},
		pgx.CopyFromRows(erows)); err != nil {
		return 0, fmt.Errorf("storage: replace http links: copy endpoints: %w", err)
	}

	// Reserve one id per call so candidates can reference them without
	// depending on RETURNING order.
	ids := make([]int64, 0, len(set.Calls))
	if len(set.Calls) > 0 {
		rows, err := tx.Query(ctx,
			`SELECT nextval(pg_get_serial_sequence('http_link_calls', 'id')) FROM generate_series(1, $1::int)`, len(set.Calls))
		if err != nil {
			return 0, fmt.Errorf("storage: replace http links: reserve call ids: %w", err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return 0, fmt.Errorf("storage: replace http links: scan call id: %w", err)
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, fmt.Errorf("storage: replace http links: reserve call ids: %w", err)
		}
	}
	crows := make([][]any, 0, len(set.Calls))
	var candRows [][]any
	for i, c := range set.Calls {
		crows = append(crows, []any{ids[i], c.Repo, c.FilePath, c.Line, c.SymbolName, nullIfEmpty(c.SymbolScip),
			c.Language, c.Method, c.URLExpr, c.Outcome, nullIfEmpty(c.EndpointIdentity), nullIfEmpty(c.ExternalHost),
			nullIfEmpty(c.Provenance), nullIfEmpty(c.ConfidenceClass), c.Confidence, nullIfEmpty(c.Model),
			nullIfEmpty(c.ModelDigest), nullIfEmpty(c.ModelNote), nullIfEmpty(c.Evidence), c.FactsCommit, c.DecidedAt,
			nullIfEmpty(c.PathState), nullIfEmpty(c.PathSource), nullIfEmpty(c.PathSourceName), pathPatternsArg(c.PathPatterns), nullIfZero(c.PathValues), nullIfEmpty(c.PathOpenReason), nullIfEmpty(c.PlacedRepo)})
		for r, ep := range c.Candidates {
			candRows = append(candRows, []any{ids[i], int16(r + 1), ep})
		}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"http_link_calls"},
		[]string{"id", "repo", "file_path", "line", "symbol_name", "symbol_scip", "language", "method", "url_expr", "outcome",
			"endpoint_identity", "external_host", "provenance", "confidence_class", "confidence", "model", "model_digest",
			"model_note", "evidence", "facts_commit", "decided_at",
			"path_state", "path_source", "path_source_name", "path_patterns", "path_values", "path_open_reason", "placed_repo"},
		pgx.CopyFromRows(crows)); err != nil {
		return 0, fmt.Errorf("storage: replace http links: copy calls: %w", err)
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"http_link_candidates"},
		[]string{"call_id", "rank", "endpoint_identity"}, pgx.CopyFromRows(candRows)); err != nil {
		return 0, fmt.Errorf("storage: replace http links: copy candidates: %w", err)
	}

	used := make([]string, 0, len(set.Decisions))
	for _, d := range set.Decisions {
		used = append(used, d.Key)
		if _, err := tx.Exec(ctx, `
			INSERT INTO http_link_decisions (key, choice, score, model, model_digest, material, decided_at, used_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, now())
			ON CONFLICT (key) DO UPDATE SET choice = EXCLUDED.choice, score = EXCLUDED.score, model = EXCLUDED.model,
				model_digest = EXCLUDED.model_digest, material = EXCLUDED.material,
				decided_at = EXCLUDED.decided_at, used_at = now()`,
			d.Key, d.Choice, d.Score, d.Model, d.ModelDigest, d.Material, d.DecidedAt); err != nil {
			return 0, fmt.Errorf("storage: replace http links: upsert decision: %w", err)
		}
	}
	if set.PruneDecisions {
		if _, err := tx.Exec(ctx, `DELETE FROM http_link_decisions WHERE NOT (key = ANY($1))`, used); err != nil {
			return 0, fmt.Errorf("storage: replace http links: prune decisions: %w", err)
		}
	}

	runID, err := insertHTTPLinkRun(ctx, tx, run)
	if err != nil {
		return 0, fmt.Errorf("storage: replace http links: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("storage: replace http links: commit: %w", err)
	}
	return runID, nil
}

// LookupHTTPDecisions returns the cached decisions among keys, by key.
func (db *DB) LookupHTTPDecisions(ctx context.Context, keys []string) (map[string]HTTPDecisionRow, error) {
	out := map[string]HTTPDecisionRow{}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT key, choice, score, model, model_digest, material, decided_at, used_at
		FROM http_link_decisions WHERE key = ANY($1)`, keys)
	if err != nil {
		return nil, fmt.Errorf("storage: lookup http decisions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d HTTPDecisionRow
		if err := rows.Scan(&d.Key, &d.Choice, &d.Score, &d.Model, &d.ModelDigest, &d.Material, &d.DecidedAt, &d.UsedAt); err != nil {
			return nil, fmt.Errorf("storage: scan http decision: %w", err)
		}
		out[d.Key] = d
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: lookup http decisions: %w", err)
	}
	return out, nil
}

// LatestHTTPLinkRun returns the most recent link run; ok is false when none.
func (db *DB) LatestHTTPLinkRun(ctx context.Context) (HTTPLinkRun, bool, error) {
	var r HTTPLinkRun
	var summary []byte
	err := db.Pool.QueryRow(ctx, `
		SELECT id, started_at, completed_at, trigger, status, summary
		FROM http_link_runs ORDER BY id DESC LIMIT 1`).
		Scan(&r.ID, &r.StartedAt, &r.CompletedAt, &r.Trigger, &r.Status, &summary)
	if errors.Is(err, pgx.ErrNoRows) {
		return HTTPLinkRun{}, false, nil
	}
	if err != nil {
		return HTTPLinkRun{}, false, fmt.Errorf("storage: latest http link run: %w", err)
	}
	r.Summary = summary
	return r, true, nil
}

// LockHTTPLinks takes the catalog's HTTP link advisory lock on a dedicated
// pooled connection, blocking until it is free. The returned release unlocks
// and returns the connection; it is safe to call more than once. The pool
// needs a second connection for the work done under the lock.
func (db *DB) LockHTTPLinks(ctx context.Context) (func(), error) {
	conn, err := db.Pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: lock http links: acquire: %w", err)
	}
	const key = `hashtext(current_schema() || ':http_links')`
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(`+key+`)`); err != nil {
		conn.Release()
		return nil, fmt.Errorf("storage: lock http links: %w", err)
	}
	released := false
	return func() {
		if released {
			return
		}
		released = true
		// A canceled caller context must not leave the lock held on a pooled
		// connection, so unlock on a fresh context; on failure drop the
		// connection, which ends the session and releases the lock.
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock(`+key+`)`); err != nil {
			_ = conn.Conn().Close(uctx)
		}
		conn.Release()
	}, nil
}

// HTTPLinkRunFailed is the status of a link step that wrote no set.
const HTTPLinkRunFailed = "failed"

// RecordFailedHTTPLinkRun records a failed link step: one http_link_runs row
// with status failed (run.Status is ignored) and the summary given, runs
// beyond the latest 20 pruned. The link set and the decision cache are not
// touched. It returns the run id, which is also stored as summary.run_id.
func (db *DB) RecordFailedHTTPLinkRun(ctx context.Context, run HTTPLinkRun) (int64, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("storage: record failed http link run: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	run.Status = HTTPLinkRunFailed
	id, err := insertHTTPLinkRun(ctx, tx, run)
	if err != nil {
		return 0, fmt.Errorf("storage: record failed http link run: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("storage: record failed http link run: commit: %w", err)
	}
	return id, nil
}

// insertHTTPLinkRun reserves the run's id, stores it as summary.run_id (the
// summary must be a JSON object; empty means {}), inserts the row and prunes
// runs beyond the latest httpRunsKept.
func insertHTTPLinkRun(ctx context.Context, tx pgx.Tx, run HTTPLinkRun) (int64, error) {
	var id int64
	if err := tx.QueryRow(ctx, `SELECT nextval(pg_get_serial_sequence('http_link_runs', 'id'))`).Scan(&id); err != nil {
		return 0, fmt.Errorf("reserve run id: %w", err)
	}
	fields := map[string]json.RawMessage{}
	if len(run.Summary) > 0 {
		if err := json.Unmarshal(run.Summary, &fields); err != nil {
			return 0, fmt.Errorf("summary is not a JSON object: %w", err)
		}
	}
	if fields == nil { // a JSON null
		fields = map[string]json.RawMessage{}
	}
	fields["run_id"] = json.RawMessage(strconv.FormatInt(id, 10))
	summary, err := json.Marshal(fields)
	if err != nil {
		return 0, fmt.Errorf("marshal summary: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO http_link_runs (id, started_at, completed_at, trigger, status, summary)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		id, run.StartedAt, run.CompletedAt, run.Trigger, run.Status, summary); err != nil {
		return 0, fmt.Errorf("insert run: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM http_link_runs WHERE id NOT IN (SELECT id FROM http_link_runs ORDER BY id DESC LIMIT $1)`, httpRunsKept); err != nil {
		return 0, fmt.Errorf("prune runs: %w", err)
	}
	return id, nil
}

// pathPatternsArg is the TEXT[] value of path_patterns, NULL when empty.
func pathPatternsArg(p []string) any {
	if len(p) == 0 {
		return nil
	}
	return p
}

func nullIfZero(n int) any {
	if n == 0 {
		return nil
	}
	return n
}
