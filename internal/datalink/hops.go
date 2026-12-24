package datalink

import (
	"cmp"
	"fmt"
	"slices"
	"sort"

	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/storage"
)

// FetchFunc reads inferred syntax call edges for symbols of several members
// at once (repo slug -> symbol ids): storage CallersOf for Callers,
// CalleesOf for Forward. Callers and Forward call it once per level, so
// lens-mcp can fan the reads out in parallel.
type FetchFunc func(ids map[string][]int64) (map[string][]storage.CallEdgeRow, error)

// Node is a symbol of a member.
type Node struct {
	Repo           string
	ID             int64
	Language, Name string
}

// DispatchStep is one call that can run a method through an interface or
// abstract method, or, with Through empty, through the name match of an
// interface no member defines (spec 012).
type DispatchStep struct {
	Repo       string // the caller's member
	SourceType string // "symbol" | "file"
	SourceID   int64
	Language   string
	Name       string // the called name
	Line       int
	Caller     storage.DefinitionRow
	Target     Node   // the implementation
	Through    string // the abstract method's display name
	// Certain: the target is the only implementation. Otherwise Candidates
	// implementations are possible and the call is attributed to none.
	Certain    bool
	Candidates int
}

// Dispatch finds dispatched calls: those that can run one of the nodes for
// Callers, those the nodes make for Forward (certain ones only). It is
// called at most once per level.
type Dispatch func(nodes []Node) ([]DispatchStep, error)

type symKey struct {
	repo string
	id   int64
}

func (n Node) key() symKey { return symKey{n.Repo, n.ID} }

// reached is a source a walk arrived at.
type reached struct {
	node        Node
	typ         string
	level, line int
	row         storage.DefinitionRow
	through     string
}

type uncertain struct {
	step  DispatchStep
	level int
}

type walk struct {
	// lines are what the walk's start passes on.
	lines []Linked
	// dispatchOnly: the start's own callers over call edges already have
	// their lines (the index run walked them), so its first step is a
	// dispatch.
	dispatchOnly bool
	budget       int
	seen         map[symKey]bool
	frontier     []reached
	reached      []reached
	uncertain    []uncertain
}

