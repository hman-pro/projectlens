package mcpserver

import (
	"github.com/hman-pro/projectlens/internal/indexstate"
	"github.com/hman-pro/projectlens/internal/retrieval"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// ProviderHealth reports the state of one configured provider.
type ProviderHealth = indexstate.ProviderHealth

// StageFreshness mirrors the per-stage shape used in index_status.
type StageFreshness = indexstate.StageFreshness

// SummarizerProber matches the summarizer probe contract used by indexstate.
type SummarizerProber = indexstate.SummarizerProber

// EvidenceSpan points at the bytes a structured result is derived from
// so an agent can cheaply re-read and verify before acting on them.
type EvidenceSpan struct {
	FilePath  string `json:"file_path"`
	LineStart int    `json:"line_start"`
	LineEnd   int    `json:"line_end"`
}

// Degradation signals that a result is partial because a backend was
// unavailable. Agents should treat results as best-effort when
// Degraded == true; when false, Reason and Fallback are omitted and
// the result is fully trusted.
type Degradation struct {
	Degraded bool   `json:"degraded"`
	Reason   string `json:"reason,omitempty"`
	Fallback string `json:"fallback,omitempty"`
}

// SymbolHit is one structured result row used by find_symbol and any
// other tool that returns ranked symbols. The Evidence span points an
// agent at the bytes that produced this hit so it can re-read before
// acting.
type SymbolHit struct {
	// Repo is the workspace member the hit came from; always set (FR-018).
	Repo        string       `json:"repo"`
	Kind        string       `json:"kind"`
	Name        string       `json:"name"`
	Signature   string       `json:"signature,omitempty"`
	PackageName string       `json:"package_name,omitempty"`
	Language    string       `json:"language,omitempty"` // go, csharp or python; set for every indexed symbol
	Score       float64      `json:"score"`
	DocComment  string       `json:"doc_comment,omitempty"`
	Evidence    EvidenceSpan `json:"evidence"`
	// ScipSymbol is the exact symbol id: pass it back as scip_symbol to
	// get_symbol_context or get_change_history.
	ScipSymbol string `json:"scip_symbol,omitempty"`
	// Provenance + ConfidenceClass are set on graph-derived hits
	// (callers/callees/implementors/bases/derived) and identify the trust
	// class of the edge that produced the hit. Empty on the Target hit and on
	// lexical/semantic results.
	Provenance      string `json:"provenance,omitempty"`
	ConfidenceClass string `json:"confidence_class,omitempty"`
	// Dispatch is set on a caller or callee reached through an interface or
	// abstract method (spec 012).
	Dispatch *DispatchHit `json:"dispatch,omitempty"`
}

// DispatchHit names the interface or abstract method a call passed through
// and how many implementations it has. The hit is inferred when it is the
// only one for certain, else ambiguous.
type DispatchHit struct {
	Through         string `json:"through"`
	ThroughScip     string `json:"through_scip"`
	ThroughRepo     string `json:"through_repo"`
	Implementations int    `json:"implementations"`
}

// DispatchOverCap is an interface or abstract method with more
// implementations than resolution.ambiguity_cap: none is listed.
type DispatchOverCap DispatchHit

// SkippedMember is a member a cross-member query did not answer from, and
// why: "missing", "not_indexed", "not_ready" or "error: <msg>" (FR-020).
type SkippedMember struct {
	Repo   string `json:"repo"`
	Reason string `json:"reason"`
}

// ScopeReport says which members a query covered (research R8).
// Requested is "home", a member slug, or "*". Members lists every member in
// scope, home first and then by slug. Counts holds each queried member's
// match count before the cap; Truncated is set when the merged list was cut.
type ScopeReport struct {
	Requested string          `json:"requested"`
	Members   []string        `json:"members"`
	Counts    map[string]int  `json:"counts"`
	Skipped   []SkippedMember `json:"skipped,omitempty"`
	Truncated bool            `json:"truncated"`
}

// AmbiguousMemberPayload answers a single-member tool whose target exists in
// more than one member when no member was named (research R9).
type AmbiguousMemberPayload struct {
	Query          string   `json:"query"`
	AmbiguousRepo  bool     `json:"ambiguous_repo"`
	CandidateRepos []string `json:"candidate_repos"`
	Hint           string   `json:"hint"`
}

// FindSymbolPayload is the structured response for find_symbol.
// Kind and Language echo the request's filters.
type FindSymbolPayload struct {
	Query    string       `json:"query"`
	Kind     string       `json:"kind,omitempty"`
	Language string       `json:"language,omitempty"`
	Hits     []SymbolHit  `json:"hits"`
	Total    int          `json:"total"`
	Scope    *ScopeReport `json:"scope,omitempty"`
}

// SearchCodePayload is the structured response for search_code (renamed
// from search_go_context). Degradation is non-zero when a backend was
// unavailable in some member — agents should treat Hits as best-effort
// then; each reason is prefixed with the member's slug. Language echoes the
// request's language filter.
type SearchCodePayload struct {
	Query       string       `json:"query"`
	QueryType   string       `json:"query_type"`
	Language    string       `json:"language,omitempty"`
	Hits        []SymbolHit  `json:"hits"`
	Total       int          `json:"total"`
	Degradation Degradation  `json:"degradation"`
	Scope       *ScopeReport `json:"scope,omitempty"`

	// rows and warnings carry what the text rendering needs beyond Hits;
	// they are not part of the JSON payload.
	rows     []codeRow
	warnings []string
}

// codeRow is one search_code hit plus the display-only fields of its
// retrieval result.
type codeRow struct {
	hit        SymbolHit
	sourceType string
	source     string
}

// toSymbolHit converts a retrieval.SearchResult from member repo into the
// structured SymbolHit shape.
func toSymbolHit(repo string, r retrieval.SearchResult) SymbolHit {
	return SymbolHit{
		Repo:            repo,
		Kind:            r.Kind,
		Name:            r.SymbolName,
		Signature:       formatSignature(r),
		PackageName:     r.PackageName,
		Language:        r.Language,
		Score:           r.Score,
		DocComment:      r.DocComment,
		Evidence:        EvidenceSpan{FilePath: r.FilePath, LineStart: r.LineStart, LineEnd: r.LineEnd},
		ScipSymbol:      r.ScipSymbol,
		Provenance:      r.Provenance,
		ConfidenceClass: r.ConfidenceClass,
	}
}

// SymbolContextPayload is the structured response for get_symbol_context.
// Target carries the matched symbol (Evidence.FilePath:LineStart-LineEnd
// is where it lives). Callers and Callees carry only calls edges.
// Implementors are sources of incoming implements edges (any target kind),
// Bases are targets of outgoing inherits + implements edges, and Derived are
// sources of incoming inherits edges. Each slice is SymbolHit so each hit
// carries its own evidence span. NotFound is set when the lookup matched no
// symbol — Target and the slices are then zero.
type SymbolContextPayload struct {
	Repo     string    `json:"repo,omitempty"`
	Query    string    `json:"query,omitempty"`
	NotFound bool      `json:"not_found,omitempty"`
	Target   SymbolHit `json:"target"`
	// Ambiguous is set when the name matched several symbols: Candidates
	// lists up to maxSymbolCandidates of them and CandidateCount is the true
	// total. Target and the relation slices are then empty.
	Ambiguous      bool        `json:"ambiguous,omitempty"`
	Candidates     []SymbolHit `json:"candidates,omitempty"`
	CandidateCount int         `json:"candidate_count,omitempty"`
	Callers        []SymbolHit `json:"callers,omitempty"`
	Callees        []SymbolHit `json:"callees,omitempty"`
	Implementors   []SymbolHit `json:"implementors,omitempty"`
	Bases          []SymbolHit `json:"bases,omitempty"`
	Derived        []SymbolHit `json:"derived,omitempty"`
	// DataAccess lists the data containers and SQL tables the target reads,
	// writes or references (spec 003).
	DataAccess []DataAccessHit `json:"data_access,omitempty"`
	// DataAccessCount is the full number when DataAccess is cut at 200.
	DataAccessCount int `json:"data_access_count,omitempty"`
	// HTTP lists the HTTP endpoints the symbol serves and the calls it
	// makes (spec 009); omitted when it does neither.
	HTTP  *SymbolHTTP `json:"http,omitempty"`
	Trust *Trust      `json:"trust,omitempty"`
	// Scope is set only on a not-found answer from several members (R9).
	Scope *ScopeReport `json:"scope,omitempty"`
	// DispatchOverCap lists the interface and abstract methods whose
	// implementations are too many to list.
	DispatchOverCap []DispatchOverCap `json:"dispatch_over_cap,omitempty"`
	// ReindexNeeded lists the members indexed before dispatch facts were
	// stored: until they are indexed again no dispatch is inferred.
	ReindexNeeded []string `json:"reindex_needed,omitempty"`
}

// Trust summarizes the worst confidence class encountered across the edges
// that fed a response. Agents can read this single field instead of scanning
// every hit. Ordering: ambiguous > inferred > extracted (worst first).
type Trust struct {
	WorstClass string `json:"worst_class"`
}

// worstClassRank maps the three confidence classes to their severity rank.
// Anything outside the enum is ignored (rank 0).
var worstClassRank = map[string]int{"extracted": 1, "inferred": 2, "ambiguous": 3}

// worstClassOf returns the worst (least trusted) class observed in classes.
// Empty strings and unknown values are ignored.
func worstClassOf(classes []string) string {
	worst := ""
	rank := 0
	for _, c := range classes {
		r, ok := worstClassRank[c]
		if !ok {
			continue
		}
		if r > rank {
			worst = c
			rank = r
		}
	}
	return worst
}

// worstClass returns the worst class across SymbolHit groups.
func worstClass(hits ...[]SymbolHit) string {
	var classes []string
	for _, group := range hits {
		for _, h := range group {
			classes = append(classes, h.ConfidenceClass)
		}
	}
	return worstClassOf(classes)
}

// PackageSummary is one member's package for get_package_summary.
// GeneratedAt + AgeMinutes + Stale are derived
// from the summaries row at response time. Stale is set when the
// summary is older than 7 days; agents can use it to decide whether
// to ask for a re-summarize before quoting. PackageName is a Go package,
// C# namespace or Python module; Language echoes the request's filter.
type PackageSummary struct {
	Repo            string   `json:"repo"`
	PackageName     string   `json:"package_name"`
	Language        string   `json:"language,omitempty"`
	Summary         string   `json:"summary,omitempty"`
	ModelVersion    string   `json:"model_version,omitempty"`
	GeneratedAt     string   `json:"generated_at,omitempty"`
	AgeMinutes      float64  `json:"age_minutes,omitempty"`
	Stale           bool     `json:"stale"`
	ExportedSymbols []string `json:"exported_symbols,omitempty"`
}

// PackageSummaryListPayload is the structured response for
// get_package_summary: the matching package in each member in scope, home
// first and then by slug. PackageName and Language echo the request.
type PackageSummaryListPayload struct {
	PackageName string           `json:"package_name"`
	Language    string           `json:"language,omitempty"`
	Packages    []PackageSummary `json:"packages"`
	Scope       *ScopeReport     `json:"scope"`
}

// LanguageStatus is one language's result in the latest code run, as
// exposed by index_status.languages (contracts/mcp-tools.md § index_status).
// Status is "ok", "degraded" or "failed"; Reason explains a non-ok status.
// DroppedEdges counts resolved C#/Python edges skipped because an endpoint's
// identifier is declared by more than one file; omitted when zero.
type LanguageStatus = workspace.LanguageStatus

// TableColumn is one column from a datastore_tables.columns JSON blob.
type TableColumn struct {
	Name         string `json:"name"`
	Type         string `json:"type,omitempty"`
	IsNullable   bool   `json:"is_nullable"`
	IsPrimaryKey bool   `json:"is_primary_key"`
	Default      string `json:"default,omitempty"`
	ForeignKey   string `json:"foreign_key,omitempty"`
}

// DataContextPayload is the structured response for get_data_context
// (spec 003 contracts/mcp-tools.md): who reads and writes one data
// container or SQL table across the workspace. Name, Kind and Database
// describe the answer; on an ambiguous or not-found answer they echo the
// request. Ambiguous carries only Candidates; NotFound carries nothing else.
type DataContextPayload struct {
	Name       string          `json:"name"`
	Kind       string          `json:"kind"`
	Database   string          `json:"database"`
	NotFound   bool            `json:"not_found"`
	Ambiguous  bool            `json:"ambiguous"`
	Candidates []DataCandidate `json:"candidates,omitempty"`
	Columns    []TableColumn   `json:"columns,omitempty"` // SQL tables only
	// Models lists the model classes that map the answered table (spec 013).
	Models []MappedModelRef `json:"models,omitempty"`
	Repos  []RepoDataAccess `json:"repos,omitzero"` // [] on an answer; absent (nil) when not found or ambiguous
	// Unresolved lists catalog-named accesses of the answer's kind whose
	// catalog member has no value in any member (capped); UnresolvedCount
	// is the full number.
	Unresolved      []UnresolvedAccess `json:"unresolved,omitempty"`
	UnresolvedCount int                `json:"unresolved_count,omitempty"`
	// UnresolvedCalls lists calls with several candidate helpers, one of
	// which reaches the container (spec 004 FR-015, capped);
	// UnresolvedCallCount is the full number. Never readers or writers.
	UnresolvedCalls     []UnresolvedCall `json:"unresolved_calls,omitempty"`
	UnresolvedCallCount int              `json:"unresolved_call_count,omitempty"`
	// Truncated is set when the line cap cut lines; counts stay complete.
	Truncated bool         `json:"truncated"`
	Trust     *Trust       `json:"trust,omitempty"`
	Scope     *ScopeReport `json:"scope"`
	// ReindexNeeded: see SymbolContextPayload.
	ReindexNeeded []string `json:"reindex_needed,omitempty"`
	// ModelTablesMissing lists the members in scope that hold Python or C#
	// files and whose model tables are missing or old: until they are indexed
	// again, their models' tables and accesses are not shown (specs 013, 014).
	ModelTablesMissing []string `json:"model_tables_missing,omitempty"`
}

// MappedModelRef is one model class that maps a table. FilePath is "" and
// Line 0 for a framework's own model.
type MappedModelRef struct {
	Repo       string `json:"repo"`
	Model      string `json:"model"`
	FilePath   string `json:"file_path"`
	Line       int    `json:"line"`
	NameSource string `json:"name_source"` // explicit | default | builtin
}

// DataCandidate is one (kind, database) an ambiguous name exists in.
type DataCandidate struct {
	Kind     string `json:"kind"`
	Database string `json:"database"`
	// Repo is set for a migration or mapped (SQL) table: each member's
	// tables are its own database.
	Repo string `json:"repo,omitempty"`
}

// RepoDataAccess is one member's accesses to the container. Readers,
// Writers and References are full counts of distinct sources; Lines and
// ReferenceLines may be cut by the line cap.
type RepoDataAccess struct {
	Repo           string     `json:"repo"`
	Readers        int        `json:"readers"`
	Writers        int        `json:"writers"`
	References     int        `json:"references"`
	Lines          []DataLine `json:"lines"`
	ReferenceLines []DataLine `json:"reference_lines"`
}

// DataLine is one source's access to a container: a symbol, or a file for
// module-level code (Symbol, Kind and ScipSymbol empty). Direction is read,
// write, both or reference. Via and Hops are set on inferred lines,
// CandidateDatabases on ambiguous ones. A line a consumer gets through a
// helper in another project (spec 004) also carries ViaRepo, the helper's
// repository, and Calls, the library function called when it is not Via.
type DataLine struct {
	Direction       string `json:"direction"`
	Symbol          string `json:"symbol"`
	Kind            string `json:"kind"`
	ScipSymbol      string `json:"scip_symbol"`
	FilePath        string `json:"file_path"`
	Line            int    `json:"line"`
	ConfidenceClass string `json:"confidence_class"`
	Provenance      string `json:"provenance"`
	Via             string `json:"via,omitempty"`
	// ViaScip is the stable id of the method Via names.
	ViaScip            string   `json:"via_scip,omitempty"`
	Calls              string   `json:"calls,omitempty"`
	ViaRepo            string   `json:"via_repo,omitempty"`
	Hops               int      `json:"hops,omitempty"`
	CandidateDatabases []string `json:"candidate_databases,omitempty"`
	// Through is the interface or abstract method the access passes
	// through (spec 012).
	Through string `json:"through,omitempty"`
	// ForClasses is set on a function of a generic base class: the
	// subclasses it touches the table for (spec 015).
	ForClasses []string `json:"for_classes,omitempty"`
}

// DataAccessHit is one data container or table a symbol touches. Name is
// empty when the access goes through a catalog member (Catalog, Member) no
// indexed member defines a value for. Database is empty when it is unknown
// or ambiguous (CandidateDatabases then lists the candidates).
type DataAccessHit struct {
	Direction       string `json:"direction"` // read | write | both | reference
	Kind            string `json:"kind"`
	Database        string `json:"database"`
	Name            string `json:"name"`
	Catalog         string `json:"catalog,omitempty"`
	Member          string `json:"member,omitempty"`
	Line            int    `json:"line"`
	ConfidenceClass string `json:"confidence_class"`
	Via             string `json:"via,omitempty"`
	// ViaScip, Calls, ViaRepo and Hops describe an access through a helper
	// (spec 004): the helper's stable id, the library function the symbol
	// calls when it is not the helper, the repository that defines the
	// helper, and the call hops to the container.
	ViaScip            string   `json:"via_scip,omitempty"`
	Calls              string   `json:"calls,omitempty"`
	ViaRepo            string   `json:"via_repo,omitempty"`
	Hops               int      `json:"hops,omitempty"`
	CandidateDatabases []string `json:"candidate_databases,omitempty"`
	Provenance         string   `json:"provenance"`
	// Through is the interface or abstract method the access passes
	// through (spec 012).
	Through string `json:"through,omitempty"`
	// ForClasses: see DataLine.
	ForClasses []string `json:"for_classes,omitempty"`
	// mapped marks a model's table, which stays apart from a declared
	// container of its kind and name; not part of the payload.
	mapped bool
}

// DataListPayload is the structured response for list_data_containers.
type DataListPayload struct {
	Databases       []DataDatabase `json:"databases"`
	UnresolvedCount int            `json:"unresolved_count"`
	// UnresolvedCallCount is the number of consumer calls into a module
	// the workspace defines that several helpers match, or that match no
	// definition (spec 004 FR-015, research R7). Never readers or writers.
	UnresolvedCallCount int          `json:"unresolved_call_count"`
	Scope               *ScopeReport `json:"scope"`
	// ReindexNeeded: see SymbolContextPayload.
	ReindexNeeded []string `json:"reindex_needed,omitempty"`
	// ModelTablesMissing: see DataContextPayload.
	ModelTablesMissing []string `json:"model_tables_missing,omitempty"`
}

// DataDatabase groups the containers of one (kind, database).
type DataDatabase struct {
	Kind       string          `json:"kind"`
	Database   string          `json:"database"`
	Containers []DataContainer `json:"containers"`
}

// DataContainer is one container with distinct reader, writer and
// reference counts across the members in scope.
type DataContainer struct {
	Name string `json:"name"`
	// Repo is set for a migration or mapped (SQL) table: the member whose
	// database holds it. Code containers merge across members and leave it empty.
	Repo       string   `json:"repo,omitempty"`
	Readers    int      `json:"readers"`
	Writers    int      `json:"writers"`
	References int      `json:"references"`
	Repos      []string `json:"repos"`
}

// UnresolvedCall is a consumer's call that several helpers match, one of
// which reaches the container (spec 004 FR-015): it is never attributed.
// Symbol is empty for module-level code; Name is the called name.
type UnresolvedCall struct {
	Repo       string `json:"repo"`
	Symbol     string `json:"symbol"`
	FilePath   string `json:"file_path"`
	Line       int    `json:"line"`
	Name       string `json:"name"`
	Candidates int    `json:"candidates"`
	// Through is set when the candidates are implementations of this
	// interface or abstract method (spec 012); at least 2 when one that is
	// not seen may exist.
	Through string `json:"through,omitempty"`
}

// UnresolvedAccess is an access through a catalog member that no indexed
// member defines a value for (FR-018).
type UnresolvedAccess struct {
	Repo     string `json:"repo"`
	Catalog  string `json:"catalog"`
	Member   string `json:"member"`
	FilePath string `json:"file_path"`
	Line     int    `json:"line"`
}

// ChangeRecord is one structured change-history entry. Subject is the
// first line of the commit message when available; otherwise empty.
type ChangeRecord struct {
	Hash       string `json:"hash"`
	ShortHash  string `json:"short_hash"`
	Author     string `json:"author"`
	Date       string `json:"date"` // ISO date YYYY-MM-DD
	ChangeType string `json:"change_type,omitempty"`
	Subject    string `json:"subject,omitempty"`
}

// ChangeHistoryPayload is the structured response for get_change_history.
// TargetKind is "file" or "symbol" (empty when nothing matched). Evidence
// is populated when the target resolved to a symbol. NotFound is true
// when neither a file nor a symbol matched the query.
type ChangeHistoryPayload struct {
	Repo       string        `json:"repo,omitempty"`
	Target     string        `json:"target"`
	TargetKind string        `json:"target_kind,omitempty"`
	NotFound   bool          `json:"not_found,omitempty"`
	Evidence   *EvidenceSpan `json:"evidence,omitempty"`
	// Ambiguous, Candidates and CandidateCount mirror SymbolContextPayload:
	// a symbol name that matched several definitions returns the list and no
	// records.
	Ambiguous      bool           `json:"ambiguous,omitempty"`
	Candidates     []SymbolHit    `json:"candidates,omitempty"`
	CandidateCount int            `json:"candidate_count,omitempty"`
	Records        []ChangeRecord `json:"records"`
	Scope          *ScopeReport   `json:"scope,omitempty"`
}

// CouplingEntry is one structurally exposed co-change relationship.
// Provenance + ConfidenceClass identify the trust class of the underlying
// co_changes edge (typically history/inferred).
type CouplingEntry struct {
	FilePath        string  `json:"file_path"`
	Strength        float64 `json:"strength"`
	Provenance      string  `json:"provenance,omitempty"`
	ConfidenceClass string  `json:"confidence_class,omitempty"`
}

// CouplingPayload is the structured response for get_coupling. NotFound
// is set when the named file isn't indexed; Coupled is then nil. Trust
// summarizes the worst class across the Coupled entries.
type CouplingPayload struct {
	Repo        string          `json:"repo,omitempty"`
	Target      string          `json:"target"`
	NotFound    bool            `json:"not_found,omitempty"`
	MinStrength float64         `json:"min_strength"`
	Coupled     []CouplingEntry `json:"coupled"`
	Trust       *Trust          `json:"trust,omitempty"`
	Scope       *ScopeReport    `json:"scope,omitempty"`
}

// SaveKnowledgePayload is the structured response for save_knowledge.
//
// Deduped is true when the handler short-circuited on a recent duplicate
// (same source+title+body within the dedup window) — the returned ID points
// at the pre-existing entry. Anchors from the dup-hit call are still resolved
// and merged into the existing entry's edges (idempotent via the edges
// unique constraint), so a retry with corrected anchors can still attach.
//
// AnchorsUnresolved entries are formatted as "type:ref (reason)" — the
// reason is the resolver's diagnostic ("not found", "ambiguous: N matches
// — use SCIP id") so the agent can pick a canonical ref instead of retrying
// with the same short name.
//
// KnowledgeScope is "repo" for an entry owned by one member (Repo names it)
// or "workspace" for a catalog entry (Repo omitted), per FR-023/FR-024.
type SaveKnowledgePayload struct {
	Repo              string   `json:"repo,omitempty"`
	KnowledgeScope    string   `json:"knowledge_scope"`
	ID                int64    `json:"id"`
	Embedded          bool     `json:"embedded"`
	Deduped           bool     `json:"deduped,omitempty"`
	AnchorsResolved   int      `json:"anchors_resolved"`
	AnchorsUnresolved []string `json:"anchors_unresolved,omitempty"`
}

// KnowledgeHit is one structured row used by search_knowledge.
// KnowledgeScope is "repo" (Repo names the member) or "workspace" (Repo
// omitted). IDs are unique per scope: a member entry and a workspace entry
// can share an id.
type KnowledgeHit struct {
	Repo           string   `json:"repo,omitempty"`
	KnowledgeScope string   `json:"knowledge_scope"`
	ID             int64    `json:"id"`
	Category       string   `json:"category"`
	Title          string   `json:"title"`
	Body           string   `json:"body"`
	Tags           []string `json:"tags,omitempty"`
	Score          float64  `json:"score,omitempty"`
	MatchedVia     string   `json:"matched_via"` // "vector" | "anchor" | "both"
}

// SearchKnowledgePayload is the structured response for search_knowledge.
// Repo names the searched member when the scope resolved to one; Scope lists
// the members searched (workspace entries are always included, FR-025).
type SearchKnowledgePayload struct {
	Repo    string         `json:"repo,omitempty"`
	Query   string         `json:"query,omitempty"`
	Total   int            `json:"total"`
	Entries []KnowledgeHit `json:"entries"`
	Scope   *ScopeReport   `json:"scope,omitempty"`
}

// IndexStatusPayload is the index_status result: every resolved member's
// freshness (listed even when missing, not ready or not indexed, FR-022),
// the latest workspace run, and one provider probe.
type IndexStatusPayload struct {
	Workspace    string                      `json:"workspace"`
	Home         string                      `json:"home,omitempty"`
	Members      []workspace.MemberStatus    `json:"members"`
	WorkspaceRun *workspace.WorkspaceRunView `json:"workspace_run,omitempty"`
	Providers    []ProviderHealth            `json:"providers"`
	Scope        *ScopeReport                `json:"scope"`
	// DataDeclarationsUnmatched lists declaration entries no member's latest
	// code run matched, judged over every workspace member whatever the
	// scope: [] when all match; omitted (nil) unless the workspace declares
	// data and every member has a code run that recorded its matches.
	DataDeclarationsUnmatched []string `json:"data_declarations_unmatched,omitzero"`
	// HTTPLinks is the latest HTTP link run (spec 009); omitted before the
	// first one.
	HTTPLinks *workspace.HTTPLinkRunView `json:"http_links,omitempty"`
}

// HTTPCaller is one HTTP call of the workspace link set (spec 009,
// contracts/mcp-tools.md). Fields that do not apply are omitted: Rank only
// in an unresolved list, ExternalHost only for external, the model fields
// only when the model decided.
type HTTPCaller struct {
	Repo            string   `json:"repo"`
	File            string   `json:"file"`
	Line            int      `json:"line"`
	Symbol          string   `json:"symbol"`
	ScipSymbol      string   `json:"scip_symbol,omitempty"`
	Method          string   `json:"method"`
	URLExpr         string   `json:"url_expr"`
	Label           string   `json:"label"`
	Provenance      string   `json:"provenance,omitempty"`
	ConfidenceClass string   `json:"confidence_class,omitempty"`
	Confidence      *float64 `json:"confidence,omitempty"`
	Model           string   `json:"model,omitempty"`
	ModelDigest     string   `json:"model_digest,omitempty"`
	Evidence        string   `json:"evidence,omitempty"`
	ModelNote       string   `json:"model_note,omitempty"`
	Rank            int      `json:"rank,omitempty"`
	ExternalHost    string   `json:"external_host,omitempty"`
	FactsCommit     string   `json:"facts_commit"`
	// Endpoint is the identity of the endpoint a linked call reaches
	// (matched, model_linked, possible); empty for unresolved and external.
	Endpoint string `json:"endpoint,omitempty"`
	// PathState is resolved, partial or unresolved; always present. PathSource
	// (parameter, local, field, call_result, unknown) and PathSourceName
	// (the variable or field the path came from) are left out for a resolved
	// call, and the name when it is empty.
	PathState      string `json:"path_state"`
	PathSource     string `json:"path_source,omitempty"`
	PathSourceName string `json:"path_source_name,omitempty"`
	// PathValues and PathPatterns describe a closed value set (state several,
	// or resolved from a set); PathPatterns is sorted and holds the one stored
	// pattern of an open call. PathOpenReason says why a partial or
	// unresolved call is open (no_value_sets for facts from before spec 011).
	PathValues     int      `json:"path_values,omitempty"`
	PathPatterns   []string `json:"path_patterns,omitempty"`
	PathOpenReason string   `json:"path_open_reason,omitempty"`
	// Measured is the measured precision of the call's label for the decider
	// that linked it (spec 010); only on linked callers.
	Measured *HTTPMeasured `json:"measured,omitempty"`
}

// HTTPMeasured is a measured label precision with its 95% interval and
// sample size, or Status "not_measured" when the label has no entry for the
// decider or fewer than 10 measured cases.
type HTTPMeasured struct {
	Status    string   `json:"status,omitempty"`
	Precision *float64 `json:"precision,omitempty"`
	N         int      `json:"n,omitempty"`
	Low       *float64 `json:"low,omitempty"`
	High      *float64 `json:"high,omitempty"`
	Source    string   `json:"source,omitempty"`
}

// HTTPEndpoint is one HTTP endpoint of a member; Route and Handler are the
// redacted display forms.
type HTTPEndpoint struct {
	Identity    string   `json:"identity"`
	Repo        string   `json:"repo"`
	Methods     []string `json:"methods"`
	Route       string   `json:"route"`
	Handler     string   `json:"handler"`
	ScipSymbol  string   `json:"scip_symbol,omitempty"`
	File        string   `json:"file"`
	Line        int      `json:"line"`
	FactsCommit string   `json:"facts_commit"`
}

// HTTPCallersByLabel groups an endpoint's linked callers by label.
type HTTPCallersByLabel struct {
	Matched     []HTTPCaller `json:"matched"`
	ModelLinked []HTTPCaller `json:"model_linked"`
	Possible    []HTTPCaller `json:"possible"`
}

// HTTPCallersPayload is the structured response for get_http_links
// mode=callers. Ambiguous: Endpoint is omitted, Candidates lists the
// matches and Callers is empty. NotFound: no endpoint matched. Unresolved
// lists the unresolved calls that name the endpoint as a candidate, capped
// at 50 unless unresolved_repo was given; UnresolvedTotal is the full count.
// The other modes get their own payload types, since "unresolved" differs.
type HTTPCallersPayload struct {
	Mode                string             `json:"mode"`
	Endpoint            *HTTPEndpoint      `json:"endpoint,omitempty"`
	NotFound            bool               `json:"not_found,omitempty"`
	Ambiguous           bool               `json:"ambiguous"`
	Candidates          []HTTPEndpoint     `json:"candidates,omitempty"`
	Callers             HTTPCallersByLabel `json:"callers"`
	Unresolved          []HTTPCaller       `json:"unresolved"`
	UnresolvedTotal     int                `json:"unresolved_total"`
	UnresolvedCapped    bool               `json:"unresolved_capped"`
	MembersWithoutFacts []string           `json:"members_without_facts"`
	LinkRun             *LinkRunView       `json:"link_run,omitempty"`
	// NotRuledOut lists the calls that cannot be ruled out as callers of the
	// endpoint (spec 010 FR-001, FR-002), most shared literal segments first,
	// then member, file, line; each caller's Label is its current outcome and
	// Endpoint its current link target. Capped at 50 unless unresolved_repo
	// narrows it to one member; NotRuledOutTotal and NotRuledOutByMember count
	// the whole (narrowed) set.
	NotRuledOut         []HTTPCaller   `json:"not_ruled_out"`
	NotRuledOutTotal    int            `json:"not_ruled_out_total"`
	NotRuledOutByMember map[string]int `json:"not_ruled_out_by_member"`
	NotRuledOutCapped   bool           `json:"not_ruled_out_capped"`
	// NotFit lists the calls whose closed value set cannot reach the endpoint
	// (spec 011 FR-015), only for the member not_fit_repo names ("*": every
	// member), uncapped; [] otherwise. NotFitTotal and NotFitByMember count
	// every member.
	NotFit         []HTTPCaller   `json:"not_fit"`
	NotFitTotal    int            `json:"not_fit_total"`
	NotFitByMember map[string]int `json:"not_fit_by_member"`
	// HostMapDeclared is true when the latest link run used a declared host map
	// (http_links.members).
	HostMapDeclared bool `json:"host_map_declared"`
	// MembersWithoutPathState are the members whose facts predate path
	// states (extractor version 1): their calls cannot be narrowed.
	MembersWithoutPathState []string `json:"members_without_path_state"`
	// MembersWithoutValueSets are the members whose facts predate value sets
	// (facts version 3): their calls are never classified as not fit.
	MembersWithoutValueSets []string `json:"members_without_value_sets"`
}

// LinkRunView is the HTTP link step's state, shared by get_http_links and
// index_status.http_links. It is defined once, in the workspace package,
// where lens status uses it too. Status and Error come from the latest run
// row; Counts, Model and Members from the latest completed one.
type (
	LinkRunView = workspace.HTTPLinkRunView
	LinkCounts  = workspace.HTTPLinkCounts
	LinkModel   = workspace.HTTPLinkModel
	LinkMember  = workspace.HTTPLinkMember
)

// HTTPLinkedCounts are linked calls per label.
type HTTPLinkedCounts struct {
	Matched     int `json:"matched"`
	ModelLinked int `json:"model_linked"`
	Possible    int `json:"possible"`
}

// HTTPDependenciesPayload is the structured response for get_http_links
// mode=dependencies: the calls repo makes, by endpoint it reaches, external
// host, and unresolved call with its candidates.
type HTTPDependenciesPayload struct {
	Mode                string                     `json:"mode"`
	Repo                string                     `json:"repo"`
	Endpoints           []HTTPDependencyEndpoint   `json:"endpoints"`
	External            []HTTPDependencyExternal   `json:"external"`
	Unresolved          []HTTPDependencyUnresolved `json:"unresolved"`
	MembersWithoutFacts []string                   `json:"members_without_facts"`
	LinkRun             *LinkRunView               `json:"link_run,omitempty"`
}

// HTTPDependencyEndpoint is one endpoint repo calls and the calls that reach it.
type HTTPDependencyEndpoint struct {
	Endpoint HTTPEndpoint `json:"endpoint"`
	Calls    []HTTPCaller `json:"calls"`
}

// HTTPDependencyExternal is one external host repo calls.
type HTTPDependencyExternal struct {
	Host  string       `json:"host"`
	Calls []HTTPCaller `json:"calls"`
}

// HTTPDependencyUnresolved is an unresolved call of repo and its candidate
// endpoints, in rank order.
type HTTPDependencyUnresolved struct {
	Call       HTTPCaller     `json:"call"`
	Candidates []HTTPEndpoint `json:"candidates"`
}

// HTTPDependentsPayload is the structured response for get_http_links
// mode=dependents: the members that call repo, with linked counts per label,
// and how many unresolved calls of other members name a repo endpoint as a
// candidate.
type HTTPDependentsPayload struct {
	Mode                 string                `json:"mode"`
	Repo                 string                `json:"repo"`
	Members              []HTTPDependentMember `json:"members"`
	UnresolvedCandidates int                   `json:"unresolved_candidates"`
	MembersWithoutFacts  []string              `json:"members_without_facts"`
	LinkRun              *LinkRunView          `json:"link_run,omitempty"`
}

// HTTPDependentMember is one calling member's linked counts.
type HTTPDependentMember struct {
	Repo   string           `json:"repo"`
	Counts HTTPLinkedCounts `json:"counts"`
}

// HTTPMapPayload is the structured response for get_http_links mode=map:
// the workspace's service map.
type HTTPMapPayload struct {
	Mode                string              `json:"mode"`
	Edges               []HTTPMapEdge       `json:"edges"`
	Self                []HTTPMapSelf       `json:"self"`
	External            []HTTPMapExternal   `json:"external"`
	Unresolved          []HTTPMapUnresolved `json:"unresolved"`
	MembersWithoutFacts []string            `json:"members_without_facts"`
	LinkRun             *LinkRunView        `json:"link_run,omitempty"`
}

// HTTPMapEdge is the linked calls from one member to another's endpoints.
type HTTPMapEdge struct {
	From   string           `json:"from"`
	To     string           `json:"to"`
	Counts HTTPLinkedCounts `json:"counts"`
}

// HTTPMapSelf is a member's linked calls to its own endpoints.
type HTTPMapSelf struct {
	Repo   string           `json:"repo"`
	Counts HTTPLinkedCounts `json:"counts"`
}

// HTTPMapExternal is a member's calls to one external host.
type HTTPMapExternal struct {
	From  string `json:"from"`
	Host  string `json:"host"`
	Calls int    `json:"calls"`
}

// HTTPMapUnresolved is a member's unresolved calls.
type HTTPMapUnresolved struct {
	Repo  string `json:"repo"`
	Calls int    `json:"calls"`
}

// SymbolHTTP is get_symbol_context's http block: the endpoints the symbol
// serves and the calls it makes.
type SymbolHTTP struct {
	Serves []HTTPServed `json:"serves"`
	Calls  []HTTPCaller `json:"calls"`
	// MembersWithoutFacts are the members the latest completed link run had
	// no HTTP facts for (FR-016a).
	MembersWithoutFacts []string `json:"members_without_facts,omitempty"`
}

// HTTPServedCounts counts an endpoint's callers per label.
type HTTPServedCounts struct {
	Matched     int `json:"matched"`
	ModelLinked int `json:"model_linked"`
	Possible    int `json:"possible"`
	Unresolved  int `json:"unresolved"`
	// NotRuledOut is the total of calls that cannot be ruled out as callers.
	NotRuledOut int `json:"not_ruled_out"`
	// NotFit is the total of calls whose visible values do not fit.
	NotFit int `json:"not_fit"`
}

// HTTPServed is one endpoint a symbol serves: counts per label and up to 10
// linked callers, matched first.
type HTTPServed struct {
	Endpoint HTTPEndpoint     `json:"endpoint"`
	Counts   HTTPServedCounts `json:"counts"`
	Callers  []HTTPCaller     `json:"callers"`
}
