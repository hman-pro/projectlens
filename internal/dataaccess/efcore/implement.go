package efcore

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// The class behind a repository's interface (specs/016-efcore-open-repositories,
// research R4).

// registration is one statement that a class stands for an interface.
type registration struct {
	args  []tref // the interface's, nil when it is for all: typeof(IRepository<>)
	class tref
}

// implementations are the classes that a use of t with these type arguments
// can lead to, as the object of that class: those of the first step of FR-009
// that has any left without the classes in skip.
func (r *reader) implementations(t *typ, args []tref, skip []*typ) []instance {
	r.c.loadType(t)
	key := useKey(t, args)
	steps, ok := r.impls[key]
	if !ok {
		steps = r.implementationSteps(t, args)
		r.impls[key] = steps
	}
	for _, step := range steps {
		var out []instance
		for _, in := range step {
			if !slices.Contains(skip, in.typ) {
				out = append(out, in)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func (r *reader) implementationSteps(t *typ, args []tref) [][]instance {
	if t.kind != "interface" && !t.abstract() {
		in, _ := r.c.boundIn(tref{typs: []*typ{t}, args: args}, instance{self: true, named: args})
		return [][]instance{{in}}
	}
	var own, every, open, closing []instance
	add := func(to *[]instance, in instance) {
		if !slices.ContainsFunc(*to, func(o instance) bool { return o.typ == in.typ }) {
			*to = append(*to, in)
		}
	}
	for _, reg := range r.registrations(t) {
		if reg.args == nil {
			if in, _, ok := r.implement(reg.class.typs[0], t, args); ok {
				add(&every, in)
			}
		} else if slices.EqualFunc(reg.args, args, sameArg) {
			in, _ := r.c.boundIn(reg.class, instance{self: true, named: args})
			add(&own, in)
		}
	}
	for _, o := range r.below([]*typ{t}) {
		r.c.loadType(o)
		if o.abstract() {
			continue
		}
		if in, leaves, ok := r.implement(o, t, args); !ok {
			continue
		} else if leaves {
			open = append(open, in)
		} else {
			closing = append(closing, in)
		}
	}
	return [][]instance{own, every, open, closing}
}

// implement is the object of class o that stands for t with these arguments;
// ok is false when o cannot. leaves says that o leaves the entity open.
func (r *reader) implement(o, t *typ, args []tref) (in instance, leaves, ok bool) {
	self := r.c.instance(o)
	var as instance
	r.c.ancestry(self, func(i instance, _ tref) bool {
		if i.typ == t {
			as = i
		}
		return as.typ == nil
	})
	if as.typ == nil {
		return instance{}, false, false
	}
	got := map[string]tref{}
	for i, name := range t.params() {
		if i >= len(args) || !r.match(as.binds[name], args[i], o, got) {
			return instance{}, false, false
		}
		if p := as.binds[name]; p.param != "" && p.paramOf == o && r.isEntity(args[i]) {
			leaves = true
		}
	}
	for name, a := range got { // `where T : ISoftDeleted` rules out other entities
		for _, b := range self.binds[name].bounds {
			if len(a.typs) > 0 && len(b.typs) > 0 && !r.c.mayBe(a, b.typs[0]) {
				return instance{}, false, false
			}
		}
	}
	ref := tref{typs: []*typ{o}}
	for _, name := range o.params() {
		a, ok := got[name]
		if !ok {
			a = self.binds[name]
		}
		ref.args = append(ref.args, a)
	}
	in, _ = r.c.boundIn(ref, instance{self: true, named: args})
	return in, leaves, true
}

// mayBe reports that a type derives from o or implements it, or has a base
// that the member does not hold.
func (c *code) mayBe(t tref, o *typ) bool {
	in, _ := c.bound(t)
	yes := false
	c.ancestry(in, func(i instance, _ tref) bool {
		yes = i.typ == nil || i.typ == o
		return !yes
	})
	return yes
}

// isEntity reports a type argument that can be the entity: a mapped class, or a
// type that is still open. A key type is none.
func (r *reader) isEntity(a tref) bool {
	return a.param != "" || len(a.typs) > 0 && a.typs[0].kind != "enum" && a.typs[0].kind != "struct"
}

// match compares a type argument as class o writes it with the one of a use,
// and notes what o's own parameters stand for.
func (r *reader) match(p, a tref, o *typ, got map[string]tref) bool {
	if p.param != "" && p.paramOf == o {
		if old, ok := got[p.param]; ok {
			return sameArg(old, a)
		}
		got[p.param] = a
		return true
	}
	if len(p.args) != len(a.args) || !sameHead(p, a) {
		return false
	}
	for i := range p.args {
		if !r.match(p.args[i], a.args[i], o, got) {
			return false
		}
	}
	return true
}

// sameHead compares two types without their arguments.
func sameHead(a, b tref) bool {
	switch {
	case a.param != "" || b.param != "":
		return a.param == b.param && a.paramOf == b.paramOf
	case len(a.typs) > 0 && len(b.typs) > 0:
		return a.typs[0] == b.typs[0]
	}
	return len(a.typs) == len(b.typs) && a.csName() == b.csName()
}

func sameArg(a, b tref) bool { return sameHead(a, b) && slices.EqualFunc(a.args, b.args, sameArg) }

// key tells type arguments apart that lead to different walks.
func (t tref) key() string {
	s := fmt.Sprintf("%s/%p/%d", t.csName(), t.paramOf, t.bind)
	if len(t.typs) > 0 {
		s = fmt.Sprintf("%p/%d", t.typs[0], t.bind)
	}
	for _, a := range t.args {
		s += "<" + a.key()
	}
	return s
}

func useKey(t *typ, args []tref) string {
	key := fmt.Sprintf("%p", t)
	for _, a := range args {
		key += "," + a.key()
	}
	return key
}

// names is the type argument of the use that a is, or nil.
func (in instance) names(a tref) *tref {
	for i := range in.named {
		if sameArg(in.named[i], a) {
			return &in.named[i]
		}
	}
	return nil
}

// registrations are those of t in the files that name it (FR-010).
func (r *reader) registrations(t *typ) []registration {
	if got, ok := r.regs[t]; ok {
		return got
	}
	var out []registration
	for _, f := range r.names[t.name] {
		tree := r.c.load(f)
		r.eachCall(tree, scope{f: f}, func(call *syntax.Node, s scope) {
			faces := r.callTypes(call, s)
			classes := faces
			if callName(call) == "As" { // Autofac: RegisterGeneric(typeof(C<>)).As(typeof(I<>))
				for _, c := range chain(call) {
					if n := callName(c); n == "RegisterGeneric" || n == "RegisterType" {
						classes = r.callTypes(c, s)
					}
				}
			}
			for _, i := range faces {
				if i.typs[0] != t {
					continue
				}
				for _, c := range classes {
					if o := c.typs[0]; o != t && o.kind != "interface" && r.c.derives(o, t) && (i.args == nil || c.args != nil || o.arity == 0) {
						out = append(out, registration{args: i.args, class: c})
					}
				}
			}
		})
	}
	r.regs[t] = out
	return out
}

// eachCall calls f for the calls and constructions below n, with the scope
// they are written in.
func (r *reader) eachCall(n *syntax.Node, s scope, f func(*syntax.Node, scope)) {
	if n == nil {
		return
	}
	if typeDecls[n.Kind] {
		for _, t := range s.f.types {
			if slices.ContainsFunc(t.decls, func(d decl) bool { return d.node == n }) {
				s = t.scopeIn(s.f)
			}
		}
	}
	if n.Is("invocation_expression", "object_creation_expression") {
		f(n, s)
	}
	for _, c := range n.Children {
		r.eachCall(c, s, f)
	}
}

// callTypes are the member's types that a call names as its type arguments or
// in `typeof` arguments. An unbound generic one has no arguments.
func (r *reader) callTypes(call *syntax.Node, s scope) []tref {
	nodes := slices.Clone(typeArgs(calleeName(call)))
	for _, a := range argNodes(call) {
		if a.Is("typeof_expression") {
			nodes = append(nodes, a.Child("type"))
		}
	}
	var out []tref
	for _, n := range nodes {
		t := r.c.ref(n, s)
		g := n
		if g.Is("qualified_name", "alias_qualified_name") {
			g = g.Child("name")
		}
		if l := g.Of("type_argument_list"); l != nil && len(l.Children) == 0 { // IRepository<,>
			t = tref{full: dotted(n), typs: r.c.find(dotted(n), strings.Count(l.Text, ",")+1, s)}
		}
		if len(t.typs) > 0 {
			out = append(out, t)
		}
	}
	return out
}
