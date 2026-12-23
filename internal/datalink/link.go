// Package datalink links consumers' outbound calls to helpers defined in
// other projects of the workspace when a question is answered (spec 004,
// research R5–R8). It is pure Go over plain inputs that lens-mcp fetches
// from every member: it never touches a database or an extractor.
//
// Backward (a container answer):
//
//  1. Helpers(repo, lines) per member: the lines that may pass across.
//  2. Names(helpers, reexports): the names to fetch outbound calls and
//     definitions for, per language.
//  3. Optionally Match(in).Overloaded: definitions whose every access line
//     the FR-005 comparison needs (Input.Reach).
//  4. Link(in): level-0 consumer lines, unresolved calls, unmatched count.
//  5. Callers(lines, helpers, fetch, dispatch): the callers of the consumers
//     and, through interfaces, of the helpers, within the budget.
//  6. Merge(stored, linked): one line per (repo, source, direction).
//
// Forward (a symbol answer): Forward walks the symbol's callees, Link links
// the outbound calls of the symbols reached, Attribute lifts the lines to
// the symbol.
package datalink

import (
	"sort"

	"github.com/hman-pro/projectlens/internal/storage"
)

const (
	modeQualified = "qualified"
	modeMember    = "member"
)

// Member is one member repository's facts, keyed by language where the
// storage reads are per language.
type Member struct {
	Outbound    []storage.OutboundCallRow
	Definitions map[string][]storage.DefinitionRow // language -> DefinitionsByNames
	Packages    map[string][]string                // language -> DefinedPackages
}

// Input is everything one link needs.
type Input struct {
	// Helpers are the lines in the answer's scope (Helpers()).
	Helpers []Helper
	// Reach optionally adds lines outside the scope, used only to compare
	// overloads' (node, direction) sets (FR-005): every line of each
	// definition in Match(in).Overloaded. Without it the comparison sees
	// the scope's lines only.
	Reach     []Helper
	Reexports []storage.PythonReexport
	Members   map[string]Member // repo slug -> facts
	// Dispatches reports whether dispatch found an implementation for the
	// call at c's site (spec 012); nil when it was not asked.
	Dispatches func(repo string, c storage.OutboundCallRow) bool
}

// Linked is one consumer line: a symbol (or file) in Repo that reaches Node
// through a helper in ViaRepo.
type Linked struct {
	Repo       string
	SourceType string // "symbol" | "file"
	SourceID   int64
	// Display data of the source (empty for a file source but FilePath).
	SymbolName, SymbolKind, Receiver, Scip, Package, Language, FilePath string
	Line                                                                int   // the call (or the call towards it)
	NodeID                                                              int64 // the node's id in ViaRepo's schema
	Node                                                                storage.DataNode
	Direction                                                           string // read | write
	Hops                                                                int
	Via, ViaScip                                                        string // the method that touches the container
	Calls                                                               string // the library function called, when not Via
	ViaRepo                                                             string
	Through                                                             string // the interface or abstract method the path crosses (spec 012)
}

// Result is what Link found.
type Result struct {
	// Lines are the level-0 consumer lines: one per (outbound call, node,
	// direction), sorted. Callers adds the consumers' callers.
	Lines []Linked
	// Unresolved are the calls with more than one candidate of which at
	// least one reaches a container in scope (research R7), sorted.
	Unresolved []UnresolvedCall
	// Unmatched counts qualified calls that match no definition although
	// the module (a module-level function's) or the type (a method's) they
	// name is defined by some member (the workspace overview only). A type
	// the workspace does not define, in a namespace it does, is not counted.
	Unmatched int
}

// UnresolvedCount is the workspace overview's count: the unresolved calls
// plus the unmatched ones (research R7).
func (r Result) UnresolvedCount() int { return len(r.Unresolved) + r.Unmatched }

// defKey is one definition across the workspace.
type defKey struct {
	repo string
	id   int64
}

// groupKey is a definition group: same-named overloads of one type in one
// file of one member are one group (research R4). Storage records no
// project, so the file keeps two projects of one repository (or a C#
// partial class split across files) apart: separate candidates, never a
// link on a guess (FR-002).
type groupKey struct {
	repo, lang, pkg, recv, name, file string
}

type definition struct {
	repo string
	row  storage.DefinitionRow
}

// index holds the workspace's definitions, helpers and re-exports.
type index struct {
	exact    map[groupKey][]definition  // repo and file empty: every member's
	byPkg    map[[3]string][]definition // (lang, package, name), receivers non-empty
	packages map[string]map[string]bool // lang -> defined packages
	types    map[string]map[string]bool // lang -> "<package>:<type chain>" of the fetched type definitions
	helpers  map[defKey][]Helper
	reach    map[defKey]map[nodeDir]bool
	rx       reexports
}