// Callers adds, to the level-0 lines Link returned, the symbols that reach
// them along single-candidate (inferred) calls inside a member (FR-009,
// research R5 step 6) and along certain dispatches, which may come from
// another member (spec 012 R9): a caller k levels up gets the line with
// hops + k, at the line of its call into the next symbol, as long as the
// total stays within dataaccess.MaxHops (FR-010). The helpers' own stored
// lines start walks too, whose first step is a dispatch. Excluded callers
// pass nothing on and are not walked through. Each symbol is reached once
// per starting symbol, at its fewest levels (spec 003's walk). The result
// holds the level-0 lines too, one line per (repo, source, node, direction)
// kept by dataaccess.Preferred, sorted.
//
// A dispatch that is not certain ends its path: the call is returned as
// unresolved, with the containers it may reach (spec 012 FR-014).
func Callers(lines []Linked, helpers []Helper, fetch FetchFunc, dispatch Dispatch) ([]Linked, []UnresolvedCall, error) {
	type startKey struct {
		symKey
		dispatchOnly bool
	}
	walks := map[startKey]*walk{}
	var order []*walk
	start := func(l Linked, name string, dispatchOnly bool) {
		if l.SourceType != "symbol" || l.Hops >= dataaccess.MaxHops {
			return
		}
		n := Node{Repo: l.Repo, ID: l.SourceID, Language: l.Language, Name: name}
		k := startKey{n.key(), dispatchOnly}
		w := walks[k]
		if w == nil {
			w = &walk{dispatchOnly: dispatchOnly, seen: map[symKey]bool{n.key(): true}, frontier: []reached{{node: n}}}
			walks[k] = w
			order = append(order, w)
		}
		w.lines = append(w.lines, l)
		w.budget = max(w.budget, dataaccess.MaxHops-l.Hops)
	}
	for _, l := range lines {
		start(l, l.SymbolName, false)
	}
	if dispatch != nil {
		for _, h := range helpers {
			start(h.line(), h.Name, true)
		}
	}
	slices.SortStableFunc(order, func(a, b *walk) int { return compareNodes(a.frontier[0].node, b.frontier[0].node) })

	edges := map[symKey][]storage.CallEdgeRow{}
	steps := map[symKey][]DispatchStep{}
	edgesRead, stepsRead := map[symKey]bool{}, map[symKey]bool{}
	for level := 1; level <= dataaccess.MaxHops; level++ {
		need := map[string][]int64{}
		var ask []Node
		for _, w := range order {
			if w.budget < level {
				continue
			}
			for _, f := range w.frontier {
				k := f.node.key()
				if !(w.dispatchOnly && level == 1) && !edgesRead[k] {
					edgesRead[k] = true
					need[k.repo] = append(need[k.repo], k.id)
				}
				if dispatch != nil && !stepsRead[k] {
					stepsRead[k] = true
					ask = append(ask, f.node)
				}
			}
		}
		if len(need) > 0 {
			for _, ids := range need {
				slices.Sort(ids)
			}
			rows, err := fetch(need)
			if err != nil {
				return nil, nil, fmt.Errorf("datalink: callers: %w", err)
			}
			for _, repo := range sortedKeys(rows) {
				for _, r := range rows[repo] {
					k := symKey{repo, r.TargetID}
					edges[k] = append(edges[k], r)
				}
			}
		}
		if len(ask) > 0 {
			slices.SortFunc(ask, compareNodes)
			got, err := dispatch(ask)
			if err != nil {
				return nil, nil, fmt.Errorf("datalink: dispatched callers: %w", err)
			}
			for _, s := range got {
				steps[s.Target.key()] = append(steps[s.Target.key()], s)
			}
		}
		for _, w := range order {
			if w.budget >= level {
				w.step(level, edges, steps)
			}
		}
	}

	out := slices.Clone(lines)
	open := unresolvedSet{}
	for _, w := range order {
		for _, l := range w.lines {
			for _, r := range w.reached {
				if l.Hops+r.level > dataaccess.MaxHops {
					continue
				}
				n := l
				n.Repo, n.SourceType, n.SourceID = r.node.Repo, r.typ, r.node.ID
				n.Line, n.Hops, n.Through = r.line, l.Hops+r.level, r.through
				n.SymbolName, n.SymbolKind, n.Receiver, n.Scip = r.row.Name, r.row.Kind, r.row.Receiver, r.row.Scip
				n.Package, n.FilePath, n.Language = r.row.Package, r.row.FilePath, r.node.Language
				out = append(out, n)
			}
			for _, u := range w.uncertain {
				if l.Hops+u.level <= dataaccess.MaxHops {
					open.add(u.step.unresolved(l.Node))
				}
			}
		}
	}
	return dedupe(out), open.list(), nil
}

// step moves the walk one level up.
func (w *walk) step(level int, edges map[symKey][]storage.CallEdgeRow, steps map[symKey][]DispatchStep) {
	var next []reached
	for _, f := range w.frontier {
		if !(w.dispatchOnly && level == 1) {
			for _, r := range edges[f.node.key()] {
				n := Node{Repo: f.node.Repo, ID: r.SourceID, Language: f.node.Language, Name: r.Other.Name}
				if n.key() == f.node.key() || w.seen[n.key()] {
					continue
				}
				w.seen[n.key()] = true
				if r.Other.Excluded {
					continue // excluded code passes nothing on (FR-006)
				}
				line := r.Line
				if line == 0 {
					line = r.Other.LineStart // an edge stored before calls carried a line
				}
				next = append(next, reached{node: n, typ: "symbol", level: level, line: line, row: r.Other, through: f.through})
			}
		}
	}
	var files []reached
	for _, f := range w.frontier {
		for _, s := range steps[f.node.key()] {
			n := Node{Repo: s.Repo, ID: s.SourceID, Language: s.Language, Name: s.Caller.Name}
			if s.Caller.Excluded {
				continue
			}
			if !s.Certain {
				w.uncertain = append(w.uncertain, uncertain{s, level})
				continue
			}
			through := s.Through
			if through == "" {
				through = f.through
			}
			r := reached{node: n, typ: s.SourceType, level: level, line: s.Line, row: s.Caller, through: through}
			if s.SourceType == "file" { // module-level code: nothing calls it
				files = append(files, r)
				continue
			}
			if n.key() == f.node.key() || w.seen[n.key()] {
				continue
			}
			w.seen[n.key()] = true
			next = append(next, r)
		}
	}
	w.reached = append(append(w.reached, next...), files...)
	w.frontier = next
}

