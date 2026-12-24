package mcpserver

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/hman-pro/projectlens/internal/datalink"
	"github.com/hman-pro/projectlens/internal/history"
	"github.com/hman-pro/projectlens/internal/retrieval"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// supportedLanguages are the values of the optional language parameter.
var supportedLanguages = map[string]bool{"go": true, "csharp": true, "python": true}

// languageArg reads the optional language filter. ok is false (with a tool
// error result) when the value is not one of go, csharp, python.
func languageArg(req mcp.CallToolRequest, tool string) (string, *mcp.CallToolResult) {
	lang := req.GetString("language", "")
	if lang != "" && !supportedLanguages[lang] {
		return "", mcp.NewToolResultError(fmt.Sprintf("%s: unsupported language %q (want go, csharp, or python)", tool, lang))
	}
	return lang, nil
}

// Per-tool arguments, parsed and validated once by the Workspace handler
// and passed to each member.
type (
	findSymbolArgs struct{ name, kind, language string }
	searchCodeArgs struct {
		query, pkgFilter, language string
		topK                       int
	}
	symbolContextArgs struct {
		name, scip, filePath string
		// values loads catalog values from every member, only when a data
		// edge needs them; nil maps none.
		// It also returns the members whose values could not be read.
		values func(context.Context) (catalogValues, []SkippedMember)
		// join opens the view of the other members that calls through
		// interfaces (spec 012) and data links across projects (spec 004)
		// need.
		join func(context.Context, *member) *symbolJoin
		// http reads the HTTP endpoints the symbol serves and the calls it
		// makes from the workspace catalog (spec 009); nil without a
		// catalog, nil result when there are none.
		http func(ctx context.Context, repo, scip string) *SymbolHTTP
	}
	packageSummaryArgs struct{ packageName, language string }
	changeHistoryArgs  struct {
		name, scip, filePath string
		limit                int
	}
	couplingArgs struct {
		name        string
		minStrength float32
	}
)

// findSymbolLimit is find_symbol's per-member and merged cap.
const findSymbolLimit = 20

// findSymbol looks a symbol up by name in this member.
func (m *member) findSymbol(ctx context.Context, a findSymbolArgs) (FindSymbolPayload, string, error) {
	results, err := retrieval.LexicalSearch(ctx, m.db, a.name, a.language, findSymbolLimit)
	if err != nil {
		return FindSymbolPayload{}, "", fmt.Errorf("find_symbol: search failed: %w", err)
	}

	// Filter by kind if specified.
	if a.kind != "" {
		filtered := results[:0]
		for _, r := range results {
			if r.Kind == a.kind {
				filtered = append(filtered, r)
			}
		}
		results = filtered
	}

	payload := FindSymbolPayload{Query: a.name, Kind: a.kind, Language: a.language, Total: len(results)}
	payload.Hits = make([]SymbolHit, 0, len(results))
	for _, r := range results {
		payload.Hits = append(payload.Hits, toSymbolHit(m.slug, r))
	}
	return payload, renderFindSymbol(a.name, payload.Hits), nil
}

// renderFindSymbol is find_symbol's text output for (merged) hits.
func renderFindSymbol(query string, hits []SymbolHit) string {
	var b strings.Builder
	if len(hits) == 0 {
		fmt.Fprintf(&b, "No symbols found matching %q.", query)
		return b.String()
	}
	fmt.Fprintf(&b, "Found %d symbol(s) matching %q:\n", len(hits), query)
	for i, h := range hits {
		b.WriteString("\n")
		fmt.Fprintf(&b, "%d. %s %s [%s]\n", i+1, h.Kind, h.Signature, h.Repo)
		fmt.Fprintf(&b, "   Package: %s%s\n", h.PackageName, languageSuffix(h.Language))
		fmt.Fprintf(&b, "   File: %s:%d-%d\n", h.Evidence.FilePath, h.Evidence.LineStart, h.Evidence.LineEnd)
		fmt.Fprintf(&b, "   Score: %.2f\n", h.Score)
		if h.DocComment != "" {
			fmt.Fprintf(&b, "   Doc: %s\n", truncateDoc(h.DocComment))
		}
	}
	return b.String()
}

