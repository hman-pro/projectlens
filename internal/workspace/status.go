package workspace

import (
	"context"
	"fmt"
	"time"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/indexstate"
	"github.com/hman-pro/projectlens/internal/storage"
)

// Member states (data-model.md MemberStatus.state).
const (
	StateReady      = "ready"
	StateMissing    = "missing"
	StateNotIndexed = "not_indexed"
	StateNotReady   = "not_ready"
)

// LanguageStatus is one language's result in the latest code run.
type LanguageStatus struct {
	Files        int    `json:"files"`
	Symbols      int    `json:"symbols"`
	Edges        int    `json:"edges"`
	Status       string `json:"status"`
	Reason       string `json:"reason,omitempty"`
	DroppedEdges int    `json:"dropped_edges,omitempty"`
}

// LastRun is the latest index run of any stage.
type LastRun struct {
	Stage       string `json:"stage"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
	CompletedAt string `json:"completed_at,omitempty"`
}

// MemberStatus is one member's freshness (contracts/mcp-tools.md
// index_status, contracts/cli.md lens status --json).
type MemberStatus struct {
	Repo          string `json:"repo"`
	State         string `json:"state"`
	LastIndexedAt string `json:"last_indexed_at,omitempty"`
	IndexedCommit string `json:"indexed_commit,omitempty"`
	Head          string `json:"head,omitempty"`
	Dirty         bool   `json:"dirty"`
	// Stale is stale = indexed_commit != HEAD || dirty (research R13); nil
	// unless the state is ready.
	Stale     *bool                                `json:"stale,omitempty"`
	LastRun   *LastRun                             `json:"last_run,omitempty"`
	Stages    map[string]indexstate.StageFreshness `json:"stages,omitempty"`
	Languages map[string]LanguageStatus            `json:"languages,omitempty"`
	// Data is the data-access summary of the latest completed code run; nil
	// unless the workspace declares data and the member has been indexed.
	Data *MemberData `json:"data,omitempty"`
	// ModelTables counts the SQL tables reached through ORM models (spec
	// 013), with or without a data declaration.
	ModelTables ModelTablesStatus `json:"model_tables,omitzero"`
}

// MemberData is a member's data-access summary (contracts/mcp-tools.md
// index_status): the counts come from the code run's metrics.data, Unresolved
// is computed at query time.
type MemberData struct {
	Accesses   int `json:"accesses"`
	Extracted  int `json:"extracted"`
	Inferred   int `json:"inferred"`
	Ambiguous  int `json:"ambiguous"`
	References int `json:"references"`
	Unresolved int `json:"unresolved"`
	// MatchedDecls are the declaration ids the run matched; nil when the run
	// recorded no data metric. Not part of the payload.
	MatchedDecls []string `json:"-"`
}

// DataFromMetrics reads a code run's metrics.data (JSONB, so numbers are
// float64). A run without it yields zero counts and nil MatchedDecls.
func DataFromMetrics(metrics map[string]any, unresolved int) *MemberData {
	d := &MemberData{Unresolved: unresolved}
	m, ok := metrics["data"].(map[string]any)
	if !ok {
		return d
	}
	d.Accesses, d.Extracted, d.Inferred = metricInt(m["accesses"]), metricInt(m["extracted"]), metricInt(m["inferred"])
	d.Ambiguous, d.References = metricInt(m["ambiguous"]), metricInt(m["references"])
	if raw, ok := m["matched_decls"].([]any); ok {
		d.MatchedDecls = []string{}
		for _, v := range raw {
			if s, ok := v.(string); ok {
				d.MatchedDecls = append(d.MatchedDecls, s)
			}
		}
	}
	return d
}

// CatalogKeys is the set of (catalog, member) pairs that have a value in at
// least one workspace member.
type CatalogKeys map[[2]string]bool

// Add records the keys of one member's catalog values.
func (k CatalogKeys) Add(values []storage.CatalogValue) {
	for _, v := range values {
		k[[2]string{v.Catalog, v.Member}] = true
	}
}

// CountUnresolved counts the distinct catalog-member nodes with no value in
// any member.
func CountUnresolved(nodes []storage.DataNodeRow, known CatalogKeys) int {
	seen := map[[2]string]bool{}
	for _, n := range nodes {
		key := [2]string{n.Catalog, n.Member}
		if n.Catalog != "" && !known[key] {
			seen[key] = true
		}
	}
	return len(seen)
}

// AddDataStatus fills st.Data for a ready member by reading its catalog
// nodes; known is the workspace-wide set of catalog keys with values.
func AddDataStatus(ctx context.Context, st *MemberStatus, db *storage.DB, known CatalogKeys) error {
	if db == nil || st.State != StateReady {
		return nil
	}
	run, err := db.GetLatestCompletedCodeRun(ctx)
	if err != nil {
		return fmt.Errorf("member %s data status: %w", st.Repo, err)
	}
	if run == nil {
		return nil
	}
	nodes, err := db.DataNodes(ctx, storage.DataNodeFilter{})
	if err != nil {
		return fmt.Errorf("member %s data status: %w", st.Repo, err)
	}
	st.Data = DataFromMetrics(run.Metrics, CountUnresolved(nodes, known))
	return nil
}

// DeclsMatched reads the declaration ids a member's latest completed code
// run matched: nil when db is nil, the member has no completed code run, or
// the run recorded no data metric (it cannot be judged).
func DeclsMatched(ctx context.Context, db *storage.DB) ([]string, error) {
	if db == nil {
		return nil, nil
	}
	run, err := db.GetLatestCompletedCodeRun(ctx)
	if err != nil {
		return nil, fmt.Errorf("declarations matched: %w", err)
	}
	if run == nil {
		return nil, nil
	}
	return DataFromMetrics(run.Metrics, 0).MatchedDecls, nil
}

// UnmatchedDecls lists the declaration ids no member's latest code run
// matched; matched holds DeclsMatched of every workspace member. ok is false
// when it cannot be judged: no declaration, no members, or a member with no
// list (not indexed, not readable, or a run without a data metric).
func UnmatchedDecls(decl *config.DataDeclaration, matchedBy [][]string) (unmatched []string, ok bool) {
	if decl == nil || len(matchedBy) == 0 {
		return nil, false
	}
	matched := map[string]bool{}
	for _, ids := range matchedBy {
		if ids == nil {
			return nil, false
		}
		for _, id := range ids {
			matched[id] = true
		}
	}
	unmatched = []string{}
	for _, id := range decl.IDs() {
		if !matched[id] {
			unmatched = append(unmatched, id)
		}
	}
	return unmatched, true
}

// StatusInputs are the facts a MemberStatus is derived from.
type StatusInputs struct {
	Slug     string
	NotReady string // "missing" or "not_ready: ..."; empty when ready to read
	// Indexed is the latest completed code run, nil when there is none.
	Indexed *storage.IndexRunRecord
	// Latest is the latest run of any stage, nil when there is none.
	Latest  *storage.IndexRunRecord
	ByStage map[string]storage.IndexRunRecord
	Head    string
	Dirty   bool
	Now     time.Time // for stage ages; zero means time.Now()
}

// DeriveMemberStatus is the pure state and staleness logic.
func DeriveMemberStatus(in StatusInputs) MemberStatus {
	s := MemberStatus{Repo: in.Slug, Head: in.Head, Dirty: in.Dirty}
	switch {
	case in.NotReady == "missing":
		s.State = StateMissing
		return s
	case in.NotReady != "":
		s.State = StateNotReady
		return s
	case in.Indexed == nil:
		s.State = StateNotIndexed
	default:
		s.State = StateReady
		s.IndexedCommit = in.Indexed.CommitSHA
		if in.Indexed.CompletedAt != nil {
			s.LastIndexedAt = in.Indexed.CompletedAt.Format(time.RFC3339)
		}
		stale := in.Indexed.CommitSHA != in.Head || in.Dirty
		s.Stale = &stale
	}
	if in.Latest != nil {
		s.LastRun = &LastRun{Stage: in.Latest.Stage, Status: in.Latest.Status, Error: in.Latest.ErrorText}
		if in.Latest.CompletedAt != nil {
			s.LastRun.CompletedAt = in.Latest.CompletedAt.Format(time.RFC3339)
		}
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	if len(in.ByStage) > 0 {
		s.Stages = map[string]indexstate.StageFreshness{}
		for stage, run := range in.ByStage {
			st := indexstate.StageFreshness{
				Stage: stage, Status: run.Status, CommitSHA: run.CommitSHA,
				StartedAt: run.StartedAt.Format(time.RFC3339), Metrics: run.Metrics,
			}
			if run.CompletedAt != nil {
				st.CompletedAt = run.CompletedAt.Format(time.RFC3339)
				st.AgeMinutes = now.Sub(*run.CompletedAt).Minutes()
			}
			s.Stages[stage] = st
		}
		if code, ok := in.ByStage["code"]; ok {
			s.Languages = LanguagesFromMetrics(code.Metrics)
		}
	}
	return s
}

// GitFunc returns a repository's HEAD and whether its working tree is dirty.
type GitFunc func(ctx context.Context, path string) (head string, dirty bool)

// GitHeadAndDirty is the real GitFunc, as indexstate computes it today.
func GitHeadAndDirty(ctx context.Context, path string) (string, bool) {
	gs := (&indexstate.DefaultInspector{RepoPath: path}).GitHeadAndDirty(ctx)
	return gs.Head, gs.Dirty
}

// BuildMemberStatus gathers one member's facts and derives its status. db is
// nil when the member is missing or not ready (notReady says why). Git is
// consulted whenever the directory is not known to be missing, even for a
// member that is not indexed.
func BuildMemberStatus(ctx context.Context, slug, path string, db *storage.DB, notReady string, git GitFunc) (MemberStatus, error) {
	in := StatusInputs{Slug: slug, NotReady: notReady}
	if notReady != "missing" && git != nil {
		in.Head, in.Dirty = git(ctx, path)
	}
	if db != nil && notReady == "" {
		var err error
		if in.Indexed, err = db.GetLatestCompletedCodeRun(ctx); err != nil {
			return MemberStatus{}, fmt.Errorf("member %s status: %w", slug, err)
		}
		if in.Latest, err = db.GetLatestRun(ctx); err != nil {
			return MemberStatus{}, fmt.Errorf("member %s status: %w", slug, err)
		}
		if in.ByStage, err = db.GetLatestRunsByStage(ctx); err != nil {
			return MemberStatus{}, fmt.Errorf("member %s status: %w", slug, err)
		}
	}
	st := DeriveMemberStatus(in)
	if st.State == StateReady {
		meta, ok, err := db.ModelTablesMeta(ctx)
		if err != nil {
			return MemberStatus{}, fmt.Errorf("member %s status: %w", slug, err)
		}
		st.ModelTables = modelTablesFromMeta(meta, ok)
	}
	return st, nil
}

// MemberOutcomeView is one member's result in a workspace run.
type MemberOutcomeView struct {
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

// WorkspaceRunView is the latest workspace run as status reports it.
type WorkspaceRunView struct {
	ID          int64                        `json:"id"`
	Command     string                       `json:"command"`
	Status      string                       `json:"status"`
	StartedAt   string                       `json:"started_at"`
	CompletedAt string                       `json:"completed_at,omitempty"`
	Members     map[string]MemberOutcomeView `json:"members"`
}

// LatestWorkspaceRunView returns the catalog's latest workspace run, or nil
// when it has none.
func LatestWorkspaceRunView(ctx context.Context, catalog *storage.DB) (*WorkspaceRunView, error) {
	if catalog == nil {
		return nil, nil
	}
	r, err := catalog.LatestWorkspaceRun(ctx)
	if err != nil {
		return nil, fmt.Errorf("latest workspace run: %w", err)
	}
	if r == nil {
		return nil, nil
	}
	v := &WorkspaceRunView{ID: r.ID, Command: r.Command, Status: r.Status,
		StartedAt: r.StartedAt.Format(time.RFC3339), Members: map[string]MemberOutcomeView{}}
	if r.CompletedAt != nil {
		v.CompletedAt = r.CompletedAt.Format(time.RFC3339)
	}
	for slug, o := range r.Members {
		v.Members[slug] = MemberOutcomeView{Outcome: o.Outcome, Reason: o.Reason}
	}
	return v, nil
}

// LanguagesFromMetrics reads index_status.languages from a code run's
// metrics.languages (JSONB, so numbers are float64). Languages with zero
// files and malformed entries are dropped. Returns nil when nothing remains,
// so the payload omits the field.
func LanguagesFromMetrics(metrics map[string]any) map[string]LanguageStatus {
	raw, ok := metrics["languages"].(map[string]any)
	if !ok {
		return nil
	}
	out := map[string]LanguageStatus{}
	for lang, v := range raw {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		ls := LanguageStatus{
			Files:        metricInt(m["files"]),
			Symbols:      metricInt(m["symbols"]),
			Edges:        metricInt(m["edges"]),
			DroppedEdges: metricInt(m["dropped_edges"]),
		}
		ls.Status, _ = m["status"].(string)
		ls.Reason, _ = m["reason"].(string)
		if ls.Files == 0 {
			continue
		}
		out[lang] = ls
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// metricInt converts a metrics number (float64 from JSON, or an int) to int.
func metricInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}
