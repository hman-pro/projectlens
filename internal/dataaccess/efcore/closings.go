package efcore

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// Functions of generic base classes (specs/015-efcore-generic-bases).
//
// The walk of a generic class leaves its type parameters open, so an access to
// one has no table. The functions that make such accesses are walked again here
// for each closing class: the class whose base list gives the parameter a type.

// closure is a class with the chain of classes it derives from, itself first,
// each bound as that class sees it.
type closure struct {
	chain []instance
	calls map[*syntax.Node]map[*member]bool // see baseCalls
}

// closeBases walks the base functions for every closing class, and counts the
// accesses that still have no table (FR-009).
func (r *reader) closeBases() {
	byType := map[*typ][]function{}
	for _, fn := range r.bases {
		byType[fn.t] = append(byType[fn.t], fn)
	}
	closed, open := map[typeParam]bool{}, map[typeParam]bool{}
	out := &baseAccesses{at: map[accessKey]int{}, missed: map[missKey]bool{}}
	for _, t := range r.below(byType) {
		x := r.c.closure(t)
		for i, in := range x.chain[1:] {
			closes := false
			for name, a := range in.binds {
				p := typeParam{in.typ, name}
				switch {
				case r.held[p] == 0:
				case a.bind == bindClosed:
					closed[p], closes = true, true
				case a.param != "" && !t.abstract():
					open[p] = true
				}
			}
			for _, fn := range byType[in.typ] {
				if closes && r.serves(x, i+1, fn) {
					r.walkFunction(fn, in, nil, func(sym int, s *sink) { r.close(out, t, fn, sym, s) })
				}
			}
		}
	}
	for p, n := range r.held {
		if !closed[p] || open[p] || !p.of.abstract() {
			r.res.Unattached[missGeneric] += n
		}
	}
	names := closingNames(out.classes)
	for _, a := range out.all {
		for _, t := range a.closing {
			a.For = append(a.For, names[t])
		}
		slices.Sort(a.For)
		r.res.Accesses = append(r.res.Accesses, a.TableAccess)
	}
}

// below are the classes that derive from one of the types, in file order.
func (r *reader) below(types map[*typ][]function) []*typ {
	if len(types) == 0 {
		return nil
	}
	children := r.c.children()
	in := map[*typ]bool{}
	var down func(*typ)
	down = func(t *typ) {
		for _, o := range children[t] {
			if !in[o] && o.kind != "interface" {
				in[o] = true
				down(o)
			}
		}
	}
	for t := range types {
		down(t)
	}
	return slices.DeleteFunc(slices.Clone(r.c.types), func(t *typ) bool { return !in[t] })
}

// children are the types whose base lists name a type, by that type.
func (c *code) children() map[*typ][]*typ {
	out := map[*typ][]*typ{}
	for _, t := range c.types {
		for _, b := range c.flatBases(t) {
			for _, o := range b.typs {
				out[o] = append(out[o], t)
			}
		}
	}
	return out
}

// closure binds the classes t derives from. What t's own base list writes out,
// no parameter of t, is closed by t; what a class in between writes out, that
// class closes.
func (c *code) closure(t *typ) *closure {
	in := c.instance(t)
	in.self = true
	x := &closure{chain: []instance{in}, calls: map[*syntax.Node]map[*member]bool{}}
	seen := map[*typ]bool{t: true}
	for {
		next, ok := c.superclass(in)
		if !ok || seen[next.typ] {
			return x
		}
		seen[next.typ] = true
		if len(x.chain) == 1 {
			for _, name := range next.typ.params() {
				if a := next.binds[name]; a.param == "" {
					a.bind = bindClosed
					next.binds[name] = a
				}
			}
		}
		x.chain = append(x.chain, next)
		in = next
	}
}

// params are the names of t's own type parameters; t is loaded.
func (t *typ) params() []string {
	if len(t.decls) == 0 {
		return nil
	}
	var out []string
	for _, p := range t.decls[0].node.Of("type_parameter_list").Kids() {
		out = append(out, p.Child("name").Str())
	}
	return out
}

