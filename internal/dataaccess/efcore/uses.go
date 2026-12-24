package efcore

import (
	"fmt"
	"slices"

	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// Uses of a generic repository that name the entity (specs/016-efcore-open-repositories).
//
// `IRepository<Order> r; r.Remove(o)` is an access of the function that holds
// it. The body of the function it leads to is walked for the caller, with the
// type parameters bound to the arguments of the use: what it does to the
// entity's sets moves to the caller, and what it returns is the call's value.

// followSteps is what walking one more function costs of maxSteps.
const followSteps = 100

// followed is what one function did for a use.
type followed struct {
	m       *member
	recs    []*access
	got     *value
	through []*typ
}

// useCall evaluates a call of a repository function; ok is false for any other
// call, and for a function that touches no set of the entity.
func (w *walker) useCall(v *value, name string, nameNode, n *syntax.Node, vals []*value) (*value, bool) {
	shape, same := shapeOf(vals)
	same = same && len(typeArgs(nameNode)) == 0
	return w.use(v, name, n, nameLine(n), shape, same, func(in instance, ms []*member, owner instance) []*followed {
		var out []*followed
		for _, m := range w.overloads(ms, owner, vals) {
			s := w.withTypeArgs(m, w.r.c.memberScope(m, owner), nameNode)
			out = append(out, w.follow(m, s, in, func(sub *walker) *value {
				sub.takeParams(m.node.Child("parameters"), argList(n), vals)
				return merge(sub.eval(m.node.Child("body")), sub.rets)
			}))
		}
		return out
	}, mMethod)
}

// useMember is useCall for a property, a field or an indexer.
func (w *walker) useMember(v *value, name string, n *syntax.Node) (*value, bool) {
	line := n.Line
	if l := n.Child("name"); l != nil {
		line = l.Line
	}
	return w.use(v, name, n, line, "", true, func(in instance, ms []*member, owner instance) []*followed {
		m := ms[0]
		return []*followed{w.follow(m, w.r.c.memberScope(m, owner), in, func(sub *walker) *value {
			body := m.getter()
			sub.takeParams(m.node.Child("parameters"), nil, nil)
			if body == nil {
				return sub.mention(sub.typed(m.typeNode), n)
			}
			return merge(sub.eval(body), sub.rets)
		})}
	}, mProperty, mField, mIndexer)
}

// shapeOf tells apart the arguments that can lead to different walks; ok is
// false for a loaded row, whose walk is about that row.
func shapeOf(vals []*value) (shape string, ok bool) {
	for _, v := range vals {
		if v == nil {
			shape += ",-"
			continue
		}
		e := v
		if v.is(kQuery) {
			e = v.elem
		}
		if len(v.recs) > 0 || e.is(kObject) && e.tracked || v.kind != kQuery && v.kind != kObject && v.kind != kString {
			return "", false
		}
		shape += fmt.Sprintf(",%d:%s", v.kind, v.str)
		if e.is(kObject) {
			shape += fmt.Sprintf(":%p:%t:%v", e.ent, e.generic, e.param)
		}
	}
	return shape, true
}

// use finds the functions that a member of v leads to, has them walked and
// moves what they do to this place. same says that arguments of this shape
// lead to the same walk, which then happens once for all uses of the type.
func (w *walker) use(v *value, name string, n *syntax.Node, line int, shape string, same bool, walk func(in instance, ms []*member, owner instance) []*followed, kinds ...string) (*value, bool) {
	if w.mapping != nil || !v.is(kObject) || v.in.typ == nil {
		return nil, false
	}
	if got, ok := w.sink.uses[n]; ok {
		return got.copy(), true
	}
	var classes []instance
	face, key := false, ""
	switch {
	case v.in.self:
		if w.call == nil || !w.call.use {
			return nil, false
		}
		classes = []instance{v.in}
	case v.in.typ.arity == 0 || !w.r.repos[v.in.typ]:
		return nil, false
	default:
		var args []tref
		for _, p := range v.in.typ.params() {
			a := v.in.binds[p]
			a.outside = false
			args = append(args, a)
		}
		left := maxTypeArgs
		if !withinBudget(args, &left) {
			return nil, false
		}
		var skip []*typ
		if w.call != nil {
			skip = w.call.in
		}
		face = v.in.typ.kind == "interface"
		if same && w.call == nil {
			key = useKey(v.in.typ, args) + "." + name + shape
			if f, ok := w.r.walks[key]; ok {
				return w.move(f.clone(), n, line)
			}
		}
		classes = w.r.implementations(v.in.typ, args, skip)
	}
	var all []*followed
	for _, in := range classes {
		ms, owner := w.r.c.implementing(in, name, face, kinds)
		if len(ms) == 0 || !owner.leavesOpen() {
			continue
		}
		self := in
		if v.super {
			self = *w.self
		}
		for _, f := range walk(self, ms, owner) {
			if f != nil && len(f.recs) > 0 {
				all = append(all, f)
			}
		}
	}
	var f *followed
	switch len(all) {
	case 0:
	case 1:
		f = all[0]
	default:
		f = agree(all)
	}
	if key != "" {
		w.r.walks[key] = f.clone()
	}
	return w.move(f, n, line)
}

// move makes what a repository function did an access of this place.
func (w *walker) move(f *followed, n *syntax.Node, line int) (*value, bool) {
	if f == nil {
		return nil, false
	}
	for i, a := range f.recs {
		if a.generic && i > 0 { // an open entity is one gap at this place
			break
		}
		a.line, a.via, a.use, a.through = line, f.m, true, union(a.through, f.through)
		a.key = sinkKey{node: n, line: -1}
		w.sink.recs = append(w.sink.recs, a)
	}
	w.sink.uses[n] = f.got
	return f.got, true
}

// withinBudget reports that types have at most left nested arguments. Types
// built up from base to base share their parts, and can be far too large to
// walk. Comparing one with another type stays within the smaller of the two.
func withinBudget(ts []tref, left *int) bool {
	for _, t := range ts {
		if *left--; *left < 0 || !withinBudget(t.args, left) {
			return false
		}
	}
	return true
}

// implementing finds the members called name that run for an object of a class:
// those of the nearest type that has some of the kinds. Seen through an
// interface, an explicit implementation comes first.
func (c *code) implementing(in instance, name string, face bool, kinds []string) (ms []*member, owner instance) {
	c.ancestry(in, func(i instance, _ tref) bool {
		if i.typ == nil {
			return true
		}
		var plain, explicit []*member
		for _, m := range i.typ.members[name] {
			switch {
			case !slices.Contains(kinds, m.kind):
			case m.explicit():
				explicit = append(explicit, m)
			default:
				plain = append(plain, m)
			}
		}
		if ms, owner = plain, i; face && len(explicit) > 0 {
			ms = explicit
		}
		return len(ms) == 0
	})
	return ms, owner
}

// leavesOpen reports that one of the type's own parameters stands for an
// argument of the use: the entity is open in its code. A class that writes the
// entity out is listed itself (FR-003).
func (in instance) leavesOpen() bool {
	for _, p := range in.typ.params() {
		if in.names(in.binds[p]) != nil {
			return true
		}
	}
	return false
}

// follow walks one function of the object self for a use and collects its
// accesses to the entity.
func (w *walker) follow(m *member, s scope, self instance, body func(*walker) *value) *followed {
	stack := w.stack()
	if len(stack) >= maxMethodDepth || slices.Contains(stack, m) || w.spent() {
		return nil
	}
	*w.steps += followSteps
	to := newSink()
	call := &methodCall{via: m, root: to, line: m.node.Line, stack: append(stack[:len(stack):len(stack)], m), use: true}
	if w.call != nil {
		call.in = w.call.in
	}
	call.in = append(call.in[:len(call.in):len(call.in)], self.typ)
	sub := &walker{r: w.r, s: s, self: &self, env: newEnv(nil, false), sink: to, call: call, maybe: w.maybe, steps: w.steps}
	f := &followed{m: m, got: body(sub)}
	for _, a := range to.recs {
		if a.line == 0 || a.onlyStored() || !a.closed && !a.named && !(a.generic && self.names(tref{param: a.param.name, paramOf: a.param.of}) != nil) {
			continue
		}
		f.recs = append(f.recs, a)
	}
	w.r.c.ancestry(self, func(i instance, _ tref) bool {
		if i.typ != nil && i.typ.arity > 0 && i.typ.kind != "interface" {
			f.through = append(f.through, i.typ)
		}
		return true
	})
	return f
}

// clone is f with accesses of its own: what a caller does to one is its own.
func (f *followed) clone() *followed {
	if f == nil {
		return nil
	}
	recs := map[*access]*access{}
	own := func(as []*access) []*access {
		var out []*access
		for _, a := range as {
			if recs[a] == nil {
				b := *a
				recs[a] = &b
			}
			out = append(out, recs[a])
		}
		return out
	}
	vals := map[*value]*value{}
	var copied func(*value) *value
	copied = func(v *value) *value {
		if v == nil || vals[v] != nil {
			return vals[v]
		}
		o := *v
		vals[v] = &o
		o.recs, o.from = own(v.recs), own(v.from)
		o.elem, o.row, o.result = copied(v.elem), copied(v.row), copied(v.result)
		if v.parts != nil {
			o.parts = make(map[string]*value, len(v.parts))
			for k, p := range v.parts {
				o.parts[k] = copied(p)
			}
		}
		vals[v] = &o
		return &o
	}
	return &followed{m: f.m, recs: own(f.recs), got: copied(f.got), through: f.through}
}

// takeParams declares the parameters by their types. Of an argument only what
// it is as a row counts: loaded, and from where (research R3).
func (w *walker) takeParams(l *syntax.Node, list []arg, vals []*value) {
	for i, p := range params(l) {
		v := w.typed(p.typeNode)
		if i < len(vals) && !p.variadic && !list[i].node.Is("lambda_expression", "anonymous_method_expression") {
			v = v.asLoaded(vals[i])
		}
		w.env.declare(p.name, v)
	}
}

// asLoaded is v as the row, or list of rows, that x is.
func (v *value) asLoaded(x *value) *value {
	switch {
	case v == nil:
		return x
	case v.is(kObject) && x.is(kObject) && x.tracked:
		v = v.copy()
		v.tracked, v.from = true, x.from
	case v.is(kQuery) && x.is(kQuery) && !v.isSet && v.elem != nil:
		v = v.copy()
		v.elem = v.elem.asLoaded(x.elem)
	}
	return v
}

// agree is what several classes that can be behind one interface have in
// common (FR-011): one access with the directions all share, in the contexts
// of all. What they return goes on when each returns some of the entity.
func agree(all []*followed) *followed {
	a := *all[0].recs[0]
	a.read, a.run, a.write, a.raw, a.ctxs, a.through = mark{}, mark{}, mark{}, false, nil, nil
	reads, writes, hands := true, true, true
	out := &followed{m: all[0].m}
	for _, f := range all {
		r, w := false, false
		for _, x := range f.recs {
			r, w = r || x.read.on || x.run.on, w || x.write.on
			a.ctxs, a.through = union(a.ctxs, x.ctxs), union(a.through, x.through)
		}
		reads, writes, hands = reads && r, writes && w, hands && f.got.handsBack(f.recs)
		out.got, out.through = merge(out.got, f.got), union(out.through, f.through)
	}
	a.run.on, a.write.on = reads, writes
	out.recs = []*access{&a}
	if hands {
		out.got = out.got.through1(&a)
	} else {
		out.got = nil
	}
	return out
}

// handsBack reports a query of the accesses, or a row loaded through them.
func (v *value) handsBack(recs []*access) bool {
	of := func(as []*access) bool {
		return slices.ContainsFunc(as, func(a *access) bool { return slices.Contains(recs, a) })
	}
	return v.is(kQuery) && (of(v.recs) || v.elem.is(kObject) && of(v.elem.from)) || v.is(kObject) && of(v.from)
}

// through1 is v with one access behind it.
func (v *value) through1(a *access) *value {
	v = v.copy()
	switch {
	case v.is(kQuery):
		if len(v.recs) > 0 {
			v.recs = []*access{a}
		}
		if v.elem.is(kObject) {
			v.elem = v.elem.through1(a)
		}
	case v.is(kObject) && len(v.from) > 0:
		v.from = []*access{a}
	}
	return v
}

// keepsType reports that a name keeps the type t it is declared with when it
// gets the value v: a repository's type names who is behind it (research R8).
func (w *walker) keepsType(t, v *value) bool {
	return t.is(kObject) && v.is(kObject) && w.r.repos[t.in.typ] && v.in.typ != t.in.typ
}

// listed notes the generic classes that a use with a table went through: their
// own accesses are no gap any more (FR-017).
func (r *reader) listed(a *access, got []dataaccess.TableAccess) {
	if len(got) > 0 {
		for _, t := range a.through {
			r.used[t] = true
		}
	}
}
