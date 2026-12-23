package dispatch

import (
	"slices"
	"strings"
)

// Method is a method definition, with what a reader shows of it.
type Method struct {
	Ref
	Scip     string
	Abstract bool
	Explicit string // the interface a C# member implements explicitly
}

// Methods are the definitions of one name in one language, by their type.
type Methods map[*node][]Method

// Methods groups the definitions of one name by the type that declares them.
func (h *Hierarchy) Methods(ms []Method) Methods {
	out := Methods{}
	for _, m := range ms {
		if n := h.byScip[m.Repo][ownerScip(m.Scip)]; n != nil {
			out[n] = append(out[n], m)
		}
	}
	for _, own := range out {
		slices.SortFunc(own, func(a, b Method) int { return strings.Compare(a.Scip, b.Scip) })
	}
	return out
}

// Group is one implementation: a type and its methods of the called name.
type Group struct {
	Type    Ref
	Methods []Method
}

// Result is what a call can run.
type Result struct {
	// Abstract are the methods the call names: the abstract ones of the
	// declared type, or an interface's, default bodies included. Empty when
	// the call is no dispatch.
	Abstract []Method
	Groups   []Group
	// Certain: exactly one implementation, and nothing in the workspace
	// that could be another.
	Certain bool
}

// Candidates is the number of implementations an answer reports: at least
// two when one that is not seen may exist.
func (r Result) Candidates() int {
	if !r.Certain && len(r.Groups) > 0 {
		return max(len(r.Groups), 2)
	}
	return len(r.Groups)
}

// Runs reports whether the call can run method m.
func (r Result) Runs(m Ref) bool {
	for _, g := range r.Groups {
		for _, x := range g.Methods {
			if x.Ref == m {
				return true
			}
		}
	}
	return false
}

// Implementations are the methods a call on the declared types can run
// (research R7). single is false when the receiver may hold another type
// too, whose result is then never certain.
func (h *Hierarchy) Implementations(declared []Ref, single bool, ms Methods) Result {
	var res Result
	w := &walk{ms: ms, groups: map[*node][]Method{}, sure: map[*node]bool{}}
	certain := single && len(declared) == 1
	for _, r := range declared {
		t := h.nodes[r]
		if t == nil {
			certain = false
			continue
		}
		called, ifaces, ok := w.called(t)
		if !ok {
			continue
		}
		for _, m := range called {
			if !slices.ContainsFunc(res.Abstract, func(x Method) bool { return x.Ref == m.Ref }) {
				res.Abstract = append(res.Abstract, m)
			}
		}
		certain = certain && !t.protocol // classes match a Protocol without naming it
		w.below(t, ifaces)
	}
	if len(res.Abstract) == 0 {
		return Result{}
	}
	counts := map[int]bool{}
	for _, m := range res.Abstract {
		counts[params(m.Scip)] = true
	}
	owners := make([]*node, 0, len(w.groups))
	for n := range w.groups {
		owners = append(owners, n)
	}
	slices.SortFunc(owners, compareNodes)
	for _, n := range owners {
		res.Groups = append(res.Groups, Group{Type: n.ref, Methods: sameArity(n, w.groups[n], counts)})
	}
	res.Certain = certain && len(owners) == 1 && w.sure[owners[0]] && !w.unseen && !w.guessed(owners[0])
	return res
}

type walk struct {
	ms     Methods
	groups map[*node][]Method
	sure   map[*node]bool // the group is reached by sure links only
	unseen bool           // a type below may implement the method in a base no member defines
	maybe  []*node        // the owners that only guessed links reach
}

func (w *walk) guessed(only *node) bool {
	return slices.ContainsFunc(w.maybe, func(n *node) bool { return n != only })
}

// called returns the methods a call names on declared type t and, for an
// interface, the simple names of the interfaces they come from. An interface
// merges the methods of every interface it extends; a class takes its
// nearest definition, and dispatches only when that has no body.
func (w *walk) called(t *node) ([]Method, map[string]bool, bool) {
	if !t.iface() {
		b := w.body(t, nil)
		return b.abstract, nil, len(b.abstract) > 0 && len(b.concrete) == 0
	}
	var out []Method
	ifaces := map[string]bool{}
	seen := map[*node]bool{t: true}
	for level := []link{{t, sure}}; len(level) > 0; {
		var next []link
		for _, l := range level {
			n := l.to
			ifaces[n.typ.Chain[strings.LastIndex(n.typ.Chain, ".")+1:]] = true
			own := plain(w.ms[n])
			out = append(out, own...)
			for _, u := range n.up {
				if u.trust != guess && !seen[u.to] {
					seen[u.to] = true
					next = append(next, link{u.to, min(l.trust, u.trust)})
				}
			}
			if hasBody(own) { // a default body is itself a candidate
				w.add(n, bodies(own), l.trust == sure)
			}
		}
		level = next
	}
	return out, ifaces, len(out) > 0
}

// below adds the body each type under t would run.
func (w *walk) below(t *node, ifaces map[string]bool) {
	best := map[*node]trust{t: sure}
	for queue := []*node{t}; len(queue) > 0; queue = queue[1:] {
		n := queue[0]
		for _, d := range n.down {
			tr := min(best[n], d.trust)
			if was, ok := best[d.to]; !ok || tr > was {
				best[d.to] = tr
				queue = append(queue, d.to)
			}
		}
	}
	for n, tr := range best {
		if n == t {
			continue
		}
		if n.iface() {
			own := explicitOr(w.ms[n], ifaces)
			if hasBody(own) {
				w.found(n, bodies(own), tr, true)
			}
			continue
		}
		b := w.body(n, ifaces)
		if len(b.concrete) == 0 {
			w.unseen = w.unseen || b.opaque
		}
		for _, c := range b.concrete {
			w.found(c.owner, c.methods, tr, c.sure && !b.opaque && len(b.concrete) == 1)
		}
	}
}