// serves reports whether a function of x.chain[i] runs for the class x is of
// (FR-006): no class below overrides it, or one calls it through `base` in a
// function that itself runs.
func (r *reader) serves(x *closure, i int, fn function) bool {
	m := fn.member()
	if m == nil {
		return true
	}
	replaced := false
	for j := i - 1; j >= 0; j-- { // the first that declares it again decides
		if o := r.sameMember(x.chain[j], m, x.chain[i]); o != nil {
			replaced = o.outer.HasModifier("override")
			break
		}
	}
	if !replaced {
		return true
	}
	for j := i - 1; j >= 0; j-- {
		in := x.chain[j]
		for _, d := range in.typ.decls {
			runs := false
			eachMember(d.node.Child("body"), func(n *syntax.Node) {
				caller := function{d: d, t: in.typ, node: n}
				runs = runs || r.baseCalls(x, in, caller)[m] && r.serves(x, j, caller)
			})
			if runs {
				return true
			}
		}
	}
	return false
}

// member is the function as a member of its type; nil for one that has no name.
func (fn function) member() *member {
	for _, m := range fn.t.members[fn.node.Child("name").Str()] {
		if m.node == fn.node && (m.kind == mMethod || m.kind == mProperty) {
			return m
		}
	}
	return nil
}

// sameMember is the member of in's type that overrides or hides m of base.
func (r *reader) sameMember(in instance, m *member, base instance) *member {
	for _, o := range in.typ.members[m.name] {
		if r.sameSignature(o, in, m, base) {
			return o
		}
	}
	return nil
}

func (r *reader) sameSignature(a *member, ain instance, b *member, bin instance) bool {
	if a.kind != b.kind || a.kind != mMethod {
		return a.kind == b.kind
	}
	as, bs := params(a.node.Child("parameters")), params(b.node.Child("parameters"))
	if len(as) != len(bs) || len(a.typeParams()) != len(b.typeParams()) {
		return false
	}
	sa, sb := r.c.memberScope(a, ain), r.c.memberScope(b, bin)
	for i := range as {
		if !sameType(r.c.ref(as[i].typeNode, sa), a, r.c.ref(bs[i].typeNode, sb), b, 0) {
			return false
		}
	}
	return true
}

// typeParams are the names of a method's own type parameters.
func (m *member) typeParams() []string {
	var out []string
	for _, p := range m.node.Of("type_parameter_list").Kids() {
		out = append(out, p.Child("name").Str())
	}
	return out
}

// systemNames are the names of .NET for C#'s own.
var systemNames = map[string]string{"String": "string", "Int32": "int", "Int64": "long", "Int16": "short", "Boolean": "bool", "Object": "object",
	"Byte": "byte", "Char": "char", "Decimal": "decimal", "Double": "double", "Single": "float"}

// maxTypeDepth bounds the nested type arguments that are compared.
const maxTypeDepth = 8

// sameType compares the parameter types a of method am and b of bm.
func sameType(a tref, am *member, b tref, bm *member, depth int) bool {
	if a.param != "" || b.param != "" {
		if a.paramOf != b.paramOf || a.param == "" || b.param == "" {
			return false
		}
		if a.paramOf != nil {
			return a.param == b.param
		}
		return slices.Index(am.typeParams(), a.param) == slices.Index(bm.typeParams(), b.param)
	}
	if len(a.typs) > 0 && len(b.typs) > 0 {
		if a.typs[0] != b.typs[0] {
			return false
		}
	} else if len(a.typs) != len(b.typs) || cmp.Or(systemNames[a.name], a.name) != cmp.Or(systemNames[b.name], b.name) {
		return false
	}
	if len(a.args) != len(b.args) {
		return false
	}
	for i := range a.args {
		if depth < maxTypeDepth && !sameType(a.args[i], am, b.args[i], bm, depth+1) {
			return false
		}
	}
	return true
}

