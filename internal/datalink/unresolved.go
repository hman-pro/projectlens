package datalink

import (
	"sort"

	"github.com/hman-pro/projectlens/internal/storage"
)

// UnresolvedCall is an outbound call with several candidate helpers, one of
// which reaches a container in scope (research R7). It is never attributed.
type UnresolvedCall struct {
	Repo       string
	SourceType string // "symbol" | "file"
	SourceID   int64
	Symbol     string // "Receiver.Name" or "Name"; empty for a file source
	Scip       string
	FilePath   string
	Name       string // the called name
	Line       int
	Candidates int
	// Nodes are the containers in scope some candidate reaches, sorted.
	Nodes []storage.DataNode
	// Through is the interface or abstract method called, when the
	// candidates are its implementations (spec 012).
	Through string
}

// nodesOf returns the in-scope containers the groups' helpers reach, sorted.
func (ix *index) nodesOf(groups map[groupKey][]definition) []storage.DataNode {
	seen := map[storage.DataNode]bool{}
	var out []storage.DataNode
	for _, defs := range groups {
		for _, d := range defs {
			for _, h := range ix.helpers[defKey{d.repo, d.row.ID}] {
				if !seen[h.Node] {
					seen[h.Node] = true
					out = append(out, h.Node)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return lessNode(out[i], out[j]) })
	return out
}

func unresolvedCall(repo string, c storage.OutboundCallRow, candidates int, nodes []storage.DataNode) UnresolvedCall {
	u := UnresolvedCall{
		Repo: repo, SourceType: c.SourceType, SourceID: c.SourceID, Scip: c.Scip,
		FilePath: c.FilePath, Name: c.Name, Line: c.Line, Candidates: candidates, Nodes: nodes,
	}
	if c.SourceType == "symbol" {
		u.Symbol = displayName(c.Receiver, c.SymbolName)
	}
	return u
}

// Reaches reports whether some candidate of the call reaches node: the
// call belongs in that container's unresolved group.
func (u UnresolvedCall) Reaches(node storage.DataNode) bool {
	for _, n := range u.Nodes {
		if n == node {
			return true
		}
	}
	return false
}

// sortUnresolved orders by repo, file and line (contracts: unresolved_calls).
func sortUnresolved(us []UnresolvedCall) {
	sort.SliceStable(us, func(i, j int) bool {
		a, b := us[i], us[j]
		switch {
		case a.Repo != b.Repo:
			return a.Repo < b.Repo
		case a.FilePath != b.FilePath:
			return a.FilePath < b.FilePath
		case a.Line != b.Line:
			return a.Line < b.Line
		case a.SourceID != b.SourceID:
			return a.SourceID < b.SourceID
		}
		return a.Name < b.Name
	})
}
