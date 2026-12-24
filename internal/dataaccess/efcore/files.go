package efcore

import (
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// reach finds the files whose code can hold a context or a set (research R1):
// those that name a context, a set or the like, and those that name a carrier,
// a type that hands one out. Only their syntax trees are walked.
type reach struct {
	r        *reader
	children map[*typ][]*typ
	files    map[*file]bool
	named    map[string]bool
	queue    []*file
}

// indexNames notes which files name which type of the member, and the few
// names of EF Core that matter.
func (r *reader) indexNames() {
	want := map[string]bool{"DbContext": true, "DbSet": true, "IDbContextFactory": true}
	for _, t := range r.c.types {
		want[t.name] = true
	}
	r.names = map[string][]*file{}
	for _, p := range r.c.paths {
		f := r.c.files[p]
		src := r.c.source(f)
		f.src = src
		seen := map[string]bool{}
		eachIdentifier(src, func(id []byte) {
			if want[string(id)] && !seen[string(id)] {
				s := string(id)
				seen[s] = true
				r.names[s] = append(r.names[s], f)
			}
			if len(id) > 16 && strings.HasSuffix(string(id), "NamingConvention") && strings.HasPrefix(string(id), "Use") {
				f.convention = true
			}
		})
	}
}

func eachIdentifier(src []byte, f func([]byte)) {
	start := -1
	for i, b := range src {
		word := b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
		switch {
		case word && start < 0:
			start = i
		case !word && start >= 0:
			f(src[start:i])
			start = -1
		}
	}
	if start >= 0 {
		f(src[start:])
	}
}

func (r *reader) reachable() map[*file]bool {
	h := &reach{r: r, children: r.c.children(), files: map[*file]bool{}, named: map[string]bool{}}
	for _, n := range []string{"DbContext", "DbSet", "IDbContextFactory"} {
		h.name(n)
	}
	for _, x := range r.contexts {
		h.name(x.typ.name)
		for _, f := range parts(x.typ) {
			h.add(f)
		}
	}
	for _, t := range r.c.types {
		if t.kind == "interface" && r.contextValue(t) != nil {
			h.name(t.name)
		}
	}
	for len(h.queue) > 0 {
		f := h.queue[0]
		h.queue = h.queue[1:]
		r.c.load(f)
		for _, t := range f.types {
			if t.arity > 0 && t.kind != "interface" {
				h.repository(t)
			}
		}
		for _, t := range f.types {
			h.carrier(t, f)
		}
	}
	return h.files
}

// repository notes a generic class that may hold a set of its type parameter,
// with the generic types it derives from or implements and the generic classes
// derived from it: code that names one may use it for an entity (spec 016 R6).
// The files that name it are searched again, as a type of theirs may now give
// a repository out.
func (h *reach) repository(t *typ) {
	if t.arity == 0 || h.r.repos[t] {
		return
	}
	h.r.repos[t] = true
	h.name(t.name)
	for _, f := range h.r.names[t.name] {
		h.queue = append(h.queue, f)
	}
	for _, b := range h.r.c.flatBases(t) {
		for _, o := range b.typs {
			h.repository(o)
		}
	}
	if t.kind != "interface" {
		for _, o := range h.children[t] {
			h.repository(o)
		}
	}
}

func parts(t *typ) []*file {
	var out []*file
	for _, p := range t.parts {
		out = append(out, p.f)
	}
	return out
}

func (h *reach) add(f *file) {
	if !h.files[f] {
		h.files[f] = true
		h.queue = append(h.queue, f)
	}
}

func (h *reach) name(n string) {
	if !h.named[n] {
		h.named[n] = true
		for _, f := range h.r.names[n] {
			h.add(f)
		}
	}
}

// carrier follows a type that gives a context or a set to code outside it: to
// the files that name it, and for a protected member to its descendants.
func (h *reach) carrier(t *typ, f *file) {
	outside, below := false, false
	for _, ms := range t.members {
		for _, m := range ms {
			if m.f != f || m.kind == mCtor || m.kind == mIndexer || !h.gives(m) {
				continue
			}
			switch {
			case t.kind == "interface" || m.kind == mParam && t.kind == "record" || m.outer.HasModifier("public") || m.outer.HasModifier("internal"):
				outside = true
			case m.outer.HasModifier("protected"):
				below = true
			}
		}
	}
	if !outside && !below {
		return
	}
	seen := map[*typ]bool{}
	var down func(*typ)
	down = func(t *typ) {
		if seen[t] {
			return
		}
		seen[t] = true
		if outside {
			h.name(t.name)
		}
		for _, f := range parts(t) {
			h.add(f)
		}
		for _, c := range h.children[t] {
			down(c)
		}
	}
	down(t)
}

func (h *reach) gives(m *member) bool {
	c := h.r.c
	v := h.r.valueOf(c.ref(m.typeNode, c.memberScope(m, c.instance(m.owner))))
	if v.is(kFunc) {
		v = v.result
	}
	return v.is(kContext) || v.is(kFactory) || v.is(kQuery) && v.isSet || v.is(kObject) && h.r.repos[v.in.typ]
}

// walkFile records what the code of one file does.
func (r *reader) walkFile(f *file) {
	r.c.load(f)
	for i, t := range f.types {
		if !slices.Contains(f.types[:i], t) {
			r.walkType(f, t)
		}
	}
	top := &walker{r: r, s: scope{f: f}, env: newEnv(nil, false), sink: newSink()}
	for _, n := range f.tree.Kids() {
		if n.Kind == "global_statement" {
			top.eval(n)
		}
	}
	r.finish(f, nil, -1, top.sink)
}

type symKey struct {
	name string
	line int
	typ  bool
}

func typeKind(kind string) bool {
	for _, k := range typeKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// index is the file's symbol of a name at a line, or -1.
func (f *file) index(k symKey) int {
	if f.symbols == nil {
		f.symbols = map[symKey]int{}
		for i, s := range f.facts.Symbols {
			k := symKey{s.Name, s.LineStart, typeKind(s.Kind)}
			if _, ok := f.symbols[k]; !ok {
				f.symbols[k] = i
			}
		}
	}
	if i, ok := f.symbols[k]; ok {
		return i
	}
	return -1
}

func (r *reader) walkType(f *file, t *typ) {
	if r.configuration(t) || r.generated(t) {
		return
	}
	in := r.c.instance(t)
	in.self = true
	for _, d := range t.decls {
		if d.f != f {
			continue
		}
		eachMember(d.node.Child("body"), func(n *syntax.Node) {
			fn := function{d: d, t: t, node: n}
			base := false
			r.walkFunction(fn, in, nil, func(sym int, s *sink) { base = r.finish(f, t, sym, s) || base })
			if base {
				r.bases = append(r.bases, fn)
			}
		})
	}
}

// function is one member declaration of a type that has code of its own.
type function struct {
	d    decl
	t    *typ
	node *syntax.Node
}

// walkFunction walks a function in an instance of its type and hands over what
// it does, with the symbol that holds it: one sink, or one for each field of a
// declaration. calls collects the members it calls through `base`, when set.
func (r *reader) walkFunction(fn function, in instance, calls *baseCalls, done func(sym int, s *sink)) {
	f, t, n := fn.d.f, fn.t, fn.node
	symbol := func(name string) int {
		if i := f.index(symKey{name, n.Line, false}); i >= 0 {
			return i
		}
		return f.index(symKey{t.name, fn.d.node.Line, true})
	}
	s := t.scopeIn(f)
	s.binds = in.binds
	w := &walker{r: r, s: s, self: &in, env: newEnv(nil, false), sink: newSink(), baseCalls: calls}
	name := n.Child("name").Str()
	switch n.Kind {
	case "field_declaration", "event_field_declaration":
		for _, v := range n.Of("variable_declaration").Kids() {
			if v.Kind != "variable_declarator" || v.Last() == v.Child("name") {
				continue
			}
			w.sink = newSink()
			stored(w.given(v.Last()))
			done(symbol(v.Child("name").Str()), w.sink)
		}
		return
	case "property_declaration", "event_declaration", "indexer_declaration":
		var got *value
		if v := n.Child("value"); v != nil {
			got = w.eval(v)
		}
		for _, a := range n.Child("accessors").Kids() {
			w.rets = nil
			w.block(false, func() { stored(merge(w.eval(a.Child("body")), w.rets)) })
		}
		// A property that only exposes a set makes no access.
		if got.is(kQuery) && got.isSet {
			for _, a := range got.recs {
				if !a.touched() {
					a.line = 0
				}
			}
		}
	case "method_declaration", "constructor_declaration", "operator_declaration", "conversion_operator_declaration", "destructor_declaration":
		_, context := r.byTyp[t]
		if context && (name == "OnModelCreating" || name == "OnConfiguring" || name == "ConfigureConventions") || mapsModels(n) {
			return
		}
		if n.Of("type_parameter_list") != nil {
			binds := map[string]tref{}
			for k, v := range s.binds {
				binds[k] = v
			}
			r.c.typeParams(n, s, nil, binds)
			w.s.binds = binds
		}
		w.declareParams(n.Child("parameters"), nil)
		w.eval(n.Child("body"))
	default:
		return
	}
	done(symbol(name), w.sink)
}

// generated reports migrations and snapshots.
func (r *reader) generated(t *typ) bool {
	for _, b := range r.c.flatBases(t) {
		if len(b.typs) == 0 && (b.name == "Migration" || b.name == "ModelSnapshot" || strings.HasSuffix(b.name, ".Migration")) {
			return true
		}
	}
	return false
}

// mapsModels reports a method that takes a builder: mapping code.
func mapsModels(n *syntax.Node) bool {
	for _, p := range params(n.Child("parameters")) {
		name := dotted(p.typeNode)
		if name = name[strings.LastIndexAny(name, ".:")+1:]; name == "ModelBuilder" || name == "EntityTypeBuilder" || name == "OwnedNavigationBuilder" {
			return true
		}
	}
	return false
}
