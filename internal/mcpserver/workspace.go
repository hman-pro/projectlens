package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/datalink"
	"github.com/hman-pro/projectlens/internal/retrieval"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// Workspace serves one workspace's members over MCP (research R6). It
// resolves each call's repo argument, fans out across members, merges the
// answers and builds the tool result. Each endpoint (Handler) binds a home
// member, or none for the workspace endpoint.
type Workspace struct {
	slug    string
	members map[string]*member
	order   []string // member slugs, sorted
	// catalogRepos lists the catalog's member slugs now, to tell an unknown
	// slug from one added after start-up (FR-021). nil skips the check.
	catalogRepos func(context.Context) ([]string, error)
	// catalog serves the latest workspace run and holds workspace knowledge
	// (research R11); nil omits both.
	catalog *storage.DB
	// embedder is the shared memoized query embedder, or nil.
	embedder retrieval.QueryEmbedder
	// data is the workspace's data declaration, nil when it has none; it
	// switches on the data block of index_status.
	data *config.DataDeclaration
	// ambiguityCap is resolution.ambiguity_cap: the most implementations a
	// dispatched call lists (spec 012).
	ambiguityCap int
	// noData: the configs were read and declare no data, so a dispatched
	// call leads to no container.
	noData   bool
	dispatch dispatchCache
}

// newWorkspace assembles a Workspace from built members.
func newWorkspace(slug string, members []*member, catalogRepos func(context.Context) ([]string, error)) *Workspace {
	w := &Workspace{slug: slug, members: map[string]*member{}, catalogRepos: catalogRepos, ambiguityCap: defaultAmbiguityCap}
	for _, m := range members {
		w.members[m.slug] = m
		w.order = append(w.order, m.slug)
	}
	sort.Strings(w.order)
	return w
}

// NewWorkspaceFromParts builds a Workspace from its pieces. catalog may be
// nil (no added-after-start detection); embedder may be nil (lexical only).
// The embedder is wrapped in one memoEmbedder shared by every member, so a
// cross-member semantic search embeds its query once (research R10).
func NewWorkspaceFromParts(slug string, catalog *storage.DB, parts []MemberParts, embedder retrieval.QueryEmbedder) *Workspace {
	var emb retrieval.QueryEmbedder
	if embedder != nil {
		emb = newMemoEmbedder(embedder)
	}
	members := make([]*member, 0, len(parts))
	for _, p := range parts {
		members = append(members, newMember(p, emb))
	}
	var repos func(context.Context) ([]string, error)
	if catalog != nil {
		repos = func(ctx context.Context) ([]string, error) {
			rows, err := catalog.ListRepos(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]string, 0, len(rows))
			for _, r := range rows {
				out = append(out, r.Slug)
			}
			return out, nil
		}
	}
	w := newWorkspace(slug, members, repos)
	w.catalog = catalog
	w.embedder = emb
	return w
}

// NewWorkspace builds a Workspace from an opened workspace runtime: one
// member per catalog row (active or missing). summarizer may be nil.
func NewWorkspace(rt *workspace.Runtime, embedder retrieval.QueryEmbedder, summarizer SummarizerProber) *Workspace {
	parts := make([]MemberParts, 0, len(rt.Order))
	for _, slug := range rt.Order {
		mr := rt.Members[slug]
		notReady := mr.NotReady
		if mr.DB == nil && notReady == "" {
			notReady = "not_ready: not opened"
		}
		parts = append(parts, MemberParts{
			Slug: mr.Slug, StorageSchema: mr.StorageSchema, RepoPath: mr.Path,
			DB: mr.DB, NotReady: notReady, Summarizer: summarizer,
		})
	}
	w := NewWorkspaceFromParts(rt.Workspace.Slug, rt.Catalog, parts, embedder)
	// Every member's config carries the workspace's declaration
	// (workspace.LoadMemberConfig), so any loaded one will do.
	for _, slug := range rt.Order {
		cfg := rt.Members[slug].Config
		if cfg == nil {
			continue
		}
		w.noData = cfg.Datastore.Data == nil
		if cfg.Resolution.AmbiguityCap > 0 {
			w.ambiguityCap = cfg.Resolution.AmbiguityCap
		}
		if cfg.Datastore.Data != nil {
			w.data = cfg.Datastore.Data
			break
		}
	}
	return w
}

