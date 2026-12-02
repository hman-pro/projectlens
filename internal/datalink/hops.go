package datalink

import (
	"fmt"
	"sort"

	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/storage"
)

// FetchFunc reads inferred syntax call edges for symbols of several members
// at once (repo slug -> symbol ids): storage CallersOf for Callers,
// CalleesOf for Forward. Callers and Forward call it once per level, so
// lens-mcp can fan the reads out in parallel.
type FetchFunc func(ids map[string][]int64) (map[string][]storage.CallEdgeRow, error)

type symKey struct {
	repo string
	id   int64
}

// Callers adds, to the level-0 lines Link returned, the consumer symbols
// that reach them along single-candidate (inferred) calls inside their own
// member (FR-009, research R5 step 6): a caller k levels up gets the line
// with hops + k, at the line of its call into the next symbol, as long as
// the total stays within dataaccess.MaxHops (FR-010). Excluded callers pass
// nothing on and are not walked through. Each symbol is reached once per
// starting symbol, at its fewest levels (spec 003's walk). The result holds
// the level-0 lines too, one line per (repo, source, node, direction) kept
// by dataaccess.Preferred, sorted.
func Callers(lines []Linked, fetch FetchFunc) ([]Linked, error) {
	type reached struct {
		id          int64
		level, line int
		row         storage.DefinitionRow
	}
	type walk struct {
		budget   int
		seen     map[int64]bool
		frontier []int64
		reached  []reached
	}
	walks := map[symKey]*walk{}
	var seeds []symKey
	maxBudget := 0
	for _, l := range lines {
		b := dataaccess.MaxHops - l.Hops
		if l.SourceType != "symbol" || b <= 0 {
			continue
		}
		k := symKey{l.Repo, l.SourceID}
		w := walks[k]
		if w == nil {
			w = &walk{seen: map[int64]bool{l.SourceID: true}, frontier: []int64{l.SourceID}}
			walks[k] = w
			seeds = append(seeds, k)
		}
		w.budget = max(w.budget, b)
		maxBudget = max(maxBudget, b)
	}
	sort.Slice(seeds, func(i, j int) bool {
		if seeds[i].repo != seeds[j].repo {
			return seeds[i].repo < seeds[j].repo
		}
		return seeds[i].id < seeds[j].id
	})

	callers := map[symKey][]storage.CallEdgeRow{}
	fetched := map[symKey]bool{}
	for level := 1; level <= maxBudget; level++ {
		need := map[string][]int64{}
		for _, s := range seeds {
			w := walks[s]
			if w.budget < level {
				continue
			}
			for _, id := range w.frontier {
				if k := (symKey{s.repo, id}); !fetched[k] {
					fetched[k] = true
					need[s.repo] = append(need[s.repo], id)
				}
			}
		}
		if len(need) > 0 {
			for _, ids := range need {
				sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			}
			rows, err := fetch(need)
			if err != nil {
				return nil, fmt.Errorf("datalink: callers: %w", err)
			}
			for _, repo := range sortedKeys(rows) {
				for _, r := range rows[repo] {
					k := symKey{repo, r.TargetID}
					callers[k] = append(callers[k], r)
				}
			}
		}
		for _, s := range seeds {
			w := walks[s]
			if w.budget < level {
				continue
			}
			var next []int64
			for _, callee := range w.frontier {
				for _, r := range callers[symKey{s.repo, callee}] {
					c := r.SourceID
					if c == callee || w.seen[c] {
						continue
					}
					w.seen[c] = true
					if r.Other.Excluded {
						continue // excluded code passes nothing on (FR-006)
					}
					line := r.Line
					if line == 0 {
						line = r.Other.LineStart // an edge stored before calls carried a line
					}
					w.reached = append(w.reached, reached{id: c, level: level, line: line, row: r.Other})
					next = append(next, c)
				}
			}
			w.frontier = next
		}
	}

	out := append([]Linked(nil), lines...)
	for _, l := range lines {
		w := walks[symKey{l.Repo, l.SourceID}]
		if l.SourceType != "symbol" || w == nil {
			continue
		}
		for _, r := range w.reached {
			if l.Hops+r.level > dataaccess.MaxHops {
				continue
			}
			n := l
			n.SourceID, n.Line, n.Hops = r.id, r.line, l.Hops+r.level
			n.SymbolName, n.SymbolKind, n.Receiver, n.Scip = r.row.Name, r.row.Kind, r.row.Receiver, r.row.Scip
			n.Package, n.FilePath = r.row.Package, r.row.FilePath
			out = append(out, n)
		}
	}
	return dedupe(out), nil
}

// Reached is a symbol the forward walk reached from its start: Depth calls
// away, Line being the start's line of the first call on the path (0 for
// the start itself).
type Reached struct {
	ID    int64
	Depth int
	Line  int
}

// Forward walks a symbol's callees inside its member (research R8), up to
// MaxHops-1 levels (a linked line costs at least one hop), skipping excluded
// callees. startLine stands in for an edge stored without a call line. The
// start itself is the first entry (Depth 0); then level by level, by id.
func Forward(repo string, start int64, startLine int, fetch FetchFunc) ([]Reached, error) {
	out := []Reached{{ID: start}}
	seen := map[int64]bool{start: true}
	frontier := []Reached{{ID: start}}
	for depth := 1; depth < dataaccess.MaxHops && len(frontier) > 0; depth++ {
		ids := make([]int64, 0, len(frontier))
		from := map[int64]Reached{}
		for _, f := range frontier {
			ids = append(ids, f.ID)
			from[f.ID] = f
		}
		rows, err := fetch(map[string][]int64{repo: ids})
		if err != nil {
			return nil, fmt.Errorf("datalink: forward: %w", err)
		}
		var next []Reached
		for _, r := range rows[repo] {
			parent, ok := from[r.SourceID]
			c := r.TargetID
			if !ok || c == r.SourceID || seen[c] {
				continue
			}
			seen[c] = true
			if r.Other.Excluded {
				continue
			}
			line := parent.Line
			if depth == 1 {
				line = r.Line
				if line == 0 {
					line = startLine
				}
			}
			next = append(next, Reached{ID: c, Depth: depth, Line: line})
		}
		sort.Slice(next, func(i, j int) bool { return next[i].ID < next[j].ID })
		out = append(out, next...)
		frontier = next
	}
	return out, nil
}

// Attribute lifts the linked lines of the symbols Forward reached to the
// start symbol: hops grow by the depth (dropped past MaxHops), the line is
// the start's call towards the symbol. The source display fields are left
// empty (the caller is answering about the start). One line per (node,
// direction), kept by dataaccess.Preferred, sorted.
func Attribute(repo string, start int64, reached []Reached, lines []Linked) []Linked {
	at := map[int64]Reached{}
	for _, r := range reached {
		at[r.ID] = r
	}
	var out []Linked
	for _, l := range lines {
		r, ok := at[l.SourceID]
		if l.Repo != repo || l.SourceType != "symbol" || !ok || l.Hops+r.Depth > dataaccess.MaxHops {
			continue
		}
		n := l
		n.SourceID, n.Hops = start, l.Hops+r.Depth
		if r.Depth > 0 {
			n.Line = r.Line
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
