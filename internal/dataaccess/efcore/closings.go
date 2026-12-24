package efcore

import (
	"cmp"
	"fmt"
	"maps"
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
	chain  []instance
	calls  map[*syntax.Node]map[*member]bool // see callsOf
	served map[served]bool                   // see serves
}

// served names a function of the class at a level of a closure's chain.
type served struct {
	level int
	m     *member
}

// baseCalls collects the members a function calls through `base`.
type baseCalls struct {
	fn   function
	seen map[*member]bool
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
	for _, t := range r.below(slices.Collect(maps.Keys(byType))) {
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
					r.closing = t
					r.walkFunction(fn, in, nil, func(sym int, s *sink) { r.close(out, t, fn, sym, s) })
					r.closing = nil
				}
			}
		}
	}
	for p, n := range r.held {
		if !r.used[p.of] && (!closed[p] || open[p] || !p.of.abstract()) {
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

// below are the classes that can derive from one of the types, or implement it, in file order;
// closure says which do.
func (r *reader) below(types []*typ) []*typ {
	if len(types) == 0 {
		return nil
	}
	children := r.c.children()
	// A nearer class with the base's simple name hides the base from flatBases,
	// which does not count type arguments, so bases are also taken by name.
	named := map[string][]*typ{}
	for _, t := range r.c.types {
		for _, b := range r.c.flatBases(t) {
			name := b.name[strings.LastIndexAny(b.name, ".:")+1:]
			named[name] = append(named[name], t)
		}
	}
	in := map[*typ]bool{}
	var down func(*typ)
	down = func(t *typ) {
		for _, list := range [][]*typ{children[t], named[t.name]} {
			for _, o := range list {
				if !in[o] {
					in[o] = true
					down(o)
				}
			}
		}
	}
	for _, t := range types {
		down(t)
	}
	return slices.DeleteFunc(slices.Clone(r.c.types), func(t *typ) bool { return !in[t] || t.kind == "interface" })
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
	x := &closure{chain: []instance{in}, calls: map[*syntax.Node]map[*member]bool{}, served: map[served]bool{}}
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
	k := served{i, m}
	got, ok := x.served[k]
	if !ok {
		got = r.runs(x, i, m)
		x.served[k] = got
	}
	return got
}

func (r *reader) runs(x *closure, i int, m *member) bool {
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
				runs = runs || r.callsOf(x, in, caller)[m] && r.serves(x, j, caller)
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
	name := fn.node.Child("name").Str()
	if fn.node.Is("indexer_declaration") {
		name = indexerName
	}
	for _, m := range fn.t.members[name] {
		if m.node == fn.node && (m.kind == mMethod || m.kind == mProperty || m.kind == mIndexer) {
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
	return !a.explicit() && !b.explicit() && r.sameParams(a, ain, b, bin)
}

// sameParams is sameSignature for explicit implementations too.
func (r *reader) sameParams(a *member, ain instance, b *member, bin instance) bool {
	if a.kind != b.kind {
		return false
	}
	if a.kind != mMethod && a.kind != mIndexer {
		return true
	}
	as, bs := params(a.node.Child("parameters")), params(b.node.Child("parameters"))
	if len(as) != len(bs) || len(a.typeParams()) != len(b.typeParams()) {
		return false
	}
	return r.sameFirst(a, ain, b, bin, len(as))
}

// sameFirst compares the types of the first n parameters.
func (r *reader) sameFirst(a *member, ain instance, b *member, bin instance, n int) bool {
	as, bs := params(a.node.Child("parameters")), params(b.node.Child("parameters"))
	sa, sb := r.c.memberScope(a, ain), r.c.memberScope(b, bin)
	left := maxTypeArgs
	for i, p := range as[:n] {
		q := bs[i]
		x, y := r.c.unalias(r.c.ref(p.typeNode, sa), a.f), r.c.unalias(r.c.ref(q.typeNode, sb), b.f)
		if p.byRef() != q.byRef() || !sameType(x, a, y, b, &left) {
			return false
		}
		if x.isValueType() && p.typeNode.Is("nullable_type") != q.typeNode.Is("nullable_type") {
			return false
		}
	}
	return true
}

// explicit reports an explicit interface implementation: it is no override, and
// nothing else calls it by its name.
func (m *member) explicit() bool { return m.outer.Of("explicit_interface_specifier") != nil }

func (p param) byRef() bool {
	return p.node.HasModifier("ref") || p.node.HasModifier("out") || p.node.HasModifier("in")
}

// unalias gives a type from outside the member the name that a using directive
// stands for.
func (c *code) unalias(r tref, f *file) tref {
	if len(r.typs) > 0 || r.param != "" || len(r.args) > 0 {
		return r
	}
	for _, us := range [][]using{f.usings, c.globals[f.project]} {
		for _, u := range us {
			if u.alias != "" && u.alias == r.full && !strings.Contains(u.target, "<") {
				return tref{full: u.target, name: u.target[strings.LastIndexAny(u.target, ".:")+1:]}
			}
		}
	}
	return r
}

// valueTypes are the types of .NET, by C#'s name, whose nullable form is a type
// of its own.
var valueTypes = map[string]bool{"int": true, "uint": true, "long": true, "ulong": true, "short": true, "ushort": true, "byte": true, "sbyte": true,
	"bool": true, "char": true, "decimal": true, "double": true, "float": true,
	"Guid": true, "DateTime": true, "DateTimeOffset": true, "DateOnly": true, "TimeOnly": true, "TimeSpan": true}

func (t tref) isValueType() bool {
	if len(t.typs) > 0 {
		return t.typs[0].kind == "struct" || t.typs[0].kind == "enum"
	}
	return valueTypes[t.csName()]
}

// csName is the type's name, C#'s own for a type that has one.
func (t tref) csName() string { return cmp.Or(systemNames[t.name], t.name) }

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

// sameType compares the parameter types a of method am and b of bm. left bounds
// the nested type arguments it compares; the rest counts as the same.
func sameType(a tref, am *member, b tref, bm *member, left *int) bool {
	if *left--; *left < 0 {
		return true
	}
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
	} else if len(a.typs) != len(b.typs) || a.csName() != b.csName() {
		return false
	}
	if len(a.args) != len(b.args) {
		return false
	}
	for i := range a.args {
		if !sameType(a.args[i], am, b.args[i], bm, left) {
			return false
		}
	}
	return true
}

// callsOf are the members a function of x's chain calls through `base`.
func (r *reader) callsOf(x *closure, in instance, fn function) map[*member]bool {
	got, ok := x.calls[fn.node]
	if !ok {
		got = map[*member]bool{}
		x.calls[fn.node] = got
		if len(find(fn.node, "base")) > 0 {
			r.walkFunction(fn, in, &baseCalls{fn, got}, func(int, *sink) {})
		}
	}
	return got
}

// callsBase notes which members `base.name` can mean, in being the class above:
// for a call those its arguments fit best, else (vals is nil) any overload.
func (w *walker) callsBase(in instance, name string, list []arg, vals []*value) {
	type candidate struct {
		m     *member
		in    instance
		score int
	}
	var all []candidate
	best := -1
	seen := map[*typ]bool{}
	for ok := in.typ != nil; ok && !seen[in.typ]; in, ok = w.r.c.superclass(in) {
		seen[in.typ] = true
		nearer := all
		for _, m := range in.typ.members[name] {
			if m.explicit() || slices.ContainsFunc(nearer, func(o candidate) bool { return w.r.sameSignature(o.m, o.in, m, in) }) {
				continue
			}
			c := candidate{m, in, -1}
			if vals != nil && m.kind == mMethod {
				if c.score = w.score(m, in, vals); c.score >= 0 {
					c.score += w.exact(m, in, list, vals)
				}
			}
			best = max(best, c.score)
			all = append(all, c)
		}
	}
	for _, o := range all {
		if best < 0 || o.score == best {
			w.baseCalls.seen[o.m] = true
		}
	}
}

// exact scores the arguments whose type is no value of the walk, such as an
// id: those of exactly the parameter's type.
func (w *walker) exact(m *member, in instance, list []arg, vals []*value) int {
	score := 0
	s := w.r.c.memberScope(m, in)
	for i, p := range params(m.node.Child("parameters")) {
		if i >= len(list) || list[i].name != "" || p.variadic {
			break
		}
		if vals[i] != nil {
			continue
		}
		t := w.plainType(list[i].node)
		left := maxTypeArgs
		if t.name != "" && t.param == "" && sameType(w.r.c.unalias(w.r.c.ref(p.typeNode, s), m.f), m, w.r.c.unalias(t, w.s.f), m, &left) {
			score += 3
		}
	}
	return score
}

// plainType is the type of a literal or of a parameter of the function that
// holds the code, else empty.
func (w *walker) plainType(n *syntax.Node) tref {
	switch n.Kind {
	case "integer_literal":
		return tref{name: "int"}
	case "boolean_literal":
		return tref{name: "bool"}
	case "character_literal":
		return tref{name: "char"}
	case "identifier":
		for _, p := range params(w.baseCalls.fn.node.Child("parameters")) {
			if p.name == n.Text {
				return w.r.c.ref(p.typeNode, w.s)
			}
		}
	}
	return tref{}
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
		r.listed(a, got, fn.t)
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