type nodeDir struct {
	node storage.DataNode
	dir  string
}

func newIndex(in Input) *index {
	ix := &index{
		exact:    map[groupKey][]definition{},
		byPkg:    map[[3]string][]definition{},
		packages: map[string]map[string]bool{},
		types:    map[string]map[string]bool{},
		helpers:  map[defKey][]Helper{},
		reach:    map[defKey]map[nodeDir]bool{},
		rx:       indexReexports(in.Reexports),
	}
	for _, repo := range sortedRepos(in.Members) {
		m := in.Members[repo]
		for _, lang := range sortedKeys(m.Definitions) {
			seen := map[int64]bool{}
			for _, d := range m.Definitions[lang] {
				if d.Excluded || seen[d.ID] {
					continue // FR-006: an excluded definition is never a target
				}
				if typeKinds[d.Kind] {
					if ix.types[lang] == nil {
						ix.types[lang] = map[string]bool{}
					}
					ix.types[lang][d.Package+":"+joinDot(d.Receiver, d.Name)] = true
				}
				seen[d.ID] = true
				def := definition{repo: repo, row: d}
				k := groupKey{lang: lang, pkg: d.Package, recv: d.Receiver, name: d.Name}
				ix.exact[k] = append(ix.exact[k], def)
				if d.Receiver != "" {
					pk := [3]string{lang, d.Package, d.Name}
					ix.byPkg[pk] = append(ix.byPkg[pk], def)
				}
			}
		}
		for lang, ps := range m.Packages {
			if ix.packages[lang] == nil {
				ix.packages[lang] = map[string]bool{}
			}
			for _, p := range ps {
				ix.packages[lang][p] = true
			}
		}
	}
	for _, h := range in.Helpers {
		k := defKey{h.Repo, h.SymbolID}
		ix.helpers[k] = append(ix.helpers[k], h)
	}
	for _, hs := range [][]Helper{in.Helpers, in.Reach} {
		for _, h := range hs {
			k := defKey{h.Repo, h.SymbolID}
			if ix.reach[k] == nil {
				ix.reach[k] = map[nodeDir]bool{}
			}
			ix.reach[k][nodeDir{h.Node, h.Direction}] = true
		}
	}
	return ix
}

// typeKinds are the symbol kinds that define a type (a call's receiver).
var typeKinds = map[string]bool{"class": true, "struct": true, "record": true, "interface": true, "enum": true}

// match is what one outbound call matched.
type match struct {
	groups map[groupKey][]definition
	refs   []ref // every place the call's targets name, re-exports followed
}

// matchCall collects the definition groups one outbound call may land on
// (research R5 step 5): its targets, rewritten through the Python
// re-exports, matched against every member's non-excluded definitions.
func (ix *index) matchCall(c storage.OutboundCallRow) match {
	var start []ref
	for _, t := range c.Targets {
		if r, ok := parseTarget(t, c.Name, c.Mode); ok {
			start = append(start, r)
		}
	}
	refs := start
	if c.Language == "python" {
		refs = ix.rx.expand(start)
	}
	m := match{groups: map[groupKey][]definition{}}
	m.refs = refs
	for _, r := range refs {
		for _, d := range ix.lookup(c.Language, r) {
			k := groupKey{repo: d.repo, lang: c.Language, pkg: d.row.Package, recv: d.row.Receiver, name: d.row.Name, file: d.row.FilePath}
			if !containsDef(m.groups[k], d) {
				m.groups[k] = append(m.groups[k], d)
			}
		}
	}
	return m
}

func containsDef(ds []definition, d definition) bool {
	for _, x := range ds {
		if x.repo == d.repo && x.row.ID == d.row.ID {
			return true
		}
	}
	return false
}

// lookup returns the definitions one ref matches.
func (ix *index) lookup(lang string, r ref) []definition {
	var cands []definition
	if !r.any {
		cands = ix.exact[groupKey{lang: lang, pkg: r.module, recv: r.recv, name: r.name}]
	} else {
		for _, d := range ix.byPkg[[3]string{lang, r.module, r.name}] {
			if r.recv == "" || d.row.Receiver == r.recv || hasDottedPrefix(d.row.Receiver, r.recv) {
				cands = append(cands, d)
			}
		}
	}
	if !r.exported {
		return cands
	}
	var out []definition
	for _, d := range cands {
		if d.row.Exported {
			out = append(out, d)
		}
	}
	return out
}

func hasDottedPrefix(s, prefix string) bool {
	return len(s) > len(prefix) && s[len(prefix)] == '.' && s[:len(prefix)] == prefix
}

// consistent reports whether every overload of a group reaches the same
// (node, direction) set (FR-005).
func (ix *index) consistent(defs []definition) bool {
	first := ix.reach[defKey{defs[0].repo, defs[0].row.ID}]
	for _, d := range defs[1:] {
		other := ix.reach[defKey{d.repo, d.row.ID}]
		if len(other) != len(first) {
			return false
		}
		for k := range other {
			if !first[k] {
				return false
			}
		}
	}
	return true
}