// line is a helper's own stored line as a walk's start.
func (h Helper) line() Linked {
	via, viaScip := h.touch()
	l := Linked{
		Repo: h.Repo, SourceType: "symbol", SourceID: h.SymbolID, Language: h.Language,
		NodeID: h.NodeID, Node: h.Node, Direction: h.Direction, Hops: h.Hops,
		Via: via, ViaScip: viaScip, ViaRepo: h.Repo,
	}
	if d := h.display(); d != via {
		l.Calls = d
	}
	return l
}

// OwnLines are the stored lines of symbols Forward reached through a
// dispatch, for Attribute.
func OwnLines(helpers []Helper) []Linked {
	out := make([]Linked, 0, len(helpers))
	for _, h := range helpers {
		out = append(out, h.line())
	}
	return out
}

func (s DispatchStep) unresolved(node storage.DataNode) UnresolvedCall {
	u := UnresolvedCall{
		Repo: s.Repo, SourceType: s.SourceType, SourceID: s.SourceID, Scip: s.Caller.Scip, FilePath: s.Caller.FilePath,
		Name: s.Name, Line: s.Line, Candidates: s.Candidates, Nodes: []storage.DataNode{node}, Through: s.Through,
	}
	if s.SourceType == "symbol" {
		u.Symbol = displayName(s.Caller.Receiver, s.Caller.Name)
	}
	return u
}

func compareNodes(a, b Node) int {
	return cmp.Or(cmp.Compare(a.Repo, b.Repo), cmp.Compare(a.ID, b.ID))
}

// Reached is a symbol the forward walk reached from its start: Depth calls
// away, Line being the start's line of the first call on the path (0 for
// the start itself).
type Reached struct {
	Repo  string
	ID    int64
	Depth int
	Line  int
	// Through is the first interface or abstract method on the path, and
	// Dispatched whether the path has a dispatch: the symbol's own stored
	// lines are then not the start's yet.
	Through    string
	Dispatched bool
}

// Forward walks a symbol's callees (research R8): inferred calls inside a
// member and certain dispatches, which may lead into another member
// (spec 012 R9). It goes up to MaxHops levels, the last by dispatch only (a
// line linked across a project costs at least one more hop, the own line of
// an implementation none), skipping excluded callees. startLine stands in
// for an edge stored without a call line. The start itself is the first
// entry (Depth 0); then level by level, by member and id.
func Forward(repo string, start int64, startLine int, fetch FetchFunc, dispatch Dispatch) ([]Reached, error) {
	out := []Reached{{Repo: repo, ID: start}}
	seen := map[symKey]bool{{repo, start}: true}
	frontier := out
	for depth := 1; depth <= dataaccess.MaxHops && len(frontier) > 0; depth++ {
		ids := map[string][]int64{}
		var nodes []Node
		from := map[symKey]Reached{}
		for _, f := range frontier {
			from[symKey{f.Repo, f.ID}] = f
			nodes = append(nodes, Node{Repo: f.Repo, ID: f.ID})
			if depth < dataaccess.MaxHops || f.Dispatched {
				ids[f.Repo] = append(ids[f.Repo], f.ID)
			}
		}
		var next []Reached
		visit := func(parent Reached, to symKey, excluded bool, line int, through string, dispatched bool) {
			if seen[to] {
				return
			}
			seen[to] = true
			if excluded {
				return
			}
			if depth > 1 {
				line = parent.Line
			} else if line == 0 {
				line = startLine
			}
			next = append(next, Reached{Repo: to.repo, ID: to.id, Depth: depth, Line: line,
				Through: cmp.Or(parent.Through, through), Dispatched: parent.Dispatched || dispatched})
		}
		if len(ids) > 0 {
			rows, err := fetch(ids)
			if err != nil {
				return nil, fmt.Errorf("datalink: forward: %w", err)
			}
			for _, r := range sortedKeys(rows) {
				for _, e := range rows[r] {
					if parent, ok := from[symKey{r, e.SourceID}]; ok {
						visit(parent, symKey{r, e.TargetID}, e.Other.Excluded, e.Line, "", false)
					}
				}
			}
		}
		if dispatch != nil {
			steps, err := dispatch(nodes)
			if err != nil {
				return nil, fmt.Errorf("datalink: forward dispatch: %w", err)
			}
			for _, s := range steps {
				if parent, ok := from[symKey{s.Repo, s.SourceID}]; ok && s.Certain && s.SourceType == "symbol" {
					visit(parent, s.Target.key(), false, s.Line, s.Through, true)
				}
			}
		}
		slices.SortFunc(next, func(a, b Reached) int {
			return cmp.Or(cmp.Compare(a.Repo, b.Repo), cmp.Compare(a.ID, b.ID))
		})
		out = append(out, next...)
		frontier = next
	}
	return out, nil
}