// searchCode runs a natural-language or identifier query in this member.
func (m *member) searchCode(ctx context.Context, a searchCodeArgs) (SearchCodePayload, string, error) {
	qr, err := m.router.Query(ctx, a.query, a.language, a.topK)
	if err != nil {
		return SearchCodePayload{}, "", fmt.Errorf("search_code: query failed: %w", err)
	}

	results := qr.Results
	if a.pkgFilter != "" {
		filtered := results[:0]
		for _, r := range results {
			if r.PackageName == a.pkgFilter {
				filtered = append(filtered, r)
			}
		}
		results = filtered
	}

	payload := SearchCodePayload{
		Query:     a.query,
		QueryType: string(qr.QueryType),
		Language:  a.language,
		Total:     len(results),
	}
	payload.Hits = make([]SymbolHit, 0, len(results))
	for _, r := range results {
		h := toSymbolHit(m.slug, r)
		payload.Hits = append(payload.Hits, h)
		payload.rows = append(payload.rows, codeRow{hit: h, sourceType: r.SourceType, source: r.Source})
	}
	for _, w := range qr.Warnings {
		payload.warnings = append(payload.warnings, m.slug+": "+w)
	}
	payload.Degradation = degradationOf(payload.warnings)

	// The Workspace re-renders the merged rows and adds surfaced knowledge
	// once, from each hit's own member.
	return payload, renderSearchCode(payload), nil
}

// degradationOf builds search_code's degradation block from member-prefixed
// warnings.
func degradationOf(warnings []string) Degradation {
	if len(warnings) == 0 {
		return Degradation{}
	}
	return Degradation{Degraded: true, Reason: strings.Join(warnings, "; "), Fallback: "lexical-only"}
}

// renderSearchCode is search_code's text output, without surfaced knowledge.
func renderSearchCode(p SearchCodePayload) string {
	var b strings.Builder
	for _, w := range p.warnings {
		fmt.Fprintf(&b, "warning: %s\n", w)
	}
	if len(p.rows) == 0 {
		fmt.Fprintf(&b, "No results found for query %q.\n", p.Query)
		return b.String()
	}
	fmt.Fprintf(&b, "Found %d result(s) for %q (query type: %s):\n", len(p.rows), p.Query, p.QueryType)
	for i, r := range p.rows {
		h := r.hit
		b.WriteString("\n")
		fmt.Fprintf(&b, "%d. [%s] %s %s (score: %.2f, source: %s) [%s]\n", i+1, r.sourceType, h.Kind, h.Signature, h.Score, r.source, h.Repo)
		fmt.Fprintf(&b, "   Package: %s%s\n", h.PackageName, languageSuffix(h.Language))
		fmt.Fprintf(&b, "   File: %s:%d-%d\n", h.Evidence.FilePath, h.Evidence.LineStart, h.Evidence.LineEnd)
		if h.DocComment != "" {
			fmt.Fprintf(&b, "   Doc: %s\n", truncateDoc(h.DocComment))
		}
	}
	return b.String()
}

// surfaceKnowledgeForRows returns knowledge anchored to the packages of the
// first five rows, each looked up in the row's own member.
func surfaceKnowledgeForRows(ctx context.Context, rows []codeRow, memberOf func(repo string) *member) string {
	type key struct{ repo, pkg string }
	seen := map[key]struct{}{}
	var keys []key
	for i, r := range rows {
		if i >= 5 {
			break
		}
		if r.hit.PackageName == "" {
			continue
		}
		k := key{r.hit.Repo, r.hit.PackageName}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	}
	var b strings.Builder
	for _, k := range keys {
		m := memberOf(k.repo)
		if m == nil || m.db == nil {
			continue
		}
		if extra := m.surfaceKnowledgeForPackage(ctx, k.pkg); extra != "" {
			b.WriteString(extra)
		}
	}
	return b.String()
}