func (w *walk) found(owner *node, ms []Method, tr trust, isSure bool) {
	if tr == guess {
		w.maybe = append(w.maybe, owner)
		return
	}
	w.add(owner, ms, tr == sure && isSure)
}

func (w *walk) add(owner *node, ms []Method, isSure bool) {
	w.groups[owner] = ms
	w.sure[owner] = w.sure[owner] || isSure
}

// body is one definition of the name that an object may run.
type body struct {
	owner   *node
	methods []Method
	sure    bool // reached by sure links only
}

// classBodies are what a class runs for the name.
type classBodies struct {
	concrete []body
	abstract []Method // the nearest definitions without a body
	// opaque: a base no member defines may hold a nearer definition.
	opaque bool
}

// body finds the nearest definitions of the name from class d up through
// its base classes. Every branch of the bases is followed to its own
// nearest one: a Python class runs a mixin's inherited body although
// another base, nearer in levels, declares the method abstract. A
// definition above another one found is overridden by it. The order of the
// bases is not stored, so several bodies are all possible.
func (w *walk) body(d *node, ifaces map[string]bool) classBodies {
	var out classBodies
	best := map[*node]trust{d: sure}
	hits := map[*node][]Method{}
	for queue := []*node{d}; len(queue) > 0; queue = queue[1:] {
		n := queue[0]
		if own := explicitOr(w.ms[n], ifaces); len(own) > 0 {
			hits[n] = own
			continue
		}
		out.opaque = out.opaque || n.opaque
		for _, u := range n.up {
			if u.trust == guess || u.to.iface() {
				continue
			}
			tr := min(best[n], u.trust)
			if was, ok := best[u.to]; !ok || tr > was {
				best[u.to] = tr
				queue = append(queue, u.to)
			}
		}
	}
	owners := make([]*node, 0, len(hits))
	for n := range hits {
		owners = append(owners, n)
	}
	slices.SortFunc(owners, compareNodes)
	for _, n := range owners {
		if slices.ContainsFunc(owners, func(o *node) bool { return o != n && above(o, n) }) {
			continue
		}
		if own := hits[n]; hasBody(own) {
			out.concrete = append(out.concrete, body{n, bodies(own), best[n] == sure})
		} else {
			out.abstract = append(out.abstract, own...)
		}
	}
	return out
}

// above reports whether b is a base class of n, at any distance.
func above(n, b *node) bool {
	seen := map[*node]bool{n: true}
	for queue := []*node{n}; len(queue) > 0; queue = queue[1:] {
		for _, u := range queue[0].up {
			if u.trust == guess || seen[u.to] {
				continue
			}
			if u.to == b {
				return true
			}
			seen[u.to] = true
			queue = append(queue, u.to)
		}
	}
	return false
}

// explicitOr are a type's methods for a call through the interfaces: its
// explicit implementations of one of them, else its ordinary methods.
func explicitOr(ms []Method, ifaces map[string]bool) []Method {
	var explicit []Method
	for _, m := range ms {
		if m.Explicit != "" && ifaces[m.Explicit] {
			explicit = append(explicit, m)
		}
	}
	if len(explicit) > 0 {
		return explicit
	}
	return plain(ms)
}

func plain(ms []Method) []Method {
	var out []Method
	for _, m := range ms {
		if m.Explicit == "" {
			out = append(out, m)
		}
	}
	return out
}

func hasBody(ms []Method) bool {
	return slices.ContainsFunc(ms, func(m Method) bool { return !m.Abstract })
}

func bodies(ms []Method) []Method {
	return slices.DeleteFunc(slices.Clone(ms), func(m Method) bool { return m.Abstract })
}

// sameArity drops a C# type's overloads whose parameter count matches no
// called method, unless that leaves none.
func sameArity(n *node, ms []Method, counts map[int]bool) []Method {
	if n.typ.Language != "csharp" {
		return ms
	}
	var out []Method
	for _, m := range ms {
		if counts[params(m.Scip)] {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return ms
	}
	return out
}

// ownerScip is the SCIP id of the type that declares a method: everything up
// to the last '#' before the parameter list.
func ownerScip(scip string) string {
	at := strings.Index(scip, " . ")
	at = max(at, 0)
	end := strings.IndexByte(scip[at:], '(')
	if end < 0 {
		end = len(scip) - at
	}
	return scip[:strings.LastIndexByte(scip[:at+end], '#')+1]
}

// params counts the parameters in a method's SCIP id.
func params(scip string) int {
	at := strings.LastIndexByte(scip, '#')
	list := scip[at+1:]
	open := strings.IndexByte(list, '(')
	if open < 0 || strings.HasPrefix(list[open:], "()") {
		return 0
	}
	n, depth := 1, 0
	for _, r := range list[open+1:] {
		switch r {
		case '<', '(', '[':
			depth++
		case '>', ')', ']':
			depth--
		case ',':
			if depth == 0 {
				n++
			}
		}
		if depth < 0 {
			break
		}
	}
	return n
}
