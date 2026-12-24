package efcore

import (
	"fmt"
	"maps"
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
	list := w.r.c.positions(v, name, argList(n))
	shape, same := w.shapeOf(list, vals)
	same = same && len(typeArgs(nameNode)) == 0
	return w.use(v, use{name: name, node: n, line: nameLine(n), list: list, vals: vals, shape: shape, same: same, kinds: []string{mMethod},
		walk: func(t target, sub *walker) *value {
			sub.s = w.withTypeArgs(t.m, sub.s, nameNode)
			sub.takeParams(t.m.node.Child("parameters"), list, vals)
			return merge(sub.eval(t.m.node.Child("body")), sub.rets)
		}})
}

// useMember is useCall for a property, a field or an indexer, whose arguments
// are list.
func (w *walker) useMember(v *value, name string, n *syntax.Node, list []arg) (*value, bool) {
	line := n.Line
	if l := n.Child("name"); l != nil {
		line = l.Line
	}
	vals := make([]*value, len(list))
	shape, same := w.shapeOf(list, vals)
	return w.use(v, use{name: name, node: n, line: line, list: list, vals: vals, shape: shape, same: same, kinds: []string{mProperty, mField, mIndexer},
		walk: func(t target, sub *walker) *value {
			sub.takeParams(t.m.node.Child("parameters"), nil, nil)
			if body := t.m.getter(); body != nil {
				return merge(sub.eval(body), sub.rets)
			}
			return sub.mention(sub.typed(t.m.typeNode), n)
		}})
}

// setItem is useMember for `obj[key] = v`. It reports that nothing else is to be
// read from the assignment.
func (w *walker) setItem(obj *value, left *syntax.Node, v *value) bool {
	if !obj.is(kObject) || obj.super || obj.in.typ == nil {
		return false
	}
	keys := left.Child("subscript")
	list := args(keys)
	_, ok := w.use(obj, use{name: indexerName, node: keys, line: left.Line, list: list, vals: make([]*value, len(list)), kinds: []string{mIndexer},
		walk: func(t target, sub *walker) *value {
			sub.takeParams(t.m.node.Child("parameters"), nil, nil)
			sub.env.declareAs("value", sub.asLoaded(sub.typed(t.m.typeNode), v), sub.writtenType(t.m.typeNode))
			sub.eval(t.m.setter())
			return nil
		}})
	return ok || (!obj.in.self || w.call != nil && w.call.use) && obj.in.typ.arity > 0 && w.r.repos[obj.in.typ]
}

// shapeOf tells apart the arguments that can lead to different walks; ok is
// false for a loaded row, whose walk is about that row.
func (w *walker) shapeOf(list []arg, vals []*value) (shape string, ok bool) {
	for i, v := range vals {
		shape += "," + list[i].name + ":"
		if v == nil {
			t := w.argType(list[i].node)
			left := maxTypeArgs
			if !withinBudget(t.args, &left) {
				return "", false
			}
			shape += t.key()
			continue
		}
		e := v
		if v.is(kQuery) {
			e = v.elem
		}
		if len(v.recs) > 0 || e.is(kObject) && e.tracked || v.kind != kQuery && v.kind != kObject && v.kind != kString {
			return "", false
		}
		shape += fmt.Sprintf("%d:%s", v.kind, v.str)
		if e.is(kObject) {
			shape += fmt.Sprintf(":%p:%t:%v", e.ent, e.generic, e.param)
		}
	}
	return shape, true
}

// use is one place where code names a repository's member.
type use struct {
	name  string
	node  *syntax.Node
	line  int
	kinds []string // of member
	list  []arg
	vals  []*value
	// same says that arguments of this shape lead to the same walk, which then
	// happens once for all uses of the type.
	shape string
	same  bool
	// walk evaluates the member in its own walker.
	walk func(t target, sub *walker) *value
}

// target is a member that runs for a use, seen from the type that declares it.
type target struct {
	m     *member
	owner instance
}