// symbolContext returns a symbol's relationships in this member.
func (m *member) symbolContext(ctx context.Context, a symbolContextArgs) (SymbolContextPayload, string, error) {
	query := a.name
	if a.scip != "" {
		query = a.scip
	}
	results, err := retrieval.ResolveSymbol(ctx, m.db, retrieval.SymbolRef{Name: a.name, FilePath: a.filePath, Scip: a.scip})
	if err != nil {
		return SymbolContextPayload{}, "", fmt.Errorf("get_symbol_context: symbol lookup failed: %w", err)
	}
	if len(results) == 0 {
		return SymbolContextPayload{Repo: m.slug, Query: query, NotFound: true},
			fmt.Sprintf("No symbol found matching %q.", query), nil
	}
	if len(results) > 1 {
		candidates, total := symbolCandidates(m.slug, results)
		return SymbolContextPayload{Repo: m.slug, Query: query, Ambiguous: true, Candidates: candidates, CandidateCount: total},
			ambiguousText(query, candidates, total), nil
	}

	target := results[0]

	payload := SymbolContextPayload{Repo: m.slug, Query: query, Target: toSymbolHit(m.slug, target)}

	var b strings.Builder
	fmt.Fprintf(&b, "Symbol: %s %s\n", target.Kind, formatSignature(target))
	fmt.Fprintf(&b, "Package: %s%s\n", target.PackageName, languageSuffix(target.Language))
	fmt.Fprintf(&b, "File: %s:%d-%d\n", target.FilePath, target.LineStart, target.LineEnd)
	if target.DocComment != "" {
		fmt.Fprintf(&b, "Doc: %s\n", truncateDoc(target.DocComment))
	}

	if target.ScipSymbol != "" {
		fmt.Fprintf(&b, "SCIP: %s\n", target.ScipSymbol)
	}

	// Only C# and Python calls dispatch; the other members are asked once a
	// call needs them.
	join := a.join(ctx, m)
	dispatches := target.SymbolID > 0 && (target.Language == "python" || target.Language == "csharp")
	callers, err := join.walk(target, true)
	if err != nil {
		slog.Warn("get_symbol_context: callers lookup failed", "member", m.slug, "error", err)
	}
	callees, err := join.walk(target, false)
	if err != nil {
		slog.Warn("get_symbol_context: callees lookup failed", "member", m.slug, "error", err)
	}
	payload.Callers, payload.Callees = callers.hits, callees.hits
	writeCallHits(&b, "Callers", m.slug, callers.hits)
	writeCallHits(&b, "Callees", m.slug, callees.hits)
	payload.DispatchOverCap = joinOverCap(callers.over, callees.over)
	for _, o := range payload.DispatchOverCap {
		fmt.Fprintf(&b, "\n%s has %d implementations; none listed\n", o.Through, o.Implementations)
	}

	// Hierarchy for any type kind (US3): implementors (incoming implements),
	// bases (outgoing inherits + implements) and derived (incoming inherits).
	// A C#/Python hierarchy edge always joins two types, so their callables skip it.
	if !dispatches || !(target.Kind == "method" || target.Kind == "func" || target.Kind == "constructor") {
		if implementors, err := retrieval.GetImplementors(ctx, m.db, target.SymbolID); err == nil && len(implementors) > 0 {
			b.WriteString("\nImplementors:\n")
			for _, impl := range implementors {
				payload.Implementors = append(payload.Implementors, toSymbolHit(m.slug, impl))
				fmt.Fprintf(&b, "  - %s %s (%s:%d)\n", impl.Kind, impl.SymbolName, impl.FilePath, impl.LineStart)
			}
		}

		if bases, err := retrieval.GetBases(ctx, m.db, target.SymbolID); err == nil && len(bases) > 0 {
			b.WriteString("\nBases:\n")
			for _, base := range bases {
				payload.Bases = append(payload.Bases, toSymbolHit(m.slug, base))
				fmt.Fprintf(&b, "  - %s %s [%s] (%s:%d)\n", base.Kind, base.SymbolName, base.Relationship, base.FilePath, base.LineStart)
			}
		}

		if derived, err := retrieval.GetDerived(ctx, m.db, target.SymbolID); err == nil && len(derived) > 0 {
			b.WriteString("\nDerived:\n")
			for _, d := range derived {
				payload.Derived = append(payload.Derived, toSymbolHit(m.slug, d))
				fmt.Fprintf(&b, "  - %s %s (%s:%d)\n", d.Kind, d.SymbolName, d.FilePath, d.LineStart)
			}
		}
	}

	lines, err := m.db.DataAccessBySource(ctx, target.SymbolID)
	if err != nil {
		slog.Warn("get_symbol_context: data access lookup failed", "member", m.slug, "error", err)
	}
	var linked []datalink.Linked
	if dispatches {
		if linked, err = join.links(target.SymbolID, target.LineStart); err != nil {
			slog.Warn("get_symbol_context: cross-project data links failed", "member", m.slug, "error", err)
			linked = nil
		}
	}
	// A mapped table goes by its joined kind and name (spec 013).
	lines, err = symbolTableLines(lines, func() ([]storage.DataNodeRow, error) {
		return m.db.DataNodes(ctx, storage.DataNodeFilter{})
	})
	if err != nil {
		slog.Warn("get_symbol_context: table lookup failed", "member", m.slug, "error", err)
	}
	linkSkipped := uniqueSkipped(join.skippedMembers())
	if len(lines) > 0 || len(linked) > 0 || len(linkSkipped) > 0 {
		values := catalogValues{}
		skipped := linkSkipped
		needValues := false
		for _, l := range lines {
			needValues = needValues || l.Node.Catalog != ""
		}
		for _, l := range linked {
			needValues = needValues || l.Node.Catalog != ""
		}
		if needValues && a.values != nil {
			var more []SkippedMember
			values, more = a.values(ctx)
			skipped = append(skipped, more...)
		}
		payload.DataAccess = buildSymbolDataHits(lines, linked, values)
		if len(payload.DataAccess) > 0 {
			b.WriteString(dataAccessText(payload.DataAccess))
		}
		if len(skipped) > 0 {
			// Unmapped catalog accesses may only be unread values: say so.
			payload.Scope = &ScopeReport{Requested: m.slug, Members: []string{m.slug}, Counts: map[string]int{m.slug: 1}, Skipped: skipped}
			b.WriteString(scopeNote(payload.Scope))
		}
	}

	payload.ReindexNeeded = join.reindexNeeded()
	b.WriteString(reindexNote(payload.ReindexNeeded))

	if a.http != nil && target.ScipSymbol != "" {
		if h := a.http(ctx, m.slug, target.ScipSymbol); h != nil {
			payload.HTTP = h
			b.WriteString(renderSymbolHTTP(h))
		}
	}

	if target.SymbolID > 0 {
		if extra := m.surfaceKnowledgeForSymbol(ctx, target.SymbolID); extra != "" {
			b.WriteString(extra)
		}
	}

	if wc := worstClass(payload.Callers, payload.Callees, payload.Implementors, payload.Bases, payload.Derived); wc != "" {
		payload.Trust = &Trust{WorstClass: wc}
		fmt.Fprintf(&b, "\nTrust: worst edge class is %q.\n", wc)
	}

	return payload, b.String(), nil
}

