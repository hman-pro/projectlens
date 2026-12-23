// Package dispatch works out which methods a call to an interface or
// abstract method can run (spec 012). It is pure Go over the facts every
// member of a workspace stores: lens-mcp fetches them, this package joins
// them. "Exactly one implementation" is a claim about the whole workspace,
// so nothing here is computed for a member alone or stored.
package dispatch

import (
	"slices"
	"strings"
)

// Ref is a symbol row of a member.
type Ref struct {
	Repo string
	ID   int64
}

// Type is a C# or Python type definition.
type Type struct {
	ID       int64
	Language string
	Scip     string
	Package  string // C# namespace or Python module
	Chain    string // enclosing types and name, dotted
	Kind     string
}

// Base is one base reference of a type, as the member's resolver left it
// (storage type_bases).
type Base struct {
	SourceID int64
	Language string
	Name     string
	BaseIDs  []int64
	Targets  []string // "<module or namespace>:<type chain>"
	Guessed  bool
}

// Reexport is one Python package re-export.
type Reexport struct{ Module, Name, TargetModule, TargetName string }

// Member is one member's facts.
type Member struct {
	Repo      string
	Types     []Type
	Bases     []Base
	Reexports []Reexport
}

// trust is how sure a base link is.
type trust int

const (
	guess  trust = iota // a name match: never makes an implementation, but prevents "exactly one"
	either              // one of several types the reference may name
	sure
)

type link struct {
	to    *node
	trust trust
}

type node struct {
	ref      Ref
	typ      Type
	up, down []link
	// opaque: a base no member defines may give this type any method.
	opaque   bool
	protocol bool
}

func (n *node) iface() bool { return n.typ.Kind == "interface" }

type typeName struct{ lang, pkg, chain string }

// Hierarchy is the merged inheritance graph of every member. It is
// read-only once built, so requests may share it.
type Hierarchy struct {
	nodes  map[Ref]*node
	byName map[typeName][]*node
	byScip map[string]map[string]*node // repo -> SCIP id
	rx     map[[2]string][]Reexport    // module, name ("*" for a star import)
}

// pyInert are Python bases outside the workspace that give a type no method
// of its own project's making.
var pyInert = map[string]bool{"object": true, "ABC": true, "Protocol": true, "Generic": true, "ABCMeta": true}

// Build merges the members' facts. It does not depend on their order.
func Build(members []Member) *Hierarchy {
	h := &Hierarchy{nodes: map[Ref]*node{}, byName: map[typeName][]*node{}, byScip: map[string]map[string]*node{}, rx: map[[2]string][]Reexport{}}
	simple := map[[2]string][]*node{} // language, simple name
	for _, m := range members {
		h.byScip[m.Repo] = make(map[string]*node, len(m.Types))
		for _, t := range m.Types {
			n := &node{ref: Ref{m.Repo, t.ID}, typ: t}
			h.nodes[n.ref] = n
			k := typeName{t.Language, t.Package, t.Chain}
			h.byName[k] = append(h.byName[k], n)
			h.byScip[m.Repo][t.Scip] = n
			sk := [2]string{t.Language, t.Chain[strings.LastIndex(t.Chain, ".")+1:]}
			simple[sk] = append(simple[sk], n)
		}
		for _, r := range m.Reexports {
			k := [2]string{r.Module, r.Name}
			h.rx[k] = append(h.rx[k], r)
		}
	}
	for _, m := range members {
		for _, b := range m.Bases {
			n := h.nodes[Ref{m.Repo, b.SourceID}]
			if n == nil {
				continue
			}
			if b.Language == "python" && b.Name == "Protocol" {
				n.protocol = true
			}
			to, tr := h.link(m.Repo, b, simple)
			linked := false
			for _, t := range to {
				if t != n {
					n.up = append(n.up, link{t, tr})
					t.down = append(t.down, link{n, tr})
					linked = true
				}
			}
			if (!linked || tr == guess) && !inert(b) {
				n.opaque = true
			}
		}
	}
	for _, n := range h.nodes {
		sortLinks(n.up)
		sortLinks(n.down)
	}
	return h
}

// inert reports a base outside the workspace that cannot give a class a
// method: a C# interface by its naming convention (a class takes no body
// from it) and the Python typing bases.
func inert(b Base) bool {
	if b.Language == "python" {
		return pyInert[b.Name]
	}
	return len(b.Name) > 1 && b.Name[0] == 'I' && b.Name[1] >= 'A' && b.Name[1] <= 'Z' || b.Name == "object" || b.Name == "Object"
}

// link resolves a base reference (research R7): the project's own single
// candidate, else the types its targets name in any member, else a guess.
func (h *Hierarchy) link(repo string, b Base, simple map[[2]string][]*node) ([]*node, trust) {
	var own []*node
	for _, id := range b.BaseIDs {
		if n := h.nodes[Ref{repo, id}]; n != nil {
			own = append(own, n)
		}
	}
	if len(own) == 1 && !b.Guessed {
		return own, sure
	}
	switch to := h.named(b.Language, b.Targets); {
	case len(to) == 1:
		return to, sure
	case len(to) > 1:
		return to, either
	}
	if len(own) > 1 && len(b.Targets) == 0 && b.Language == "csharp" {
		return own, either // several in scope: a name with and without type parameters
	}
	if len(own) == 0 && len(b.Targets) == 0 {
		return simple[[2]string{b.Language, b.Name}], guess
	}
	return own, guess
}

// maxReexports bounds the chain of Python re-exports followed.
const maxReexports = 8

// named returns the types of every member that the targets name, Python
// re-exports followed.
func (h *Hierarchy) named(lang string, targets []string) []*node {
	var out []*node
	seen := map[string]bool{}
	var visit func(mod, chain string, hops int)
	visit = func(mod, chain string, hops int) {
		if k := mod + ":" + chain; chain == "" || seen[k] || hops > maxReexports {
			return
		} else {
			seen[k] = true
		}
		found := h.byName[typeName{lang, mod, chain}]
		for _, n := range found {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
		if len(found) > 0 || lang != "python" {
			return
		}
		first, rest, _ := strings.Cut(chain, ".")
		for _, r := range h.rx[[2]string{mod, first}] {
			visit(r.TargetModule, dotted(r.TargetName, rest), hops+1)
		}
		for _, r := range h.rx[[2]string{mod, "*"}] {
			visit(r.TargetModule, chain, hops+1)
		}
	}
	for _, t := range targets {
		mod, chain, _ := strings.Cut(t, ":")
		visit(mod, chain, 0)
	}
	slices.SortFunc(out, compareNodes)
	return out
}

// Named returns the types that targets name in any member.
func (h *Hierarchy) Named(lang string, targets []string) []Ref {
	var out []Ref
	for _, n := range h.named(lang, targets) {
		out = append(out, n.ref)
	}
	return out
}

func dotted(a, b string) string {
	if b == "" {
		return a
	}
	return a + "." + b
}

func compareNodes(a, b *node) int {
	if c := strings.Compare(a.ref.Repo, b.ref.Repo); c != 0 {
		return c
	}
	return strings.Compare(a.typ.Scip, b.typ.Scip)
}

func sortLinks(ls []link) {
	slices.SortFunc(ls, func(a, b link) int {
		if c := compareNodes(a.to, b.to); c != 0 {
			return c
		}
		return int(b.trust) - int(a.trust)
	})
}
