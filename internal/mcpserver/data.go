package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/datalink"
	"github.com/hman-pro/projectlens/internal/storage"
)

// get_data_context (spec 003, contracts/mcp-tools.md): the member side
// matches data nodes by name, the workspace side maps catalog members to
// values across every member (research R6), merges the members' answers on
// (kind, database) and builds the payload.

const (
	// dataLineCap bounds the lines of one answer across every group.
	dataLineCap = 200
	// dataUnresolvedCap bounds the unresolved accesses listed.
	dataUnresolvedCap = 20
)

// dataQuery is one get_data_context call's matching arguments.
type dataQuery struct{ name, database, kind string }

// catalogKey names one catalog member.
type catalogKey struct{ catalog, member string }

// catalogValues maps catalog members to their values, read from every
// member; a member defined in several members may carry several values.
type catalogValues map[catalogKey][]string

// add records one member's catalog values.
func (cv catalogValues) add(values []storage.CatalogValue) {
	for _, v := range values {
		k := catalogKey{v.Catalog, v.Member}
		if !containsString(cv[k], v.Value) {
			cv[k] = append(cv[k], v.Value)
		}
	}
}

func containsString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// dataMatch is a node that matches the query, with the name it matched by
// (its table or stored name, or its catalog member's value).
type dataMatch struct {
	row    storage.DataNodeRow
	name   string
	suffix bool // a table matched by its ".<name>" suffix
	// model marks a match that stands for a model's table: a mapped table no
	// migration creates, or a joined one found only by the name its model
	// states.
	model bool
}

// memberDataAccess is one member's matched nodes, the access lines into
// them, and the access lines into catalog nodes no member has a value for.
type memberDataAccess struct {
	repo       string
	nodes      []dataMatch
	lines      []storage.DataAccessLine
	unresolved []storage.DataAccessLine
	// models are the classes that map the matched tables, and modelsMissing
	// says the member's model facts are missing or old (spec 013).
	models        []storage.MappedModelRow
	modelsMissing bool
}

// Provenances of the lines into a member's SQL tables.
const (
	ormProvenance        = "orm"
	sqlScannerProvenance = "sql_scanner"
)

// Origins of a datastore node that is a SQL table of its member's own
// database: created by a migration file, or mapped by a model class.
const (
	originMigration = "migration"
	originModel     = "model"
)

func isTable(origin string) bool { return origin == originMigration || origin == originModel }

// sqlKind is the kind of a mapped table that no migration creates.
const sqlKind = "sql"

// tableNode is one of a member's data nodes after the join of its mapped
// tables with its migration tables.
type tableNode struct {
	storage.DataNodeRow
	// mapped: a model maps the table, so kind "sql" finds it too.
	mapped bool
	// joined: a mapped table that is a migration table, under its kind and name.
	joined bool
	// modelName is a joined mapped table's own name when the migration's
	// differs.
	modelName string
}

// ofKind reports whether the node answers a call's kind filter ("" = any).
func (n tableNode) ofKind(kind string) bool {
	return kind == "" || n.Kind == kind || (n.mapped && kind == sqlKind)
}

// joinModelTables gives each of one member's mapped tables that a migration
// also creates that migration table's kind and name (spec 013 research R8).
// It is the one join of get_data_context, list_data_containers and
// get_symbol_context, and it runs at answer time, so the order the index
// stages ran in does not matter. rows are all of the member's nodes, of
// every kind; they keep their ids, origins and order.
//
// A mapped table is the migration table of equal name. Else it is the only
// migration table of that name without its schema, provided the migration
// tables and models together give that name at most one schema. Case
// matters.
func joinModelTables(rows []storage.DataNodeRow) []tableNode {
	out := make([]tableNode, len(rows))
	byName, byBare := map[string][]int{}, map[string][]int{}
	schemas := map[string]map[string]bool{} // bare name -> its names with a schema, either side's
	for i, r := range rows {
		out[i] = tableNode{DataNodeRow: r, mapped: r.Origin == originModel}
		if !isTable(r.Origin) {
			continue
		}
		bare, qualified := bareName(r.Name)
		if qualified {
			if schemas[bare] == nil {
				schemas[bare] = map[string]bool{}
			}
			schemas[bare][strings.TrimSuffix(r.Name, bare)] = true
		}
		if r.Origin == originMigration {
			byName[r.Name] = append(byName[r.Name], i)
			byBare[bare] = append(byBare[bare], i)
		}
	}
	for i, r := range rows {
		if r.Origin != originModel {
			continue
		}
		found := byName[r.Name]
		if len(found) == 0 {
			if bare, _ := bareName(r.Name); len(schemas[bare]) <= 1 {
				found = byBare[bare]
			}
		}
		if len(found) != 1 {
			continue
		}
		table := rows[found[0]]
		out[found[0]].mapped = true
		out[i].joined = true
		if table.Name != r.Name {
			out[i].modelName = r.Name
		}
		out[i].Kind, out[i].Name = table.Kind, table.Name
	}
	return out
}

// bareName is a table name without its schema, and whether it had one.
func bareName(name string) (string, bool) {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i+1:], true
	}
	return name, false
}

// listNodes are a member's nodes of a kind, its mapped tables joined.
func listNodes(rows []storage.DataNodeRow, kind string) []storage.DataNodeRow {
	var out []storage.DataNodeRow
	for _, n := range joinModelTables(rows) {
		if n.ofKind(kind) {
			out = append(out, n.DataNodeRow)
		}
	}
	return out
}

// joinedLines gives a member's lines into mapped tables the joined table's
// kind and name, and marks them; rows are all of the member's nodes. An orm
// line is into a model's table whatever rows says.
func joinedLines(lines []storage.DataAccessLine, rows []storage.DataNodeRow) []storage.DataAccessLine {
	tables := map[int64]tableNode{}
	for _, n := range joinModelTables(rows) {
		if n.mapped {
			tables[n.ID] = n
		}
	}
	for i := range lines {
		lines[i].Mapped = lines[i].Provenance == ormProvenance
		if n, ok := tables[lines[i].NodeID]; ok {
			lines[i].Node.Kind, lines[i].Node.Name, lines[i].Mapped = n.Kind, n.Name, true
		}
	}
	return lines
}