// writeCallHits lists callers or callees; a hit in another member names it.
func writeCallHits(b *strings.Builder, title, home string, hits []SymbolHit) {
	if len(hits) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s:\n", title)
	for _, h := range hits {
		fmt.Fprintf(b, "  - %s %s (%s:%d)", h.Kind, h.Name, h.Evidence.FilePath, h.Evidence.LineStart)
		if h.Repo != home {
			fmt.Fprintf(b, " [%s]", h.Repo)
		}
		if h.Dispatch != nil {
			b.WriteString(throughText(h.Dispatch.Through))
			if h.ConfidenceClass == "ambiguous" {
				b.WriteString(" ambiguous")
			}
		}
		b.WriteString("\n")
	}
}

// uniqueSkipped keeps each member's first reason.
func uniqueSkipped(list []SkippedMember) []SkippedMember {
	var s skipList
	for _, m := range list {
		s.add(m.Repo, m.Reason)
	}
	return s.list
}

// packageResult is one member's get_package_summary answer. found is false
// when the member has no such package (no resolved name, no summary and no
// exported symbols).
type packageResult struct {
	summary PackageSummary
	found   bool
}

// packageSummary summarizes a package in this member.
func (m *member) packageSummary(ctx context.Context, a packageSummaryArgs) (packageResult, string, error) {
	pkgName, lang := a.packageName, a.language

	// Resolve aliases within the language filter: exact match first, then
	// the last segment ("core/supplierfunding" → Go "supplierfunding",
	// "reports.util" → C#/Python "util"). Treat resolver errors as real
	// failures, not "not found".
	resolved, err := m.db.ResolvePackageName(ctx, lang, pkgName)
	if err != nil {
		return packageResult{}, "", fmt.Errorf("get_package_summary: failed to resolve package: %w", err)
	}
	if resolved != "" && resolved != pkgName {
		pkgName = resolved
	}

	payload := PackageSummary{Repo: m.slug, PackageName: pkgName, Language: lang}

	var b strings.Builder
	fmt.Fprintf(&b, "Package: %s%s [%s]\n", pkgName, languageSuffix(lang), m.slug)

	// Get LLM summary.
	summary, err := m.db.GetSummaryByPackage(ctx, lang, pkgName)
	if err != nil {
		return packageResult{}, "", fmt.Errorf("get_package_summary: failed to get summary: %w", err)
	}
	if summary != nil {
		payload.Summary = summary.SummaryText
		payload.ModelVersion = summary.ModelVersion
		payload.GeneratedAt = summary.GeneratedAt.Format(time.RFC3339)
		age := time.Since(summary.GeneratedAt)
		payload.AgeMinutes = age.Minutes()
		if age > 7*24*time.Hour {
			payload.Stale = true
		}
		fmt.Fprintf(&b, "\nSummary:\n%s\n", summary.SummaryText)
	} else {
		b.WriteString("\nNo LLM summary available for this package.\n")
	}

	// Get exported symbols. Filter and cap in SQL so the cap cannot hide
	// exports behind unexported names.
	const exportedLimit = 500
	symbols, err := m.db.GetExportedSymbolsByPackageLimited(ctx, lang, pkgName, exportedLimit)
	if err != nil {
		return packageResult{}, "", fmt.Errorf("get_package_summary: failed to get symbols: %w", err)
	}

	if len(symbols) > 0 {
		totalExported, err := m.db.CountSymbolsByPackage(ctx, lang, pkgName)
		if err != nil {
			return packageResult{}, "", fmt.Errorf("get_package_summary: failed to count symbols: %w", err)
		}
		truncated := totalExported > len(symbols)
		if truncated {
			fmt.Fprintf(&b, "\nExported symbols (showing %d of %d, truncated):\n", len(symbols), totalExported)
		} else {
			b.WriteString("\nExported symbols:\n")
		}
		for _, sym := range symbols {
			sig := sym.Signature
			if sig == "" {
				sig = sym.Name
			}
			payload.ExportedSymbols = append(payload.ExportedSymbols, sig)
			fmt.Fprintf(&b, "  - %s %s\n", sym.Kind, sig)
		}
	} else {
		b.WriteString("\nNo exported symbols found in this package.\n")
	}

	if pkgName != "" {
		if extra := m.surfaceKnowledgeForPackage(ctx, pkgName); extra != "" {
			b.WriteString(extra)
		}
	}

	found := resolved != "" || summary != nil || len(symbols) > 0
	return packageResult{summary: payload, found: found}, b.String(), nil
}

