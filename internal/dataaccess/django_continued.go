package dataaccess

import (
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// A query set held in a variable goes on where the variable is used: the
// chain is one access (FR-007), at its end. This file takes away the starts
// that a later chain of the same function continues, unless the variable is
// also used bare (bareUses). The facts carry no control flow, so "later" is
// later in the source.

// chainEnd is what one whole chain comes to: accesses, or the reason there
// are none.
type chainEnd struct {
	call     *syntax.Call
	accesses []TableAccess
	reason   string
	stray    bool           // it also saves or deletes something nobody can tell
	builtins []*djangoModel // Django's own models among them
	dropped  bool           // another chain continues it
}

// variableUse is where chains continue what a variable holds. Positions are
// indexes into fileChains.ends, -1 for none.
type variableUse struct{ attached, missed int }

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
	if e.stray && e.reason == "" {
		c.s.r.missed[missUnknownInstance]++
	}
	if len(e.accesses) == 0 && e.reason == "" {
		return
	}
	c.ends = append(c.ends, e)
	at, sym := len(c.ends)-1, e.call.FromSymbol
	switch {
	case root != nil && root.Kind == syntax.ExprCond && len(steps) > 0:
		if c.s.r.continues(c.s.eval(root, sym), steps[0], c.s.ask) {
			c.choices = append(c.choices, choice{at, root})
		}
	case root == nil && len(steps) > 1:
		if k, ok := c.s.variable(steps[0], sym); ok && k.sym == sym && c.s.r.continues(c.s.valueOf(k), steps[1], c.s.ask) {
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
func (r *accessReader) continues(v ormValue, st chainStep, ask asking) bool {
	query, others := false, false
	for i := range v.alts {
		a := &v.alts[i]
		switch has := r.has(a, st, ask); {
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

// startsOf are the chains in e that start a query of their own.
func startsOf(e *syntax.Expr) (out []*syntax.Expr) {
	switch e.Kind {
	case syntax.ExprCond:
		for i := range e.Args {
			out = append(out, startsOf(&e.Args[i])...)
		}
	case syntax.ExprAttr, syntax.ExprCall, syntax.ExprSubscript:
		steps, root, _ := chainOf(e)
		switch {
		case calls(steps) > 0:
			out = append(out, e)
		case root != nil && root.Kind == syntax.ExprCond &&
			!slices.ContainsFunc(steps, func(st chainStep) bool { return st.name != "[]" }):
			return startsOf(root)
		}
	}
	return out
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
		for _, e := range startsOf(ch.root) {
			if !holdsQuery(s.eval(e, sym)) {
				continue
			}
			// The calls of the root follow the call they are the root of.
			at, ok := cl.take(sym, e, func(at int) bool { return at > ch.end })
			if ok && !c.writes(at) && (c.ends[ch.end].reason == "" || c.ends[at].reason != "") {
				c.ends[at].dropped = true
			}
		}
	}

	bare := c.bareUses()
	cl.next = map[endKey]int{}
	f := s.fc.f
	for i := range f.Assigns {
		a := &f.Assigns[i]
		k := scopeName{a.FromSymbol, a.Target}
		u := c.used[k]
		if u == nil || bare[k] {
			continue
		}
		for _, e := range startsOf(&a.Value) {
			if !holdsQuery(s.eval(e, k.sym)) {
				continue
			}
			at, ok := cl.take(k.sym, e, func(at int) bool { return c.ends[at].call.Line >= a.Line })
			if ok && c.writes(at) {
				continue // through a method of the project that returns a query set
			}
			if ok && (u.attached > at || c.ends[at].reason != "" && u.missed > at) {
				c.ends[at].dropped = true
			}
		}
	}
}

// writes reports a chain that changes rows before anything continues it.
func (c *fileChains) writes(at int) bool {
	return slices.ContainsFunc(c.ends[at].accesses, func(a TableAccess) bool {
		return a.Direction == DirWrite || a.Direction == DirReadWrite
	})
}

// bareUses are the variables with a query that are used other than as the
// receiver of a chain: a loop, an argument, a return or a truth test runs the
// query, or hands it on to code that may. So does `b = a` or `a[:5]`. A
// nested function's use counts for the function that binds the variable.
func (c *fileChains) bareUses() map[scopeName]bool {
	bare := map[scopeName]bool{}
	f := c.s.fc.f
	for i := range f.Uses {
		u := &f.Uses[i]
		if u.Attr {
			continue
		}
		c.s.r.work++
		if at, ok := c.s.lookup(u.FromSymbol, u.Name); ok {
			bare[scopeName{at, u.Name}] = true
		}
	}
	return bare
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