// modelFactsMissing reports whether the member holds Python or C# files
// and no current model tables: it was indexed before spec 013 or 014.
func (m *member) modelFactsMissing(ctx context.Context) (bool, error) {
	meta, _, err := m.db.ModelTablesMeta(ctx)
	if err != nil {
		return false, err
	}
	if meta.Current() {
		return false, nil
	}
	return m.db.HasFiles(ctx, classifier.LangCSharp, classifier.LangPython)
}

// matchDataNodes matches one member's data nodes, its mapped tables joined,
// against q. A code node matches by its stored name or by its catalog
// member's value; a table by its name or the name its model states, else (as
// get_table_context did) by the first schema-qualified name ending in
// ".<name>" (marked suffix: buildDataContext drops it when any member has an
// exact table). Catalog nodes without any value are returned as unresolved,
// whatever their database (contracts: of the answer's kind).
func matchDataNodes(q dataQuery, rows []storage.DataNodeRow, values catalogValues) (matches []dataMatch, unresolved map[int64]bool) {
	nodes := joinModelTables(rows)
	type table struct{ kind, name string }
	aliased := map[table]bool{} // joined tables a model names q.name
	for _, n := range nodes {
		if n.modelName == q.name {
			aliased[table{n.Kind, n.Name}] = true
		}
	}
	var suffix, modelSuffix []tableNode
	exactTable, exactModel := false, false
	unresolved = map[int64]bool{}
	for _, r := range nodes {
		if !r.ofKind(q.kind) {
			continue
		}
		if r.Catalog != "" {
			vals := values[catalogKey{r.Catalog, r.Member}]
			if len(vals) == 0 {
				unresolved[r.ID] = true
				continue
			}
			if containsString(vals, q.name) && (q.database == "" || r.Database == q.database) {
				matches = append(matches, dataMatch{row: r.DataNodeRow, name: q.name})
			}
			continue
		}
		if q.database != "" && r.Database != q.database {
			continue
		}
		model := r.Origin == originModel && !r.joined
		switch {
		case r.Name == q.name:
			matches = append(matches, dataMatch{row: r.DataNodeRow, name: r.Name, model: model})
			exactTable = exactTable || (isTable(r.Origin) && !model)
			exactModel = exactModel || model
		case isTable(r.Origin) && aliased[table{r.Kind, r.Name}]:
			matches = append(matches, dataMatch{row: r.DataNodeRow, name: r.Name, model: true})
			exactModel = true
		case isTable(r.Origin) && strings.HasSuffix(r.Name, "."+q.name):
			if model {
				modelSuffix = append(modelSuffix, r)
			} else {
				suffix = append(suffix, r)
			}
		}
	}
	// The first migration table of the suffix, with the model rows joined to it.
	if i := slices.IndexFunc(suffix, func(n tableNode) bool { return n.Origin == originMigration }); i >= 0 && !exactTable {
		for _, n := range suffix {
			if n.Kind == suffix[i].Kind && n.Name == suffix[i].Name {
				matches = append(matches, dataMatch{row: n.DataNodeRow, name: n.Name, suffix: true})
			}
		}
	}
	if !exactTable && !exactModel && len(modelSuffix) > 0 {
		m := modelSuffix[0]
		matches = append(matches, dataMatch{row: m.DataNodeRow, name: m.Name, suffix: true, model: true})
	}
	return matches, unresolved
}

// dataAccess matches this member's data nodes against q (matchDataNodes) and
// reads their access lines.
func (m *member) dataAccess(ctx context.Context, q dataQuery, values catalogValues) (memberDataAccess, error) {
	out := memberDataAccess{repo: m.slug}
	// Every kind: the join reads both sides before q.kind filters.
	rows, err := m.db.DataNodes(ctx, storage.DataNodeFilter{})
	if err != nil {
		return out, fmt.Errorf("get_data_context: %w", err)
	}
	nodes, unresolved := matchDataNodes(q, rows, values)
	out.nodes = nodes
	var mapped []int64
	for _, n := range out.nodes {
		if n.row.Origin == originModel {
			mapped = append(mapped, n.row.ID)
		}
	}
	if out.models, err = m.db.MappedModels(ctx, mapped); err != nil {
		return out, fmt.Errorf("get_data_context: %w", err)
	}
	if out.modelsMissing, err = m.modelFactsMissing(ctx); err != nil {
		return out, fmt.Errorf("get_data_context: %w", err)
	}

	ids := make([]int64, 0, len(out.nodes)+len(unresolved))
	for _, n := range out.nodes {
		ids = append(ids, n.row.ID)
	}
	for id := range unresolved {
		ids = append(ids, id)
	}
	lines, err := m.db.DataAccessLines(ctx, ids)
	if err != nil {
		return out, fmt.Errorf("get_data_context: %w", err)
	}
	for _, l := range lines {
		if unresolved[l.NodeID] {
			out.unresolved = append(out.unresolved, l)
		} else {
			out.lines = append(out.lines, l)
		}
	}
	return out, nil
}

// dataLinks is what the join across projects found for one answer
// (spec 004, research R5): consumer lines into the answer's container and
// calls several helpers match. Empty when no helper passes across.
type dataLinks struct {
	lines      []datalink.Linked
	unresolved []datalink.UnresolvedCall
	// groups are the containers a repo-limited call reaches only through
	// linked lines (its own repo names none of the matched ones), sorted;
	// nil otherwise (FR-014, T026).
	groups []DataCandidate
	// reindex are the members whose dispatch facts are missing or old.
	reindex []string
}

// answerGroups returns the groups (see groupOf) the members' matches could
// answer for: none is not found, several ambiguous.
func answerGroups(q dataQuery, members []memberDataAccess) []DataCandidate {
	return candidateGroups(q, preferExactTables(members))
}