// Attribute lifts the lines of the symbols Forward reached to the start
// symbol: hops grow by the depth (dropped past MaxHops), the line is the
// start's call towards the symbol. The source display fields are left empty
// (the caller is answering about the start). One line per (node,
// direction), kept by dataaccess.Preferred, sorted.
func Attribute(repo string, start int64, reached []Reached, lines []Linked) []Linked {
	at := map[symKey]Reached{}
	for _, r := range reached {
		at[symKey{r.Repo, r.ID}] = r
	}
	var out []Linked
	for _, l := range lines {
		r, ok := at[symKey{l.Repo, l.SourceID}]
		if l.SourceType != "symbol" || !ok || l.Hops+r.Depth > dataaccess.MaxHops {
			continue
		}
		n := l
		n.Repo, n.SourceID, n.Hops = repo, start, l.Hops+r.Depth
		if r.Depth > 0 {
			n.Line, n.Through = r.Line, r.Through
			n.SymbolName, n.SymbolKind, n.Receiver, n.Scip, n.Package, n.FilePath = "", "", "", "", "", ""
		}
		out = append(out, n)
	}
	return dedupe(out)
}

// preferred reports whether linked line a is kept over b (both inferred):
// spec 003's dataaccess.Preferred.
func preferred(a, b Linked) bool {
	return dataaccess.Preferred(asAccess(classInferred, a.Line, a.Hops, a.Via), asAccess(classInferred, b.Line, b.Hops, b.Via))
}

func asAccess(class string, line, hops int, via string) dataaccess.Access {
	return dataaccess.Access{Class: class, Line: line, Hops: hops, Via: via}
}

// dedupe keeps one line per (repo, source, node, direction), sorted.
func dedupe(ls []Linked) []Linked {
	type key struct {
		repo, typ string
		id        int64
		node      storage.DataNode
		dir       string
	}
	at := map[key]int{}
	var out []Linked
	for _, l := range ls {
		k := key{l.Repo, l.SourceType, l.SourceID, l.Node, l.Direction}
		if i, ok := at[k]; ok {
			if preferred(l, out[i]) {
				out[i] = l
			}
			continue
		}
		at[k] = len(out)
		out = append(out, l)
	}
	sortLinked(out)
	return out
}

// unresolvedSet joins unresolved calls of one call site.
type unresolvedSet map[string]*UnresolvedCall

func (s unresolvedSet) add(u UnresolvedCall) {
	k := fmt.Sprintf("%s|%s|%d|%d|%s", u.Repo, u.SourceType, u.SourceID, u.Line, u.Name)
	cur := s[k]
	if cur == nil {
		s[k] = &u
		return
	}
	cur.Candidates = max(cur.Candidates, u.Candidates)
	cur.Through = cmp.Or(cur.Through, u.Through)
	for _, n := range u.Nodes {
		if !slices.Contains(cur.Nodes, n) {
			cur.Nodes = append(slices.Clone(cur.Nodes), n)
		}
	}
	sort.Slice(cur.Nodes, func(i, j int) bool { return lessNode(cur.Nodes[i], cur.Nodes[j]) })
}

func (s unresolvedSet) list() []UnresolvedCall {
	var out []UnresolvedCall
	for _, k := range sortedKeys(s) {
		out = append(out, *s[k])
	}
	sortUnresolved(out)
	return out
}

// JoinUnresolved merges lists of unresolved calls, one entry per call site,
// sorted.
func JoinUnresolved(lists ...[]UnresolvedCall) []UnresolvedCall {
	s := unresolvedSet{}
	for _, l := range lists {
		for _, u := range l {
			s.add(u)
		}
	}
	return s.list()
}
