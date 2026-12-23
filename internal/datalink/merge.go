package datalink

import (
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/storage"
)

// confidenceInferred is the numeric confidence of an inferred data access
// (spec 003's indexer value).
const confidenceInferred = 0.8

// Merge folds linked lines into one container's stored lines (research R5
// step 7, FR-011): per (repo, source, direction) one line survives, ranked
// by spec 003's dataaccess.Preferred (extracted, then ambiguous, then
// inferred; then the smallest line; then the fewest hops). A linked line
// that wins replaces every stored line of its key; one that loses is
// dropped. A read and a write of one source stay two lines (lens-mcp folds
// them to "both"); references are left alone.
//
// Call it with the lines of one container (or container group): the key
// carries no node, so lines into two containers would compete. The input
// is not modified; a repo with only linked lines gets an entry.
func Merge(stored map[string][]storage.DataAccessLine, linked []Linked) map[string][]storage.DataAccessLine {
	type key struct {
		repo, typ string
		id        int64
		dir       string
	}
	best := map[key]Linked{}
	var order []key
	for _, l := range linked {
		k := key{l.Repo, l.SourceType, l.SourceID, l.Direction}
		cur, ok := best[k]
		if !ok {
			order = append(order, k)
		}
		if !ok || preferred(l, cur) {
			best[k] = l
		}
	}

	// A linked line wins when no stored line of its key is preferred to it.
	wins := map[key]bool{}
	for _, k := range order {
		wins[k] = true
	}
	for repo, ls := range stored {
		for _, s := range ls {
			dir, ok := lineDirection(s.EdgeType)
			if !ok {
				continue
			}
			k := key{repo, s.SourceType, s.SourceID, dir}
			if l, ok := best[k]; ok && !dataaccess.Preferred(asAccess(classInferred, l.Line, l.Hops, l.Via), storedAccess(s)) {
				wins[k] = false
			}
		}
	}

	out := make(map[string][]storage.DataAccessLine, len(stored))
	for repo, ls := range stored {
		kept := make([]storage.DataAccessLine, 0, len(ls))
		for _, s := range ls {
			if dir, ok := lineDirection(s.EdgeType); ok && wins[key{repo, s.SourceType, s.SourceID, dir}] {
				continue // a linked line replaces it
			}
			kept = append(kept, s)
		}
		out[repo] = kept
	}
	var add []Linked
	for _, k := range order {
		if wins[k] {
			add = append(add, best[k])
		}
	}
	sortLinked(add)
	for _, l := range add {
		out[l.Repo] = append(out[l.Repo], l.AccessLine())
	}
	return out
}

func lineDirection(edgeType string) (string, bool) {
	switch edgeType {
	case edgeReads:
		return dataaccess.DirRead, true
	case edgeWrites:
		return dataaccess.DirWrite, true
	}
	return "", false
}

func storedAccess(s storage.DataAccessLine) dataaccess.Access {
	via, _ := s.Properties["via"].(string)
	return asAccess(s.ConfidenceClass, s.Line, intProp(s.Properties["hops"]), via)
}

// AccessLine renders a linked line as a data-access line of the consumer's
// repo, so lens-mcp folds it with the stored ones: inferred, provenance
// data_access, properties line, via, via_scip, hops, via_repo and (when
// set) calls and through, numbers as a JSON round trip gives them. NodeID is left 0:
// the node's row lives in ViaRepo's schema (Linked.NodeID).
func (l Linked) AccessLine() storage.DataAccessLine {
	edge := edgeReads
	if l.Direction == dataaccess.DirWrite {
		edge = edgeWrites
	}
	props := map[string]any{
		"line": float64(l.Line), "hops": float64(l.Hops),
		"via": l.Via, "via_scip": l.ViaScip, "via_repo": l.ViaRepo,
	}
	if l.Calls != "" {
		props["calls"] = l.Calls
	}
	if l.Through != "" {
		props["through"] = l.Through
	}
	return storage.DataAccessLine{
		Node: l.Node, EdgeType: edge, Provenance: "data_access",
		ConfidenceClass: classInferred, Confidence: confidenceInferred, Properties: props,
		SourceType: l.SourceType, SourceID: l.SourceID,
		SymbolName: l.SymbolName, SymbolKind: l.SymbolKind, Receiver: l.Receiver, Scip: l.Scip,
		FilePath: l.FilePath, Package: l.Package, Language: l.Language, Line: l.Line,
	}
}