// buildDataContext merges the members' matches into one answer: not found,
// ambiguous over several groups (a code container's (kind, database), or one
// member's migration table), or the container's lines grouped by repo. Not
// found and ambiguous answers still list the unresolved catalog accesses (of
// q.kind, else any kind): the container may be among them (FR-018). The
// linked lines (spec 004) join the answer's lines per repo after the group
// is chosen, one line per (repo, source, direction) as datalink.Merge
// ranks them (FR-011), so counts, the cap and truncation cover them
// (FR-016); unresolved calls are listed on every answer. A repo-limited
// answer whose own matches have no group answers for the groups its linked
// lines reach (links.groups, FR-014). It sets no scope;
// counts holds each answering repo's number of lines before the cap, for
// the scope.
func buildDataContext(q dataQuery, members []memberDataAccess, links dataLinks) (DataContextPayload, map[string]int) {
	p := DataContextPayload{Name: q.name, Kind: q.kind, Database: q.database}
	p.UnresolvedCalls, p.UnresolvedCallCount = unresolvedCallsOf(links.unresolved)
	counts := map[string]int{}
	for _, m := range members {
		counts[m.repo] = 0
		if m.modelsMissing {
			p.ModelTablesMissing = append(p.ModelTablesMissing, m.repo)
		}
	}
	slices.Sort(p.ModelTablesMissing)
	members = preferExactTables(members)
	groups := candidateGroups(q, members)
	if len(groups) == 0 {
		groups = links.groups
	}
	switch len(groups) {
	case 0:
		p.NotFound = true
		p.Unresolved, p.UnresolvedCount = unresolvedOf(members, q.kind)
		return p, counts
	case 1:
	default:
		p.Ambiguous = true
		p.Candidates = groups
		p.Unresolved, p.UnresolvedCount = unresolvedOf(members, q.kind)
		return p, counts
	}
	answer := groups[0]
	p.Kind, p.Database = answer.Kind, answer.Database
	members = inGroup(members, answer)
	p.Repos = []RepoDataAccess{}

	sorted := append([]memberDataAccess(nil), members...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].repo < sorted[j].repo })
	stored := map[string][]storage.DataAccessLine{}
	for _, m := range sorted {
		for _, n := range m.nodes {
			for _, mm := range m.models {
				if mm.TableID == n.row.ID {
					p.Models = append(p.Models, MappedModelRef{Repo: m.repo, Model: mm.Model,
						FilePath: mm.FilePath, Line: mm.Line, NameSource: mm.NameSource})
				}
			}
			if isTable(n.row.Origin) {
				p.Name = n.name
				if p.Columns == nil && n.row.Columns != nil {
					var cols []TableColumn
					if err := json.Unmarshal(n.row.Columns, &cols); err == nil {
						p.Columns = cols
					}
				}
			}
		}
		if len(m.lines) > 0 {
			stored[m.repo] = m.lines
		}
	}
	// Linked lines carry no node id here (the node is the helper's), so
	// they join after inGroup; every one of them is into this container.
	if len(links.lines) > 0 {
		stored = datalink.Merge(stored, links.lines)
	}
	var classes []string
	for _, repo := range slices.Sorted(maps.Keys(stored)) {
		lines := stored[repo]
		if len(lines) == 0 {
			continue
		}
		r := repoAccess(repo, lines)
		counts[repo] = len(r.Lines) + len(r.ReferenceLines)
		for _, l := range lines {
			classes = append(classes, l.ConfidenceClass)
		}
		p.Repos = append(p.Repos, r)
	}
	p.Truncated = capDataLines(p.Repos, dataLineCap)
	if wc := worstClassOf(classes); wc != "" {
		p.Trust = &Trust{WorstClass: wc}
	}
	p.Unresolved, p.UnresolvedCount = unresolvedOf(sorted, p.Kind)
	return p, counts
}

// unresolvedCallsOf lists the unresolved calls (already ordered by repo,
// file and line), capped; it returns the full count too.
func unresolvedCallsOf(calls []datalink.UnresolvedCall) ([]UnresolvedCall, int) {
	if len(calls) == 0 {
		return nil, 0
	}
	n := min(len(calls), dataUnresolvedCap)
	out := make([]UnresolvedCall, 0, n)
	for _, c := range calls[:n] {
		out = append(out, UnresolvedCall{Repo: c.Repo, Symbol: c.Symbol, FilePath: c.FilePath, Line: c.Line, Name: c.Name, Candidates: c.Candidates, Through: c.Through})
	}
	return out, len(calls)
}

// groupOf is the answer group of a matched node: its (kind, database), and
// for a migration or mapped table also its member (each member's tables are
// its own database; code nodes merge across members).
func groupOf(repo string, n dataMatch) DataCandidate {
	g := DataCandidate{Kind: n.row.Kind, Database: n.row.Database}
	if isTable(n.row.Origin) {
		g.Repo = repo
	}
	return g
}

// preferExactTables drops tables matched by suffix, with their lines, when
// any member has a table of exactly the name. A mapped table of the name, or
// one found by the name its model states, drops only mapped ones, so a model
// never hides a migration table.
func preferExactTables(members []memberDataAccess) []memberDataAccess {
	exact, exactModel := false, false
	for _, m := range members {
		for _, n := range m.nodes {
			exact = exact || (isTable(n.row.Origin) && !n.model && !n.suffix)
			exactModel = exactModel || (n.model && !n.suffix)
		}
	}
	if !exact && !exactModel {
		return members
	}
	out := make([]memberDataAccess, 0, len(members))
	for _, m := range members {
		k := m
		k.nodes, k.lines = nil, nil
		dropped := map[int64]bool{}
		for _, n := range m.nodes {
			if n.suffix && (exact || n.model) {
				dropped[n.row.ID] = true
				continue
			}
			k.nodes = append(k.nodes, n)
		}
		for _, l := range m.lines {
			if !dropped[l.NodeID] {
				k.lines = append(k.lines, l)
			}
		}
		out = append(out, k)
	}
	return out
}

// candidateGroups returns the groups (see groupOf) the matches could answer
// for, sorted. Without a database filter, a group counts only when it is
// definite: it is a migration or mapped table or has a line that is not
// ambiguous. A
// database reached only by ambiguous lines then adds no ambiguity; when no
// group is definite, every matched group is a candidate.
func candidateGroups(q dataQuery, members []memberDataAccess) []DataCandidate {
	all, definite := map[DataCandidate]bool{}, map[DataCandidate]bool{}
	for _, m := range members {
		nodeGroup := map[int64]DataCandidate{}
		for _, n := range m.nodes {
			g := groupOf(m.repo, n)
			nodeGroup[n.row.ID] = g
			all[g] = true
			if isTable(n.row.Origin) {
				definite[g] = true
			}
		}
		for _, l := range m.lines {
			if g, ok := nodeGroup[l.NodeID]; ok && l.ConfidenceClass != "ambiguous" {
				definite[g] = true
			}
		}
	}
	pick := all
	if q.database == "" && len(definite) > 0 {
		pick = definite
	}
	out := make([]DataCandidate, 0, len(pick))
	for g := range pick {
		out = append(out, g)
	}
	sortCandidates(out)
	return out
}

