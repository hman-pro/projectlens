package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ErrHTTPLinkTablesMissing marks a catalog that has not been migrated to the
// HTTP link tables (migration c002): a read of them failed with SQLSTATE
// 42P01 undefined_table. HTTPLinkSnapshot wraps every such failure with it.
var ErrHTTPLinkTablesMissing = errors.New("storage: the catalog has no HTTP link tables; run lens migrate")

func isUndefinedTable(err error) bool { return hasPgCode(err, "42P01") }

// isUndefinedColumn reports a column a later migration adds: 42703.
func isUndefinedColumn(err error) bool { return hasPgCode(err, "42703") }

func hasPgCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

// callExtra is the optional extra column a calls query selects after
// httpLinkCallCols.
type callExtra int

const (
	callNoExtra    callExtra = iota
	callWithRank             // k.rank, into Rank
	callWithID               // c.id, into ID
	callWithListed           // the call lists endpoint $1 among its candidates, into ListsEndpoint
)

// HTTPLinkReader reads the workspace catalog's link tables inside one
// REPEATABLE READ READ ONLY snapshot, so several reads of one answer cannot
// mix the sets of two link steps. It is valid only inside the
// HTTPLinkSnapshot callback.
type HTTPLinkReader struct{ tx pgx.Tx }

// HTTPLinkSnapshot runs fn with a reader over one consistent snapshot of the
// catalog's link tables.
func (db *DB) HTTPLinkSnapshot(ctx context.Context, fn func(*HTTPLinkReader) error) error {
	tx, err := db.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("storage: http link snapshot: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(&HTTPLinkReader{tx: tx}); err != nil {
		if isUndefinedTable(err) {
			return fmt.Errorf("%w: %w", ErrHTTPLinkTablesMissing, err)
		}
		return err
	}
	return nil
}

// LatestRun returns the most recent link run, failed or not.
func (r *HTTPLinkReader) LatestRun(ctx context.Context) (HTTPLinkRun, bool, error) {
	return r.run(ctx, ``)
}

// LatestCompletedRun returns the most recent completed link run: the one the
// stored link set belongs to.
func (r *HTTPLinkReader) LatestCompletedRun(ctx context.Context) (HTTPLinkRun, bool, error) {
	return r.run(ctx, `WHERE status = 'completed'`)
}

func (r *HTTPLinkReader) run(ctx context.Context, where string) (HTTPLinkRun, bool, error) {
	var run HTTPLinkRun
	var summary []byte
	err := r.tx.QueryRow(ctx, `
		SELECT id, started_at, completed_at, trigger, status, summary
		FROM http_link_runs `+where+` ORDER BY id DESC LIMIT 1`).
		Scan(&run.ID, &run.StartedAt, &run.CompletedAt, &run.Trigger, &run.Status, &summary)
	if errors.Is(err, pgx.ErrNoRows) {
		return HTTPLinkRun{}, false, nil
	}
	if err != nil {
		return HTTPLinkRun{}, false, fmt.Errorf("storage: http link run: %w", err)
	}
	run.Summary = summary
	return run, true, nil
}

const httpLinkEndpointCols = `identity, repo, language, methods, norm, shown_template, shown_handler, handler_scip, file_path, line, facts_commit, template`

func (r *HTTPLinkReader) endpoints(ctx context.Context, where string, args ...any) ([]HTTPLinkEndpointRow, error) {
	rows, err := r.tx.Query(ctx, `SELECT `+httpLinkEndpointCols+` FROM http_link_endpoints WHERE `+where+` ORDER BY repo, norm, identity`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: http link endpoints: %w", err)
	}
	defer rows.Close()
	var out []HTTPLinkEndpointRow
	for rows.Next() {
		var e HTTPLinkEndpointRow
		var scip, template *string
		if err := rows.Scan(&e.Identity, &e.Repo, &e.Language, &e.Methods, &e.Norm, &e.ShownTemplate,
			&e.ShownHandler, &scip, &e.FilePath, &e.Line, &e.FactsCommit, &template); err != nil {
			return nil, fmt.Errorf("storage: scan http link endpoint: %w", err)
		}
		e.HandlerScip, e.Template = derefString(scip), derefString(template)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: http link endpoints: %w", err)
	}
	return out, nil
}