// renderProviders appends a human-readable "Providers:" block to b.
// The summarizer's "disabled" state is rendered as the canonical line
// `summarization: disabled` so agents and operators see a stable
// phrase when the feature is intentionally off in config.
func renderProviders(b *strings.Builder, providers []ProviderHealth) {
	b.WriteString("\nProviders:\n")
	for _, p := range providers {
		switch {
		case p.Role == "summarizer" && p.State == "disabled":
			b.WriteString("  summarization: disabled")
		case p.Provider == "":
			fmt.Fprintf(b, "  %s: %s", p.Role, p.State)
		default:
			fmt.Fprintf(b, "  %s (%s): %s", p.Role, p.Provider, p.State)
		}
		if p.Error != "" {
			fmt.Fprintf(b, " (%s)", p.Error)
		}
		b.WriteString("\n")
	}
}

// renderLanguages appends a "Languages:" block to b, one line per language,
// Go first, then by name.
func renderLanguages(b *strings.Builder, langs map[string]LanguageStatus) {
	names := make([]string, 0, len(langs))
	for lang := range langs {
		names = append(names, lang)
	}
	sort.Slice(names, func(i, j int) bool {
		if (names[i] == "go") != (names[j] == "go") {
			return names[i] == "go"
		}
		return names[i] < names[j]
	})
	b.WriteString("\nLanguages:\n")
	for _, lang := range names {
		ls := langs[lang]
		fmt.Fprintf(b, "  %s: status=%s files=%d symbols=%d edges=%d", lang, ls.Status, ls.Files, ls.Symbols, ls.Edges)
		if ls.DroppedEdges > 0 {
			fmt.Fprintf(b, " dropped_edges=%d", ls.DroppedEdges)
		}
		if ls.Reason != "" {
			fmt.Fprintf(b, " (%s)", ls.Reason)
		}
		b.WriteString("\n")
	}
}

// languageSuffix renders " (language)" for text output, or "" when unknown.
func languageSuffix(lang string) string {
	if lang == "" {
		return ""
	}
	return " (" + lang + ")"
}

