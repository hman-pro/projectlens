package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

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
// (its stored name, or its catalog member's value).
type dataMatch struct {
	row  storage.DataNodeRow
	name string
}

// memberDataAccess is one member's matched nodes, the access lines into
// them, and the access lines into catalog nodes no member has a value for.
type memberDataAccess struct {
	repo       string
	nodes      []dataMatch
	lines      []storage.DataAccessLine
	unresolved []storage.DataAccessLine
}

// dataAccess matches this member's data nodes against q and reads their
// access lines. A code node matches by its stored name or by its catalog
// member's value; a migration table by its stored name, else (as
// get_table_context did) by the first schema-qualified name ending in
// ".<name>". Catalog nodes without any value are kept as unresolved,
// whatever their database (contracts: of the answer's kind).
func (m *member) dataAccess(ctx context.Context, q dataQuery, values catalogValues) (memberDataAccess, error) {
	out := memberDataAccess{repo: m.slug}
	rows, err := m.db.DataNodes(ctx, storage.DataNodeFilter{Kind: q.kind})
	if err != nil {
		return out, fmt.Errorf("get_data_context: %w", err)
	}
	var suffix []storage.DataNodeRow
	exactTable := false
	unresolved := map[int64]bool{}
	for _, r := range rows {
		if r.Catalog != "" {
			vals := values[catalogKey{r.Catalog, r.Member}]
			if len(vals) == 0 {
				unresolved[r.ID] = true
				continue
			}
			if containsString(vals, q.name) && (q.database == "" || r.Database == q.database) {
				out.nodes = append(out.nodes, dataMatch{row: r, name: q.name})
			}
			continue
		}
		if q.database != "" && r.Database != q.database {
			continue
		}
		switch {
		case r.Name == q.name:
			out.nodes = append(out.nodes, dataMatch{row: r, name: r.Name})
			if r.Origin == "migration" {
				exactTable = true
			}
		case r.Origin == "migration" && strings.HasSuffix(r.Name, "."+q.name):
			suffix = append(suffix, r)
		}
	}
	if !exactTable && len(suffix) > 0 {
		out.nodes = append(out.nodes, dataMatch{row: suffix[0], name: suffix[0].Name})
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

// buildDataContext merges the members' matches into one answer: not found,
// ambiguous over several (kind, database), or the container's lines grouped
// by repo. It sets no scope; counts holds each answering member's number of
// lines before the cap, for the scope.
func buildDataContext(q dataQuery, members []memberDataAccess) (DataContextPayload, map[string]int) {
	p := DataContextPayload{Name: q.name, Kind: q.kind, Database: q.database}
	counts := map[string]int{}
	for _, m := range members {
		counts[m.repo] = 0
	}
	groups := candidateGroups(q, members)
	switch len(groups) {
	case 0:
		p.NotFound = true
		return p, counts
	case 1:
	default:
		p.Ambiguous = true
		p.Candidates = groups
		return p, counts
	}
	answer := groups[0]
	p.Kind, p.Database = answer.Kind, answer.Database
	members = inGroup(members, answer)
	p.Repos = []RepoDataAccess{}

	sorted := append([]memberDataAccess(nil), members...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].repo < sorted[j].repo })
	var classes []string
	for _, m := range sorted {
		for _, n := range m.nodes {
			if n.row.Origin == "migration" {
				p.Name = n.name
				if p.Columns == nil && n.row.Columns != nil {
					var cols []TableColumn
					if err := json.Unmarshal(n.row.Columns, &cols); err == nil {
						p.Columns = cols
					}
				}
			}
		}
		if len(m.lines) == 0 {
			continue
		}
		r := repoAccess(m.repo, m.lines)
		counts[m.repo] = len(r.Lines) + len(r.ReferenceLines)
		for _, l := range m.lines {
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

// candidateGroups returns the (kind, database) pairs the matches could
// answer for, sorted. Without a database filter, a pair counts only when it
// is definite: it has a migration table or a line that is not ambiguous. A
// database reached only by ambiguous lines then adds no ambiguity; when no
// pair is definite, every matched pair is a candidate.
func candidateGroups(q dataQuery, members []memberDataAccess) []DataCandidate {
	all, definite := map[DataCandidate]bool{}, map[DataCandidate]bool{}
	for _, m := range members {
		for _, n := range m.nodes {
			g := DataCandidate{Kind: n.row.Kind, Database: n.row.Database}
			all[g] = true
			if n.row.Origin == "migration" {
				definite[g] = true
			}
		}
		for _, l := range m.lines {
			if l.ConfidenceClass != "ambiguous" {
				definite[DataCandidate{Kind: l.Node.Kind, Database: l.Node.Database}] = true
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
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Database < out[j].Database
	})
	return out
}

// inGroup keeps each member's nodes and lines of group g.
func inGroup(members []memberDataAccess, g DataCandidate) []memberDataAccess {
	out := make([]memberDataAccess, 0, len(members))
	for _, m := range members {
		k := memberDataAccess{repo: m.repo, unresolved: m.unresolved}
		for _, n := range m.nodes {
			if n.row.Kind == g.Kind && n.row.Database == g.Database {
				k.nodes = append(k.nodes, n)
			}
		}
		for _, l := range m.lines {
			if l.Node.Kind == g.Kind && l.Node.Database == g.Database {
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
// helper an inferred access goes through.
func mergeAccesses(ls []storage.DataAccessLine) storage.DataAccessLine {
	worst, first := ls[0], ls[0].Line
	for _, l := range ls[1:] {
		first = min(first, l.Line)
		rl, rw := worstClassRank[l.ConfidenceClass], worstClassRank[worst.ConfidenceClass]
		if rl > rw || (rl == rw && l.Line < worst.Line) {
			worst = l
		}
	}
	worst.Line = first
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
	if via, ok := l.Properties["via"].(string); ok {
		d.Via = via
	}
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

// unresolvedOf lists the unresolved catalog accesses of kind, once per
// (repo, catalog, member, file, line), ordered by repo, file and line,
// capped; it returns the full count too.
func unresolvedOf(members []memberDataAccess, kind string) ([]UnresolvedAccess, int) {
	seen := map[UnresolvedAccess]bool{}
	var all []UnresolvedAccess
	for _, m := range members {
		for _, l := range m.unresolved {
			if l.Node.Kind != kind {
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
		b.WriteString("SQL tables come from 'lens index-datastore'; data containers from the workspace's data declaration and 'lens reindex'.\n")
		return b.String()
	case p.Ambiguous:
		fmt.Fprintf(&b, "%q exists in several databases; call again with database (and kind) set to one of:\n", p.Name)
		for _, c := range p.Candidates {
			fmt.Fprintf(&b, "  %s %s\n", c.Kind, dbLabel(c.Database))
		}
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
	if p.UnresolvedCount > 0 {
		fmt.Fprintf(&b, "\nUnresolved (%d): catalog members no indexed member defines; they may be this container:\n", p.UnresolvedCount)
		for _, u := range p.Unresolved {
			fmt.Fprintf(&b, "  %s  %s.%s  %s:%d\n", u.Repo, u.Catalog, u.Member, u.FilePath, u.Line)
		}
	}
	if p.Trust != nil {
		fmt.Fprintf(&b, "\nTrust: worst edge class is %q.\n", p.Trust.WorstClass)
	}
	return b.String()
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
		s += fmt.Sprintf("  via %s (%d %s)", l.Via, l.Hops, hops)
	}
	if len(l.CandidateDatabases) > 0 {
		s += "  databases " + strings.Join(l.CandidateDatabases, ", ")
	}
	return s + "\n"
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