// baseCalls are the members a function of x's chain calls through `base`.
func (r *reader) baseCalls(x *closure, in instance, fn function) map[*member]bool {
	got, ok := x.calls[fn.node]
	if !ok {
		got = map[*member]bool{}
		x.calls[fn.node] = got
		if len(find(fn.node, "base")) > 0 {
			r.walkFunction(fn, in, got, func(int, *sink) {})
		}
	}
	return got
}

// callsBase notes which members `base.name` can mean, in being the class above:
// as a call with these arguments, else any overload.
func (w *walker) callsBase(in instance, name string, vals []*value, call bool) {
	type candidate struct {
		m  *member
		in instance
	}
	var all []candidate
	seen := map[*typ]bool{}
	for ok := in.typ != nil; ok && !seen[in.typ]; in, ok = w.r.c.superclass(in) {
		seen[in.typ] = true
		nearer := all
		for _, m := range in.typ.members[name] {
			if !slices.ContainsFunc(nearer, func(o candidate) bool { return w.r.sameSignature(o.m, o.in, m, in) }) {
				all = append(all, candidate{m, in})
			}
		}
	}
	best := -1
	if call {
		for _, o := range all {
			if o.m.kind == mMethod {
				best = max(best, w.score(o.m, o.in, vals))
			}
		}
	}
	for _, o := range all {
		if best < 0 || o.m.kind == mMethod && w.score(o.m, o.in, vals) == best {
			w.baseCalls[o.m] = true
		}
	}
}

// baseAccesses collects what the base functions do for the closing classes.
type baseAccesses struct {
	all     []*baseAccess // in the order found
	at      map[accessKey]int
	missed  map[missKey]bool
	classes []*typ // the closing classes named
}

type baseAccess struct {
	dataaccess.TableAccess
	closing []*typ
}

// accessKey is an access whatever class it is for.
type accessKey struct {
	file                         string
	sym, line, candidates        int
	table, direction, class, via string
	viaScip                      string
}

type missKey struct {
	node   *syntax.Node
	line   int
	reason string
}

// close adds what a base function did when walked for the closing class t.
func (r *reader) close(out *baseAccesses, t *typ, fn function, sym int, s *sink) {
	for _, a := range s.recs {
		if !a.closed || a.line == 0 || a.onlyStored() {
			continue
		}
		got, reason := r.attach(fn.d.f, sym, a)
		if k := (missKey{a.key.node, a.key.line, reason}); reason != "" && !out.missed[k] {
			out.missed[k] = true
			r.res.Unattached[reason]++
		}
		for _, g := range got {
			k := accessKey{g.File, g.FromSymbol, g.Line, g.Candidates, g.Table, g.Direction, g.Class, g.Via, g.ViaScip}
			i, ok := out.at[k]
			if !ok {
				i = len(out.all)
				out.at[k] = i
				out.all = append(out.all, &baseAccess{TableAccess: g})
			}
			if c := out.all[i].closing; len(c) == 0 || c[len(c)-1] != t {
				out.all[i].closing = append(c, t)
			}
			if c := out.classes; len(c) == 0 || c[len(c)-1] != t {
				out.classes = append(c, t)
			}
		}
	}
}

// closingNames names each class so that no two are called the same (FR-014): by
// its name, else with the namespace, else with the project too.
func closingNames(classes []*typ) map[*typ]string {
	names := map[*typ]string{}
	for _, name := range []func(*typ) string{
		func(t *typ) string { return strings.TrimPrefix(t.full, t.ns+".") + arity(t) },
		func(t *typ) string { return t.full + arity(t) },
		func(t *typ) string { return fmt.Sprintf("%s%s (%s)", t.full, arity(t), t.project) },
	} {
		count := map[string]int{}
		for _, n := range names {
			count[n]++
		}
		for _, t := range classes {
			if n, ok := names[t]; !ok || count[n] > 1 {
				names[t] = name(t)
			}
		}
	}
	return names
}

// arity is what C#'s typeof writes for the type parameters of a generic class.
func arity(t *typ) string {
	if t.arity == 0 {
		return ""
	}
	return "<" + strings.Repeat(",", t.arity-1) + ">"
}