// HTTPLinkEndpointsByRepo lists a member's endpoints, ordered by route.
func (r *HTTPLinkReader) HTTPLinkEndpointsByRepo(ctx context.Context, repo string) ([]HTTPLinkEndpointRow, error) {
	return r.endpoints(ctx, `repo = $1`, repo)
}

// HTTPLinkEndpointsByHandler lists the endpoints whose handler is arg: its
// SCIP id, its shown text, or its last name segment (after a '.', '/' or
// ':'), case-sensitive. repo "" searches every member. A Go anonymous
// handler's text is "<enclosing>:<METHOD or *>" (Ruling R-f): the method
// suffix is dropped first, so the enclosing function's name finds it and the
// method alone does not.
func (r *HTTPLinkReader) HTTPLinkEndpointsByHandler(ctx context.Context, repo, scipOrName string) ([]HTTPLinkEndpointRow, error) {
	return r.endpoints(ctx, `($1 = '' OR repo = $1) AND (handler_scip = $2 OR shown_handler = $2
		OR regexp_replace(regexp_replace(shown_handler, $3, ''), '^.*[./:]', '') = $2)`, repo, scipOrName, anonMethodSuffix)
}

// anonMethodSuffix matches the ":<METHOD or *>" a Go anonymous handler's text
// ends with (Ruling R-f).
const anonMethodSuffix = `:(GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS|TRACE|CONNECT|\*)$`

const httpLinkCallCols = `c.repo, c.file_path, c.line, c.symbol_name, c.symbol_scip, c.language, c.method, c.url_expr, c.outcome,
	c.endpoint_identity, c.external_host, c.provenance, c.confidence_class, c.confidence, c.model, c.model_digest,
	c.model_note, c.evidence, c.facts_commit, c.decided_at,
	c.path_state, c.path_source, c.path_source_name, c.path_patterns, c.path_values, c.path_open_reason, c.placed_repo`

func (r *HTTPLinkReader) calls(ctx context.Context, query string, extra callExtra, args ...any) ([]HTTPLinkCallRow, error) {
	rows, err := r.tx.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: http link calls: %w", err)
	}
	defer rows.Close()
	var out []HTTPLinkCallRow
	for rows.Next() {
		var c HTTPLinkCallRow
		var scip, ident, host, prov, class, model, digest, note, evidence *string
		var pstate, psource, pname, placed, preason *string
		var ppatterns []string
		var pvalues *int32
		dest := []any{&c.Repo, &c.FilePath, &c.Line, &c.SymbolName, &scip, &c.Language, &c.Method, &c.URLExpr, &c.Outcome,
			&ident, &host, &prov, &class, &c.Confidence, &model, &digest, &note, &evidence, &c.FactsCommit, &c.DecidedAt,
			&pstate, &psource, &pname, &ppatterns, &pvalues, &preason, &placed}
		switch extra {
		case callWithRank:
			dest = append(dest, &c.Rank)
		case callWithID:
			dest = append(dest, &c.ID)
		case callWithListed:
			dest = append(dest, &c.ListsEndpoint)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("storage: scan http link call: %w", err)
		}
		c.SymbolScip, c.EndpointIdentity, c.ExternalHost = derefString(scip), derefString(ident), derefString(host)
		c.Provenance, c.ConfidenceClass = derefString(prov), derefString(class)
		c.Model, c.ModelDigest, c.ModelNote, c.Evidence = derefString(model), derefString(digest), derefString(note), derefString(evidence)
		c.PathState, c.PathSource = derefString(pstate), derefString(psource)
		if pstate == nil {
			c.PathState = "unresolved"
		}
		if psource == nil {
			c.PathSource = "unknown"
		}
		c.PathSourceName, c.PlacedRepo = derefString(pname), derefString(placed)
		c.PathPatterns, c.PathOpenReason = ppatterns, derefString(preason)
		if pvalues != nil {
			c.PathValues = int(*pvalues)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: http link calls: %w", err)
	}
	return out, nil
}