// MCPServer returns an mcp-go server with every tool bound to home. Tests
// call it in process; Handler wraps it for HTTP.
func (w *Workspace) MCPServer(home string) *server.MCPServer {
	s := server.NewMCPServer("projectlens", Version, server.WithHooks(w.loggingHooks(home)), server.WithRecovery())
	for _, r := range w.toolRegistry(home) {
		s.AddTool(r.tool, withTimeout(handlerTimeout, r.handler))
	}
	return s
}

// Handler returns a Streamable HTTP handler for one endpoint: home is the
// member of /{ws}/{repo}/mcp, or "" for /{ws}/mcp. Each call builds a fresh
// server and session manager.
func (w *Workspace) Handler(home string) http.Handler {
	return server.NewStreamableHTTPServer(w.MCPServer(home))
}

// Mount registers the workspace's endpoints on mux: /{ws}/{repo}/mcp for
// each served member (home = that member) and /{ws}/mcp (no home). It
// returns the mounted paths.
func (w *Workspace) Mount(mux *http.ServeMux) []string {
	var paths []string
	mount := func(path, home string) {
		h := http.StripPrefix(path, w.Handler(home))
		mux.Handle(path, h)
		mux.Handle(path+"/", h)
		paths = append(paths, path)
	}
	for _, slug := range w.order {
		mount("/"+w.slug+"/"+slug+"/mcp", slug)
	}
	mount("/"+w.slug+"/mcp", "")
	return paths
}

// resolution is a resolved repo argument (contracts/mcp-tools.md).
type resolution struct {
	requested string    // "home", a member slug, or "*"
	targets   []*member // home first, then by slug
	single    bool      // resolved to one member by home or by slug
}

// resolve maps the repo argument to members: "" is home (or every member
// when there is no home), a slug is that member, "*" is every member.
func (w *Workspace) resolve(ctx context.Context, home, repo string) (resolution, error) {
	if repo == "" && home != "" {
		m, ok := w.members[home]
		if !ok {
			return resolution{}, fmt.Errorf("home repo %q is not served; members: %s", home, strings.Join(w.order, ", "))
		}
		return resolution{requested: "home", targets: []*member{m}, single: true}, nil
	}
	if repo == "" || repo == "*" {
		res := resolution{requested: "*"}
		for _, slug := range orderSlugs(w.order, home) {
			res.targets = append(res.targets, w.members[slug])
		}
		return res, nil
	}
	if m, ok := w.members[repo]; ok {
		return resolution{requested: repo, targets: []*member{m}, single: true}, nil
	}
	unknown := fmt.Sprintf("unknown repo %q; members: %s", repo, strings.Join(w.order, ", "))
	if w.catalogRepos != nil {
		slugs, err := w.catalogRepos(ctx)
		if err != nil {
			return resolution{}, fmt.Errorf("%s (catalog check failed: %v)", unknown, err)
		}
		if slices.Contains(slugs, repo) {
			return resolution{}, fmt.Errorf("repo %q was added after the server started; restart lens-mcp", repo)
		}
	}
	return resolution{}, errors.New(unknown)
}

// member returns the served member for slug, or nil.
func (w *Workspace) member(slug string) *member { return w.members[slug] }

// scopeFor builds the ScopeReport for a resolution.
func scopeFor(res resolution, counts map[string]int, skipped []SkippedMember, truncated bool) *ScopeReport {
	sc := &ScopeReport{Requested: res.requested, Counts: map[string]int{}, Skipped: skipped, Truncated: truncated}
	for _, m := range res.targets {
		sc.Members = append(sc.Members, m.slug)
	}
	for k, v := range counts {
		sc.Counts[k] = v
	}
	return sc
}

// scopeNote is the text form of a scope's skips and truncation; empty for a
// complete answer, so a home-only answer reads as before.
func scopeNote(sc *ScopeReport) string {
	var b strings.Builder
	if len(sc.Skipped) > 0 {
		var parts []string
		for _, s := range sc.Skipped {
			parts = append(parts, fmt.Sprintf("%s (%s)", s.Repo, s.Reason))
		}
		fmt.Fprintf(&b, "\nSkipped members: %s\n", strings.Join(parts, ", "))
	}
	if sc.Truncated {
		var parts []string
		for _, slug := range sc.Members {
			if n, ok := sc.Counts[slug]; ok {
				parts = append(parts, fmt.Sprintf("%s=%d", slug, n))
			}
		}
		fmt.Fprintf(&b, "\nResults truncated; matches per member: %s. Pass repo to narrow.\n", strings.Join(parts, ", "))
	}
	return b.String()
}

