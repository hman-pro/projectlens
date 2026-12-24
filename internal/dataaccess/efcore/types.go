package efcore

import (
	"slices"
	"strconv"
	"strings"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// code is the C# source of one member: its types from the flat facts, and the
// syntax trees of the files something asked for.
type code struct {
	in      Input
	files   map[string]*file
	paths   []string // sorted
	types   []*typ   // in file order
	byFull  map[string][]*typ
	globals map[string][]using // global usings by project
	ext     map[string][]*file // files that declare an extension method, by its name
}

type file struct {
	path, project string
	facts         *syntax.FileResult
	usings        []using
	types         []*typ // declared here, in source order
	bySym         map[int]*typ
	src           []byte // from indexNames until it is parsed: each file is read once
	parsed        bool
	convention    bool // it calls a Use...NamingConvention
	tree          *syntax.Node
	extMembers    map[string][]*member // extension methods by name, once parsed
	symbols       map[symKey]int       // see index
}

type using struct {
	alias, target  string
	static, nested bool
}

// typ is one type of the member, its partial declarations together.
type typ struct {
	name, full, ns, project, kind string
	arity                         int
	outer                         *typ
	parts                         []part
	decls                         []decl // filled by load
	members                       map[string][]*member
	flat                          []flatBase
	flatDone                      bool
}

type part struct {
	f   *file
	sym int
}

type decl struct {
	f    *file
	node *syntax.Node
}

// flatBase is a base-list entry without its type arguments.
type flatBase struct {
	name string // dotted, as written
	f    *file
	typs []*typ
}

// Kinds of member.
const (
	mField    = "field"
	mProperty = "property"
	mMethod   = "method"
	mCtor     = "constructor"
	mParam    = "parameter" // of a primary constructor
	mIndexer  = "indexer"   // named indexerName
)

const indexerName = "this[]"

// member is one member of a type.
type member struct {
	owner    *typ
	f        *file
	kind     string
	name     string
	node     *syntax.Node // the declaration; a field's variable_declarator
	outer    *syntax.Node // the declaration that carries the modifiers
	typeNode *syntax.Node // declared or returned type; nil for a constructor
}

// scope is where a name is written: the file, the innermost type and namespace
// around it, and what the type parameters in reach stand for.
type scope struct {
	f     *file
	typ   *typ
	ns    string
	binds map[string]tref
}

// tref is a use of a type.
type tref struct {
	name  string // simple name; "[]" for an array and "()" for a tuple
	full  string // dotted as written, without type arguments
	typs  []*typ // the member's types it denotes
	args  []tref
	names []string // of a tuple's elements, "" for one without
	// param is the name of an open type parameter, paramOf the type that
	// declares it (nil for a method's), and bounds its constraints.
	param   string
	paramOf *typ
	bounds  []tref
	// bind says who bound the type parameter this type stands for.
	bind binding
	// outside marks one seen from outside: as a member of an object that is not
	// the one whose class is walked (spec 015 research R1).
	outside bool
}

// binding says how a type parameter got its type.
type binding int

const (
	bindNone      binding = iota // no type parameter: the type is written out
	bindInherited                // by a base list in the chain of the class walked
	bindUse                      // by a use that names the entity, `IRepository<Order>` (spec 016)
	bindClosed                   // by the closing class a base function is walked for
)

// instance is a type with what its type parameters stand for.
type instance struct {
	typ   *typ
	binds map[string]tref
	self  bool // the object whose class is walked, seen as this type
	// named are the type arguments of the use that led to this object, when its
	// class is walked for one (uses.go).
	named []tref
}

func newCode(in Input) *code {
	c := &code{in: in, files: map[string]*file{}, byFull: map[string][]*typ{}, globals: map[string][]using{}, ext: map[string][]*file{}}
	for i := range in.Files {
		fr := &in.Files[i]
		if fr.Language != classifier.LangCSharp || slices.Contains(in.Snapshots, fr.Path) {
			continue
		}
		c.files[fr.Path] = &file{path: fr.Path, project: fr.Project, facts: fr, bySym: map[int]*typ{}}
		c.paths = append(c.paths, fr.Path)
	}
	slices.Sort(c.paths)
	for _, p := range c.paths {
		c.addTypes(c.files[p])
	}
	for _, p := range c.paths {
		c.addUsings(c.files[p])
	}
	for _, t := range c.types {
		if i := strings.LastIndexByte(t.full, '.'); i > len(t.ns) {
			for _, o := range c.byFull[t.full[:i]] {
				if o.project == t.project {
					t.outer = o
				}
			}
		}
	}
	return c
}

var typeKinds = []string{"class", "struct", "record", "interface", "enum"}

func (c *code) addTypes(f *file) {
	for i, s := range f.facts.Symbols {
		if s.Extension && !slices.Contains(c.ext[s.Name], f) {
			c.ext[s.Name] = append(c.ext[s.Name], f)
		}
		if !slices.Contains(typeKinds, s.Kind) {
			continue
		}
		full := s.Name
		if s.Receiver != "" {
			full = s.Receiver + "." + full
		}
		if s.Package != "" {
			full = s.Package + "." + full
		}
		arity := scipArity(s.Scip)
		var t *typ
		for _, o := range c.byFull[full] {
			if o.project == f.project && o.arity == arity {
				t = o
			}
		}
		if t == nil {
			t = &typ{name: s.Name, full: full, ns: s.Package, project: f.project, kind: s.Kind, arity: arity}
			c.types = append(c.types, t)
			c.byFull[full] = append(c.byFull[full], t)
		}
		t.parts = append(t.parts, part{f, i})
		f.types = append(f.types, t)
		f.bySym[i] = t
	}
}

// scipArity is the number of type parameters in a type's SCIP id, which ends
// in "Name`2#".
func scipArity(scip string) int {
	scip, _, _ = strings.Cut(scip[strings.LastIndexByte(scip, ' ')+1:], "[")
	scip = strings.TrimSuffix(scip, "#")
	if i := strings.LastIndexByte(scip, '#'); i >= 0 {
		scip = scip[i+1:]
	}
	_, n, ok := strings.Cut(scip, "`")
	if !ok {
		return 0
	}
	a, _ := strconv.Atoi(n)
	return a
}

func (c *code) addUsings(f *file) {
	for _, r := range f.facts.Refs {
		if r.Kind != syntax.RefImport {
			continue
		}
		target, _, _ := strings.Cut(strings.TrimPrefix(r.Imported, "global::"), "<")
		u := using{alias: r.Name, target: target, static: r.Static, nested: r.Nested}
		if r.Global {
			c.globals[f.project] = append(c.globals[f.project], u)
		} else {
			f.usings = append(f.usings, u)
		}
	}
}

// scopeIn is the scope of t's body in one of its files.
func (t *typ) scopeIn(f *file) scope { return scope{f: f, typ: t, ns: t.ns} }

// find returns the member's types that a dotted name written in s denotes, in
// C#'s order of lookup. Among types of one full name those of the asking
// file's project win (FR-017). arity -1 accepts any number of type parameters.
func (c *code) find(name string, arity int, s scope) []*typ {
	if rest, ok := strings.CutPrefix(name, "global::"); ok {
		return c.hit(rest, arity, s.f)
	}
	for t := s.typ; t != nil; t = t.outer {
		if got := c.hit(t.full+"."+name, arity, s.f); got != nil {
			return got
		}
	}
	if got := c.findUsed(name, arity, s.f, s.f.usings, true); got != nil && s.ns != "" {
		// Usings inside a namespace come before the enclosing namespaces, but
		// after the namespace itself.
		if own := c.hit(s.ns+"."+name, arity, s.f); own != nil {
			return own
		}
		return got
	}
	for ns := s.ns; ns != ""; {
		if got := c.hit(ns+"."+name, arity, s.f); got != nil {
			return got
		}
		i := strings.LastIndexByte(ns, '.')
		if i < 0 {
			break
		}
		ns = ns[:i]
	}
	if got := c.hit(name, arity, s.f); got != nil {
		return got
	}
	if got := c.findUsed(name, arity, s.f, s.f.usings, false); got != nil {
		return got
	}
	return c.findUsed(name, arity, s.f, c.globals[s.f.project], false)
}

// findUsed looks a name up through using directives, aliases first.
func (c *code) findUsed(name string, arity int, f *file, us []using, nested bool) []*typ {
	first, rest, dotted := strings.Cut(name, ".")
	for _, u := range us {
		if u.nested != nested || u.alias == "" || u.alias != first {
			continue
		}
		if dotted {
			return c.hit(u.target+"."+rest, arity, f)
		}
		return c.hit(u.target, -1, f)
	}
	for _, u := range us {
		if u.nested != nested || u.alias != "" {
			continue
		}
		if got := c.hit(u.target+"."+name, arity, f); got != nil {
			return got
		}
	}
	return nil
}

func (c *code) hit(full string, arity int, f *file) []*typ {
	var own, all []*typ
	for _, t := range c.byFull[full] {
		if arity >= 0 && t.arity != arity {
			continue
		}
		all = append(all, t)
		if t.project == f.project {
			own = append(own, t)
		}
	}
	if own != nil {
		return own
	}
	return all
}

// flatBases are t's bases by name alone: cheap, no tree is parsed.
func (c *code) flatBases(t *typ) []flatBase {
	if t.flatDone {
		return t.flat
	}
	t.flatDone = true
	for _, p := range t.parts {
		for _, r := range p.f.facts.Refs {
			if r.Kind != syntax.RefBase || r.FromSymbol != p.sym {
				continue
			}
			name := r.Name
			if r.Qualifier != "" {
				name = r.Qualifier + "." + name
			}
			s := scope{f: p.f, typ: t.outer, ns: t.ns}
			b := flatBase{name: name, f: p.f}
			for _, o := range c.find(name, -1, s) {
				if o != t {
					b.typs = append(b.typs, o)
				}
			}
			t.flat = append(t.flat, b)
		}
	}
	return t.flat
}

// derives reports whether t is o or derives from or implements it.
func (c *code) derives(t, o *typ) bool {
	seen := map[*typ]bool{}
	var up func(*typ) bool
	up = func(x *typ) bool {
		if x == o {
			return true
		}
		if seen[x] {
			return false
		}
		seen[x] = true
		for _, b := range c.flatBases(x) {
			if slices.ContainsFunc(b.typs, up) {
				return true
			}
		}
		return false
	}
	return up(t)
}

// source returns the file's text, nil when it cannot be read.
func (c *code) source(f *file) []byte {
	if f.src != nil {
		return f.src
	}
	src, err := c.in.Source(f.path)
	if err != nil {
		return nil
	}
	return src
}

// load parses the file and gives its types their declarations. A file that
// cannot be read or parsed has none: the parse stage already reported it.
func (c *code) load(f *file) *syntax.Node {
	if f.parsed {
		return f.tree
	}
	f.parsed = true
	src := c.source(f)
	f.src = nil
	if src == nil {
		return nil
	}
	tree, err := c.in.Parse(src)
	if err != nil {
		return nil
	}
	f.tree = tree
	f.extMembers = map[string][]*member{}
	c.declare(f, tree, "", nil)
	return tree
}

var typeDecls = map[string]bool{
	"class_declaration": true, "struct_declaration": true, "record_declaration": true,
	"record_struct_declaration": true, "interface_declaration": true, "enum_declaration": true,
}

// declare attaches the type declarations under n to their types.
func (c *code) declare(f *file, n *syntax.Node, ns string, outer *typ) {
	for _, ch := range n.Children {
		switch {
		case ch.Kind == "file_scoped_namespace_declaration":
			ns = join(ns, dotted(ch.Child("name")))
			c.declare(f, ch, ns, outer)
		case ch.Kind == "namespace_declaration":
			c.declare(f, ch.Child("body"), join(ns, dotted(ch.Child("name"))), outer)
		case typeDecls[ch.Kind]:
			full := join(ns, ch.Child("name").Str())
			if outer != nil {
				full = outer.full + "." + ch.Child("name").Str()
			}
			arity := 0
			if l := ch.Of("type_parameter_list"); l != nil {
				arity = len(l.Children)
			}
			for _, t := range c.byFull[full] {
				if t.project == f.project && t.arity == arity {
					t.decls = append(t.decls, decl{f, ch})
					c.addMembers(f, t, ch)
					c.declare(f, ch, ns, t)
				}
			}
		case ch.Kind == "declaration_list" || strings.HasPrefix(ch.Kind, "preproc_"):
			c.declare(f, ch, ns, outer)
		}
	}
}

func join(ns, name string) string {
	if ns == "" {
		return name
	}
	return ns + "." + name
}

func (c *code) addMembers(f *file, t *typ, n *syntax.Node) {
	if t.members == nil {
		t.members = map[string][]*member{}
	}
	add := func(kind, name string, node, outer, typeNode *syntax.Node) {
		m := &member{owner: t, f: f, kind: kind, name: name, node: node, outer: outer, typeNode: typeNode}
		t.members[name] = append(t.members[name], m)
		if m.extension() {
			f.extMembers[name] = append(f.extMembers[name], m)
		}
	}
	for _, p := range params(n.Of("parameter_list")) {
		add(mParam, p.name, p.node, p.node, p.typeNode)
	}
	var body func(*syntax.Node)
	body = func(list *syntax.Node) {
		if list == nil {
			return
		}
		for _, ch := range list.Children {
			switch ch.Kind {
			case "field_declaration":
				v := ch.Of("variable_declaration")
				if v == nil {
					continue
				}
				for _, d := range v.Children {
					if d.Kind == "variable_declarator" {
						add(mField, d.Child("name").Str(), d, ch, v.Child("type"))
					}
				}
			case "property_declaration":
				add(mProperty, ch.Child("name").Str(), ch, ch, ch.Child("type"))
			case "method_declaration":
				add(mMethod, ch.Child("name").Str(), ch, ch, ch.Child("returns"))
			case "indexer_declaration":
				add(mIndexer, indexerName, ch, ch, ch.Child("type"))
			case "constructor_declaration":
				add(mCtor, ".ctor", ch, ch, nil)
			default:
				if strings.HasPrefix(ch.Kind, "preproc_") {
					body(ch)
				}
			}
		}
	}
	body(n.Child("body"))
}

func (m *member) static() bool { return m.outer.HasModifier("static") }

// unmapped reports a member that [NotMapped] keeps out of the table.
func (m *member) unmapped() bool {
	for _, l := range m.outer.Children {
		if l.Kind != "attribute_list" {
			continue
		}
		for _, a := range l.Children {
			n := dotted(a.Child("name"))
			if n = n[strings.LastIndexAny(n, ".:")+1:]; n == "NotMapped" || n == "NotMappedAttribute" {
				return true
			}
		}
	}
	return false
}

func (m *member) extension() bool {
	if m.kind != mMethod || !m.static() {
		return false
	}
	ps := params(m.node.Child("parameters"))
	return len(ps) > 0 && ps[0].node.HasModifier("this")
}

// param is one parameter of a parameter list.
type param struct {
	name     string
	node     *syntax.Node // the parameter; the list itself for a `params` one
	typeNode *syntax.Node // nil when a lambda leaves it out
	variadic bool
}

func params(list *syntax.Node) []param {
	if list == nil {
		return nil
	}
	var out []param
	for _, p := range list.Children {
		if p.Kind == "parameter" {
			out = append(out, param{name: p.Child("name").Str(), node: p, typeNode: p.Child("type")})
		}
	}
	if n := list.Child("name"); n != nil { // `params T[] x` is written into the list
		out = append(out, param{name: n.Text, node: list, typeNode: list.Child("type"), variadic: true})
	}
	return out
}

// dotted renders a possibly qualified name without type arguments; "" when n
// is no name.
func dotted(n *syntax.Node) string {
	switch {
	case n == nil:
		return ""
	case n.Kind == "identifier":
		return strings.TrimPrefix(n.Text, "@")
	case n.Kind == "generic_name":
		return dotted(n.Of("identifier"))
	case n.Kind == "qualified_name":
		return join(dotted(n.Child("qualifier")), dotted(n.Child("name")))
	case n.Kind == "alias_qualified_name":
		return n.Child("alias").Str() + "::" + dotted(n.Child("name"))
	case n.Kind == "member_access_expression":
		if q := dotted(n.Child("expression")); q != "" {
			return q + "." + dotted(n.Child("name"))
		}
	}
	return ""
}

// typeArgs are the type arguments written on the last segment of a name.
func typeArgs(n *syntax.Node) []*syntax.Node {
	if n.Is("qualified_name", "alias_qualified_name", "member_access_expression") {
		n = n.Child("name")
	}
	if l := n.Of("type_argument_list"); n.Is("generic_name") && l != nil {
		return l.Children
	}
	return nil
}

// ref says what a type written in s is.
func (c *code) ref(n *syntax.Node, s scope) tref {
	switch {
	case n == nil:
		return tref{}
	case n.Is("nullable_type", "ref_type", "scoped_type"):
		if t := n.Child("type"); t != nil {
			return c.ref(t, s)
		}
		return c.ref(n.Last(), s)
	case n.Is("array_type"):
		return tref{name: "[]", args: []tref{c.ref(n.Child("type"), s)}}
	case n.Is("tuple_type"):
		r := tref{name: "()"}
		for _, e := range n.Children {
			a := c.ref(e.Child("type"), s)
			r.args = append(r.args, a)
			r.names = append(r.names, e.Child("name").Str())
		}
		return r
	case n.Is("predefined_type"):
		return tref{name: n.Text, full: n.Text}
	}
	full := dotted(n)
	if full == "" {
		return tref{}
	}
	if b, ok := s.binds[full]; ok {
		return b
	}
	r := tref{full: full, name: full[strings.LastIndexAny(full, ".:")+1:]}
	args := typeArgs(n)
	for _, a := range args {
		r.args = append(r.args, c.ref(a, s))
	}
	r.typs = c.find(full, len(args), s)
	return r
}

// typeParams binds the parameters declared by a type or method declaration n
// to themselves, open, with their constraints. of is the type, nil for a method.
func (c *code) typeParams(n *syntax.Node, s scope, of *typ, into map[string]tref) {
	list := n.Of("type_parameter_list")
	if list == nil {
		return
	}
	for _, p := range list.Children {
		name := p.Child("name").Str()
		into[name] = tref{name: name, full: name, param: name, paramOf: of}
	}
	s.binds = into
	for _, cl := range n.Children {
		if cl.Kind != "type_parameter_constraints_clause" {
			continue
		}
		name := cl.Of("identifier").Str()
		r, ok := into[name]
		if !ok {
			continue
		}
		for _, k := range cl.Children {
			if t := k.Child("type"); k.Kind == "type_parameter_constraint" && t != nil {
				r.bounds = append(r.bounds, c.ref(t, s))
			}
		}
		into[name] = r
	}
}

// loadType parses the files that declare t.
func (c *code) loadType(t *typ) {
	for _, p := range t.parts {
		c.load(p.f)
	}
}

// instance is t with its own type parameters open.
func (c *code) instance(t *typ) instance {
	c.loadType(t)
	in := instance{typ: t, binds: map[string]tref{}}
	for o := t; o != nil; o = o.outer {
		c.loadType(o)
		for _, d := range o.decls {
			c.typeParams(d.node, o.scopeIn(d.f), o, in.binds)
		}
	}
	return in
}

// bound is the instance a reference to a member type denotes: its parameters
// stand for the reference's arguments.
func (c *code) bound(r tref) (instance, bool) { return c.boundIn(r, instance{}) }

// boundIn is bound for a reference in the base list of an instance: if that is
// the object walked, so is this one, seen as one of its bases.
func (c *code) boundIn(r tref, from instance) (instance, bool) {
	if len(r.typs) == 0 {
		return instance{}, false
	}
	self := from.self
	in := c.instance(r.typs[0])
	in.self, in.named = self, from.named
	if len(in.typ.decls) == 0 {
		return in, true
	}
	if list := in.typ.decls[0].node.Of("type_parameter_list"); list != nil {
		for i, p := range list.Children {
			if i < len(r.args) {
				a := r.args[i]
				a.outside = !self
				if self {
					a.bind = max(a.bind, bindInherited)
					if o := in.names(a); o != nil && a.param == "" {
						a.bind = max(a.bind, bindUse, o.bind)
					}
				}
				in.binds[p.Child("name").Str()] = a
			}
		}
	}
	return in, true
}

// bases are the entries of in's base lists.
func (c *code) bases(in instance) []tref {
	var out []tref
	for _, d := range in.typ.decls {
		list := d.node.Of("base_list")
		if list == nil {
			continue
		}
		s := scope{f: d.f, typ: in.typ.outer, ns: in.typ.ns, binds: in.binds}
		for _, b := range list.Children {
			if b.Kind == "primary_constructor_base_type" {
				b = b.Child("type")
			}
			if b.Is("argument_list") {
				continue
			}
			r := c.ref(b, s)
			r.typs = slices.DeleteFunc(slices.Clone(r.typs), func(t *typ) bool { return t == in.typ })
			out = append(out, r)
		}
	}
	return out
}

// superclass is the class in derives from, when the member has it.
func (c *code) superclass(in instance) (instance, bool) {
	for _, b := range c.bases(in) {
		if i, ok := c.boundIn(b, in); ok && i.typ.kind != "interface" {
			return i, true
		}
	}
	return instance{}, false
}

// ancestry calls f for in and every type it derives from or implements,
// nearest first, until f returns false. Bases outside the member come as a
// reference without types.
func (c *code) ancestry(in instance, f func(instance, tref) bool) {
	seen := map[*typ]bool{in.typ: true}
	queue := []instance{in}
	if !f(in, tref{}) {
		return
	}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, b := range c.bases(next) {
			bi, ok := c.boundIn(b, next)
			if ok && seen[bi.typ] {
				continue
			}
			if !f(bi, b) {
				return
			}
			if ok {
				seen[bi.typ] = true
				queue = append(queue, bi)
			}
		}
	}
}