// changeHistory returns the commits that changed a file or symbol in this
// member.
func (m *member) changeHistory(ctx context.Context, a changeHistoryArgs) (ChangeHistoryPayload, string, error) {
	name, limit := a.name, a.limit
	query := name
	if a.scip != "" {
		query = a.scip
	}

	// Try to find as a file path first, unless an exact symbol id was given.
	var file *storage.FileRecord
	if a.scip == "" {
		var err error
		file, err = m.db.GetFileByPath(ctx, name)
		if err != nil {
			return ChangeHistoryPayload{}, "", fmt.Errorf("get_change_history: file lookup failed: %w", err)
		}
	}

	if file != nil {
		// Found as file — get file history from DB.
		records, err := m.db.GetFileHistory(ctx, file.ID, limit)
		if err != nil {
			return ChangeHistoryPayload{}, "", fmt.Errorf("get_change_history: failed to get file history: %w", err)
		}

		payload := ChangeHistoryPayload{Repo: m.slug, Target: name, TargetKind: "file"}
		payload.Records = make([]ChangeRecord, 0, len(records))
		var b strings.Builder
		if len(records) == 0 {
			fmt.Fprintf(&b, "No change history found for %s. Run 'lens index-history --repo %s' to index git history.", name, m.slug)
			return payload, b.String(), nil
		}

		fmt.Fprintf(&b, "Change history for %s:\n\n", name)
		for i, r := range records {
			date := r.CommittedAt.Format("2006-01-02")
			shortHash := r.CommitHash
			if len(shortHash) > 7 {
				shortHash = shortHash[:7]
			}
			payload.Records = append(payload.Records, ChangeRecord{
				Hash:       r.CommitHash,
				ShortHash:  shortHash,
				Author:     r.Author,
				Date:       date,
				ChangeType: r.ChangeType,
			})
			fmt.Fprintf(&b, "%d. %s (%s) by %s — %s\n", i+1, shortHash, date, r.Author, r.ChangeType)
		}
		return payload, b.String(), nil
	}

	// Not found as file — try as symbol.
	results, err := retrieval.ResolveSymbol(ctx, m.db, retrieval.SymbolRef{Name: name, FilePath: a.filePath, Scip: a.scip})
	if err != nil {
		return ChangeHistoryPayload{}, "", fmt.Errorf("get_change_history: symbol lookup failed: %w", err)
	}
	if len(results) == 0 {
		return ChangeHistoryPayload{Repo: m.slug, Target: query, NotFound: true, Records: []ChangeRecord{}},
			fmt.Sprintf("No file or symbol found matching %q.", query), nil
	}
	if len(results) > 1 {
		candidates, total := symbolCandidates(m.slug, results)
		return ChangeHistoryPayload{Repo: m.slug, Target: query, Ambiguous: true, Candidates: candidates, CandidateCount: total, Records: []ChangeRecord{}},
			ambiguousText(query, candidates, total), nil
	}

	target := results[0]

	// If repoPath is configured, use git-based symbol evolution.
	if m.repoPath != "" {
		changes, err := history.GetSymbolEvolution(m.repoPath, target.FilePath, target.SymbolName, target.LineStart, target.LineEnd, limit)
		if err != nil {
			return ChangeHistoryPayload{}, "", fmt.Errorf("get_change_history: git history failed: %w", err)
		}

		evidence := &EvidenceSpan{FilePath: target.FilePath, LineStart: target.LineStart, LineEnd: target.LineEnd}
		payload := ChangeHistoryPayload{Repo: m.slug, Target: target.SymbolName, TargetKind: "symbol", Evidence: evidence}
		payload.Records = make([]ChangeRecord, 0, len(changes))

		var b strings.Builder
		if len(changes) == 0 {
			fmt.Fprintf(&b, "No change history found for symbol %q in %s.", target.SymbolName, target.FilePath)
			return payload, b.String(), nil
		}

		fmt.Fprintf(&b, "Change history for symbol %s (%s:%d-%d):\n\n", target.SymbolName, target.FilePath, target.LineStart, target.LineEnd)
		for i, c := range changes {
			shortHash := c.Hash
			if len(shortHash) > 7 {
				shortHash = shortHash[:7]
			}
			date := time.Unix(c.Timestamp, 0).Format("2006-01-02")
			subject := firstLine(c.Message)
			payload.Records = append(payload.Records, ChangeRecord{
				Hash:      c.Hash,
				ShortHash: shortHash,
				Author:    c.Author,
				Date:      date,
				Subject:   subject,
			})
			fmt.Fprintf(&b, "%d. %s (%s) by %s — %s\n", i+1, shortHash, date, c.Author, c.Message)
			if c.DiffSnippet != "" {
				snippet := truncateDiff(c.DiffSnippet, 500)
				for _, line := range strings.Split(snippet, "\n") {
					fmt.Fprintf(&b, "   %s\n", line)
				}
				b.WriteString("\n")
			}
		}
		return payload, b.String(), nil
	}

	// Fallback: use DB-based symbol history.
	records, err := m.db.GetSymbolHistory(ctx, target.SymbolID, limit)
	if err != nil {
		return ChangeHistoryPayload{}, "", fmt.Errorf("get_change_history: failed to get symbol history: %w", err)
	}

	evidence := &EvidenceSpan{FilePath: target.FilePath, LineStart: target.LineStart, LineEnd: target.LineEnd}
	payload := ChangeHistoryPayload{Repo: m.slug, Target: target.SymbolName, TargetKind: "symbol", Evidence: evidence}
	payload.Records = make([]ChangeRecord, 0, len(records))

	if len(records) == 0 {
		if m.repoPath == "" {
			return payload, fmt.Sprintf("Symbol-level change history needs the repository path of member %q, which this server does not have. Check the member's path in configs/workspaces.yaml, run `lens workspace sync`, then restart lens-mcp. (File-level history via get_change_history on a file path works without it.)", m.slug), nil
		}
		// Defensive: unreachable today (symbol_history is not populated); retained for when a future indexer stage writes to it.
		return payload, fmt.Sprintf("No change history found for symbol %q in %s.", target.SymbolName, target.FilePath), nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Change history for symbol %s (%s:%d-%d):\n\n", target.SymbolName, target.FilePath, target.LineStart, target.LineEnd)
	for i, r := range records {
		date := r.CommittedAt.Format("2006-01-02")
		shortHash := r.CommitHash
		if len(shortHash) > 7 {
			shortHash = shortHash[:7]
		}
		payload.Records = append(payload.Records, ChangeRecord{
			Hash:       r.CommitHash,
			ShortHash:  shortHash,
			Author:     r.Author,
			Date:       date,
			ChangeType: r.ChangeType,
		})
		fmt.Fprintf(&b, "%d. %s (%s) by %s — %s\n", i+1, shortHash, date, r.Author, r.ChangeType)
		if r.DiffSnippet != nil && *r.DiffSnippet != "" {
			snippet := truncateDiff(*r.DiffSnippet, 500)
			for _, line := range strings.Split(snippet, "\n") {
				fmt.Fprintf(&b, "   %s\n", line)
			}
			b.WriteString("\n")
		}
	}
	return payload, b.String(), nil
}

// coupling returns the files that change together with a file in this
// member.
func (m *member) coupling(ctx context.Context, a couplingArgs) (CouplingPayload, string, error) {
	name, minStrength := a.name, a.minStrength
	file, err := m.db.GetFileByPath(ctx, name)
	if err != nil {
		return CouplingPayload{}, "", fmt.Errorf("get_coupling: file lookup failed: %w", err)
	}
	if file == nil {
		return CouplingPayload{Repo: m.slug, Target: name, NotFound: true, MinStrength: float64(minStrength), Coupled: []CouplingEntry{}},
			fmt.Sprintf("No file found matching %q. Provide the exact indexed file path.", name), nil
	}

	couplings, err := m.db.GetCouplingEdges(ctx, file.ID, minStrength)
	if err != nil {
		return CouplingPayload{}, "", fmt.Errorf("get_coupling: failed to get coupling edges: %w", err)
	}

	payload := CouplingPayload{Repo: m.slug, Target: name, MinStrength: float64(minStrength)}
	payload.Coupled = make([]CouplingEntry, 0, len(couplings))
	var edgeClasses []string
	for _, c := range couplings {
		payload.Coupled = append(payload.Coupled, CouplingEntry{
			FilePath:        c.FilePath,
			Strength:        float64(c.Strength),
			Provenance:      c.Provenance,
			ConfidenceClass: c.ConfidenceClass,
		})
		edgeClasses = append(edgeClasses, c.ConfidenceClass)
	}
	if wc := worstClassOf(edgeClasses); wc != "" {
		payload.Trust = &Trust{WorstClass: wc}
	}

	var b strings.Builder
	if len(couplings) == 0 {
		fmt.Fprintf(&b, "No co-change coupling found for %s (min strength: %.1f). Run 'lens index-history --repo %s' to build coupling data.", name, minStrength, m.slug)
		return payload, b.String(), nil
	}

	fmt.Fprintf(&b, "Co-change coupling for %s:\n", name)
	var strong, notable []string
	for _, c := range couplings {
		line := fmt.Sprintf("  - %s (strength: %.2f)", c.FilePath, c.Strength)
		if c.Strength >= 0.5 {
			strong = append(strong, line)
		} else {
			notable = append(notable, line)
		}
	}
	if len(strong) > 0 {
		b.WriteString("\nStrong coupling (>= 0.5):\n")
		for _, line := range strong {
			b.WriteString(line)
			b.WriteString("\n")
		}
	}
	if len(notable) > 0 {
		fmt.Fprintf(&b, "\nNotable coupling (>= %.1f):\n", minStrength)
		for _, line := range notable {
			b.WriteString(line)
			b.WriteString("\n")
		}
	}

	return payload, b.String(), nil
}

// firstLine returns the first line of s, trimmed. Returns "" if s is
// empty. Used to extract a commit subject from a multi-line message.
func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return strings.TrimSpace(s)
}