// HTTPLinkCallsToEndpoint lists the calls linked to an endpoint (matched,
// model_linked, possible), ordered by repo, file and line. Candidates are
// not loaded.
func (r *HTTPLinkReader) HTTPLinkCallsToEndpoint(ctx context.Context, identity string) ([]HTTPLinkCallRow, error) {
	return r.calls(ctx, `SELECT `+httpLinkCallCols+` FROM http_link_calls c
		WHERE c.endpoint_identity = $1 AND c.outcome IN ('matched', 'model_linked', 'possible')
		ORDER BY c.repo, c.file_path, c.line, c.id`, callNoExtra, identity)
}

// HTTPUnresolvedForEndpoint lists the unresolved calls whose candidates
// contain the endpoint, with Rank set to the endpoint's rank, ordered by
// rank, repo, file and line; total counts them all. repo "" is every member;
// limit 0 is no limit.
func (r *HTTPLinkReader) HTTPUnresolvedForEndpoint(ctx context.Context, identity, repo string, limit int) ([]HTTPLinkCallRow, int, error) {
	var total int
	if err := r.tx.QueryRow(ctx, `
		SELECT count(*) FROM http_link_candidates k JOIN http_link_calls c ON c.id = k.call_id
		WHERE k.endpoint_identity = $1 AND c.outcome = 'unresolved' AND ($2 = '' OR c.repo = $2)`,
		identity, repo).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("storage: count unresolved http calls: %w", err)
	}
	rows, err := r.calls(ctx, `SELECT `+httpLinkCallCols+`, k.rank FROM http_link_candidates k
		JOIN http_link_calls c ON c.id = k.call_id
		WHERE k.endpoint_identity = $1 AND c.outcome = 'unresolved' AND ($2 = '' OR c.repo = $2)
		ORDER BY k.rank, c.repo, c.file_path, c.line, c.id
		LIMIT CASE WHEN $3 > 0 THEN $3 END`, callWithRank, identity, repo, limit)
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// HTTPLinkCallsBySymbol lists the calls a symbol makes, every outcome,
// ordered by file and line.
func (r *HTTPLinkReader) HTTPLinkCallsBySymbol(ctx context.Context, repo, scip string) ([]HTTPLinkCallRow, error) {
	return r.calls(ctx, `SELECT `+httpLinkCallCols+` FROM http_link_calls c
		WHERE c.repo = $1 AND c.symbol_scip = $2 ORDER BY c.file_path, c.line, c.id`, callNoExtra, repo, scip)
}

// HTTPLinkRunMembersWithoutFacts returns, sorted, the members that had no
// HTTP facts in the latest completed run (summary members.<slug>.no_facts).
func (r *HTTPLinkReader) HTTPLinkRunMembersWithoutFacts(ctx context.Context) ([]string, error) {
	run, ok, err := r.LatestCompletedRun(ctx)
	if err != nil || !ok {
		return nil, err
	}
	var s struct {
		Members map[string]struct {
			NoFacts bool `json:"no_facts"`
		} `json:"members"`
	}
	if err := json.Unmarshal(run.Summary, &s); err != nil {
		return nil, fmt.Errorf("storage: http link run summary: %w", err)
	}
	var out []string
	for slug, m := range s.Members {
		if m.NoFacts {
			out = append(out, slug)
		}
	}
	sort.Strings(out)
	return out, nil
}