// Link links every member's outbound calls (research R5 step 5): a call
// whose candidates (definition groups across members, an inconsistent
// overload group counting once per overload, plus a member-mode call's
// local_candidates; at least the receiver's bound types, T027) number
// exactly one is linked to that group's helpers; more, with one reaching
// a container in scope, is unresolved; none counts
// as unmatched for a qualified call whose module or type the workspace
// defines (research R7). A qualified row typed by a declaration (Declared,
// spec 005 R7) is dropped when every definition it matches is abstract, pins
// its site only on a concrete match, and, matching nothing, is counted
// unmatched only when no member-mode row shares its site. A member-mode
// fallback at a call site its qualified call pins is skipped (pinned).
func Link(in Input) Result {
	ix := newIndex(in)
	pinned := ix.pinned(in)
	members := memberSites(in)
	var res Result
	for _, repo := range sortedRepos(in.Members) {
		for _, c := range in.Members[repo].Outbound {
			if c.Mode == modeMember && pinned[repo][siteOf(c)] {
				continue
			}
			m := ix.matchCall(c)
			if c.Declared && c.Mode == modeQualified && allAbstract(m) {
				continue // R7: nothing to dispatch to; the fallback at its site decides
			}
			candidates := 0
			if c.Mode == modeMember {
				candidates = c.LocalCandidates // FR-003: a qualified call names its module or type
			}
			for _, defs := range m.groups {
				if len(defs) > 1 && !ix.consistent(defs) {
					candidates += len(defs)
				} else {
					candidates++
				}
			}
			if len(m.groups) > 0 && c.BoundTypes > candidates {
				// T027: every type the receiver is bound to is a candidate,
				// also one that does not define the method itself (it
				// inherits it, or lies outside the workspace).
				candidates = c.BoundTypes
			}
			switch {
			case candidates == 0:
				// A declared row with a member-mode row at its site leaves the
				// decision to that fallback: nothing is counted twice.
				if c.Mode == modeQualified && ix.targetDefined(c.Language, m.refs) && !(c.Declared && members[repo][siteOf(c)]) {
					res.Unmatched++
				}
			case candidates == 1 && len(m.groups) == 1:
				for _, defs := range m.groups {
					res.Lines = append(res.Lines, ix.linkGroup(repo, c, defs)...)
				}
			case candidates > 1:
				if nodes := ix.nodesOf(m.groups); len(nodes) > 0 {
					res.Unresolved = append(res.Unresolved, unresolvedCall(repo, c, candidates, nodes))
				}
			}
		}
	}
	sortLinked(res.Lines)
	sortUnresolved(res.Unresolved)
	return res
}

// pinned returns, per repo, the call sites whose qualified call matches a
// definition or names a module or type some member defines: a Python
// member-mode fallback recorded at such a site (`from m import x`, x maybe
// an object m binds, T026 I-1) is not used, since x is that module or type.
func (ix *index) pinned(in Input) map[string]map[site]bool {
	out := map[string]map[site]bool{}
	for _, repo := range sortedRepos(in.Members) {
		for _, c := range in.Members[repo].Outbound {
			if c.Mode != modeQualified {
				continue
			}
			m := ix.matchCall(c)
			pins := len(m.groups) > 0 || ix.targetDefined(c.Language, m.refs)
			if c.Declared {
				// R7: only a concrete match pins a declared row; the type being
				// defined (an extension method) or an abstract member does not.
				// Neither does an abstract one, unless dispatch answers for the
				// call (spec 012 R9).
				pins = hasConcrete(m) || (allAbstract(m) && in.Dispatches != nil && in.Dispatches(repo, c))
			}
			if pins {
				if out[repo] == nil {
					out[repo] = map[site]bool{}
				}
				out[repo][siteOf(c)] = true
			}
		}
	}
	return out
}

// memberSites returns, per repo, the call sites that have a member-mode row.
func memberSites(in Input) map[string]map[site]bool {
	out := map[string]map[site]bool{}
	for repo, m := range in.Members {
		for _, c := range m.Outbound {
			if c.Mode != modeMember {
				continue
			}
			if out[repo] == nil {
				out[repo] = map[site]bool{}
			}
			out[repo][siteOf(c)] = true
		}
	}
	return out
}

// hasConcrete reports whether the call matched a definition with a body.
func hasConcrete(m match) bool {
	for _, defs := range m.groups {
		for _, d := range defs {
			if !d.row.Abstract {
				return true
			}
		}
	}
	return false
}

// allAbstract reports whether the call matched definitions and every one
// is abstract (interface, abstract or Python abstract member).
func allAbstract(m match) bool { return len(m.groups) > 0 && !hasConcrete(m) }