// use finds the functions that a member of v leads to, has them walked and
// moves what they do to this place.
func (w *walker) use(v *value, u use) (*value, bool) {
	n := u.node
	if w.mapping != nil || !v.is(kObject) || v.in.typ == nil || v.outer {
		return nil, false
	}
	if got, ok := w.sink.uses[n]; ok {
		return got.copy(), true
	}
	var classes []instance
	var face *typ    // the interface the use goes through
	from := v.in.typ // the type that the code names, where C# starts to look
	var args []tref  // the type arguments named here; none for the object itself
	var skip []*typ  // classes of objects that this one is not
	key := ""
	if w.call != nil {
		skip = w.call.in
	}
	switch {
	case v.in.self:
		if w.call == nil || !w.call.use {
			return nil, false
		}
		if classes = []instance{v.in}; !v.super {
			from = w.s.typ
		}
	case v.in.typ.arity == 0 || !w.r.repos[v.in.typ]:
		return nil, false
	default:
		for _, p := range v.in.typ.params() {
			a := v.in.binds[p]
			a.outside = false
			args = append(args, a)
		}
		left := maxTypeArgs
		if !withinBudget(args, &left) || !w.r.nameEntity(args) {
			return nil, false
		}
		if v.in.typ.kind == "interface" {
			face = v.in.typ
		}
		// A decorator holds another object than itself (FR-004), when there is one.
		own, holder := w.own(), ""
		if w.call == nil && (face != nil || v.in.typ.abstract()) && slices.ContainsFunc(own, func(t *typ) bool { return w.r.c.derives(t, v.in.typ) }) {
			skip = own
			for _, t := range own {
				holder += fmt.Sprintf(",%p", t)
			}
		}
		if u.same && w.call == nil {
			key = useKey(v.in.typ, args) + "." + u.name + u.shape + holder
			if f, ok := w.r.walks[key]; ok {
				return w.move(f.clone(), n, u.line)
			}
			// A walk that others share has a budget of its own, so that it does
			// not depend on what this function did before.
			steps := w.steps
			w.steps = new(int)
			defer func() { w.steps = steps }()
		}
		classes = w.r.implementations(v.in.typ, args, skip)
		for holder != "" && len(classes) > 0 && !slices.ContainsFunc(classes, func(o instance) bool { return !w.r.wraps(o.typ, v.in.typ, args) }) {
			for _, o := range classes {
				skip = append(skip[:len(skip):len(skip)], o.typ)
			}
			classes = w.r.implementations(v.in.typ, args, skip)
		}
		if len(classes) == 0 {
			classes = slices.DeleteFunc(w.r.implementations(v.in.typ, args, nil), func(o instance) bool { return !slices.Contains(own, o.typ) })
		}
	}
	var all []*followed
	for _, in := range classes {
		if w.spent() {
			break
		}
		*w.steps += followSteps
		self := in
		if v.super {
			self = *w.self
		}
		for _, t := range w.targets(in, u, face, from) {
			if !t.owner.leavesOpen() {
				continue
			}
			f := w.follow(t, self, skip, u.walk)
			if f != nil && w.call == nil && !w.r.nameMapped(args) { // a change of a row is no access of `Bus<Message>`
				f.recs = slices.DeleteFunc(f.recs, func(a *access) bool { return a.row != nil })
			}
			if f == nil || len(f.recs) == 0 {
				continue
			}
			if !v.in.self && f.got.is(kObject) && f.got.in.self {
				f.got = nil // `return this`: to the caller an object of the declared type
			}
			if w.call != nil {
				f = w.outward(f, args)
			}
			all = append(all, f)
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
	return w.move(f, n, u.line)
}

// own are the class that holds the code and, in a base function, the class that
// closes it.
func (w *walker) own() []*typ {
	var out []*typ
	if w.self != nil {
		out = append(out, w.self.typ)
	}
	if w.call == nil && w.r.closing != nil {
		out = append(out, w.r.closing)
	}
	return out
}

// wraps reports a decorator of t for one entity, itself or by its base class:
// `Cached(IRepository<Order> inner) : IRepository<Order>`.
func (r *reader) wraps(o, t *typ, args []tref) bool {
	if o.arity > 0 {
		return false
	}
	yes := false
	r.c.ancestry(r.c.instance(o), func(i instance, _ tref) bool {
		if i.typ == nil || i.typ.kind == "interface" {
			return true
		}
		for _, ms := range i.typ.members {
			for _, m := range ms {
				if m.typeNode != nil && (m.kind == mParam || m.kind == mField || m.kind == mProperty) {
					a := r.c.ref(m.typeNode, r.c.memberScope(m, i))
					yes = yes || slices.Contains(a.typs, t) && slices.EqualFunc(a.args, args, sameArg)
				}
			}
		}
		return !yes
	})
	return yes
}

// nameEntity reports that one of the type arguments can be an entity: a use of
// `Cache<int>` names none.
func (r *reader) nameEntity(args []tref) bool {
	return slices.ContainsFunc(args, func(a tref) bool {
		if a.param != "" || len(a.typs) > 0 {
			return r.isEntity(a)
		}
		return a.name != "" && !a.isValueType() && !numbers[a.name] && !plains[a.name] && a.name != "object" && a.name != "dynamic"
	})
}

// nameMapped reports that one of the type arguments is an entity, or still open.
func (r *reader) nameMapped(args []tref) bool {
	return slices.ContainsFunc(args, func(a tref) bool {
		v := r.valueOf(a)
		return a.param != "" || v.is(kObject) && r.mapped(v.ent)
	})
}

// outward is what a function did, seen from the repository function w that
// called it, which is itself walked for a use. There an entity belongs to that
// use only when w leaves it open: an `IRepository<Audit>` held by a
// `Service<T>` names its own. args are the type arguments w wrote, none for a
// call on its own object.
func (w *walker) outward(f *followed, args []tref) *followed {
	f = f.clone()
	open := func(e *entity) bool {
		return len(args) == 0 || slices.ContainsFunc(args, func(a tref) bool {
			x := w.r.valueOf(a)
			return a.bind >= bindUse && x.is(kObject) && x.ent == e
		})
	}
	for _, a := range f.recs {
		if x := a.row; x != nil {
			a.named, a.closed, a.row = x.arg != nil || x.bind == bindUse, x.bind == bindClosed, x.arg
		} else if a.named {
			a.named = open(a.ent)
		}
	}
	done := map[*value]bool{}
	var see func(*value)
	see = func(v *value) {
		if v == nil || done[v] {
			return
		}
		done[v] = true
		if v.arg != nil {
			v.bind, v.arg = v.arg.bind, v.arg.arg
		} else if v.is(kObject) && !v.generic && v.bind == bindUse && !open(v.ent) {
			v.bind = bindNone
		}
		see(v.elem)
		see(v.row)
		see(v.result)
		for _, p := range v.parts {
			see(p)
		}
	}
	see(f.got)
	return f
}

// tupled is v with the names that the declared type gives the items of a tuple.
func (v *value) tupled(t tref) *value {
	for len(t.args) == 1 && (t.name == "Task" || t.name == "ValueTask") {
		t = t.args[0]
	}
	if !v.is(kParts) || t.name != "()" || len(t.names) != len(v.order) {
		return v
	}
	v = v.copy()
	v.parts = maps.Clone(v.parts)
	for i, name := range t.names {
		if name != "" {
			v.parts[name] = v.parts[v.order[i]]
		}
	}
	return v
}

// move makes what a repository function did an access of this place.
func (w *walker) move(f *followed, n *syntax.Node, line int) (*value, bool) {
	if f == nil {
		return nil, false
	}
	open := map[typeParam]bool{}
	for _, a := range f.recs {
		if a.generic {
			if open[a.param] { // an open entity is one gap at this place
				continue
			}
			open[a.param] = true
		}
		a.stored = false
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

// targets finds the members that run when the use meets an object of a class.
// As in C#, the type that the code names decides which member is meant, and the
// class of the object which body runs for it.
func (w *walker) targets(in instance, u use, face, from *typ) []target {
	var chain, faces []instance
	w.r.c.ancestry(in, func(i instance, _ tref) bool {
		switch {
		case i.typ == nil:
		case i.typ.kind == "interface":
			faces = append(faces, i)
		default:
			chain = append(chain, i)
		}
		return true
	})
	if face != nil {
		if got := w.implementing(chain, faces, u, face); len(got) > 0 {
			return got
		}
	}
	// What follows also serves an interface whose member no class is seen to
	// implement: the nearest class that lists it is searched instead.
	first := max(0, slices.IndexFunc(chain, func(i instance) bool { return i.typ == from || face != nil && w.r.c.lists(i.typ, face) }))
	types := chain[first:]
	// An override is no candidate of its own, unless a library declares what it
	// overrides; it runs when that member is the one meant.
	got := w.fitting(types, u, face, func(m *member, in instance) bool { return !w.r.overrides(m, in.typ) }, true)
	for k, t := range got {
		got[k] = w.r.overridden(t, chain)
		if m := got[k].m; m.outer.HasModifier("abstract") {
			got = nil // its override is not recognised, so any that fits
			break
		}
	}
	if len(got) == 0 {
		got = w.fitting(types, u, face, func(*member, instance) bool { return true }, false)
	}
	return got
}

// implementing finds the members of a class that run for a use of an interface:
// the interface's own members are the candidates, with their default values, and
// an implementation is told by its signature. It is empty when one is not seen.
func (w *walker) implementing(chain, faces []instance, u use, face *typ) []target {
	var named []instance
	for _, f := range faces {
		if f.typ == face {
			w.r.c.ancestry(f, func(i instance, _ tref) bool {
				if i.typ != nil {
					named = append(named, i)
				}
				return true
			})
		}
	}
	got := w.fitting(named, u, nil, func(*member, instance) bool { return true }, true)
	for k, t := range got {
		m, ok := w.r.implementation(t, chain, faces)
		if !ok {
			return nil
		}
		got[k] = m
	}
	return got
}

// implementation is the member that an object with these classes and interfaces,
// nearest first, runs for the interface member t: of the nearest class that
// lists the interface and up from there, an explicit one first; else the body
// that an interface gives it.
func (r *reader) implementation(t target, chain, faces []instance) (target, bool) {
	explicit := func(i instance) *member {
		for _, m := range i.typ.members[t.m.name] {
			if m.explicit() && r.implemented(m, i) == t.owner.typ && r.sameParams(m, i, t.m, t.owner) {
				return m
			}
		}
		return nil
	}
	first := slices.IndexFunc(chain, func(i instance) bool { return r.c.lists(i.typ, t.owner.typ) })
	for _, i := range chain[max(0, first):] {
		if m := explicit(i); m != nil {
			return target{m, i}, true
		}
		if m := r.sameMember(i, t.m, t.owner); m != nil {
			got := r.overridden(target{m, i}, chain)
			return got, !got.m.outer.HasModifier("abstract")
		}
	}
	for _, i := range faces {
		if m := explicit(i); m != nil {
			return target{m, i}, true
		}
	}
	return t, t.m.node.Child("body") != nil || t.m.getter() != nil
}

// overrides reports that m of type t overrides a member that the source shows.
func (r *reader) overrides(m *member, t *typ) bool {
	if !m.outer.HasModifier("override") {
		return false
	}
	yes, ok := r.over[m]
	if !ok {
		in := r.c.instance(t)
		r.c.ancestry(in, func(i instance, _ tref) bool {
			yes = i.typ != nil && i.typ != t && i.typ.kind != "interface" && r.sameMember(i, m, in) != nil
			return !yes
		})
		r.over[m] = yes
	}
	return yes
}

// overridden is the member that runs for t in an object with these classes,
// nearest first: the last override of it.
func (r *reader) overridden(t target, chain []instance) target {
	if t.m.explicit() {
		return t
	}
	for k := slices.IndexFunc(chain, func(i instance) bool { return i.typ == t.owner.typ }) - 1; k >= 0; k-- {
		if o := r.sameMember(chain[k], t.m, t.owner); o != nil {
			if !o.outer.HasModifier("override") {
				break // `new`: another member from here on
			}
			t = target{o, chain[k]}
		}
	}
	return t
}

// lists reports that the class names face, or an interface that extends it, in
// its own base list.
func (c *code) lists(t, face *typ) bool {
	return slices.ContainsFunc(c.flatBases(t), func(b flatBase) bool {
		return slices.ContainsFunc(b.typs, func(o *typ) bool { return o.kind == "interface" && c.derives(o, face) })
	})
}

// fitting are the members that fit best, abstract ones only when asked for. As
// in C# a type with a member that fits hides those it derives from; where an
// argument of unknown type leaves that open, they are looked at too.
func (w *walker) fitting(types []instance, u use, face *typ, may func(*member, instance) bool, abstract bool) []target {
	var plain, loose []target // loose: of the nearest type with some that take as many arguments
	best, counting := 0, true
	var decided []*typ
	for _, i := range types {
		if slices.ContainsFunc(decided, func(t *typ) bool { return t.kind != "interface" || w.r.c.derives(t, i.typ) }) {
			continue
		}
		var explicit, counted []target
		most, nearer, sure := 0, len(plain), false
		for _, m := range i.typ.members[u.name] {
			if !slices.Contains(u.kinds, m.kind) || !accepts(m, len(u.list), 0) {
				continue
			}
			if (m.kind == mMethod || i.typ.kind == "interface") && m.node.Child("body") == nil && m.getter() == nil && !(abstract && (i.typ.kind == "interface" || m.outer.HasModifier("abstract"))) {
				continue
			}
			ex := m.explicit()
			if ex && (face == nil || !w.r.implementsFor(m, i, face)) || !may(m, i) {
				continue
			}
			if !ex && slices.ContainsFunc(plain[:min(nearer, len(plain))], func(t target) bool { return w.r.sameSignature(t.m, t.owner, m, i) }) {
				continue // hidden
			}
			t := target{m, i}
			score, known := w.fits(m, i, u.list, u.vals)
			if score != never {
				counted = append(counted, t)
			}
			switch {
			case score < 0:
			case ex && score >= most:
				if score > most {
					most, explicit = score, nil
				}
				explicit = append(explicit, t)
			case !ex:
				sure = sure || known
				if score > best {
					best, plain, nearer = score, nil, 0
				}
				if score == best {
					plain = append(plain, t)
				}
			}
		}
		if len(explicit) > 0 {
			return explicit
		}
		if sure {
			decided = append(decided, i.typ)
		}
		if counting && len(counted) > 0 {
			loose, counting = counted, false
		}
	}
	if len(plain) > 0 {
		return w.r.direct(plain, len(u.list))
	}
	return loose
}

// direct leaves out the members that need a default value, or `params`, where
// one of the same types does without.
func (r *reader) direct(ts []target, n int) []target {
	exact := func(t target) bool {
		ps := params(t.m.node.Child("parameters"))
		return len(ps) == n && (n == 0 || !ps[n-1].variadic)
	}
	return slices.DeleteFunc(slices.Clone(ts), func(t target) bool {
		return !exact(t) && slices.ContainsFunc(ts, func(o target) bool {
			return exact(o) && len(params(t.m.node.Child("parameters"))) > n && r.sameFirst(o.m, o.owner, t.m, t.owner, n)
		})
	})
}

// implementsFor reports that an explicit implementation is one of face, or of
// an interface that face extends.
func (r *reader) implementsFor(m *member, owner instance, face *typ) bool {
	t := r.implemented(m, owner)
	return t != nil && r.c.derives(face, t)
}

// implemented is the interface that an explicit implementation is for.
func (r *reader) implemented(m *member, owner instance) *typ {
	spec := m.outer.Of("explicit_interface_specifier")
	name := spec.Child("name")
	if name == nil {
		name = spec.Last()
	}
	if t := r.c.ref(name, r.c.memberScope(m, owner)); len(t.typs) > 0 {
		return t.typs[0]
	}
	return nil
}

// positions finds the parameters of the arguments a call names. The names are
// those of the declared type, an interface's say; the class behind it may call
// its parameters otherwise.
func (c *code) positions(v *value, name string, list []arg) []arg {
	if v == nil || !slices.ContainsFunc(list, func(a arg) bool { return a.name != "" }) {
		return list
	}
	list = slices.Clone(list)
	c.ancestry(v.in, func(i instance, _ tref) bool {
		if i.typ == nil {
			return true
		}
		for _, m := range i.typ.members[name] {
			ps := params(m.node.Child("parameters"))
			if at, ok := place(ps, list); ok && m.kind == mMethod {
				for k := range list {
					list[k].at = at[k] + 1
				}
				return false
			}
		}
		return true
	})
	return list
}

// place says which parameter each argument is for; ok is false when the call
// cannot mean a member with these parameters, or only with a default value that
// another declaration gives.
func place(ps []param, list []arg) (at []int, ok bool) {
	given := make([]bool, len(ps))
	for i, a := range list {
		k := i
		if a.at > 0 {
			k = a.at - 1
		} else if a.name != "" {
			k = slices.IndexFunc(ps, func(p param) bool { return p.name == a.name })
		} else if n := len(ps); n > 0 && ps[n-1].variadic && k >= n {
			k = n - 1
		}
		if k < 0 || k >= len(ps) || given[k] && !ps[k].variadic {
			return nil, false
		}
		given[k] = true
		at = append(at, k)
	}
	for k, p := range ps {
		if last := p.node.Last(); !given[k] && !p.variadic && (last == nil || last.Field != "" || last.Kind == "modifier") {
			return at, false
		}
	}
	return at, true
}

// never is the score of a member whose parameter no conversion makes fit; -1
// leaves room for one that the entity's or the key's own type declares.
const never = -2

// fits says how well a member fits a use with these arguments, less than 0 when
// it does not; sure is false when the type of an argument is not known.
func (w *walker) fits(m *member, owner instance, list []arg, vals []*value) (score int, sure bool) {
	ps := params(m.node.Child("parameters"))
	at, ok := place(ps, list)
	if !ok {
		return -1, false
	}
	sure = true
	s := w.r.c.memberScope(m, owner)
	for i, k := range at {
		p := ps[k]
		if p.variadic || p.typeNode == nil {
			sure = false
			continue
		}
		f, known := w.fitArg(list[i].node, vals[i], w.r.c.unalias(w.r.c.ref(p.typeNode, s), m.f), m)
		switch {
		case f == never:
			return never, false
		case f < 0 || score < 0:
			score = -1
		default:
			score += f
		}
		sure = sure && known
	}
	return score, sure && score >= 0
}

// fitArg is fit for one argument: n, that holds v.
func (w *walker) fitArg(n *syntax.Node, v *value, t tref, m *member) (score int, known bool) {
	a := w.argType(n)
	builtin := numbers[a.name] || plains[a.name]
	open := t.param != "" || t.name == "object" || t.name == "dynamic"
	if v == nil || builtin && v.is(kObject) {
		f := w.fitPlain(a, t, m)
		return f, f != 0 || open && (builtin || a.name == lambdaType)
	}
	if v.is(kObject) && v.in.typ != nil && !open && len(t.typs) == 0 && (numbers[t.name] || plains[t.name] || t.isValueType()) {
		if w.r.mapped(v.ent) {
			return never, true
		}
		return 0, false // an id or an enum may convert
	}
	if (v.is(kString) || v.is(kUnclear)) && !open && t.csName() != "string" && (numbers[t.name] || plains[t.name] || t.isValueType() && len(t.typs) == 0) {
		return never, true
	}
	f := w.r.fit(v, t)
	return f, f > 1 || open && !v.generic
}

const lambdaType = "=>"

// argType is the type of an argument that holds no value of the walk, as far as
// the source shows it.
func (w *walker) argType(n *syntax.Node) tref {
	if n == nil {
		return tref{}
	}
	switch n.Kind {
	case "lambda_expression", "anonymous_method_expression":
		return tref{name: lambdaType}
	case "integer_literal":
		return tref{name: "int"}
	case "boolean_literal":
		return tref{name: "bool"}
	case "string_literal", "verbatim_string_literal", "raw_string_literal", "interpolated_string_expression":
		return tref{name: "string"}
	case "binary_expression": // "o-" + id
		if n.Text == "+" && (w.argType(n.Child("left")).name == "string" || w.argType(n.Child("right")).name == "string") {
			return tref{name: "string"}
		}
	case "character_literal":
		return tref{name: "char"}
	case "identifier":
		if _, ok := w.env.get(n.Text); ok || w.self == nil {
			return w.r.c.unalias(w.env.typeOf(n.Text), w.s.f)
		}
		return w.r.c.memberType(*w.self, n.Text)
	case "parenthesized_expression", "postfix_unary_expression": // id!
		return w.argType(n.Last())
	case "cast_expression":
		return w.writtenType(n.Child("type"))
	case "invocation_expression": // int.Parse(s), Guid.NewGuid()
		if fn := n.Child("function"); fn.Is("member_access_expression") && (dotted(fn.Child("name")) == "Parse" || dotted(fn.Child("name")) == "NewGuid") {
			if t := w.r.c.unalias(tref{name: fn.Child("expression").Str()}, w.s.f); numbers[t.name] || plains[t.name] {
				return t
			}
		}
	case "member_access_expression": // order.Id, id.Value
		name := dotted(n.Child("name"))
		if t := w.argType(n.Child("expression")); name == "Value" && t.isValueType() {
			return t
		} else if len(t.typs) > 0 {
			return w.r.c.memberType(w.r.instanceOf(t), name)
		}
		if n.Child("expression").Str() == "Guid" && name == "Empty" {
			return tref{name: "Guid"}
		}
		if x := n.Child("expression"); x.Is("identifier") {
			if v, ok := w.env.get(x.Text); ok && v.is(kObject) && v.in.typ != nil {
				return w.r.c.memberType(v.in, dotted(n.Child("name")))
			}
		}
	}
	return tref{}
}

// memberType is the written type of a property, field or constructor parameter.
func (c *code) memberType(in instance, name string) tref {
	if m, owner := c.member(in, name); m != nil && m.typeNode != nil && (m.kind == mProperty || m.kind == mField || m.kind == mParam) {
		return c.unalias(c.ref(m.typeNode, c.memberScope(m, owner)), m.f)
	}
	return tref{}
}

var (
	numbers   = map[string]bool{"int": true, "long": true, "short": true, "byte": true, "decimal": true, "double": true, "float": true}
	plains    = map[string]bool{"string": true, "bool": true, "char": true, "Guid": true, "DateTime": true, "DateTimeOffset": true}
	delegates = map[string]bool{"Func": true, "Action": true, "Expression": true, "Predicate": true, "Comparison": true, "Delegate": true}
	sequences = map[string]bool{"IQueryable": true, "IEnumerable": true, "ICollection": true, "IList": true, "List": true, "[]": true}
)

// fitPlain is fit for an argument of type a that holds no value of the walk.
func (w *walker) fitPlain(a, t tref, m *member) int {
	lambda := a.name == lambdaType
	if !lambda && !numbers[a.name] && !plains[a.name] {
		return 0 // nothing is known
	}
	class := len(t.typs) > 0 && t.typs[0].kind != "enum" && t.typs[0].kind != "delegate"
	switch left := maxTypeArgs; {
	case t.param != "" || t.name == "object" || t.name == "dynamic":
		if lambda {
			return -1
		}
		return 0
	case class || sequences[t.name]:
		return -1
	case lambda:
		if delegates[t.name] {
			return 3
		}
		if numbers[t.name] || plains[t.name] {
			return never
		}
		return 0
	case sameType(t, m, a, m, &left):
		return 3
	case numbers[a.name] && numbers[t.name]:
		return 1
	case a.name == "DateTime" && t.name == "DateTimeOffset":
		return 1
	case numbers[t.name] || plains[t.name] || delegates[t.name]:
		return never
	}
	return 0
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
func (w *walker) follow(t target, self instance, skip []*typ, body func(target, *walker) *value) *followed {
	m := t.m
	stack := w.stack()
	if len(stack) >= maxMethodDepth || slices.Contains(stack, m) || w.spent() {
		return nil
	}
	to := newSink()
	call := &methodCall{via: m, root: to, line: m.node.Line, stack: append(stack[:len(stack):len(stack)], m), use: true}
	call.in = append(skip[:len(skip):len(skip)], self.typ)
	sub := &walker{r: w.r, s: w.r.c.memberScope(m, t.owner), self: &self, env: newEnv(nil, false), sink: to, call: call, maybe: w.maybe, steps: w.steps}
	f := &followed{m: m, got: body(t, sub)}
	for _, a := range to.recs {
		if a.line == 0 || a.onlyStored() && !f.got.handsBack([]*access{a}) || !a.closed && !a.named && !(a.generic && self.names(tref{param: a.param.name, paramOf: a.param.of}) != nil) {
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
	ps := params(l)
	vs := make([]*value, len(ps))
	for k, p := range ps {
		vs[k] = w.typed(p.typeNode)
	}
	at, _ := place(ps, list)
	for i, k := range at {
		x := vals[i]
		if list[i].node.Is("lambda_expression", "anonymous_method_expression") {
			continue
		}
		if ps[k].variadic && vs[k].is(kQuery) && x.is(kObject) { // one of several rows
			x = &value{kind: kQuery, elem: x}
		}
		vs[k] = w.asLoaded(vs[k], x)
	}
	for k, p := range ps {
		w.env.declareAs(p.name, vs[k], w.writtenType(p.typeNode))
	}
}

// asLoaded is v as the row, or list of rows, that x is. A row is the caller's:
// changing it is the use's write whatever type the parameter has (FR-008). A
// write on the context itself is the repository's when it writes the type out.
func (w *walker) asLoaded(v, x *value) *value {
	switch {
	case v == nil:
		v = x.copy() // what the function does to it stays there
		if v.is(kQuery) {
			v.elem = v.elem.copy()
		}
	case v.is(kObject) && x.is(kObject) && x.tracked:
		if !x.generic && (v.generic || !w.r.mapped(v.ent)) { // `U x`, `IHasStatus x`
			v = x
		}
		v = v.copy()
		v.tracked, v.arg, v.from = true, x, x.from
	case v.is(kQuery) && x.is(kQuery) && !v.isSet && v.elem != nil:
		v = v.copy()
		v.elem = w.asLoaded(v.elem, x.elem)
	}
	return v
}

// entityKey tells the entities apart that one function accesses.
type entityKey struct {
	ent     *entity
	generic bool
	param   typeParam
}

// agree is what several functions that can be meant have in common (FR-011):
// for each entity one access with the directions shared by all that touch it,
// in the contexts of all. What they return goes on when each returns some of
// the entity.
func agree(all []*followed) *followed {
	type shared struct {
		*access
		reads, writes bool
	}
	out := &followed{m: all[0].m}
	of, now := map[entityKey]*shared{}, map[*access]*access{}
	hands := true
	for _, f := range all {
		type did struct{ read, write, set bool }
		mine := map[entityKey]*did{}
		for _, x := range f.recs {
			k := entityKey{x.ent, x.generic, x.param}
			g := of[k]
			if g == nil {
				a := *x
				a.read, a.run, a.write, a.raw, a.ctxs, a.through = mark{}, mark{}, mark{}, false, nil, nil
				g = &shared{&a, true, true}
				of[k] = g
				out.recs = append(out.recs, &a)
			}
			d := mine[k]
			if d == nil {
				d = &did{}
				mine[k] = d
			}
			now[x] = g.access
			if x.row == nil {
				g.row = nil
			}
			g.ctxs, g.through = union(g.ctxs, x.ctxs), union(g.through, x.through)
			if !x.raw {
				d.read, d.write, d.set = d.read || x.read.on || x.run.on, d.write || x.write.on, true
			}
		}
		for k, d := range mine {
			g := of[k]
			g.reads, g.writes = g.reads && d.read, g.writes && d.write
			g.raw = g.raw || !d.set // the rows of one come from a SQL string
		}
		hands = hands && f.got.handsBack(f.recs)
		out.got, out.through = merge(out.got, f.got), union(out.through, f.through)
	}
	for _, g := range of {
		g.run.on, g.write.on = g.reads, g.writes
	}
	if hands {
		out.got = out.got.swapped(now)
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

// swapped is v with the accesses behind it replaced.
func (v *value) swapped(now map[*access]*access) *value {
	if !v.is(kQuery) && !v.is(kObject) {
		return v
	}
	swap := func(as []*access) []*access {
		var out []*access
		for _, a := range as {
			if b := now[a]; b != nil {
				a = b
			}
			out = union(out, []*access{a})
		}
		return out
	}
	v = v.copy()
	v.recs, v.from, v.elem = swap(v.recs), swap(v.from), v.elem.swapped(now)
	return v
}

// keep is what a name written with the type t holds when it gets the value v:
// t, for a repository's type names who is behind it (research R8), with v for
// what is no use of a repository. It is nil when v just goes on. A row stays
// what it is, also as a generic base of its class.
func (w *walker) keep(t, v *value) *value {
	if !t.is(kObject) || !v.is(kObject) || !w.r.repos[t.in.typ] || !w.r.nameEntity(slices.Collect(maps.Values(t.in.binds))) || v.in.typ == t.in.typ || v.in.self || v.tracked || len(v.from) > 0 || w.r.mapped(v.ent) {
		return nil
	}
	t = t.copy()
	if t.was = v; v.was != nil { // one step back is enough
		t.was = v.was
	}
	return t
}

// mapped reports an entity that a context has a mapping for.
func (r *reader) mapped(e *entity) bool {
	return e != nil && slices.ContainsFunc(r.contexts, func(x *dbContext) bool { return x.maps[e] != nil })
}

// listed notes the generic classes that a use with a table went through: their
// own accesses are no gap any more (FR-017). A base function of type own that
// uses another object of its class names no entity.
func (r *reader) listed(a *access, got []dataaccess.TableAccess, own *typ) {
	if len(got) > 0 {
		for _, t := range a.through {
			if !a.closed || own == nil || !r.c.derives(own, t) {
				r.used[t] = true
			}
		}
	}
}