// sortCandidates orders groups by kind, database and repo.
func sortCandidates(out []DataCandidate) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Database != out[j].Database {
			return out[i].Database < out[j].Database
		}
		return out[i].Repo < out[j].Repo
	})
}

// inGroup keeps each member's nodes of group g and the lines into them.
func inGroup(members []memberDataAccess, g DataCandidate) []memberDataAccess {
	out := make([]memberDataAccess, 0, len(members))
	for _, m := range members {
		k := m
		k.nodes, k.lines = nil, nil
		kept := map[int64]bool{}
		for _, n := range m.nodes {
			if groupOf(m.repo, n) == g {
				k.nodes = append(k.nodes, n)
				kept[n.row.ID] = true
			}
		}
		for _, l := range m.lines {
			if kept[l.NodeID] {
				k.lines = append(k.lines, l)
			}
		}
		out = append(out, k)
	}
	return out
}

// repoAccess folds one member's access lines into per-source lines: a read
// and a write of one source are one "both" line at the smaller line; a
// reference from a source that also reads or writes is dropped.
func repoAccess(repo string, lines []storage.DataAccessLine) RepoDataAccess {
	type source struct {
		typ string
		id  int64
	}
	type acc struct{ rw, refs []storage.DataAccessLine }
	bySource := map[source]*acc{}
	var order []source
	for _, l := range lines {
		k := source{l.SourceType, l.SourceID}
		a := bySource[k]
		if a == nil {
			a = &acc{}
			bySource[k] = a
			order = append(order, k)
		}
		if l.EdgeType == "references_table" {
			a.refs = append(a.refs, l)
		} else {
			a.rw = append(a.rw, l)
		}
	}
	r := RepoDataAccess{Repo: repo, Lines: []DataLine{}, ReferenceLines: []DataLine{}}
	for _, k := range order {
		a := bySource[k]
		if len(a.rw) == 0 {
			r.ReferenceLines = append(r.ReferenceLines, dataLine("reference", mergeAccesses(a.refs)))
			r.References++
			continue
		}
		read, write := false, false
		for _, l := range a.rw {
			if l.EdgeType == "reads_table" {
				read = true
			} else {
				write = true
			}
		}
		dir := "read"
		switch {
		case read && write:
			dir = "both"
		case write:
			dir = "write"
		}
		if read {
			r.Readers++
		}
		if write {
			r.Writers++
		}
		r.Lines = append(r.Lines, dataLine(dir, mergeAccesses(a.rw)))
	}
	sortDataLines(r.Lines)
	sortDataLines(r.ReferenceLines)
	return r
}

// mergeAccesses folds one source's edges into one: the smallest line, with
// the class and properties (via, hops, candidate databases) of the least
// trusted edge, so a merged line never overstates trust or drops the
// helper an inferred access goes through. for_classes is the union, or none
// when an edge has none (spec 015 FR-013).
func mergeAccesses(ls []storage.DataAccessLine) storage.DataAccessLine {
	if len(ls) == 1 {
		return ls[0]
	}
	worst, first := ls[0], ls[0].Line
	classes := propertyStrings(worst.Properties, forClassesKey)
	for _, l := range ls[1:] {
		if more := propertyStrings(l.Properties, forClassesKey); len(classes) == 0 || len(more) == 0 {
			classes = nil
		} else {
			classes = append(classes, more...)
			slices.Sort(classes)
			classes = slices.Compact(classes)
		}
		first = min(first, l.Line)
		rl, rw := worstClassRank[l.ConfidenceClass], worstClassRank[worst.ConfidenceClass]
		if rl > rw || (rl == rw && l.Line < worst.Line) {
			worst = l
		}
	}
	worst.Line = first
	if worst.Properties[forClassesKey] != nil {
		worst.Properties = maps.Clone(worst.Properties)
		delete(worst.Properties, forClassesKey)
		if len(classes) > 0 {
			names := make([]any, len(classes))
			for i, c := range classes {
				names[i] = c
			}
			worst.Properties[forClassesKey] = names
		}
	}
	return worst
}

