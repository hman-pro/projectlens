package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hman-pro/projectlens/internal/history"
	"github.com/hman-pro/projectlens/internal/retrieval"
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
	symbolContextArgs  struct{ name, filePath string }
	packageSummaryArgs struct{ packageName, language string }
	tableContextArgs   struct{ tableName string }
	changeHistoryArgs  struct {
		name  string
		limit int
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
	name, filePath := a.name, a.filePath
	results, err := retrieval.LexicalSearch(ctx, m.db, name, "", 10)
	if err != nil {
		return SymbolContextPayload{}, "", fmt.Errorf("get_symbol_context: symbol lookup failed: %w", err)
	}
	if len(results) == 0 {
		return SymbolContextPayload{Repo: m.slug, Query: name, NotFound: true},
			fmt.Sprintf("No symbol found matching %q.", name), nil
	}

	target := results[0]
	if filePath != "" {
		for _, r := range results {
			if r.FilePath == filePath {
				target = r
				break
			}
		}
	}

	payload := SymbolContextPayload{Repo: m.slug, Query: name, Target: toSymbolHit(m.slug, target)}

	var b strings.Builder
	fmt.Fprintf(&b, "Symbol: %s %s\n", target.Kind, formatSignature(target))
	fmt.Fprintf(&b, "Package: %s%s\n", target.PackageName, languageSuffix(target.Language))
	fmt.Fprintf(&b, "File: %s:%d-%d\n", target.FilePath, target.LineStart, target.LineEnd)
	if target.DocComment != "" {
		fmt.Fprintf(&b, "Doc: %s\n", truncateDoc(target.DocComment))
	}

	symRecords, _ := m.db.GetSymbolByName(ctx, target.Language, target.SymbolName)
	for _, sr := range symRecords {
		if sr.ID == target.SymbolID {
			if sr.ScipSymbol != nil {
				payload.ScipSymbol = *sr.ScipSymbol
				fmt.Fprintf(&b, "SCIP: %s\n", *sr.ScipSymbol)
			}
			break
		}
	}

	if callers, err := retrieval.GetCallers(ctx, m.db, target.SymbolID, 2); err == nil && len(callers) > 0 {
		b.WriteString("\nCallers:\n")
		for _, c := range callers {
			payload.Callers = append(payload.Callers, toSymbolHit(m.slug, c))
			fmt.Fprintf(&b, "  - %s %s (%s:%d)\n", c.Kind, c.SymbolName, c.FilePath, c.LineStart)
		}
	}

	if callees, err := retrieval.GetCallees(ctx, m.db, target.SymbolID, 2); err == nil && len(callees) > 0 {
		b.WriteString("\nCallees:\n")
		for _, c := range callees {
			payload.Callees = append(payload.Callees, toSymbolHit(m.slug, c))
			fmt.Fprintf(&b, "  - %s %s (%s:%d)\n", c.Kind, c.SymbolName, c.FilePath, c.LineStart)
		}
	}

	// Hierarchy for any type kind (US3): implementors (incoming implements),
	// bases (outgoing inherits + implements) and derived (incoming inherits).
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

// tableContext returns a table's schema and code references in this member.
func (m *member) tableContext(ctx context.Context, a tableContextArgs) (TableContextPayload, string, error) {
	tableName := a.tableName
	table, err := m.db.GetDatastoreTableByName(ctx, tableName, "postgres")
	if err != nil {
		return TableContextPayload{}, "", fmt.Errorf("get_table_context: lookup failed: %w", err)
	}
	if table == nil {
		tables, _ := m.db.ListDatastoreTables(ctx)
		for _, t := range tables {
			if strings.HasSuffix(t.Name, "."+tableName) || t.Name == tableName {
				table = &t
				break
			}
		}
	}
	if table == nil {
		return TableContextPayload{Repo: m.slug, TableName: tableName, NotFound: true},
			fmt.Sprintf("No table found matching %q. Run 'lens index-datastore' to index database schemas.", tableName), nil
	}

	payload := TableContextPayload{Repo: m.slug, TableName: table.Name, Engine: table.Engine}

	var b strings.Builder
	fmt.Fprintf(&b, "Table: %s\n", table.Name)
	fmt.Fprintf(&b, "Engine: %s\n", table.Engine)

	if table.Columns != nil {
		b.WriteString("\nColumns:\n")
		var columns []TableColumn
		if err := json.Unmarshal(table.Columns, &columns); err == nil {
			payload.Columns = columns
			for _, col := range columns {
				attrs := col.Type
				if col.IsPrimaryKey {
					attrs += " PRIMARY KEY"
				}
				if !col.IsNullable {
					attrs += " NOT NULL"
				}
				if col.Default != "" {
					attrs += " DEFAULT " + col.Default
				}
				if col.ForeignKey != "" {
					attrs += " → " + col.ForeignKey
				}
				fmt.Fprintf(&b, "  - %s %s\n", col.Name, attrs)
			}
		}
	}

	readEdges, _ := m.db.GetEdgesTargetingDatastoreTable(ctx, table.ID, "reads_table")
	writeEdges, _ := m.db.GetEdgesTargetingDatastoreTable(ctx, table.ID, "writes_table")

	var edgeClasses []string
	if len(readEdges) > 0 {
		b.WriteString("\nRead by:\n")
		for _, e := range readEdges {
			payload.ReadBy = append(payload.ReadBy, TableEdgeHit{
				Kind:            e.SymbolKind,
				Name:            e.SymbolName,
				Evidence:        EvidenceSpan{FilePath: e.FilePath, LineStart: e.LineStart, LineEnd: e.LineEnd},
				Provenance:      e.Provenance,
				ConfidenceClass: e.ConfidenceClass,
			})
			edgeClasses = append(edgeClasses, e.ConfidenceClass)
			fmt.Fprintf(&b, "  - %s %s (%s:%d)\n", e.SymbolKind, e.SymbolName, e.FilePath, e.LineStart)
		}
	}
	if len(writeEdges) > 0 {
		b.WriteString("\nWritten by:\n")
		for _, e := range writeEdges {
			payload.WrittenBy = append(payload.WrittenBy, TableEdgeHit{
				Kind:            e.SymbolKind,
				Name:            e.SymbolName,
				Evidence:        EvidenceSpan{FilePath: e.FilePath, LineStart: e.LineStart, LineEnd: e.LineEnd},
				Provenance:      e.Provenance,
				ConfidenceClass: e.ConfidenceClass,
			})
			edgeClasses = append(edgeClasses, e.ConfidenceClass)
			fmt.Fprintf(&b, "  - %s %s (%s:%d)\n", e.SymbolKind, e.SymbolName, e.FilePath, e.LineStart)
		}
	}
	if len(readEdges) == 0 && len(writeEdges) == 0 {
		b.WriteString("\nNo code references discovered. Run 'lens index-datastore' to scan for SQL usage.\n")
	}

	if wc := worstClassOf(edgeClasses); wc != "" {
		payload.Trust = &Trust{WorstClass: wc}
		fmt.Fprintf(&b, "\nTrust: worst edge class is %q.\n", wc)
	}

	return payload, b.String(), nil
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

// indexStatusPayload is the machine-parseable block agents can inspect
// without text-scraping. Fields here are stable; skill SKILL.md
// references them by name.
type indexStatusPayload struct {
	Repo          string                    `json:"repo,omitempty"`
	ProjectSlug   string                    `json:"project_slug,omitempty"`
	StorageSchema string                    `json:"storage_schema,omitempty"`
	Stages        map[string]StageFreshness `json:"stages"`
	Git           struct {
		Head  string `json:"head,omitempty"`
		Dirty bool   `json:"dirty"`
	} `json:"git"`
	Providers []ProviderHealth `json:"providers"`
	// Languages is the latest code run's per-language result
	// (metrics.languages); omitted when that run recorded none.
	Languages map[string]LanguageStatus `json:"languages,omitempty"`
}

// indexStatus reports this member's per-stage freshness, git HEAD/dirty
// state and provider health (the per-member payload).
func (m *member) indexStatus(ctx context.Context) (indexStatusPayload, string, error) {
	byStage, err := m.db.GetLatestRunsByStage(ctx)
	if err != nil {
		return indexStatusPayload{}, "", fmt.Errorf("index_status: failed to get latest runs by stage: %w", err)
	}

	payload := indexStatusPayload{
		Repo:          m.slug,
		ProjectSlug:   m.slug,
		StorageSchema: m.schema,
		Stages:        map[string]StageFreshness{},
		Providers:     m.probeProviders(ctx),
	}
	for stage, run := range byStage {
		st := StageFreshness{
			Stage:          stage,
			Status:         run.Status,
			CommitSHA:      run.CommitSHA,
			StartedAt:      run.StartedAt.Format(time.RFC3339),
			FilesProcessed: run.FilesProcessed,
		}
		if run.CompletedAt != nil {
			st.CompletedAt = run.CompletedAt.Format(time.RFC3339)
			st.AgeMinutes = time.Since(*run.CompletedAt).Minutes()
		}
		payload.Stages[stage] = st
	}
	if code, ok := byStage["code"]; ok {
		payload.Languages = languagesFromMetrics(code.Metrics)
	}

	payload.Git.Head, payload.Git.Dirty = m.gitHeadAndDirty(ctx)

	var b strings.Builder
	if m.slug != "" {
		fmt.Fprintf(&b, "repo: %s (storage_schema=%s)\n\n", m.slug, m.schema)
	}
	b.WriteString("ProjectLens Index Status\n")
	b.WriteString("=======================\n")
	if len(payload.Stages) == 0 {
		b.WriteString("No index runs found. Run 'lens bootstrap' to create the initial index.\n")
	} else {
		for _, stage := range []string{"code", "summarize", "embed", "history", "datastore"} {
			st, ok := payload.Stages[stage]
			if !ok {
				continue
			}
			fmt.Fprintf(&b, "[%s] status=%s", st.Stage, st.Status)
			if st.CompletedAt != "" {
				fmt.Fprintf(&b, " completed=%s age=%.0fm", st.CompletedAt, st.AgeMinutes)
			} else if st.StartedAt != "" {
				fmt.Fprintf(&b, " started=%s", st.StartedAt)
			}
			if st.FilesProcessed > 0 {
				fmt.Fprintf(&b, " files=%d", st.FilesProcessed)
			}
			b.WriteString("\n")
			if st.AgeMinutes > 24*60 && st.Status == "completed" {
				fmt.Fprintf(&b, "  WARNING: %s stage is %.0fh old — consider reindex.\n", stage, st.AgeMinutes/60)
			}
		}
	}

	if len(payload.Languages) > 0 {
		renderLanguages(&b, payload.Languages)
	}

	if payload.Git.Head != "" {
		fmt.Fprintf(&b, "Git HEAD: %s (dirty=%v)\n", payload.Git.Head, payload.Git.Dirty)
	}

	if len(payload.Providers) > 0 {
		renderProviders(&b, payload.Providers)
	}

	return payload, b.String(), nil
}

// languagesFromMetrics reads index_status.languages from a code run's
// metrics.languages (JSONB, so numbers are float64). Languages with zero
// files and malformed entries are dropped. Returns nil when nothing remains,
// so the payload omits the field.
func languagesFromMetrics(metrics map[string]any) map[string]LanguageStatus {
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

	// Try to find as a file path first.
	file, err := m.db.GetFileByPath(ctx, name)
	if err != nil {
		return ChangeHistoryPayload{}, "", fmt.Errorf("get_change_history: file lookup failed: %w", err)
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
			fmt.Fprintf(&b, "No change history found for %s. Run 'lens index-history' to index git history.", name)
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
	results, err := retrieval.LexicalSearch(ctx, m.db, name, "", 1)
	if err != nil {
		return ChangeHistoryPayload{}, "", fmt.Errorf("get_change_history: symbol lookup failed: %w", err)
	}
	if len(results) == 0 {
		return ChangeHistoryPayload{Repo: m.slug, Target: name, NotFound: true, Records: []ChangeRecord{}},
			fmt.Sprintf("No file or symbol found matching %q.", name), nil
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
			return payload, "Symbol-level change history requires repoPath configured on the MCP server. Set PROJECTLENS_REPO_PATH env or repo_path in configs/index.yaml, then restart. (File-level history via get_change_history on a file path works without it.)", nil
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
		fmt.Fprintf(&b, "No co-change coupling found for %s (min strength: %.1f). Run 'lens index-history' to build coupling data.", name, minStrength)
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