// targetDefined reports whether a member defines what one of the refs
// names: the module of a module-level function, the type of a method.
func (ix *index) targetDefined(lang string, refs []ref) bool {
	for _, r := range refs {
		switch {
		case r.any:
		case r.recv == "":
			if ix.packages[lang][r.module] {
				return true
			}
		case ix.types[lang][r.module+":"+r.recv]:
			return true
		}
	}
	return false
}

// linkGroup gives the consumer call one line per (node, direction) the
// group's helpers reach in scope, through the helper with the fewest hops
// (research R6: hops = helper hops + 1).
func (ix *index) linkGroup(repo string, c storage.OutboundCallRow, defs []definition) []Linked {
	best := map[nodeDir]Helper{}
	var order []nodeDir
	for _, d := range defs {
		for _, h := range ix.helpers[defKey{d.repo, d.row.ID}] {
			k := nodeDir{h.Node, h.Direction}
			cur, ok := best[k]
			if !ok {
				order = append(order, k)
			}
			if !ok || h.Hops < cur.Hops || (h.Hops == cur.Hops && h.Scip < cur.Scip) {
				best[k] = h
			}
		}
	}
	called := displayName(defs[0].row.Receiver, defs[0].row.Name)
	var out []Linked
	for _, k := range order {
		h := best[k]
		via, viaScip := h.touch()
		l := Linked{
			Repo: repo, SourceType: c.SourceType, SourceID: c.SourceID,
			SymbolName: c.SymbolName, SymbolKind: c.SymbolKind, Receiver: c.Receiver, Scip: c.Scip,
			Package: c.Package, Language: c.Language, FilePath: c.FilePath, Line: c.Line,
			NodeID: h.NodeID, Node: h.Node, Direction: h.Direction, Hops: h.Hops + 1,
			Via: via, ViaScip: viaScip, ViaRepo: h.Repo,
		}
		if called != via {
			l.Calls = called
		}
		out = append(out, l)
	}
	return out
}

// Matches lists the definitions outbound calls land on, per repo, sorted.
type Matches struct {
	// All is every matched definition: the forward walk (research R8)
	// fetches their access lines as Helpers.
	All map[string][]int64
	// Overloaded is the matched definitions in groups of more than one
	// overload: their full access lines are Input.Reach (FR-005).
	Overloaded map[string][]int64
}

// Match returns the definitions in.Members' outbound calls may land on.
// It needs no helpers.
func Match(in Input) Matches {
	ix := newIndex(in)
	pinned := ix.pinned(in)
	all, over := map[defKey]bool{}, map[defKey]bool{}
	for _, repo := range sortedRepos(in.Members) {
		for _, c := range in.Members[repo].Outbound {
			if c.Mode == modeMember && pinned[repo][siteOf(c)] {
				continue
			}
			m := ix.matchCall(c)
			if c.Declared && c.Mode == modeQualified && allAbstract(m) {
				continue
			}
			for _, defs := range m.groups {
				for _, d := range defs {
					k := defKey{d.repo, d.row.ID}
					all[k] = true
					if len(defs) > 1 {
						over[k] = true
					}
				}
			}
		}
	}
	return Matches{All: byRepo(all), Overloaded: byRepo(over)}
}

func byRepo(keys map[defKey]bool) map[string][]int64 {
	out := map[string][]int64{}
	for k := range keys {
		out[k.repo] = append(out[k.repo], k.id)
	}
	for _, ids := range out {
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	}
	return out
}

func sortedRepos(m map[string]Member) []string {
	out := make([]string, 0, len(m))
	for r := range m {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func lessNode(a, b storage.DataNode) bool {
	for _, p := range [][2]string{{a.Kind, b.Kind}, {a.Database, b.Database}, {a.Name, b.Name}, {a.Catalog, b.Catalog}, {a.Member, b.Member}} {
		if p[0] != p[1] {
			return p[0] < p[1]
		}
	}
	return false
}

func sortLinked(ls []Linked) {
	sort.SliceStable(ls, func(i, j int) bool {
		a, b := ls[i], ls[j]
		switch {
		case a.Repo != b.Repo:
			return a.Repo < b.Repo
		case a.FilePath != b.FilePath:
			return a.FilePath < b.FilePath
		case a.Line != b.Line:
			return a.Line < b.Line
		case a.SourceType != b.SourceType:
			return a.SourceType < b.SourceType
		case a.SourceID != b.SourceID:
			return a.SourceID < b.SourceID
		case a.Node != b.Node:
			return lessNode(a.Node, b.Node)
		case a.Direction != b.Direction:
			return a.Direction < b.Direction
		case a.Hops != b.Hops:
			return a.Hops < b.Hops
		}
		return a.ViaScip < b.ViaScip
	})
}