// truncateDiff truncates a diff snippet to maxLen bytes, cutting at the last
// newline before the limit.
func truncateDiff(diff string, maxLen int) string {
	if len(diff) <= maxLen {
		return diff
	}
	truncated := diff[:maxLen]
	if idx := strings.LastIndex(truncated, "\n"); idx > 0 {
		truncated = truncated[:idx]
	}
	return truncated + "\n   ..."
}

// formatSignature formats a SearchResult's display name. If a signature exists
// it is used; otherwise the symbol name is returned.
func formatSignature(r retrieval.SearchResult) string {
	if r.Signature != "" {
		return r.Signature
	}
	return r.SymbolName
}

// truncateDoc returns the first sentence or up to 120 characters of a doc
// comment, whichever is shorter.
func truncateDoc(doc string) string {
	doc = strings.TrimSpace(doc)
	if idx := strings.Index(doc, "\n"); idx > 0 {
		doc = doc[:idx]
	}
	if len(doc) > 120 {
		doc = doc[:117] + "..."
	}
	return doc
}

// maxSymbolCandidates caps the candidates an ambiguous answer lists.
const maxSymbolCandidates = 20

// symbolCandidates converts resolved definitions into at most
// maxSymbolCandidates hits and returns the true total.
func symbolCandidates(repo string, results []retrieval.SearchResult) ([]SymbolHit, int) {
	total := len(results)
	if len(results) > maxSymbolCandidates {
		results = results[:maxSymbolCandidates]
	}
	hits := make([]SymbolHit, 0, len(results))
	for _, r := range results {
		hits = append(hits, toSymbolHit(repo, r))
	}
	return hits, total
}

// sameScip reports whether every candidate carries one and the same
// scip_symbol, which then cannot tell them apart (several Go "func init" in
// one package).
func sameScip(c []SymbolHit) bool {
	for _, h := range c {
		if h.ScipSymbol == "" || h.ScipSymbol != c[0].ScipSymbol {
			return false
		}
	}
	return len(c) > 1
}

// ambiguousText renders an ambiguous answer: one line per candidate, then
// how to pick one.
func ambiguousText(query string, candidates []SymbolHit, total int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%q matches %d symbols; none was chosen.\n", query, total)
	for _, c := range candidates {
		fmt.Fprintf(&b, "  %s  %s  %s:%d\n", c.ScipSymbol, c.Kind, c.Evidence.FilePath, c.Evidence.LineStart)
	}
	if total > len(candidates) {
		fmt.Fprintf(&b, "  ... and %d more\n", total-len(candidates))
	}
	if sameScip(candidates) {
		b.WriteString("These definitions share one scip_symbol; call again with file_path (repo-relative, from the list above) to pick one.")
	} else {
		b.WriteString("Call again with scip_symbol set to one of the ids above (and repo, from a workspace endpoint), or narrow with file_path or Receiver.Name.")
	}
	return b.String()
}
