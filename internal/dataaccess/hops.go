package dataaccess

import (
	"slices"
	"sort"

	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// symRef locates a symbol: file context and index into its Symbols.
type symRef struct {
	fc  *fileCtx
	sym int
}

// propagate applies research R8: each extracted read/write of a symbol
// reaches the symbols that call it over inferred `calls` edges, up to
// MaxHops away, as inferred accesses naming the helper (Via). Ambiguous
// accesses, references and ambiguous call edges never propagate. Excluded
// callers (rule 1) receive nothing.
func (r *recogniser) propagate(ctxs []*fileCtx, calls []resolve.Edge) {
	callers := map[string][]string{}
	for _, e := range calls {
		if e.EdgeType == resolve.EdgeCalls && e.ConfidenceClass == resolve.ClassInferred && e.SourceScip != e.TargetScip {
			callers[e.TargetScip] = append(callers[e.TargetScip], e.SourceScip)
		}
	}
	if len(callers) == 0 {
		return
	}
	byScip := map[string]symRef{}
	byFile := map[string]*fileCtx{}
	for _, fc := range ctxs {
		if fc == nil {
			continue
		}
		byFile[fc.f.Path] = fc
		for i, s := range fc.f.Symbols {
			if _, dup := byScip[s.Scip]; s.Scip != "" && !dup {
				byScip[s.Scip] = symRef{fc: fc, sym: i}
			}
		}
	}

	type hop struct {
		scip   string
		callee string // the next symbol towards the helper
		hops   int
	}
	reach := map[string][]hop{} // helper SCIP -> callers within MaxHops (BFS order)
	direct := r.accesses
	for _, a := range direct {
		if a.Class != ClassExtracted || a.Direction == DirReference || a.FromSymbol < 0 {
			continue
		}
		fc := byFile[a.File]
		helper := fc.f.Symbols[a.FromSymbol]
		if helper.Scip == "" {
			continue
		}
		hs, done := reach[helper.Scip]
		if !done {
			seen := map[string]bool{helper.Scip: true}
			frontier := []string{helper.Scip}
			for h := 1; h <= MaxHops && len(frontier) > 0; h++ {
				var next []string
				for _, callee := range frontier {
					for _, c := range callers[callee] {
						if seen[c] {
							continue
						}
						seen[c] = true
						if ref, ok := byScip[c]; ok && r.skip(ref.fc, ref.sym) {
							continue // excluded code passes nothing on
						}
						hs = append(hs, hop{scip: c, callee: callee, hops: h})
						next = append(next, c)
					}
				}
				frontier = next
			}
			reach[helper.Scip] = hs
		}
		via := helper.Name
		if helper.Receiver != "" {
			via = helper.Receiver + "." + helper.Name
		}
		for _, h := range hs {
			caller, ok := byScip[h.scip]
			if !ok || r.skip(caller.fc, caller.sym) {
				continue
			}
			calleeName := ""
			if ref, ok := byScip[h.callee]; ok {
				calleeName = ref.fc.f.Symbols[ref.sym].Name
			}
			r.accesses = append(r.accesses, Access{
				FromSymbol: caller.sym,
				File:       caller.fc.f.Path,
				Line:       callLine(caller, calleeName),
				Node:       a.Node,
				Direction:  a.Direction,
				Class:      ClassInferred,
				Via:        via,
				ViaScip:    helper.Scip,
				Hops:       h.hops,
			})
		}
	}
}

// callLine is the first line in caller that calls name: from the call facts,
// else the call references, else the caller's first line.
func callLine(caller symRef, name string) int {
	best := 0
	for _, c := range caller.fc.f.Calls {
		if c.FromSymbol == caller.sym && c.Expr.Text == name && (best == 0 || c.Line < best) {
			best = c.Line
		}
	}
	if best == 0 {
		for _, ref := range caller.fc.f.Refs {
			if ref.FromSymbol == caller.sym && ref.Name == name && ref.Kind != syntax.RefImport && (best == 0 || ref.Line < best) {
				best = ref.Line
			}
		}
	}
	if best == 0 {
		best = caller.fc.f.Symbols[caller.sym].LineStart
	}
	return best
}

type sourceKey struct {
	file string
	sym  int
}

// Preferred reports whether a is kept over b when both are one source's
// access of one node in one direction: extracted over ambiguous over
// inferred, then the smallest line, then the fewest hops.
func Preferred(a, b Access) bool {
	if ra, rb := classRank[a.Class], classRank[b.Class]; ra != rb {
		return ra < rb
	}
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	if a.Hops != b.Hops {
		return a.Hops < b.Hops
	}
	return a.Via < b.Via
}

// classRank orders trust classes for Preferred: lower is kept.
var classRank = map[string]int{ClassExtracted: 0, ClassAmbiguous: 1, ClassInferred: 2}

// finalise keeps one access per (source, node, direction) (see Preferred), drops
// references of a node the same source reads or writes (an ambiguous
// reference as a whole when it reads or writes any candidate), and sorts.
func finalise(in []Access) []Access {
	type key struct {
		src  sourceKey
		node NodeKey
		dir  string
	}
	better := Preferred
	best := map[key]int{}
	var kept []Access
	for _, a := range in {
		k := key{sourceKey{a.File, a.FromSymbol}, a.Node, a.Direction}
		if i, ok := best[k]; ok {
			if better(a, kept[i]) {
				kept[i] = a
			}
			continue
		}
		best[k] = len(kept)
		kept = append(kept, a)
	}
	accessed := map[sourceKey]map[NodeKey]bool{}
	for _, a := range kept {
		if a.Direction == DirReference {
			continue
		}
		src := sourceKey{a.File, a.FromSymbol}
		if accessed[src] == nil {
			accessed[src] = map[NodeKey]bool{}
		}
		accessed[src][a.Node] = true
	}
	// An ambiguous reference goes as a whole when any candidate is accessed.
	touched := func(a Access) bool {
		seen := accessed[sourceKey{a.File, a.FromSymbol}]
		if seen[a.Node] {
			return true
		}
		for _, db := range a.CandidateDatabases {
			n := a.Node
			n.Database = db
			if seen[n] {
				return true
			}
		}
		return false
	}
	out := kept[:0]
	for _, a := range kept {
		if a.Direction == DirReference && touched(a) {
			continue
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool { return less(out[i], out[j]) })
	return slices.Clip(out)
}

func less(a, b Access) bool {
	if a.File != b.File {
		return a.File < b.File
	}
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	if a.FromSymbol != b.FromSymbol {
		return a.FromSymbol < b.FromSymbol
	}
	if a.Direction != b.Direction {
		return a.Direction < b.Direction
	}
	x, y := a.Node, b.Node
	for _, p := range [][2]string{{x.Kind, y.Kind}, {x.Database, y.Database}, {x.Catalog, y.Catalog}, {x.Member, y.Member}, {x.Name, y.Name}} {
		if p[0] != p[1] {
			return p[0] < p[1]
		}
	}
	return a.Class < b.Class
}