// member finds the member called name of in or its bases, and the instance
// that declares it. The first of several overloads is returned; nil for an
// instance of a type the member does not define.
func (c *code) member(in instance, name string) (*member, instance) {
	var got *member
	var owner instance
	if in.typ == nil {
		return nil, owner
	}
	c.ancestry(in, func(i instance, _ tref) bool {
		if i.typ == nil || len(i.typ.members[name]) == 0 {
			return true
		}
		got, owner = i.typ.members[name][0], i
		return false
	})
	return got, owner
}

// methods finds the methods called name of the nearest type that has some.
func (c *code) methods(in instance, name string) ([]*member, instance) {
	m, owner := c.member(in, name)
	if m == nil || m.kind != mMethod {
		return nil, instance{}
	}
	return owner.typ.members[name], owner
}

// memberScope is the scope of m's declaration in the instance that has it.
func (c *code) memberScope(m *member, in instance) scope {
	s := scope{f: m.f, typ: m.owner, ns: m.owner.ns, binds: in.binds}
	if m.kind == mMethod && m.node.Of("type_parameter_list") != nil {
		binds := make(map[string]tref, len(in.binds)+1)
		for k, v := range in.binds {
			binds[k] = v
		}
		c.typeParams(m.node, s, nil, binds)
		s.binds = binds
	}
	return s
}