// HTTPLinkCallsByRepo lists every call a member makes, every outcome, ordered
// by file and line. An unresolved call carries its candidate identities in
// rank order.
func (r *HTTPLinkReader) HTTPLinkCallsByRepo(ctx context.Context, repo string) ([]HTTPLinkCallRow, error) {
	calls, err := r.calls(ctx, `SELECT `+httpLinkCallCols+`, c.id FROM http_link_calls c
		WHERE c.repo = $1 ORDER BY c.file_path, c.line, c.id`, callWithID, repo)
	if err != nil {
		return nil, err
	}
	rows, err := r.tx.Query(ctx, `SELECT k.call_id, k.endpoint_identity FROM http_link_candidates k
		JOIN http_link_calls c ON c.id = k.call_id WHERE c.repo = $1 ORDER BY k.call_id, k.rank`, repo)
	if err != nil {
		return nil, fmt.Errorf("storage: http link candidates: %w", err)
	}
	defer rows.Close()
	byID := map[int64][]string{}
	for rows.Next() {
		var id int64
		var ident string
		if err := rows.Scan(&id, &ident); err != nil {
			return nil, fmt.Errorf("storage: scan http link candidate: %w", err)
		}
		byID[id] = append(byID[id], ident)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: http link candidates: %w", err)
	}
	for i := range calls {
		calls[i].Candidates = byID[calls[i].ID]
	}
	return calls, nil
}

// HTTPLinkEndpointsByIdentity returns the endpoints with the given
// identities, ordered by repo and route; unknown identities are skipped.
func (r *HTTPLinkReader) HTTPLinkEndpointsByIdentity(ctx context.Context, identities []string) ([]HTTPLinkEndpointRow, error) {
	if len(identities) == 0 {
		return nil, nil
	}
	return r.endpoints(ctx, `identity = ANY($1)`, identities)
}

// HTTPLabelCounts are linked calls per label.
type HTTPLabelCounts struct{ Matched, ModelLinked, Possible int }

// HTTPCallerCounts is a member's linked-call counts.
type HTTPCallerCounts struct {
	Repo   string
	Counts HTTPLabelCounts
}

// HTTPMapEdge is the linked calls from one member to another's endpoints.
type HTTPMapEdge struct {
	From, To string
	Counts   HTTPLabelCounts
}

// HTTPExternalCount is a member's calls to one external host.
type HTTPExternalCount struct {
	From, Host string
	Calls      int
}

// HTTPUnresolvedCount is a member's unresolved calls.
type HTTPUnresolvedCount struct {
	Repo  string
	Calls int
}

// HTTPServiceMapRows is the workspace's service map: member-to-member edges
// (self pairs apart), external hosts and unresolved calls.
type HTTPServiceMapRows struct {
	Edges      []HTTPMapEdge
	Self       []HTTPCallerCounts
	External   []HTTPExternalCount
	Unresolved []HTTPUnresolvedCount
}

func (c *HTTPLabelCounts) add(outcome string, n int) {
	switch outcome {
	case "matched":
		c.Matched += n
	case "model_linked":
		c.ModelLinked += n
	case "possible":
		c.Possible += n
	}
}