// unavailable explains why a resolved single member cannot answer, or "".
func unavailable(m *member) string {
	switch {
	case m.notReady != "":
		return fmt.Sprintf("repo %q is not available (%s)", m.slug, m.notReady)
	case m.db == nil:
		return fmt.Sprintf("repo %q is not available (not_ready)", m.slug)
	}
	return ""
}

// answer is one member's payload and text.
type answer[P any] struct {
	p    P
	text string
}

// bindMethod adapts a member method to fanOut.
func bindMethod[P, A any](method func(*member, context.Context, A) (P, string, error), a A) func(context.Context, *member) (answer[P], error) {
	return func(ctx context.Context, m *member) (answer[P], error) {
		p, text, err := method(m, ctx, a)
		return answer[P]{p, text}, err
	}
}

// singleFailure turns a failed call on a single resolved member into a tool
// error, as before workspaces; a fan-out reports it in scope.skipped.
func singleFailure[T any](res resolution, outs []outcome[T]) *mcp.CallToolResult {
	if res.single && len(outs) == 1 && outs[0].err != nil {
		return mcp.NewToolResultError(outs[0].err.Error())
	}
	return nil
}

// --- fan-out tools -------------------------------------------------------

func (w *Workspace) handleFindSymbol(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	name, err := req.RequireString("name")
	if err != nil {
		return mcp.NewToolResultError("find_symbol: missing required argument 'name'"), nil
	}
	lang, errResult := languageArg(req, "find_symbol")
	if errResult != nil {
		return errResult, nil
	}
	res, err := w.resolve(ctx, home, req.GetString("repo", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	a := findSymbolArgs{name: name, kind: req.GetString("kind", ""), language: lang}
	outs := fanOutFor(ctx, res, bindMethod((*member).findSymbol, a))
	if r := singleFailure(res, outs); r != nil {
		return r, nil
	}
	var lists []memberList[SymbolHit]
	for _, o := range outs {
		if o.reason == "" {
			lists = append(lists, memberList[SymbolHit]{repo: o.repo, items: o.val.p.Hits})
		}
	}
	hits, counts, truncated := mergeScored(lists, home, func(h SymbolHit) float64 { return h.Score }, findSymbolLimit)
	scope := scopeFor(res, counts, skippedOf(outs), truncated)
	payload := FindSymbolPayload{Query: name, Kind: a.kind, Language: lang, Hits: hits, Total: len(hits), Scope: scope}
	return mcp.NewToolResultStructured(payload, renderFindSymbol(name, hits)+scopeNote(scope)), nil
}

func (w *Workspace) handleSearchCode(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	query, err := req.RequireString("query")
	if err != nil {
		return mcp.NewToolResultError("search_code: missing required argument 'query'"), nil
	}
	topK := req.GetInt("top_k", 10)
	if topK <= 0 {
		topK = 10
	}
	lang, errResult := languageArg(req, "search_code")
	if errResult != nil {
		return errResult, nil
	}
	res, err := w.resolve(ctx, home, req.GetString("repo", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	a := searchCodeArgs{query: query, pkgFilter: req.GetString("package_filter", ""), language: lang, topK: topK}
	outs := fanOutFor(ctx, res, bindMethod((*member).searchCode, a))
	if r := singleFailure(res, outs); r != nil {
		return r, nil
	}
	payload := SearchCodePayload{Query: query, Language: lang}
	var lists []memberList[codeRow]
	for _, o := range outs {
		if o.reason != "" {
			continue
		}
		if payload.QueryType == "" {
			payload.QueryType = o.val.p.QueryType
		}
		payload.warnings = append(payload.warnings, o.val.p.warnings...)
		lists = append(lists, memberList[codeRow]{repo: o.repo, items: o.val.p.rows})
	}
	if payload.QueryType == "" {
		payload.QueryType = string(retrieval.ClassifyQuery(query))
	}
	rows, counts, truncated := mergeScored(lists, home, func(r codeRow) float64 { return r.hit.Score }, topK)
	payload.rows = rows
	payload.Hits = make([]SymbolHit, 0, len(rows))
	for _, r := range rows {
		payload.Hits = append(payload.Hits, r.hit)
	}
	payload.Total = len(payload.Hits)
	payload.Degradation = degradationOf(payload.warnings)
	payload.Scope = scopeFor(res, counts, skippedOf(outs), truncated)

	text := renderSearchCode(payload)
	if len(rows) > 0 {
		text += surfaceKnowledgeForRows(ctx, rows, w.member)
	}
	return mcp.NewToolResultStructured(payload, text+scopeNote(payload.Scope)), nil
}

func (w *Workspace) handleGetPackageSummary(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	pkgName, err := req.RequireString("package_name")
	if err != nil {
		return mcp.NewToolResultError("get_package_summary: missing required argument 'package_name'"), nil
	}
	lang, errResult := languageArg(req, "get_package_summary")
	if errResult != nil {
		return errResult, nil
	}
	res, err := w.resolve(ctx, home, req.GetString("repo", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	a := packageSummaryArgs{packageName: pkgName, language: lang}
	outs := fanOutFor(ctx, res, bindMethod((*member).packageSummary, a))
	if r := singleFailure(res, outs); r != nil {
		return r, nil
	}
	type found struct {
		summary PackageSummary
		text    string
	}
	var lists []memberList[found]
	for _, o := range outs {
		if o.reason != "" {
			continue
		}
		l := memberList[found]{repo: o.repo}
		if o.val.p.found {
			l.items = []found{{o.val.p.summary, o.val.text}}
		}
		lists = append(lists, l)
	}
	merged, counts, _ := mergeUnscored(lists, home, 0)
	scope := scopeFor(res, counts, skippedOf(outs), false)
	payload := PackageSummaryListPayload{PackageName: pkgName, Language: lang, Packages: []PackageSummary{}, Scope: scope}
	var texts []string
	for _, f := range merged {
		payload.Packages = append(payload.Packages, f.summary)
		texts = append(texts, f.text)
	}

	var text string
	switch {
	case len(res.targets) == 1 && len(lists) == 1:
		// One member answered: its own text, found or not, as before.
		text = outs[0].val.text
	case len(texts) == 0:
		text = fmt.Sprintf("No package matching %q in %s.\n", pkgName, strings.Join(scope.Members, ", "))
	default:
		text = strings.Join(texts, "\n")
	}
	return mcp.NewToolResultStructured(payload, text+scopeNote(scope)), nil
}

// --- single-member tools (research R9) -----------------------------------

// singleMemberTool answers a single-member tool. A resolved member answers
// directly. With no home and no repo, or repo "*", every eligible member is
// probed: one match answers, none gives none(scope), several give an
// AmbiguousMemberPayload.
func singleMemberTool[P any](ctx context.Context, res resolution, query string,
	fn func(context.Context, *member) (answer[P], error),
	notFound func(P) bool,
	withScope func(P, *ScopeReport) P,
	none func(*ScopeReport) (P, string),
) *mcp.CallToolResult {
	if res.single {
		m := res.targets[0]
		if why := unavailable(m); why != "" {
			return mcp.NewToolResultError(why)
		}
		a, err := fn(ctx, m)
		if err != nil {
			return mcp.NewToolResultError(err.Error())
		}
		return mcp.NewToolResultStructured(a.p, "Repo: "+m.slug+"\n"+a.text)
	}

	outs := fanOutFor(ctx, res, fn)
	counts := map[string]int{}
	var hits []outcome[answer[P]]
	for _, o := range outs {
		if o.reason != "" {
			continue
		}
		if notFound(o.val.p) {
			counts[o.repo] = 0
			continue
		}
		counts[o.repo] = 1
		hits = append(hits, o)
	}
	scope := scopeFor(res, counts, skippedOf(outs), false)
	switch len(hits) {
	case 1:
		p, text := hits[0].val.p, hits[0].val.text
		if len(scope.Skipped) > 0 {
			// Some members could not be asked: say so, or the single
			// answer would look like the only one there is.
			p, text = withScope(p, scope), text+scopeNote(scope)
		}
		return mcp.NewToolResultStructured(p, "Repo: "+hits[0].repo+"\n"+text)
	case 0:
		p, text := none(scope)
		return mcp.NewToolResultStructured(p, text+scopeNote(scope))
	}
	var candidates []string
	for _, h := range hits {
		candidates = append(candidates, h.repo)
	}
	payload := AmbiguousMemberPayload{
		Query: query, AmbiguousRepo: true, CandidateRepos: candidates,
		Hint: fmt.Sprintf("%q exists in members %s; call again with repo set to one of them", query, strings.Join(candidates, ", ")),
	}
	return mcp.NewToolResultStructured(payload, payload.Hint+".")
}

func (w *Workspace) handleGetSymbolContext(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	name, scip := req.GetString("name", ""), req.GetString("scip_symbol", "")
	if name == "" && scip == "" {
		return mcp.NewToolResultError("get_symbol_context: missing required argument 'name' or 'scip_symbol'"), nil
	}
	query := name
	if scip != "" {
		query = scip
	}
	res, err := w.resolve(ctx, home, req.GetString("repo", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	a := symbolContextArgs{name: name, scip: scip, filePath: req.GetString("file_path", "")}
	// The target's catalog may live in another member: load every member's
	// values once, and only if a data edge needs them.
	var once sync.Once
	var values catalogValues
	var skipped []SkippedMember
	a.values = func(ctx context.Context) (catalogValues, []SkippedMember) {
		once.Do(func() {
			var fail *mcp.CallToolResult
			values, skipped, _, fail = w.loadCatalogValues(ctx, resolution{}, "get_symbol_context")
			if fail != nil || len(skipped) > 0 {
				slog.Warn("get_symbol_context: catalog values incomplete", "skipped", skipped)
			}
		})
		if values == nil {
			values = catalogValues{}
		}
		return values, skipped
	}
	a.join = func(ctx context.Context, m *member) *symbolJoin { return &symbolJoin{w: w, ctx: ctx, m: m} }
	if w.catalog != nil {
		a.http = w.symbolHTTP
	}
	return singleMemberTool(ctx, res, query, bindMethod((*member).symbolContext, a),
		func(p SymbolContextPayload) bool { return p.NotFound },
		func(p SymbolContextPayload, sc *ScopeReport) SymbolContextPayload {
			if p.Scope != nil { // catalog members that could not be read
				sc.Skipped = append(sc.Skipped, p.Scope.Skipped...)
			}
			p.Scope = sc
			return p
		},
		func(sc *ScopeReport) (SymbolContextPayload, string) {
			return SymbolContextPayload{Query: query, NotFound: true, Scope: sc},
				fmt.Sprintf("No symbol found matching %q in any member.", query)
		}), nil
}

// handleGetDataContext answers get_data_context. The default scope is
// every member, even on a home endpoint; repo limits whose accesses are
// listed. Catalog values are read from every member regardless, since a
// catalog usually lives in another member (research R6).
func (w *Workspace) handleGetDataContext(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	name, err := req.RequireString("name")
	if err != nil || name == "" {
		return mcp.NewToolResultError("get_data_context: missing required argument 'name'"), nil
	}
	q := dataQuery{name: name, database: req.GetString("database", ""), kind: req.GetString("kind", "")}
	repo := req.GetString("repo", "")
	if repo == "" {
		repo = "*"
	}
	res, err := w.resolve(ctx, home, repo)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if res.single {
		if why := unavailable(res.targets[0]); why != "" {
			return mcp.NewToolResultError(why), nil
		}
	}

	values, skipped, skippedRepos, fail := w.loadCatalogValues(ctx, res, "get_data_context")
	if fail != nil {
		return fail, nil
	}

	outs := fanOutFor(ctx, res, func(ctx context.Context, m *member) (memberDataAccess, error) {
		return m.dataAccess(ctx, q, values)
	})
	if r := singleFailure(res, outs); r != nil {
		return r, nil
	}
	var answers []memberDataAccess
	for _, o := range outs {
		if o.reason != "" {
			if !skippedRepos[o.repo] {
				skipped = append(skipped, SkippedMember{Repo: o.repo, Reason: o.reason})
				skippedRepos[o.repo] = true
			}
			continue
		}
		answers = append(answers, o.val)
	}

	links, linkSkipped, err := w.dataLinksFor(ctx, res, q, values, answers)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	for _, s := range linkSkipped {
		if !skippedRepos[s.Repo] {
			skipped = append(skipped, s)
			skippedRepos[s.Repo] = true
		}
	}
	sort.SliceStable(skipped, func(i, j int) bool { return skipped[i].Repo < skipped[j].Repo })

	payload, counts := buildDataContext(q, answers, links)
	payload.ReindexNeeded = links.reindex
	payload.Scope = scopeFor(res, counts, skipped, payload.Truncated)
	return mcp.NewToolResultStructured(payload, renderDataContext(payload, payload.Scope.Members)+modelTablesNote(payload.ModelTablesMissing)+reindexNote(payload.ReindexNeeded)+scopeNote(payload.Scope)), nil
}

// dataLinksFor joins consumers in the call's scope to helpers in other
// projects (spec 004): the helpers are the lines into the answer's
// container (into every candidate of an ambiguous answer) of every member,
// in scope or not, so a repo-limited answer lists the same lines for its
// repo as the full one. A repo-limited call whose repo matches nothing
// joins over the groups the other members match, and answers for those its
// linked lines reach (links.groups, FR-014); none leaves spec 003's not
// found. Nothing is asked when no member in scope matched on a call over
// every member.
func (w *Workspace) dataLinksFor(ctx context.Context, res resolution, q dataQuery, values catalogValues, answers []memberDataAccess) (dataLinks, []SkippedMember, error) {
	groups := answerGroups(q, answers)
	if len(groups) == 0 && !res.single {
		return dataLinks{}, nil, nil
	}
	ready, skipped := w.linkMembers(ctx, res)
	helperMembers := answers
	consumers := map[string]bool{}
	for _, a := range answers {
		consumers[a.repo] = true
	}
	var others []*member
	for _, m := range ready {
		if !consumers[m.slug] && !slices.Contains(res.targets, m) {
			others = append(others, m)
		}
	}
	for _, o := range fanOutAll(ctx, others, func(ctx context.Context, m *member) (memberDataAccess, error) {
		return m.dataAccess(ctx, q, values)
	}) {
		if o.reason != "" {
			skipped = append(skipped, SkippedMember{Repo: o.repo, Reason: o.reason})
			continue
		}
		helperMembers = append(helperMembers, o.val)
	}
	viaLinks := len(groups) == 0
	if viaLinks {
		if groups = answerGroups(q, helperMembers); len(groups) == 0 {
			return dataLinks{}, skipped, nil
		}
	}
	links, more, err := w.joinDataLinks(ctx, ready, consumers, linkScopeLines(helperMembers, groups))
	skipped = append(skipped, more...)
	if err != nil || !viaLinks {
		return links, skipped, err
	}
	reached := linkedGroups(helperMembers, links.lines)
	if len(reached) == 1 && len(groups) > 1 {
		// One container reached: its lines and unresolved calls only, as
		// an answer found by the repo's own matches would list them.
		links, more, err = w.joinDataLinks(ctx, ready, consumers, linkScopeLines(helperMembers, reached))
		skipped = append(skipped, more...)
	}
	links.groups = reached
	return links, skipped, err
}

// linkedGroups returns the groups (see groupOf) of the helper nodes the
// linked lines reach, sorted.
func linkedGroups(members []memberDataAccess, lines []datalink.Linked) []DataCandidate {
	type nodeKey struct {
		repo string
		id   int64
	}
	nodeGroup := map[nodeKey]DataCandidate{}
	for _, m := range members {
		for _, n := range m.nodes {
			nodeGroup[nodeKey{m.repo, n.row.ID}] = groupOf(m.repo, n)
		}
	}
	seen := map[DataCandidate]bool{}
	var out []DataCandidate
	for _, l := range lines {
		if g, ok := nodeGroup[nodeKey{l.ViaRepo, l.NodeID}]; ok && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	sortCandidates(out)
	return out
}

// loadCatalogValues reads the catalog values of every member, whatever the
// call's scope (a catalog usually lives in another member, research R6). A
// member that cannot be asked is skipped, unless it is the call's single
// target, which is a tool error (the fail result).
func (w *Workspace) loadCatalogValues(ctx context.Context, res resolution, tool string) (values catalogValues, skipped []SkippedMember, skippedRepos map[string]bool, fail *mcp.CallToolResult) {
	everyone := make([]*member, 0, len(w.order))
	for _, slug := range w.order {
		everyone = append(everyone, w.members[slug])
	}
	valueOuts := fanOutEligible(ctx, everyone,
		func(ctx context.Context, m *member) string { return m.eligibility(ctx, false) },
		func(ctx context.Context, m *member) ([]storage.CatalogValue, error) { return m.db.CatalogValues(ctx) })
	values = catalogValues{}
	skippedRepos = map[string]bool{}
	for _, o := range valueOuts {
		if o.reason != "" {
			if res.single && o.m == res.targets[0] {
				return nil, nil, nil, mcp.NewToolResultError(fmt.Sprintf("%s: %s", tool, o.reason))
			}
			skipped = append(skipped, SkippedMember{Repo: o.repo, Reason: o.reason})
			skippedRepos[o.repo] = true
			continue
		}
		values.add(o.val)
	}
	return values, skipped, skippedRepos, nil
}

// handleListDataContainers answers list_data_containers: every container
// and SQL table in scope (default every member) with reader, writer and
// reference counts, consumers linked through a library's helpers included
// (spec 004 US3), and the number of unresolved calls.
func (w *Workspace) handleListDataContainers(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	kind, database := req.GetString("kind", ""), req.GetString("database", "")
	repo := req.GetString("repo", "")
	if repo == "" {
		repo = "*"
	}
	res, err := w.resolve(ctx, home, repo)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if res.single {
		if why := unavailable(res.targets[0]); why != "" {
			return mcp.NewToolResultError(why), nil
		}
	}
	values, skipped, skippedRepos, fail := w.loadCatalogValues(ctx, res, "list_data_containers")
	if fail != nil {
		return fail, nil
	}
	outs := fanOutFor(ctx, res, func(ctx context.Context, m *member) (memberContainers, error) {
		return m.listData(ctx, kind, database)
	})
	if r := singleFailure(res, outs); r != nil {
		return r, nil
	}
	var answers []memberContainers
	for _, o := range outs {
		if o.reason != "" {
			if !skippedRepos[o.repo] {
				skipped = append(skipped, SkippedMember{Repo: o.repo, Reason: o.reason})
				skippedRepos[o.repo] = true
			}
			continue
		}
		answers = append(answers, o.val)
	}
	links, linkSkipped, err := w.listDataLinks(ctx, res, kind, database, values, answers)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	for _, s := range linkSkipped {
		if !skippedRepos[s.Repo] {
			skipped = append(skipped, s)
			skippedRepos[s.Repo] = true
		}
	}
	sort.SliceStable(skipped, func(i, j int) bool { return skipped[i].Repo < skipped[j].Repo })

	payload, counts := buildDataList(answers, values, links)
	payload.ReindexNeeded = links.reindex
	payload.Scope = scopeFor(res, counts, skipped, false)
	return mcp.NewToolResultStructured(payload, renderDataList(payload)+modelTablesNote(payload.ModelTablesMissing)+reindexNote(payload.ReindexNeeded)+scopeNote(payload.Scope)), nil
}

func (w *Workspace) handleGetChangeHistory(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	name, scip := req.GetString("name", ""), req.GetString("scip_symbol", "")
	if name == "" && scip == "" {
		return mcp.NewToolResultError("get_change_history: missing required argument 'name' or 'scip_symbol'"), nil
	}
	query := name
	if scip != "" {
		query = scip
	}
	limit := req.GetInt("limit", 10)
	if limit <= 0 {
		limit = 10
	}
	res, err := w.resolve(ctx, home, req.GetString("repo", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return singleMemberTool(ctx, res, query, bindMethod((*member).changeHistory, changeHistoryArgs{name: name, scip: scip, filePath: req.GetString("file_path", ""), limit: limit}),
		func(p ChangeHistoryPayload) bool { return p.NotFound },
		func(p ChangeHistoryPayload, sc *ScopeReport) ChangeHistoryPayload { p.Scope = sc; return p },
		func(sc *ScopeReport) (ChangeHistoryPayload, string) {
			return ChangeHistoryPayload{Target: query, NotFound: true, Records: []ChangeRecord{}, Scope: sc},
				fmt.Sprintf("No file or symbol found matching %q in any member.", query)
		}), nil
}

func (w *Workspace) handleGetCoupling(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	name, err := req.RequireString("name")
	if err != nil {
		return mcp.NewToolResultError("get_coupling: missing required argument 'name'"), nil
	}
	minStrength := float32(req.GetFloat("min_strength", 0.3))
	if minStrength < 0 {
		minStrength = 0
	}
	if minStrength > 1 {
		minStrength = 1
	}
	res, err := w.resolve(ctx, home, req.GetString("repo", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return singleMemberTool(ctx, res, name, bindMethod((*member).coupling, couplingArgs{name: name, minStrength: minStrength}),
		func(p CouplingPayload) bool { return p.NotFound },
		func(p CouplingPayload, sc *ScopeReport) CouplingPayload { p.Scope = sc; return p },
		func(sc *ScopeReport) (CouplingPayload, string) {
			return CouplingPayload{Target: name, NotFound: true, MinStrength: float64(minStrength), Coupled: []CouplingEntry{}, Scope: sc},
				fmt.Sprintf("No file found matching %q in any member. Provide the exact indexed file path.", name)
		}), nil
}

// --- index_status --------------------------------------------------------

func (w *Workspace) handleIndexStatus(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	res, err := w.resolve(ctx, home, req.GetString("repo", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	payload := IndexStatusPayload{Workspace: w.slug, Home: home, Members: []workspace.MemberStatus{}}
	known := w.catalogKeys(ctx)
	outs := fanOutAll(ctx, res.targets, func(ctx context.Context, m *member) (workspace.MemberStatus, error) {
		st, err := m.status(ctx)
		if err == nil && known != nil {
			err = workspace.AddDataStatus(ctx, &st, m.db, known)
		}
		return st, err
	})
	var skipped []SkippedMember
	var prober *member
	for _, o := range outs {
		st := o.val
		if o.err != nil {
			if res.single {
				return mcp.NewToolResultError("index_status: " + o.err.Error()), nil
			}
			// Still listed, so the member is not silently absent.
			st = workspace.MemberStatus{Repo: o.repo, State: workspace.StateNotReady}
			skipped = append(skipped, SkippedMember{Repo: o.repo, Reason: o.reason})
		}
		payload.Members = append(payload.Members, st)
		if prober == nil && st.State != workspace.StateMissing && st.State != workspace.StateNotReady {
			prober = o.m
		}
	}
	payload.Providers = []ProviderHealth{}
	if prober != nil {
		payload.Providers = prober.probeProviders(ctx)
	}
	var runNote string
	if w.catalog != nil {
		run, err := workspace.LatestWorkspaceRunView(ctx, w.catalog)
		if err != nil {
			slog.Warn("index_status: workspace run lookup failed", "workspace", w.slug, "error", err)
			runNote = fmt.Sprintf("\nworkspace run: unavailable (%v)\n", err)
		}
		payload.WorkspaceRun = run
		if payload.HTTPLinks, err = workspace.LatestHTTPLinkRunView(ctx, w.catalog); err != nil {
			slog.Warn("index_status: http link run lookup failed", "workspace", w.slug, "error", err)
			runNote += fmt.Sprintf("\nhttp links: unavailable (%v)\n", err)
		}
	}
	// The unmatched check judges every workspace member, whatever the scope.
	if un, ok := w.unmatchedDecls(ctx); ok {
		payload.DataDeclarationsUnmatched = un
	}
	payload.Scope = scopeFor(res, nil, skipped, false)
	return mcp.NewToolResultStructured(payload, renderIndexStatus(payload)+runNote), nil
}

// unmatchedDecls lists the declaration entries no member matched, read
// from every workspace member's latest code run; ok is false when the
// workspace declares no data or a member cannot be judged.
func (w *Workspace) unmatchedDecls(ctx context.Context) ([]string, bool) {
	if w.data == nil {
		return nil, false
	}
	everyone := make([]*member, 0, len(w.order))
	for _, slug := range w.order {
		everyone = append(everyone, w.members[slug])
	}
	outs := fanOutEligible(ctx, everyone,
		func(ctx context.Context, m *member) string { return m.eligibility(ctx, false) },
		func(ctx context.Context, m *member) ([]string, error) { return workspace.DeclsMatched(ctx, m.db) })
	matched := make([][]string, 0, len(outs))
	for _, o := range outs {
		if o.reason != "" {
			return nil, false
		}
		matched = append(matched, o.val)
	}
	return workspace.UnmatchedDecls(w.data, matched)
}

// catalogKeys reads every ready member's catalog values (the keys that
// resolve to a value anywhere in the workspace). nil when the workspace
// declares no data, which also switches the data block off.
func (w *Workspace) catalogKeys(ctx context.Context) workspace.CatalogKeys {
	if w.data == nil {
		return nil
	}
	everyone := make([]*member, 0, len(w.order))
	for _, slug := range w.order {
		everyone = append(everyone, w.members[slug])
	}
	outs := fanOutEligible(ctx, everyone,
		func(ctx context.Context, m *member) string { return m.eligibility(ctx, false) },
		func(ctx context.Context, m *member) ([]storage.CatalogValue, error) { return m.db.CatalogValues(ctx) })
	known := workspace.CatalogKeys{}
	for _, o := range outs {
		if o.reason == "" {
			known.Add(o.val)
		}
	}
	return known
}
