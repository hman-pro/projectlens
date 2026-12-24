package dataaccess

import (
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// A query set held in a variable goes on where the variable is used: the
// chain is one access (FR-007), at its end. This file takes away the starts
// that a later chain of the same function continues. The facts carry no
// control flow, so "later" is later in the source.

// chainEnd is what one whole chain comes to: accesses, or the reason there
// are none.
type chainEnd struct {
	call     *syntax.Call
	accesses []TableAccess
	reason   string
	builtins []*djangoModel // Django's own models among them
	dropped  bool           // another chain continues it
}

// variableUse is where chains continue what a variable holds. Positions are
// indexes into fileChains.ends, -1 for none; a use through another variable
// (`b = a`) counts at the line that hands it over, 0 for none.
type variableUse struct {
	attached, missed         int
	attachedLine, missedLine int
	iterated                 []int // lines of loops and comprehensions over it
}

// choice is a chain that starts at `(a if c else b)`.
type choice struct {
	end  int
	root *syntax.Expr
}

// fileChains are the chains of one file, in the order of its calls.
type fileChains struct {
	s       *fileScopes
	ends    []chainEnd
	used    map[scopeName]*variableUse
	choices []choice
}

func (c *fileChains) use(k scopeName) *variableUse {
	u := c.used[k]
	if u == nil {
		u = &variableUse{attached: -1, missed: -1}
		c.used[k] = u
	}
	return u
}

func (c *fileChains) mark(k scopeName, end int) {
	if u := c.use(k); c.ends[end].reason == "" {
		u.attached = max(u.attached, end)
	} else {
		u.missed = max(u.missed, end)
	}
}

// add records the outcome of a chain, and what it continues.
func (c *fileChains) add(e chainEnd, steps []chainStep, root *syntax.Expr) {
	if len(e.accesses) == 0 && e.reason == "" {
		return
	}
	c.ends = append(c.ends, e)
	at, sym := len(c.ends)-1, e.call.FromSymbol
	switch {
	case root != nil && root.Kind == syntax.ExprCond && len(steps) > 0:
		if c.s.r.continues(c.s.eval(root, sym), steps[0]) {
			c.choices = append(c.choices, choice{at, root})
		}
	case root == nil && len(steps) > 1:
		if k, ok := c.s.variable(steps[0], sym); ok && k.sym == sym && c.s.r.continues(c.s.valueOf(k), steps[1]) {
			c.mark(k, at)
		}
	}
}

// variable is the variable a chain starts at, in whatever scope binds it.
func (s *fileScopes) variable(first chainStep, sym int) (scopeName, bool) {
	at, ok := s.lookup(sym, first.name)
	k := scopeName{at, first.name}
	return k, ok && !first.called && s.plain[k]
}

// continues reports whether step st goes on with a query v holds, rather than
// with an instance.
func (r *accessReader) continues(v ormValue, st chainStep) bool {
	query, others := false, false
	for i := range v.alts {
		a := &v.alts[i]
		switch has := r.has(a, st); {
		case a.kind == ormQuery, a.kind == ormRowOrQs && !(st.called && instanceWrites[st.name]):
			if has {
				return true
			}
			query = true
		case has:
			others = true
		}
	}
	return query && !others
}

// sources are the variables whose query e hands on as it is (`qs`, `qs[:5]`),
// and the chains in e that start a query of their own.
func (s *fileScopes) sources(e *syntax.Expr, sym int) (vars []scopeName, starts []*syntax.Expr) {
	switch e.Kind {
	case syntax.ExprCond:
		for i := range e.Args {
			v, st := s.sources(&e.Args[i], sym)
			vars, starts = append(vars, v...), append(starts, st...)
		}
		return vars, starts
	case syntax.ExprName, syntax.ExprAttr, syntax.ExprCall, syntax.ExprSubscript:
	default:
		return nil, nil
	}
	steps, root, _ := chainOf(e)
	if calls(steps) > 0 {
		return nil, []*syntax.Expr{e}
	}
	own := steps
	if root == nil {
		own = steps[1:]
	}
	if slices.ContainsFunc(own, func(st chainStep) bool { return st.name != "[]" }) {
		return nil, nil
	}
	if root != nil {
		if root.Kind == syntax.ExprCond {
			return s.sources(root, sym)
		}
		return nil, nil
	}
	if k, ok := s.variable(steps[0], sym); ok {
		vars = append(vars, k)
	}
	return vars, nil
}

type endKey struct {
	sym   int
	chain string
}

// keyOf tells chains of one function apart, up to their last call.
func keyOf(sym int, e *syntax.Expr) endKey {
	steps, root, _ := chainOf(e)
	for len(steps) > 0 && !steps[len(steps)-1].called {
		steps = steps[:len(steps)-1]
	}
	var b strings.Builder
	if root != nil {
		b.WriteString("?")
	}
	for _, st := range steps {
		b.WriteString("." + st.name)
		if st.called {
			b.WriteString("()")
		}
	}
	return endKey{sym, b.String()}
}

// claims hands out ends by their chain, in order: the facts do not say which
// Call an expression is.
type claims struct {
	c     *fileChains
	byKey map[endKey][]int
	next  map[endKey]int
}

func (cl *claims) take(sym int, e *syntax.Expr, ok func(at int) bool) (int, bool) {
	k := keyOf(sym, e)
	ends := cl.byKey[k]
	for i := cl.next[k]; i < len(ends); i++ {
		cl.c.s.r.work++
		if at := ends[i]; ok(at) && !cl.c.ends[at].dropped {
			cl.next[k] = i + 1
			return at, true
		}
		cl.next[k] = i + 1
	}
	return 0, false
}

func holdsQuery(v ormValue) bool {
	return slices.ContainsFunc(v.alts, func(a ormAlt) bool { return a.kind == ormQuery || a.kind == ormRowOrQs })
}

// join drops the starts other chains continue.
func (c *fileChains) join() {
	if len(c.used) == 0 && len(c.choices) == 0 {
		return
	}
	s := c.s
	byKey := map[endKey][]int{}
	for i := range c.ends {
		k := keyOf(c.ends[i].call.FromSymbol, &c.ends[i].call.Expr)
		byKey[k] = append(byKey[k], i)
	}
	cl := &claims{c: c, byKey: byKey, next: map[endKey]int{}}
	for _, ch := range c.choices {
		sym := c.ends[ch.end].call.FromSymbol
		vars, starts := s.sources(ch.root, sym)
		for _, k := range vars {
			if k.sym == sym {
				c.mark(k, ch.end)
			}
		}
		for _, e := range starts {
			if !holdsQuery(s.eval(e, sym)) {
				continue
			}
			// The calls of the root follow the call they are the root of.
			at, ok := cl.take(sym, e, func(at int) bool { return at > ch.end })
			if ok && (c.ends[ch.end].reason == "" || c.ends[at].reason != "") {
				c.ends[at].dropped = true
			}
		}
	}

	c.handOver()
	type start struct{ end, line int }
	starts := map[scopeName][]start{}
	rebound := map[scopeName][]int{} // the starts that continue the variable itself
	cl.next = map[endKey]int{}
	f := s.fc.f
	for i := range f.Assigns {
		a := &f.Assigns[i]
		k := scopeName{a.FromSymbol, a.Target}
		if c.used[k] == nil {
			continue
		}
		_, exprs := s.sources(&a.Value, k.sym)
		for _, e := range exprs {
			if !holdsQuery(s.eval(e, k.sym)) {
				continue
			}
			at, ok := cl.take(k.sym, e, func(at int) bool { return c.ends[at].call.Line >= a.Line })
			if !ok {
				continue
			}
			starts[k] = append(starts[k], start{at, c.ends[at].call.Line})
			if steps, root, _ := chainOf(e); root == nil && steps[0].name == k.name {
				rebound[k] = append(rebound[k], at)
			}
		}
	}
	for k, ss := range starts {
		u := c.used[k]
		slices.Sort(u.iterated)
		for _, st := range ss {
			s.r.work++
			// The first loop after the start runs its query, unless the
			// variable was bound to a longer chain by then.
			if i, _ := slices.BinarySearch(u.iterated, st.line+1); i < len(u.iterated) {
				j, _ := slices.BinarySearch(rebound[k], st.end+1)
				if j == len(rebound[k]) || u.iterated[i] <= c.ends[rebound[k][j]].call.Line {
					continue
				}
			}
			e := &c.ends[st.end]
			if u.attached > st.end || u.attachedLine > st.line ||
				e.reason != "" && (u.missed > st.end || u.missedLine > st.line) {
				e.dropped = true
			}
		}
	}
}

// handOver finds the loops over each variable, and gives a variable the uses
// of those it is handed on to: after `b = a[:5]`, b.delete() continues a.
func (c *fileChains) handOver() {
	s, f := c.s, c.s.fc.f
	for i := range f.Locals {
		if l := &f.Locals[i]; l.FromKind == syntax.FromIter {
			vars, _ := s.sources(l.From, l.FromSymbol)
			for _, k := range vars {
				u := c.use(k)
				u.iterated = append(u.iterated, l.Line)
			}
		}
	}
	type edge struct {
		from scopeName
		line int
	}
	edges := map[scopeName][]edge{}
	for i := range f.Assigns {
		a := &f.Assigns[i]
		vars, _ := s.sources(&a.Value, a.FromSymbol)
		for _, from := range vars {
			if to := (scopeName{a.FromSymbol, a.Target}); from.sym == to.sym && from != to {
				edges[to] = append(edges[to], edge{from, a.Line})
			}
		}
	}
	// Each kind of use passes every edge once.
	pass := func(has func(*variableUse) bool, give func(*variableUse, int)) {
		var queue []scopeName
		done := map[scopeName]bool{}
		for k, u := range c.used {
			if has(u) {
				done[k] = true
				queue = append(queue, k)
			}
		}
		for len(queue) > 0 {
			k := queue[len(queue)-1]
			queue = queue[:len(queue)-1]
			for _, e := range edges[k] {
				s.r.work++
				give(c.use(e.from), e.line)
				if !done[e.from] {
					done[e.from] = true
					queue = append(queue, e.from)
				}
			}
		}
	}
	pass(func(u *variableUse) bool { return u.attached >= 0 }, func(u *variableUse, line int) { u.attachedLine = max(u.attachedLine, line) })
	pass(func(u *variableUse) bool { return u.missed >= 0 }, func(u *variableUse, line int) { u.missedLine = max(u.missedLine, line) })
	pass(func(u *variableUse) bool { return len(u.iterated) > 0 }, func(u *variableUse, line int) { u.iterated = append(u.iterated, line) })
}

// flush gives the reader what is left.
func (c *fileChains) flush() {
	r := c.s.r
	for i := range c.ends {
		e := &c.ends[i]
		switch {
		case e.dropped:
			if e.reason == "" {
				r.joined++
			}
		case e.reason != "":
			r.missed[e.reason]++
		default:
			r.accesses = append(r.accesses, e.accesses...)
			for _, m := range e.builtins {
				r.builtins[m] = true
			}
		}
	}
}