// linkedPairs counts linked calls per (caller repo, endpoint repo,
// outcome), ordered by the pair.
func (r *HTTPLinkReader) linkedPairs(ctx context.Context, where string, args ...any) ([]HTTPMapEdge, error) {
	rows, err := r.tx.Query(ctx, `SELECT c.repo, e.repo, c.outcome, count(*) FROM http_link_calls c
		JOIN http_link_endpoints e ON e.identity = c.endpoint_identity
		WHERE c.outcome IN ('matched', 'model_linked', 'possible') `+where+`
		GROUP BY c.repo, e.repo, c.outcome ORDER BY c.repo, e.repo`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: http link pair counts: %w", err)
	}
	defer rows.Close()
	var out []HTTPMapEdge
	for rows.Next() {
		var from, to, outcome string
		var n int
		if err := rows.Scan(&from, &to, &outcome, &n); err != nil {
			return nil, fmt.Errorf("storage: scan http link pair count: %w", err)
		}
		if len(out) == 0 || out[len(out)-1].From != from || out[len(out)-1].To != to {
			out = append(out, HTTPMapEdge{From: from, To: to})
		}
		out[len(out)-1].Counts.add(outcome, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: http link pair counts: %w", err)
	}
	return out, nil
}

// HTTPDependentCounts counts, per other member, the linked calls whose
// endpoint belongs to repo, and the unresolved calls of other members that
// name one of repo's endpoints as a candidate. A member's calls to its own
// endpoints are not dependents.
func (r *HTTPLinkReader) HTTPDependentCounts(ctx context.Context, repo string) ([]HTTPCallerCounts, int, error) {
	pairs, err := r.linkedPairs(ctx, `AND e.repo = $1 AND c.repo <> $1`, repo)
	if err != nil {
		return nil, 0, err
	}
	var out []HTTPCallerCounts
	for _, p := range pairs {
		out = append(out, HTTPCallerCounts{Repo: p.From, Counts: p.Counts})
	}
	var unresolved int
	if err := r.tx.QueryRow(ctx, `SELECT count(DISTINCT c.id) FROM http_link_calls c
		JOIN http_link_candidates k ON k.call_id = c.id
		JOIN http_link_endpoints e ON e.identity = k.endpoint_identity
		WHERE c.outcome = 'unresolved' AND e.repo = $1 AND c.repo <> $1`, repo).Scan(&unresolved); err != nil {
		return nil, 0, fmt.Errorf("storage: count unresolved http candidates: %w", err)
	}
	return out, unresolved, nil
}

// HTTPServiceMap summarises the whole link set by member pair.
func (r *HTTPLinkReader) HTTPServiceMap(ctx context.Context) (HTTPServiceMapRows, error) {
	var m HTTPServiceMapRows
	pairs, err := r.linkedPairs(ctx, ``)
	if err != nil {
		return m, err
	}
	for _, p := range pairs {
		if p.From == p.To {
			m.Self = append(m.Self, HTTPCallerCounts{Repo: p.From, Counts: p.Counts})
		} else {
			m.Edges = append(m.Edges, p)
		}
	}
	rows, err := r.tx.Query(ctx, `SELECT repo, external_host, count(*) FROM http_link_calls
		WHERE outcome = 'external' GROUP BY repo, external_host ORDER BY repo, external_host`)
	if err != nil {
		return m, fmt.Errorf("storage: http link external counts: %w", err)
	}
	for rows.Next() {
		var x HTTPExternalCount
		if err := rows.Scan(&x.From, &x.Host, &x.Calls); err != nil {
			rows.Close()
			return m, fmt.Errorf("storage: scan http link external count: %w", err)
		}
		m.External = append(m.External, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return m, fmt.Errorf("storage: http link external counts: %w", err)
	}
	rows, err = r.tx.Query(ctx, `SELECT repo, count(*) FROM http_link_calls
		WHERE outcome = 'unresolved' GROUP BY repo ORDER BY repo`)
	if err != nil {
		return m, fmt.Errorf("storage: http link unresolved counts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var u HTTPUnresolvedCount
		if err := rows.Scan(&u.Repo, &u.Calls); err != nil {
			return m, fmt.Errorf("storage: scan http link unresolved count: %w", err)
		}
		m.Unresolved = append(m.Unresolved, u)
	}
	if err := rows.Err(); err != nil {
		return m, fmt.Errorf("storage: http link unresolved counts: %w", err)
	}
	return m, nil
}

// NotRuledOutCandidates pre-filters the calls that cannot be ruled out as
// callers of endpoint (spec 010 FR-001, FR-002): calls with a path state not
// resolved, outcome not external, placed_repo null or the endpoint's member, a
// compatible method (unknown, the endpoint lists none, or listed), not linked
// to the endpoint and not an unresolved call listing it; plus every call
// linked possible or model_linked elsewhere that lists it among its
// candidates, whatever its path state or method. The caller applies
// httpeval.CannotRuleOut to the rows, which carry ListsEndpoint (the candidates
// themselves are not loaded).
// repo "" is every member. Ordered by repo, file and line.
func (r *HTTPLinkReader) NotRuledOutCandidates(ctx context.Context, endpoint HTTPLinkEndpointRow, repo string) ([]HTTPLinkCallRow, error) {
	methods := endpoint.Methods
	if methods == nil {
		methods = []string{}
	}
	return r.calls(ctx, `SELECT `+httpLinkCallCols+`,
		EXISTS (SELECT 1 FROM http_link_candidates k WHERE k.call_id = c.id AND k.endpoint_identity = $1)
		FROM http_link_calls c
		WHERE ($4 = '' OR c.repo = $4)
		  AND c.endpoint_identity IS DISTINCT FROM $1
		  AND (
		    (c.outcome IN ('possible', 'model_linked') AND EXISTS (
		      SELECT 1 FROM http_link_candidates k WHERE k.call_id = c.id AND k.endpoint_identity = $1))
		    OR (
		      c.path_state IS DISTINCT FROM 'resolved'
		      AND c.outcome <> 'external'
		      AND (c.placed_repo IS NULL OR c.placed_repo = $2)
		      AND (c.method IN ('?', '') OR cardinality($3::text[]) = 0 OR c.method = ANY($3::text[]))
		      AND NOT (c.outcome = 'unresolved' AND EXISTS (
		        SELECT 1 FROM http_link_candidates k WHERE k.call_id = c.id AND k.endpoint_identity = $1))))
		ORDER BY c.repo, c.file_path, c.line, c.id`, callWithListed, endpoint.Identity, endpoint.Repo, methods, repo)
}

// HTTPLinkRunMembersWithoutPathState returns, sorted, the members of the
// latest completed run whose facts carry no path source (extractor version 1,
// or a run from before spec 010): summary members.<slug>.path_sources is false
// or absent. A member with no facts is not listed (it is in
// HTTPLinkRunMembersWithoutFacts).
func (r *HTTPLinkReader) HTTPLinkRunMembersWithoutPathState(ctx context.Context) ([]string, error) {
	run, ok, err := r.LatestCompletedRun(ctx)
	if err != nil || !ok {
		return nil, err
	}
	var s struct {
		Members map[string]struct {
			NoFacts     bool `json:"no_facts"`
			PathSources bool `json:"path_sources"`
		} `json:"members"`
	}
	if err := json.Unmarshal(run.Summary, &s); err != nil {
		return nil, fmt.Errorf("storage: http link run summary: %w", err)
	}
	var out []string
	for slug, m := range s.Members {
		if !m.NoFacts && !m.PathSources {
			out = append(out, slug)
		}
	}
	sort.Strings(out)
	return out, nil
}

// HTTPLinkRunMembersWithoutValueSets returns, sorted, the members of the
// latest completed run whose facts carry no value sets (extractor version 2 or
// older, or a run from before spec 011): summary members.<slug>.value_sets is
// false or absent. A member with no facts is not listed.
func (r *HTTPLinkReader) HTTPLinkRunMembersWithoutValueSets(ctx context.Context) ([]string, error) {
	run, ok, err := r.LatestCompletedRun(ctx)
	if err != nil || !ok {
		return nil, err
	}
	var s struct {
		Members map[string]struct {
			NoFacts   bool `json:"no_facts"`
			ValueSets bool `json:"value_sets"`
		} `json:"members"`
	}
	if err := json.Unmarshal(run.Summary, &s); err != nil {
		return nil, fmt.Errorf("storage: http link run summary: %w", err)
	}
	var out []string
	for slug, m := range s.Members {
		if !m.NoFacts && !m.ValueSets {
			out = append(out, slug)
		}
	}
	sort.Strings(out)
	return out, nil
}