func sortDataLines(ls []DataLine) {
	sort.SliceStable(ls, func(i, j int) bool {
		a, b := ls[i], ls[j]
		if a.FilePath != b.FilePath {
			return a.FilePath < b.FilePath
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Symbol < b.Symbol
	})
}

// dataLine renders one access edge as a payload line.
func dataLine(dir string, l storage.DataAccessLine) DataLine {
	d := DataLine{
		Direction: dir, FilePath: l.FilePath, Line: l.Line,
		ConfidenceClass: l.ConfidenceClass, Provenance: l.Provenance,
	}
	if l.SourceType == "symbol" {
		d.Symbol, d.Kind, d.ScipSymbol = l.SymbolName, l.SymbolKind, l.Scip
		if l.Receiver != "" {
			d.Symbol = l.Receiver + "." + l.SymbolName
		}
	}
	d.Via, _ = l.Properties["via"].(string)
	d.ViaScip, _ = l.Properties["via_scip"].(string)
	d.Calls, _ = l.Properties["calls"].(string)
	d.ViaRepo, _ = l.Properties["via_repo"].(string)
	d.Through, _ = l.Properties["through"].(string)
	d.ForClasses = propertyStrings(l.Properties, forClassesKey)
	if hops, ok := l.Properties["hops"].(float64); ok {
		d.Hops = int(hops)
	}
	if cands, ok := l.Properties["candidate_databases"].([]any); ok {
		for _, c := range cands {
			if s, ok := c.(string); ok {
				d.CandidateDatabases = append(d.CandidateDatabases, s)
			}
		}
	}
	return d
}

// capDataLines keeps at most limit lines across every repo: readers and
// writers first, repo by repo, then references. It reports whether any
// line was cut; counts are left complete.
func capDataLines(repos []RepoDataAccess, limit int) bool {
	left, cut := limit, false
	take := func(ls []DataLine) []DataLine {
		if len(ls) > left {
			ls, cut = ls[:left], true
		}
		left -= len(ls)
		return ls
	}
	for i := range repos {
		repos[i].Lines = take(repos[i].Lines)
	}
	for i := range repos {
		repos[i].ReferenceLines = take(repos[i].ReferenceLines)
	}
	return cut
}

// unresolvedOf lists the unresolved catalog accesses of kind ("" = any), once per
// (repo, catalog, member, file, line), ordered by repo, file and line,
// capped; it returns the full count too.
func unresolvedOf(members []memberDataAccess, kind string) ([]UnresolvedAccess, int) {
	seen := map[UnresolvedAccess]bool{}
	var all []UnresolvedAccess
	for _, m := range members {
		for _, l := range m.unresolved {
			if kind != "" && l.Node.Kind != kind {
				continue
			}
			u := UnresolvedAccess{Repo: m.repo, Catalog: l.Node.Catalog, Member: l.Node.Member, FilePath: l.FilePath, Line: l.Line}
			if !seen[u] {
				seen[u] = true
				all = append(all, u)
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if a.Repo != b.Repo {
			return a.Repo < b.Repo
		}
		if a.FilePath != b.FilePath {
			return a.FilePath < b.FilePath
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Catalog != b.Catalog {
			return a.Catalog < b.Catalog
		}
		return a.Member < b.Member
	})
	n := len(all)
	if n > dataUnresolvedCap {
		all = all[:dataUnresolvedCap]
	}
	return all, n
}

// renderDataContext is get_data_context's text output.
func renderDataContext(p DataContextPayload, members []string) string {
	var b strings.Builder
	switch {
	case p.NotFound:
		fmt.Fprintf(&b, "No data container or table named %q in %s.\n", p.Name, strings.Join(members, ", "))
		b.WriteString("SQL tables come from 'lens index-datastore' (.sql migrations) and from Django model classes and EF Core entities through 'lens reindex'; " +
			"data containers from the workspace's data declaration and 'lens reindex'.\n")
		writeUnresolved(&b, p)
		writeUnresolvedCalls(&b, p)
		return b.String()
	case p.Ambiguous:
		fmt.Fprintf(&b, "%q exists in several databases; call again with database (and kind), or repo for a SQL table, set to one of:\n", p.Name)
		for _, c := range p.Candidates {
			if c.Repo != "" {
				fmt.Fprintf(&b, "  %s %s  repo %s\n", c.Kind, dbLabel(c.Database), c.Repo)
			} else {
				fmt.Fprintf(&b, "  %s %s\n", c.Kind, dbLabel(c.Database))
			}
		}
		writeUnresolved(&b, p)
		writeUnresolvedCalls(&b, p)
		return b.String()
	}
	if p.Database == "" {
		fmt.Fprintf(&b, "%s (%s)\n", p.Name, p.Kind)
	} else {
		fmt.Fprintf(&b, "%s (%s, database %s)\n", p.Name, p.Kind, p.Database)
	}
	if len(p.Columns) > 0 {
		b.WriteString("Columns:\n")
		for _, col := range p.Columns {
			fmt.Fprintf(&b, "  - %s\n", columnText(col))
		}
	}
	if len(p.Models) > 0 {
		b.WriteString("Models:\n")
		for _, m := range p.Models {
			at := "(builtin)"
			if m.FilePath != "" {
				at = fmt.Sprintf("%s:%d", m.FilePath, m.Line)
			}
			fmt.Fprintf(&b, "  %s  %s  %s\n", m.Repo, m.Model, at)
		}
	}
	if len(p.Repos) == 0 {
		b.WriteString("No code reads or writes it.\n")
	}
	for _, r := range p.Repos {
		fmt.Fprintf(&b, "\nRepo: %s\n", r.Repo)
		for _, l := range r.Lines {
			b.WriteString(dataLineText(l))
		}
		if len(r.ReferenceLines) > 0 {
			b.WriteString("  References:\n")
			for _, l := range r.ReferenceLines {
				b.WriteString("  " + dataLineText(l))
			}
		}
		fmt.Fprintf(&b, "  readers %d, writers %d, references %d\n", r.Readers, r.Writers, r.References)
	}
	writeUnresolved(&b, p)
	writeUnresolvedCalls(&b, p)
	if p.Trust != nil {
		fmt.Fprintf(&b, "\nTrust: worst edge class is %q.\n", p.Trust.WorstClass)
	}
	return b.String()
}

// writeUnresolved lists the unresolved catalog accesses of an answer.
func writeUnresolved(b *strings.Builder, p DataContextPayload) {
	if p.UnresolvedCount == 0 {
		return
	}
	fmt.Fprintf(b, "\nUnresolved (%d): catalog members no indexed member defines; they may be this container:\n", p.UnresolvedCount)
	for _, u := range p.Unresolved {
		fmt.Fprintf(b, "  %s  %s.%s  %s:%d\n", u.Repo, u.Catalog, u.Member, u.FilePath, u.Line)
	}
}

// writeUnresolvedCalls lists the calls several helpers match (spec 004).
func writeUnresolvedCalls(b *strings.Builder, p DataContextPayload) {
	if p.UnresolvedCallCount == 0 {
		return
	}
	fmt.Fprintf(b, "\nUnresolved calls (%d of %d): several helpers match; none is attributed\n", len(p.UnresolvedCalls), p.UnresolvedCallCount)
	for _, u := range p.UnresolvedCalls {
		sym := u.Symbol
		if sym == "" {
			sym = "(module level)"
		}
		fmt.Fprintf(b, "  %s  %s  %s:%d  %s → %d candidates%s\n", u.Repo, sym, u.FilePath, u.Line, u.Name, u.Candidates, throughText(u.Through))
	}
}

// throughText names the interface or abstract method of a dispatched call.
func throughText(through string) string {
	if through == "" {
		return ""
	}
	return " (via " + through + ")"
}

// dataLineText is one access line, e.g.
// "  read  extracted  OrdersRepo.GetUser  src/Orders/OrdersRepo.cs:42".
func dataLineText(l DataLine) string {
	sym := l.Symbol
	if sym == "" {
		sym = "(module level)"
	}
	s := fmt.Sprintf("  %s  %s  %s  %s:%d", l.Direction, l.ConfidenceClass, sym, l.FilePath, l.Line)
	if l.Via != "" {
		hops := "hops"
		if l.Hops == 1 {
			hops = "hop"
		}
		if l.ViaRepo == "" {
			s += "  via " + l.Via
			if l.Hops > 0 { // an orm line has none (spec 013)
				s += fmt.Sprintf(" (%d %s)", l.Hops, hops)
			}
		} else { // through a helper in another project (spec 004)
			s += fmt.Sprintf("  via %s (%s)", l.Via, l.ViaRepo)
			if l.Calls != "" {
				s += ", calls " + l.Calls
			}
			s += fmt.Sprintf(", %d %s", l.Hops, hops)
		}
		s += throughText(l.Through)
	}
	if len(l.CandidateDatabases) > 0 {
		s += "  databases " + strings.Join(l.CandidateDatabases, ", ")
	}
	return s + forClassesText(l.ForClasses) + "\n"
}

// forClassesKey is the edge property naming the closing classes of a function of
// a generic base class.
const forClassesKey = "for_classes"

func forClassesText(classes []string) string {
	if len(classes) == 0 {
		return ""
	}
	return "  for " + strings.Join(classes, ", ")
}

func dbLabel(db string) string {
	if db == "" {
		return "(no database)"
	}
	return db
}

// columnText is one column's attributes, as get_table_context printed them.
func columnText(col TableColumn) string {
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
	return col.Name + " " + attrs
}

// --- get_symbol_context: data_access ---------------------------------------

// symbolTableLines is a symbol's lines with their mapped tables joined and
// marked (joinedLines). read returns all of the member's nodes; it is asked
// only when a line may be into a table. When it fails the lines keep their
// stored names, orm ones still marked, and the error is returned to report.
func symbolTableLines(lines []storage.DataAccessLine, read func() ([]storage.DataNodeRow, error)) ([]storage.DataAccessLine, error) {
	var rows []storage.DataNodeRow
	var err error
	if slices.ContainsFunc(lines, func(l storage.DataAccessLine) bool {
		return l.Provenance == ormProvenance || l.Provenance == sqlScannerProvenance
	}) {
		rows, err = read()
	}
	return joinedLines(lines, rows), err
}

// dataAccessKey groups one symbol's access edges into one hit: the same
// container (after mapping catalog members to values) and, for lines whose
// database is not determined, the ambiguous group of that container.
type dataAccessKey struct {
	kind, database, name, catalog, member string
	ambiguous                             bool
	// mapped keeps a model's table apart from a declared container of its
	// kind and name (spec 013 FR-016).
	mapped bool
}

type dataAccessGroup struct {
	rw, refs   []storage.DataAccessLine
	candidates []string
}

// buildDataAccessHits turns one symbol's outgoing data edges into payload
// hits. Catalog nodes map to their values (every value of the member is a
// hit); a node no value maps stays unresolved: name "" with its catalog and
// member. A read and a write of one container merge to "both" (smallest
// line, worst class), a reference of a container the symbol also reads or
// writes is dropped, and an ambiguous edge, which the indexer stores once
// per candidate database, is one hit with candidate_databases. A mapped
// table (joinedLines) is one group whatever its lines' trust, since an
// ambiguous one of them is unsure of the table, not of a database.
func buildDataAccessHits(lines []storage.DataAccessLine, values catalogValues) []DataAccessHit {
	groups := map[dataAccessKey]*dataAccessGroup{}
	for _, l := range lines {
		names := []string{l.Node.Name}
		k := dataAccessKey{kind: l.Node.Kind, database: l.Node.Database, mapped: l.Mapped,
			ambiguous: l.ConfidenceClass == "ambiguous" && !l.Mapped}
		if l.Node.Catalog != "" {
			names = values[catalogKey{l.Node.Catalog, l.Node.Member}]
			if len(names) == 0 {
				names = []string{""}
				k.catalog, k.member = l.Node.Catalog, l.Node.Member
			}
		}
		if k.ambiguous {
			k.database = ""
		}
		for _, name := range names {
			k.name = name
			g := groups[k]
			if g == nil {
				g = &dataAccessGroup{}
				groups[k] = g
			}
			if l.EdgeType == "references_table" {
				g.refs = append(g.refs, l)
			} else {
				g.rw = append(g.rw, l)
			}
			if k.ambiguous {
				g.candidates = appendUnique(g.candidates, l.Node.Database)
				for _, c := range propertyStrings(l.Properties, "candidate_databases") {
					g.candidates = appendUnique(g.candidates, c)
				}
			}
		}
	}
	hits := make([]DataAccessHit, 0, len(groups))
	for k, g := range groups {
		dir, src := "reference", g.refs
		if len(g.rw) > 0 {
			read, write := false, false
			for _, l := range g.rw {
				if l.EdgeType == "reads_table" {
					read = true
				} else {
					write = true
				}
			}
			switch {
			case read && write:
				dir = "both"
			case write:
				dir = "write"
			default:
				dir = "read"
			}
			src = g.rw
		}
		m := mergeAccesses(src)
		h := DataAccessHit{
			Direction: dir, Kind: k.kind, Database: k.database, Name: k.name,
			Catalog: k.catalog, Member: k.member, Line: m.Line,
			ConfidenceClass: m.ConfidenceClass, Provenance: m.Provenance, mapped: k.mapped,
		}
		h.Via, _ = m.Properties["via"].(string)
		h.ViaScip, _ = m.Properties["via_scip"].(string)
		h.Calls, _ = m.Properties["calls"].(string)
		h.ViaRepo, _ = m.Properties["via_repo"].(string)
		h.Through, _ = m.Properties["through"].(string)
		h.ForClasses = propertyStrings(m.Properties, forClassesKey)
		if hops, ok := m.Properties["hops"].(float64); ok {
			h.Hops = int(hops)
		}
		if k.ambiguous {
			h.CandidateDatabases = g.candidates
			sort.Strings(h.CandidateDatabases)
			h.CandidateDatabases = dropEmpty(h.CandidateDatabases)
		} else {
			h.CandidateDatabases = propertyStrings(m.Properties, "candidate_databases")
		}
		hits = append(hits, h)
	}
	sortDataAccessHits(hits)
	return hits
}

func sortDataAccessHits(hits []DataAccessHit) {
	sort.Slice(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		switch {
		case a.Kind != b.Kind:
			return a.Kind < b.Kind
		case a.Database != b.Database:
			return a.Database < b.Database
		case a.Name != b.Name:
			return a.Name < b.Name
		case a.mapped != b.mapped:
			return b.mapped
		case a.Line != b.Line:
			return a.Line < b.Line
		}
		return a.Direction < b.Direction
	})
}

// buildSymbolDataHits is a symbol's data_access: its own lines' hits plus the
// containers it reaches through library helpers in other projects (spec 004,
// research R8). A linked hit is dropped when the symbol already accesses the
// container in that direction itself (FR-011: the direct hit wins, whatever
// its class); otherwise it stands as its own hit, since its via, calls and
// via_repo differ from any direct line's.
func buildSymbolDataHits(lines []storage.DataAccessLine, linked []datalink.Linked, values catalogValues) []DataAccessHit {
	hits := buildDataAccessHits(lines, values)
	if len(linked) == 0 {
		return hits
	}
	type container struct {
		kind, database, name, catalog, member string
		mapped                                bool
	}
	of := func(h DataAccessHit) container {
		return container{h.Kind, h.Database, h.Name, h.Catalog, h.Member, h.mapped}
	}
	direct := map[container]map[string]bool{} // container -> directions covered
	for _, h := range hits {
		if direct[of(h)] == nil {
			direct[of(h)] = map[string]bool{}
		}
		switch h.Direction {
		case "both":
			direct[of(h)]["read"], direct[of(h)]["write"] = true, true
		default:
			direct[of(h)][h.Direction] = true
		}
	}
	for _, dir := range []string{"read", "write"} {
		var ls []storage.DataAccessLine
		for _, l := range linked {
			if l.Direction == dir {
				ls = append(ls, l.AccessLine())
			}
		}
		for _, h := range buildDataAccessHits(ls, values) {
			if !direct[of(h)][dir] {
				hits = append(hits, h)
			}
		}
	}
	sortDataAccessHits(hits)
	return hits
}

func appendUnique(xs []string, s string) []string {
	if containsString(xs, s) {
		return xs
	}
	return append(xs, s)
}

// dropEmpty drops empty strings, returning nil when none remain.
func dropEmpty(xs []string) []string {
	var out []string
	for _, x := range xs {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

// propertyStrings reads a string-array edge property.
func propertyStrings(props map[string]any, key string) []string {
	var out []string
	if xs, ok := props[key].([]any); ok {
		for _, x := range xs {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// dataAccessText is the "Data access" section of get_symbol_context's text.
func dataAccessText(hits []DataAccessHit) string {
	var b strings.Builder
	b.WriteString("\nData access:\n")
	for _, h := range hits {
		name := h.Name
		if name == "" {
			name = fmt.Sprintf("(unresolved %s.%s)", h.Catalog, h.Member)
		}
		fmt.Fprintf(&b, "  %s  %s  %s %s", h.Direction, h.ConfidenceClass, h.Kind, name)
		if h.Database != "" {
			b.WriteString(" / " + h.Database)
		}
		if h.mapped { // apart from a declared container of its kind and name
			b.WriteString(" (model table)")
		}
		fmt.Fprintf(&b, "  line %d", h.Line)
		if h.Via != "" {
			b.WriteString("  via " + h.Via)
			if h.ViaRepo != "" { // through a helper in another project (spec 004)
				b.WriteString(" (" + h.ViaRepo + ")")
				if h.Calls != "" {
					b.WriteString(", calls " + h.Calls)
				}
				hops := "hops"
				if h.Hops == 1 {
					hops = "hop"
				}
				fmt.Fprintf(&b, ", %d %s", h.Hops, hops)
			}
			b.WriteString(throughText(h.Through))
		}
		if len(h.CandidateDatabases) > 0 {
			b.WriteString("  databases " + strings.Join(h.CandidateDatabases, ", "))
		}
		b.WriteString(forClassesText(h.ForClasses) + "\n")
	}
	return b.String()
}

// setDataAccess puts a symbol's hits on the payload, the first dataLineCap of
// them with the full count when there are more, and returns their text.
func (p *SymbolContextPayload) setDataAccess(hits []DataAccessHit) string {
	p.DataAccess = hits
	if len(hits) == 0 {
		return ""
	}
	if len(hits) <= dataLineCap {
		return dataAccessText(hits)
	}
	p.DataAccess, p.DataAccessCount = hits[:dataLineCap], len(hits)
	return dataAccessText(p.DataAccess) + fmt.Sprintf("  ... first %d of %d\n", dataLineCap, len(hits))
}

// --- list_data_containers --------------------------------------------------

// memberContainers is one member's data nodes in scope and the access lines
// into them.
type memberContainers struct {
	repo  string
	nodes []storage.DataNodeRow
	lines []storage.DataAccessLine
	// modelsMissing: see memberDataAccess.
	modelsMissing bool
}

// listData reads this member's data nodes (filtered by kind and database)
// and their access lines.
func (m *member) listData(ctx context.Context, kind, database string) (memberContainers, error) {
	out := memberContainers{repo: m.slug}
	// Every kind: the join reads both sides before kind filters.
	rows, err := m.db.DataNodes(ctx, storage.DataNodeFilter{Database: database})
	if err != nil {
		return out, fmt.Errorf("list_data_containers: %w", err)
	}
	out.nodes = listNodes(rows, kind)
	ids := make([]int64, 0, len(out.nodes))
	for _, r := range out.nodes {
		ids = append(ids, r.ID)
	}
	if out.lines, err = m.db.DataAccessLines(ctx, ids); err != nil {
		return out, fmt.Errorf("list_data_containers: %w", err)
	}
	if out.modelsMissing, err = m.modelFactsMissing(ctx); err != nil {
		return out, fmt.Errorf("list_data_containers: %w", err)
	}
	return out, nil
}

// containerKey is one listed container: code containers merge across
// members (repo ""); a migration or mapped table is its member's own (repo
// set).
type containerKey struct{ kind, database, name, repo string }

type containerAgg struct {
	readers, writers, references int
	repos                        []string
}

// listLinks is what the join across projects found for the overview
// (spec 004 US3): the consumer lines linked through helpers into every
// container in scope, the helper members outside the call's scope (their
// nodes place the lines linked through them, nothing more), and the
// unresolved calls.
type listLinks struct {
	lines           []datalink.Linked
	others          []memberContainers
	unresolvedCalls int
	reindex         []string
}

// containerKeysOf maps a member's nodes to the containers they are listed
// as (a catalog node as each of its member's values), and returns the
// catalog members with no value, which are not listed.
func containerKeysOf(m memberContainers, values catalogValues) (map[int64][]containerKey, []catalogKey) {
	keys := map[int64][]containerKey{}
	var unresolved []catalogKey
	for _, n := range m.nodes {
		ns := []string{n.Name}
		if n.Catalog != "" {
			ns = values[catalogKey{n.Catalog, n.Member}]
			if len(ns) == 0 {
				unresolved = append(unresolved, catalogKey{n.Catalog, n.Member})
				continue
			}
		}
		repo := ""
		if isTable(n.Origin) {
			repo = m.repo
		}
		for _, name := range ns {
			keys[n.ID] = append(keys[n.ID], containerKey{n.Kind, n.Database, name, repo})
		}
	}
	return keys, unresolved
}

// buildDataList merges the members' nodes and lines into containers grouped
// by (kind, database); each member's migration tables stay apart. The lines
// linked through helpers (spec 004) join each container's lines through
// datalink.Merge, one line per (repo, source, direction), and every repo's
// lines fold through repoAccess: the same steps get_data_context takes, so
// the two always agree (FR-014). A linked line is placed by its helper's
// node, in the helper's member. counts holds each member's number of
// containers it accesses, for the scope.
func buildDataList(members []memberContainers, values catalogValues, links listLinks) (DataListPayload, map[string]int) {
	aggs := map[containerKey]*containerAgg{}
	counts := map[string]int{}
	unresolved := map[catalogKey]bool{}
	nodeKeys := map[string]map[int64][]containerKey{}
	stored := map[containerKey]map[string][]storage.DataAccessLine{}
	for _, m := range members {
		counts[m.repo] = 0
		keys, lost := containerKeysOf(m, values)
		nodeKeys[m.repo] = keys
		for _, k := range lost {
			unresolved[k] = true
		}
		for _, ks := range keys {
			for _, k := range ks {
				if aggs[k] == nil {
					aggs[k] = &containerAgg{}
				}
			}
		}
		for _, l := range m.lines {
			for _, k := range keys[l.NodeID] {
				if stored[k] == nil {
					stored[k] = map[string][]storage.DataAccessLine{}
				}
				stored[k][m.repo] = append(stored[k][m.repo], l)
			}
		}
	}
	for _, m := range links.others {
		nodeKeys[m.repo], _ = containerKeysOf(m, values)
	}
	linked := map[containerKey][]datalink.Linked{}
	for _, l := range links.lines {
		for _, k := range nodeKeys[l.ViaRepo][l.NodeID] {
			linked[k] = append(linked[k], l)
		}
	}

	for k := range linked {
		if aggs[k] == nil {
			aggs[k] = &containerAgg{} // reached only through a helper outside the scope
		}
	}
	for k, a := range aggs {
		lines := stored[k]
		if len(linked[k]) > 0 {
			lines = datalink.Merge(lines, linked[k])
		}
		for repo, ls := range lines {
			if len(ls) == 0 {
				continue
			}
			r := repoAccess(repo, ls)
			a.readers += r.Readers
			a.writers += r.Writers
			a.references += r.References
			a.repos = append(a.repos, repo)
			counts[repo]++
		}
	}

	keys := make([]containerKey, 0, len(aggs))
	for k := range aggs {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		if a.database != b.database {
			return a.database < b.database
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.repo < b.repo
	})
	p := DataListPayload{Databases: []DataDatabase{}, UnresolvedCount: len(unresolved), UnresolvedCallCount: links.unresolvedCalls}
	for _, m := range members {
		if m.modelsMissing {
			p.ModelTablesMissing = append(p.ModelTablesMissing, m.repo)
		}
	}
	slices.Sort(p.ModelTablesMissing)
	for _, k := range keys {
		if n := len(p.Databases); n == 0 || p.Databases[n-1].Kind != k.kind || p.Databases[n-1].Database != k.database {
			p.Databases = append(p.Databases, DataDatabase{Kind: k.kind, Database: k.database, Containers: []DataContainer{}})
		}
		a := aggs[k]
		sort.Strings(a.repos)
		d := &p.Databases[len(p.Databases)-1]
		d.Containers = append(d.Containers, DataContainer{
			Name: k.name, Repo: k.repo, Readers: a.readers, Writers: a.writers, References: a.references, Repos: append([]string{}, a.repos...),
		})
	}
	return p, counts
}

// modelTablesNote names the members whose model tables are unknown.
func modelTablesNote(repos []string) string {
	if len(repos) == 0 {
		return ""
	}
	return fmt.Sprintf("\nModel tables unknown for: %s (run 'lens reindex' there; their models' tables are not shown).\n",
		strings.Join(repos, ", "))
}

// renderDataList is list_data_containers' text output.
func renderDataList(p DataListPayload) string {
	var b strings.Builder
	if len(p.Databases) == 0 {
		b.WriteString("No data containers or SQL tables found.\n")
	}
	for _, d := range p.Databases {
		if d.Database == "" {
			fmt.Fprintf(&b, "%s\n", d.Kind)
		} else {
			fmt.Fprintf(&b, "%s / %s\n", d.Kind, d.Database)
		}
		for _, c := range d.Containers {
			name := c.Name
			if c.Repo != "" {
				name += " (" + c.Repo + ")"
			}
			fmt.Fprintf(&b, "  %s  readers %d  writers %d  references %d  [%s]\n",
				name, c.Readers, c.Writers, c.References, strings.Join(c.Repos, ", "))
		}
	}
	if p.UnresolvedCount > 0 {
		fmt.Fprintf(&b, "\n%d catalog member(s) have no value in any indexed member; their accesses are not listed.\n", p.UnresolvedCount)
	}
	if p.UnresolvedCallCount > 0 {
		fmt.Fprintf(&b, "\n%d unresolved call(s): several helpers or no definition match; none is attributed.\n", p.UnresolvedCallCount)
	}
	return b.String()
}
