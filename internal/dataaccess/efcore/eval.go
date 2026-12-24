package efcore

import (
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

const (
	// maxMethodDepth bounds the project methods, each called by the one before,
	// that a query is followed through (FR-011), and maxMappingDepth those a
	// model builder is.
	maxMethodDepth  = 5
	maxMappingDepth = 8
	// maxSteps bounds the nodes evaluated in called methods for one function,
	// or for the mapping code of one context.
	maxSteps = 300_000
)

// walker walks one function body and evaluates it: what each name holds, and
// what the function does to the sets it reaches.
type walker struct {
	r    *reader
	s    scope     // for the names of types
	self *instance // the enclosing type; nil in top-level statements
	env  *env
	sink *sink
	// cond is what `?.` was applied to, for the member after it.
	cond *value
	// rets collects the values the body returns.
	rets *value
	// call is set while a project method is walked for its caller.
	call *methodCall
	// mapping is set while mapping code is read, and maybe while it is in a
	// branch that may not run.
	mapping *mapper
	maybe   bool
	// steps counts the nodes evaluated in called methods; the walkers of one
	// function share it.
	steps *int
	// baseCalls collects the members the function calls through `base`, when set.
	baseCalls *baseCalls
}

// methodCall is the call of a project method that is being looked into. What
// happens to the caller's sets is the caller's, through the method.
type methodCall struct {
	via   *member // the method the function called
	root  *sink   // the function's
	line  int
	stack []*member
	// builders are the entities whose builders the methods of the stack got,
	// nil for the model's.
	builders []*mapping
	// use is set while a repository function is walked for a use: its own
	// accesses count too. in are the classes of the objects walked so.
	use bool
	in  []*typ
}

func (w *walker) via() *member {
	if w.call == nil {
		return nil
	}
	return w.call.via
}

func (w *walker) block(cond bool, f func()) {
	old := w.env
	w.env = newEnv(old, cond)
	f()
	w.env = old
}

// branch is a block that runs only in some cases.
func (w *walker) branch(f func()) {
	old := w.maybe
	w.maybe = true
	w.block(true, f)
	w.maybe = old
}

// spent reports that the function's budget for called methods is used up.
func (w *walker) spent() bool {
	if w.steps == nil {
		w.steps = new(int)
	}
	if *w.steps < maxSteps {
		return false
	}
	if w.mapping != nil {
		w.mapping.renamed = true
	}
	return true
}

func (w *walker) all(ns []*syntax.Node) {
	for _, n := range ns {
		w.eval(n)
	}
}

func (w *walker) typeRef(n *syntax.Node) tref { return w.r.c.ref(n, w.s) }

// typed is a value of a written type; nil for `var` and types that hold
// nothing of interest.
func (w *walker) typed(n *syntax.Node) *value {
	if n == nil || n.Kind == "implicit_type" {
		return nil
	}
	return w.r.valueOf(w.typeRef(n))
}

// eval evaluates a statement or an expression.
func (w *walker) eval(n *syntax.Node) *value {
	if n == nil {
		return nil
	}
	if w.call != nil && w.steps != nil {
		*w.steps++
	}
	switch n.Kind {
	// Statements.
	case "block", "using_statement", "for_statement", "checked_statement", "fixed_statement", "lock_statement":
		w.block(n.Kind == "for_statement", func() { w.all(n.Children) })
	case "while_statement", "do_statement", "finally_clause":
		w.block(true, func() { w.all(n.Children) })
	case "catch_clause", "switch_section":
		w.branch(func() { w.all(n.Children) })
	case "if_statement":
		w.eval(n.Child("condition"))
		for _, c := range n.Children {
			if c.Field != "condition" {
				w.branch(func() { w.eval(c) })
			}
		}
	case "try_statement":
		w.block(false, func() { w.all(n.Children) })
	case "switch_statement":
		v := w.eval(n.Child("value"))
		for _, sec := range n.Child("body").Kids() {
			w.branch(func() {
				for _, c := range sec.Children {
					if isPattern(c) {
						w.bind(c, v)
					} else {
						w.eval(c)
					}
				}
			})
		}
	case "foreach_statement":
		w.foreach(n)
	case "return_statement":
		if v := w.eval(n.Last()); v != nil {
			w.rets = merge(w.rets, v)
		}
	case "variable_declaration":
		w.declaration(n)
	case "local_function_statement":
		w.localFunction(n)

	// Names.
	case "identifier":
		return w.name(n)
	case "generic_name", "qualified_name", "alias_qualified_name":
		return w.typeName(n)
	case "this":
		return w.this()
	case "base":
		return w.base()
	case "member_access_expression":
		return w.access(n)
	case "member_binding_expression":
		return w.member(w.cond, n.Child("name"), n)
	case "conditional_access_expression":
		old := w.cond
		w.cond = w.eval(n.Child("condition"))
		v := w.eval(n.Last())
		w.cond = old
		return v
	case "element_binding_expression":
		w.all(n.Children)
		return item(w.cond)
	case "element_access_expression":
		return w.element(n, func(*value) bool { return false })

	// Transparent and combining expressions.
	case "parenthesized_expression", "await_expression", "checked_expression", "ref_expression", "expression_statement",
		"arrow_expression_clause", "argument", "global_statement", "expression_element", "collection_element", "equals_value_clause":
		return w.eval(n.Last())
	case "postfix_unary_expression", "prefix_unary_expression":
		if n.Text == "++" || n.Text == "--" {
			w.write(n.Last(), nil)
			return nil
		}
		v := w.eval(n.Last())
		if n.Text == "!" && n.Kind == "postfix_unary_expression" {
			return v
		}
		return nil
	case "cast_expression":
		return w.mention(w.cast(w.eval(n.Child("value")), n.Child("type")), n)
	case "as_expression":
		return w.mention(w.cast(w.eval(n.Child("left")), n.Child("right")), n)
	case "conditional_expression":
		w.eval(n.Child("condition"))
		var a, b *value
		w.branch(func() { a = w.eval(n.Child("consequence")) })
		w.branch(func() { b = w.eval(n.Child("alternative")) })
		return either(a, b)
	case "binary_expression":
		l, r := w.eval(n.Child("left")), w.eval(n.Child("right"))
		switch {
		case n.Text == "==" || n.Text == "!=": // a set compared: with null
			stored(l)
			stored(r)
		case n.Text == "??":
			return either(l, r)
		case n.Text == "+" && l.is(kString) && r.is(kString):
			return text(l.str, r.str)
		}
		return nil
	case "is_pattern_expression":
		v := w.eval(n.Child("expression"))
		if n.Child("pattern").Is("constant_pattern", "negated_pattern") { // is null
			stored(v)
		}
		w.bind(n.Child("pattern"), v)
		return nil
	case "switch_expression":
		return w.switchExpression(n)
	case "assignment_expression":
		return w.assignment(n)
	case "invocation_expression":
		return w.mention(w.invocation(n), n)
	case "object_creation_expression", "implicit_object_creation_expression":
		return w.creation(n)
	case "anonymous_object_creation_expression":
		return w.anonymous(n)
	case "tuple_expression":
		return w.tuple(n)
	case "collection_expression", "array_creation_expression", "implicit_array_creation_expression", "initializer_expression":
		l := list(nil)
		w.items(l, n)
		return l
	case "with_expression":
		v := w.eval(n.Children[0])
		w.all(n.Of("with_initializer").Kids())
		return v.untracked()
	case "query_expression":
		return w.query(n)
	case "lambda_expression", "anonymous_method_expression":
		w.lambda(n, nil)
		return nil

	// Values.
	case "string_literal", "verbatim_string_literal", "raw_string_literal":
		return &value{kind: kString, str: n.Text}
	case "interpolated_string_expression":
		return w.interpolated(n)
	case "typeof_expression":
		r := w.typeRef(n.Child("type"))
		return &value{kind: kType, str: r.name, in: w.r.instanceOf(r)}

	case "implicit_type", "predefined_type", "array_type", "nullable_type", "attribute_list", "modifier":
	default:
		w.all(n.Children)
	}
	return nil
}

// element is what `a[key]` holds. set is asked first whether it takes care of
// the object, for one that is assigned to.
func (w *walker) element(n *syntax.Node, set func(*value) bool) *value {
	v := w.eval(n.Child("expression"))
	if v != nil && v.super && w.baseCalls != nil {
		w.callsBase(v.in, indexerName, nil, nil)
	}
	w.all(n.Child("subscript").Kids())
	if set(v) {
		return nil
	}
	if got, ok := w.useMember(v, indexerName, n, args(n.Child("subscript"))); ok {
		return got
	}
	return item(v)
}

// item is what an index or key gives.
func item(v *value) *value {
	switch {
	case v.is(kQuery):
		return v.elem.copy()
	case v.is(kEntryAll):
		return &value{kind: kEntryPart, row: v.row, ctxs: v.ctxs, sure: v.sure}
	}
	return nil
}

// this is the enclosing object. In a method called for its caller it is known
// by its type alone, as everywhere else.
func (w *walker) this() *value {
	if w.self == nil {
		return nil
	}
	if x := w.r.contextValue(w.self.typ); x != nil {
		return x
	}
	return w.r.object(*w.self)
}

// base is the enclosing object as its base class.
func (w *walker) base() *value {
	v := w.this().copy()
	if v == nil || w.s.typ == nil {
		return v
	}
	in := w.r.c.instance(w.s.typ)
	in.binds, in.self, in.named = w.s.binds, w.self.self, w.self.named
	v.super = true
	v.in, _ = w.r.c.superclass(in)
	return v
}

// name is what a simple name holds: a local, a member of an enclosing type or
// a type.
func (w *walker) name(n *syntax.Node) *value {
	name := strings.TrimPrefix(n.Text, "@")
	if v, ok := w.env.get(name); ok {
		return w.mention(v, n)
	}
	if v, ok := w.selfMember(name, n); ok {
		return v
	}
	return w.typeName(n)
}

// selfMember looks a name up in the enclosing types, innermost first.
func (w *walker) selfMember(name string, n *syntax.Node) (*value, bool) {
	if w.self == nil {
		return nil, false
	}
	for t := w.self; t != nil; {
		if v, ok := w.memberOf(w.enclosing(t), name, n); ok {
			return v, true
		}
		if t.typ.outer == nil {
			break
		}
		o := w.r.c.instance(t.typ.outer)
		t = &o
	}
	return nil, false
}

func (w *walker) enclosing(t *instance) *value {
	if x := w.r.contextValue(t.typ); x != nil {
		return x
	}
	v := w.r.object(*t)
	v.outer = t != w.self
	return v
}

func (w *walker) typeName(n *syntax.Node) *value {
	name := dotted(n)
	if name == "" {
		return nil
	}
	r := w.typeRef(n)
	if len(r.typs) == 0 {
		return nil
	}
	return &value{kind: kType, str: r.name, in: w.r.instanceOf(r)}
}

// access evaluates `a.B`.
func (w *walker) access(n *syntax.Node) *value {
	x := n.Child("expression")
	v := w.eval(x)
	if v == nil && !x.Is("this", "base") {
		if d := dotted(n); d != "" { // a type written with its namespace
			return w.typeName(n)
		}
		return nil
	}
	return w.member(v, n.Child("name"), n)
}

func (w *walker) member(v *value, name, n *syntax.Node) *value {
	m, _ := w.memberOf(v, dotted(name), n)
	return m
}

// mention is a value at a place that names it. A set known by its declared
// type only becomes an access here.
func (w *walker) mention(v *value, n *syntax.Node) *value {
	if !v.is(kQuery) || !v.typed {
		return v
	}
	return w.newSet(n, v.elem, w.r.contexts, false)
}

// newSet is a set mentioned at n: a new access.
func (w *walker) newSet(n *syntax.Node, elem *value, ctxs []*dbContext, sure bool) *value {
	a := access{line: n.Line, ctxs: ctxs, sure: sure}
	if n.Kind == "invocation_expression" {
		a.line = nameLine(n)
	} else if l := n.Child("name"); l != nil {
		a.line = l.Line
	}
	row := elem.copy()
	a.of(row)
	if row.is(kObject) && row.bind != bindNone {
		a.sure = false // the code names a type parameter
	}
	rec := w.sink.at(sinkKey{node: n, ent: a.ent}, a)
	if row.is(kObject) {
		row.tracked, row.from = true, []*access{rec}
	}
	return &value{kind: kQuery, isSet: true, recs: []*access{rec}, elem: row}
}

// memberOf is what `v.name` holds; ok is false when v has no such member.
func (w *walker) memberOf(v *value, name string, n *syntax.Node) (*value, bool) {
	if v == nil {
		return nil, false
	}
	if name == "Result" && v.kind != kParts {
		if m, _ := w.r.c.member(v.in, name); m == nil {
			return v, true // of a task
		}
	}
	switch v.kind {
	case kContext:
		if s, ctxs := setOf(v.ctxs, name); s != nil {
			elem := w.r.valueOf(s.of)
			if s.of.param != "" || s.of.outside {
				elem = &value{kind: kObject, generic: true}
			}
			return w.newSet(n, elem, ctxs, v.sure), true
		}
		return w.declared(v, name, n)
	case kObject, kType:
		if v.kind == kType && name == "Name" && v.str != "" {
			if m, _ := w.r.c.member(v.in, name); m == nil {
				return &value{kind: kString, str: v.str}, true
			}
		}
		return w.declared(v, name, n)
	case kParts:
		p, ok := v.parts[name]
		return p, ok
	case kEntry:
		switch name {
		case "Entity":
			return v.row, true
		case "CurrentValues":
			return &value{kind: kEntryAll, row: v.row, ctxs: v.ctxs, sure: v.sure}, true
		}
	case kQuery:
		switch {
		case v.dict && name == "Values":
			return list(v.elem), true
		case v.dict && name == "Value":
			return v.elem, true
		case name == "Local":
			return &value{kind: kQuery, recs: v.recs, elem: v.elem}, true
		}
	case kEntity:
		if name == "Metadata" {
			return v, true
		}
	}
	return nil, false
}

// setOf finds the set called name among the contexts, and those that have it.
func setOf(ctxs []*dbContext, name string) (*set, []*dbContext) {
	var got *set
	var with []*dbContext
	for _, x := range ctxs {
		if s := x.set(name); s != nil {
			if got == nil {
				got = s
			}
			with = append(with, x)
		}
	}
	return got, with
}

// declared is a member of a type of the member, by its declaration.
func (w *walker) declared(v *value, name string, n *syntax.Node) (*value, bool) {
	c := w.r.c
	m, in := c.member(v.in, name)
	if v.super && w.baseCalls != nil {
		w.callsBase(v.in, name, nil, nil)
	}
	if m == nil {
		if v.in.typ != nil && v.kind == kType {
			if t := c.byFull[v.in.typ.full+"."+name]; len(t) > 0 {
				return &value{kind: kType, str: name, in: c.instance(t[0])}, true
			}
		}
		return nil, false
	}
	if got, ok := w.useMember(v, name, n, nil); ok {
		return got, true
	}
	if v.was != nil {
		return w.memberOf(v.was, name, n)
	}
	switch m.kind {
	case mMethod, mCtor:
		return nil, m.kind == mMethod
	case mField, mProperty:
		if s := w.constant(m, in); s != nil {
			return s, true
		}
	}
	r := c.ref(m.typeNode, c.memberScope(m, in))
	if r.isSet() {
		if m.owner.kind == "interface" { // no context of the member implements it
			return nil, true
		}
		if q := w.exposedSet(m, in); q != nil && len(q.recs) == 1 {
			a := q.recs[0]
			return w.newSet(n, q.elem, a.ctxs, a.sure), true
		}
		return w.mention(w.r.valueOf(r), n), true
	}
	return w.r.valueOf(r), true
}

// getter is the expression or body a property, field or indexer gives its value by.
func (m *member) getter() *syntax.Node {
	switch m.kind {
	case mField:
		if l := m.node.Last(); l != m.node.Child("name") {
			return l
		}
	case mProperty, mIndexer:
		if v := m.node.Child("value"); v != nil {
			return v
		}
		for _, a := range m.node.Child("accessors").Kids() {
			if a.Text == "get" {
				return a.Child("body")
			}
		}
	}
	return nil
}

// setter is the body that sets a property or an indexer.
func (m *member) setter() *syntax.Node {
	for _, a := range m.node.Child("accessors").Kids() {
		if a.Text == "set" {
			return a.Child("body")
		}
	}
	return nil
}

// constant is the string a const, readonly or expression-bodied string member
// holds, when the source shows it.
func (w *walker) constant(m *member, in instance) *value {
	if m.typeNode.Str() != "string" || m.getter() == nil {
		return nil
	}
	if m.kind == mField && !m.outer.HasModifier("const") && !(m.static() && m.outer.HasModifier("readonly")) {
		return nil
	}
	if m.kind == mProperty && (m.node.Child("accessors") != nil || m.outer.HasModifier("virtual") || m.outer.HasModifier("abstract")) {
		return nil
	}
	if v := w.inside(m, in); v.is(kString) {
		return v
	}
	return nil
}

// exposedSet is the set that a property such as `=> _db.Orders` gives.
func (w *walker) exposedSet(m *member, in instance) *value {
	if m.kind != mProperty || m.getter() == nil {
		return nil
	}
	if v := w.inside(m, in); v.is(kQuery) && v.isSet {
		return v
	}
	return nil
}

// inside evaluates a member's getter where it is declared, for its value only.
func (w *walker) inside(m *member, in instance) *value {
	stack := w.stack()
	if len(stack) >= maxMethodDepth || contains(stack, m) || w.spent() {
		return nil
	}
	sub := &walker{steps: w.steps, r: w.r, s: w.r.c.memberScope(m, in), self: &in, env: newEnv(nil, false), sink: newSink(),
		call: &methodCall{via: m, root: newSink(), stack: append(stack[:len(stack):len(stack)], m)}}
	return merge(sub.eval(m.getter()), sub.rets)
}

func (w *walker) stack() []*member {
	if w.call == nil {
		return nil
	}
	return w.call.stack
}

func contains(ms []*member, m *member) bool {
	for _, x := range ms {
		if x == m {
			return true
		}
	}
	return false
}

func (w *walker) foreach(n *syntax.Node) {
	v := w.eval(n.Child("right"))
	var elem *value
	if v.is(kQuery) {
		w.runs(v)
		elem = v.elem.copy()
		if v.dict {
			elem = &value{kind: kParts, parts: map[string]*value{"Value": v.elem, "Key": nil}, order: []string{"Key", "Value"}}
		}
	}
	w.block(true, func() {
		if t := w.typed(n.Child("type")); elem == nil {
			elem = t
		}
		w.target(n.Child("left"), elem)
		if l := n.Child("left"); elem == nil && l.Is("identifier") {
			t := w.writtenType(n.Child("type"))
			if of := w.argType(n.Child("right")); t.name == "" && sequences[of.name] && len(of.args) == 1 {
				t = of.args[0]
			}
			w.env.declareAs(strings.TrimPrefix(l.Text, "@"), nil, t)
		}
		w.eval(n.Child("body"))
	})
}

// target declares the names of an identifier, a tuple pattern or a tuple of
// declarations.
func (w *walker) target(n *syntax.Node, v *value) {
	switch {
	case n == nil:
	case n.Kind == "identifier" || n.Kind == "implicit_parameter":
		w.env.declare(strings.TrimPrefix(n.Text, "@"), v)
	case n.Is("tuple_pattern", "parenthesized_variable_designation", "tuple_expression"):
		for i, c := range n.Children {
			var p *value
			if v.is(kParts) && i < len(v.order) {
				p = v.parts[v.order[i]]
			}
			w.target(c, p)
		}
	case n.Kind == "argument":
		w.target(n.Last(), v)
	case n.Is("declaration_expression", "declaration_pattern"):
		if v == nil {
			v = w.typed(n.Child("type"))
		}
		w.target(n.Child("name"), v)
	}
}

func (w *walker) declaration(n *syntax.Node) {
	typ := n.Child("type")
	for _, d := range n.Children {
		if d.Kind != "variable_declarator" {
			continue
		}
		var v *value
		name := d.Child("name")
		init := d.Last()
		if name == nil && len(d.Children) > 1 { // var (a, b) = x
			w.target(d.Children[0], w.eval(init))
			continue
		}
		switch {
		case init == name:
		case init.Is("lambda_expression", "anonymous_method_expression") && typ != nil && typ.Kind != "implicit_type":
			r := w.typeRef(typ)
			w.lambda(init, w.r.delegateParams(r))
			v = w.r.valueOf(r)
		default:
			v = w.eval(init)
		}
		if t := w.typed(typ); v == nil {
			v = t
		} else if k := w.keep(t, v); k != nil {
			v = k
		} else if t.is(kQuery) && v.is(kQuery) && v.elem == nil {
			v = v.copy()
			v.elem = t.elem
		}
		w.target(name, v)
		if v == nil && name.Is("identifier") {
			t := w.writtenType(typ)
			if t.name == "" && init != nil {
				t = w.argType(init)
			}
			w.env.declareAs(strings.TrimPrefix(name.Text, "@"), nil, t)
		}
	}
}

// writtenType is the type a declaration writes out; empty for `var` and none.
func (w *walker) writtenType(n *syntax.Node) tref {
	if n == nil || n.Kind == "implicit_type" {
		return tref{}
	}
	return w.typeRef(n)
}

func (w *walker) localFunction(n *syntax.Node) {
	s := w.s
	if n.Of("type_parameter_list") != nil {
		binds := map[string]tref{}
		for k, v := range s.binds {
			binds[k] = v
		}
		w.r.c.typeParams(n, s, nil, binds)
		s.binds = binds
	}
	ret := w.r.valueOf(w.r.c.ref(n.Child("type"), s))
	w.env.declare(n.Child("name").Str(), &value{kind: kFunc, result: ret})
	old, rets := w.s, w.rets
	w.s = s
	w.block(true, func() {
		w.declareParams(n.Child("parameters"), nil)
		w.eval(n.Child("body"))
	})
	w.s, w.rets = old, rets
}

// declareParams declares parameters with the given values, else by type.
func (w *walker) declareParams(l *syntax.Node, vals []*value) {
	for i, p := range params(l) {
		var v *value
		if i < len(vals) {
			v = vals[i]
		}
		if v == nil {
			v = w.typed(p.typeNode)
		}
		w.env.declareAs(p.name, v, w.writtenType(p.typeNode))
	}
}

// lambda walks a lambda with the values its parameters get and returns what it
// gives.
func (w *walker) lambda(n *syntax.Node, vals []*value) *value {
	rets := w.rets
	w.rets = nil
	var v *value
	w.block(true, func() {
		if p := n.Child("parameters"); p.Is("implicit_parameter", "identifier") {
			var first *value
			if len(vals) > 0 {
				first = vals[0]
			}
			w.env.declare(p.Text, first)
		} else {
			w.declareParams(p, vals)
		}
		body := n.Child("body")
		if body == nil {
			body = n.Last()
		}
		v = merge(w.eval(body), w.rets)
	})
	w.rets = rets
	return v
}

func isPattern(n *syntax.Node) bool {
	return strings.HasSuffix(n.Kind, "_pattern") || n.Is("discard")
}

// bind declares the names a pattern gives a value.
func (w *walker) bind(p *syntax.Node, v *value) {
	switch {
	case p == nil:
	case p.Is("declaration_pattern", "recursive_pattern"):
		if t := p.Child("type"); t != nil {
			v = w.cast(v, t)
		}
		w.target(p.Child("name"), v)
		for _, s := range p.Of("property_pattern_clause").Kids() {
			m, _ := w.memberOf(v, dotted(s.Of("identifier")), s)
			w.bind(s.Last(), m)
		}
	case p.Kind == "var_pattern":
		w.target(p.Last(), v)
	case p.Is("negated_pattern", "and_pattern", "or_pattern", "parenthesized_pattern"):
		for _, c := range p.Children {
			w.bind(c, v)
		}
	case p.Kind == "constant_pattern":
		// The grammar reads `x is null || f()` as x tested for `null || f()`.
		w.all(p.Children)
	}
}

// cast is v seen as a written type.
func (w *walker) cast(v *value, typ *syntax.Node) *value {
	t := w.typed(typ)
	k := w.keep(t, v)
	switch {
	case t == nil:
		return v
	case v == nil:
		return t
	case k != nil:
		return k
	case t.is(kObject) && v.is(kObject):
		if t.ent == v.ent || t.ent == nil || w.r.c.isBase(t.ent.typ, v.ent) {
			return v
		}
		t.tracked, t.from = v.tracked, v.from
		return t
	}
	return v
}

func (w *walker) switchExpression(n *syntax.Node) *value {
	if len(n.Children) == 0 {
		return nil
	}
	v := w.eval(n.Children[0])
	var out *value
	for k, arm := range n.Children[1:] {
		w.branch(func() {
			for i, c := range arm.Children {
				switch {
				case i == len(arm.Children)-1:
					if x := w.eval(c); k == 0 {
						out = x
					} else {
						out = either(out, x)
					}
				case isPattern(c):
					w.bind(c, v)
				default:
					w.eval(c)
				}
			}
		})
	}
	return out
}

func (w *walker) assignment(n *syntax.Node) *value {
	left := n.Child("left")
	if left.Kind == "tuple_expression" {
		v := w.eval(n.Child("right"))
		for i, a := range left.Children {
			var p *value
			if v.is(kParts) && i < len(v.order) {
				p = v.parts[v.order[i]]
			}
			w.assign(a.Last(), p, nil)
		}
		return nil
	}
	right := n.Child("right")
	own := w.ownMember(left)
	v := w.given(right)
	if right.Is("lambda_expression", "anonymous_method_expression") {
		if own {
			stored(v)
		}
		v = nil
	}
	switch {
	case n.Text == "??=":
		v = either(w.eval(left), v)
	case n.Text != "" && n.Text != "=" && left.Kind == "identifier": // +=
		if old, ok := w.env.get(strings.TrimPrefix(left.Text, "@")); ok {
			switch {
			case old.is(kString) && v.is(kString):
				v = text(old.str, v.str)
			case old.is(kString):
				v = &value{kind: kUnclear}
			default:
				v = old
			}
		}
	}
	if own {
		stored(v)
	}
	w.assign(left, v, right)
	return v
}

// ownMember reports a name of the object the code is in, no local's.
func (w *walker) ownMember(left *syntax.Node) bool {
	if left.Is("identifier") {
		_, local := w.env.get(strings.TrimPrefix(left.Text, "@"))
		return !local
	}
	return left.Is("member_access_expression") && left.Child("expression").Is("this", "base")
}

// given is what an expression holds, or what a lambda gives.
func (w *walker) given(n *syntax.Node) *value {
	if n.Is("lambda_expression", "anonymous_method_expression") {
		return w.lambda(n, nil)
	}
	return w.eval(n)
}

func (w *walker) assign(left *syntax.Node, v *value, right *syntax.Node) {
	if left.Is("declaration_expression", "tuple_pattern") {
		w.target(left, v)
		return
	}
	if left.Kind == "identifier" {
		name := strings.TrimPrefix(left.Text, "@")
		if old, ok := w.env.get(name); ok {
			if k := w.keep(old, v); k != nil {
				v = k
			}
		}
		if w.env.assign(name, v) {
			return
		}
	}
	if left.Is("element_access_expression") {
		w.overwrite(left, w.element(left, func(obj *value) bool { return w.setItem(obj, left, v) }))
		return
	}
	w.write(left, right)
}

// write is an assignment to a member of an object: of a loaded row, or of
// what Entry gives. right is the value's node, nil when it has none.
func (w *walker) write(left, right *syntax.Node) {
	for left.Is("postfix_unary_expression", "parenthesized_expression") {
		left = left.Last()
	}
	var obj *value
	name := ""
	switch {
	case left.Is("member_access_expression"):
		obj, name = w.eval(left.Child("expression")), dotted(left.Child("name"))
	case left.Is("member_binding_expression"):
		obj, name = w.cond, dotted(left.Child("name"))
	case left.Is("conditional_access_expression"):
		old := w.cond
		w.cond = w.eval(left.Child("condition"))
		w.write(left.Last(), right)
		w.cond = old
		return
	default:
		w.overwrite(left, w.eval(left))
		return
	}
	switch {
	case obj.is(kObject):
		if m, _ := w.r.c.member(obj.in, name); obj.tracked && (m == nil || !m.unmapped()) {
			w.changed(obj, left.Line, left, nil)
		}
	case obj.is(kEntry) && name == "State":
		if d := entryState(right); d != dirNone {
			w.rowWrite(obj, left, d)
		}
	case obj.is(kEntryPart) && name == "IsModified":
		switch right.Str() {
		case "true":
			w.rowWrite(obj, left, dirWrite)
		case "false":
		default:
			w.rowWrite(obj, left, dirReference)
		}
	case obj.is(kEntryPart) && name == "CurrentValue":
		w.rowWrite(obj, left, dirWrite)
	}
}

// overwrite is an assignment to a place that holds v.
func (w *walker) overwrite(left *syntax.Node, v *value) {
	if v.is(kEntryPart) {
		w.rowWrite(v, left, dirWrite)
	}
	stored(v) // a new set in a member is no use of the old one
}

// Directions of a write that names no set.
type dir int

const (
	dirNone dir = iota
	dirWrite
	dirReference
)

func entryState(n *syntax.Node) dir {
	for n.Is("parenthesized_expression") {
		n = n.Last()
	}
	if n.Is("member_access_expression") && strings.HasSuffix(dotted(n.Child("expression")), "EntityState") {
		switch dotted(n.Child("name")) {
		case "Modified", "Added", "Deleted":
			return dirWrite
		}
		return dirNone
	}
	return dirReference
}

// changed records that the function changes a loaded row.
func (w *walker) changed(row *value, line int, n *syntax.Node, via *member) {
	if row.generic {
		return // its set is already counted as one of an open type
	}
	a := access{line: line, via: via}
	a.of(row)
	a.named, a.row = a.named || row.arg != nil, row.arg
	for _, f := range row.from {
		a.ctxs = union(a.ctxs, f.ctxs)
	}
	a.write.set(via)
	w.record(n, a)
}

// record adds an access that names no set to the function: in a project method
// only when it changes the caller's rows.
func (w *walker) record(n *syntax.Node, a access) {
	s := w.sink
	if w.call != nil {
		s, a.line, a.via = w.call.root, w.call.line, w.call.via
		a.write = mark{on: a.write.on, via: a.via}
	}
	s.at(sinkKey{node: n, ent: a.ent, via: a.via}, a)
}

// rowWrite records an access through an entity object: an Entry, or a write
// on the context itself. Inside a project method the object is not the
// caller's query, so there is none.
func (w *walker) rowWrite(v *value, n *syntax.Node, d dir) {
	if w.call != nil && !w.call.use {
		return
	}
	a := access{line: n.Line, ctxs: v.ctxs}
	a.of(v.row)
	if d == dirWrite {
		a.write.set(nil)
	}
	w.sink.at(sinkKey{node: n, ent: a.ent, line: 1}, a)
}

func (w *walker) creation(n *syntax.Node) *value {
	var v *value
	if t := n.Child("type"); t != nil {
		v = w.typed(t)
	}
	vals := w.args(n, nil)
	if v == nil && w.mapping != nil {
		w.mapping.passed(vals)
	}
	init := n.Child("initializer")
	if v.is(kQuery) {
		v = v.copy()
		w.items(v, init)
		if len(vals) > 0 && vals[0].is(kQuery) { // new List<T>(items)
			w.runs(vals[0])
			v.elem = merge(vals[0].elem, v.elem)
		}
		return v
	}
	w.initializer(init)
	return v
}

// initializer evaluates the values of an object initializer.
func (w *walker) initializer(n *syntax.Node) {
	for _, c := range n.Kids() {
		if c.Kind != "assignment_expression" {
			w.eval(c)
			continue
		}
		if r := c.Child("right"); r.Is("initializer_expression") {
			w.initializer(r)
		} else {
			w.eval(r)
		}
	}
}

// items adds the elements written in n to a list.
func (w *walker) items(l *value, n *syntax.Node) {
	for _, c := range n.Kids() {
		switch {
		case c.Is("array_type", "array_rank_specifier"):
			if t := w.typed(c); t.is(kQuery) {
				l.elem = merge(l.elem, t.elem)
			}
		case c.Kind == "initializer_expression":
			w.items(l, c)
		case c.Kind == "assignment_expression":
			w.eval(c.Child("right"))
		case c.Kind == "collection_element" && c.Of("spread_element") != nil:
			if v := w.eval(c.Of("spread_element").Last()); v.is(kQuery) {
				w.runs(v)
				l.elem = merge(l.elem, v.elem)
			}
		default:
			l.elem = merge(l.elem, w.eval(c))
		}
	}
}

func (w *walker) anonymous(n *syntax.Node) *value {
	v := &value{kind: kParts, parts: map[string]*value{}}
	name := ""
	for _, c := range n.Children {
		if c.Field == "name" {
			name = c.Text
			continue
		}
		if name == "" {
			name = dotted(c)
			name = name[strings.LastIndexByte(name, '.')+1:]
		}
		v.parts[name] = w.eval(c)
		v.order = append(v.order, name)
		name = ""
	}
	return v
}

func (w *walker) tuple(n *syntax.Node) *value {
	v := &value{kind: kParts, parts: map[string]*value{}}
	for i, a := range n.Children {
		x := a.Last()
		p := w.eval(x)
		name := "Item" + string(rune('1'+i))
		v.parts[name] = p
		v.order = append(v.order, name)
		if l := a.Child("name"); l != nil && l != x {
			v.parts[l.Text] = p
		} else if d := dotted(x); d != "" {
			v.parts[d[strings.LastIndexByte(d, '.')+1:]] = p
		}
	}
	return v
}

func (w *walker) interpolated(n *syntax.Node) *value {
	out, known := text(), true
	add := func(s string) {
		out = text(out.str, s)
		known = known && out.is(kString)
	}
	for _, c := range n.Children {
		switch c.Kind {
		case "string_content", "escape_sequence":
			add(c.Text)
		case "interpolation":
			for _, x := range c.Children {
				switch x.Kind {
				case "interpolation_brace":
				case "interpolation_alignment_clause", "interpolation_format_clause":
					known = false
				default:
					if v := w.eval(x); v.is(kString) {
						add(v.str)
					} else {
						known = false
					}
				}
			}
		}
	}
	if !known {
		return nil
	}
	return out
}

// query evaluates `from x in xs ... select y`.
func (w *walker) query(n *syntax.Node) *value {
	q := &value{kind: kQuery}
	source := func(x *syntax.Node) *value {
		v := w.eval(x)
		if !v.is(kQuery) {
			return nil
		}
		w.reads(v)
		q.recs = union(q.recs, v.recs)
		return v.elem.copy()
	}
	w.block(true, func() {
		for _, c := range n.Children {
			switch c.Kind {
			case "from_clause":
				elem := source(c.Last())
				if elem == nil {
					elem = w.typed(c.Child("type"))
				}
				w.env.declare(c.Child("name").Str(), elem)
			case "join_clause":
				w.join(c, source)
			case "let_clause":
				v := w.eval(c.Last())
				w.env.declare(c.Of("identifier").Str(), v)
			case "select_clause":
				q.elem = w.eval(c.Last())
			case "group_clause":
				if len(c.Children) > 0 {
					q.elem = list(w.eval(c.Children[0]))
					w.all(c.Children[1:])
				}
			case "identifier": // into g
				w.env.declare(c.Text, q.elem)
			default:
				w.eval(c)
			}
		}
	})
	return q
}

// join reads `join [T] x in xs on a equals b [into g]`.
func (w *walker) join(c *syntax.Node, source func(*syntax.Node) *value) {
	kids := c.Children
	if len(kids) > 0 && kids[0].Field == "type" {
		kids = kids[1:]
	}
	if len(kids) < 2 {
		return
	}
	elem := source(kids[1])
	w.env.declare(kids[0].Text, elem)
	for _, k := range kids[2:] {
		if k.Kind == "join_into_clause" {
			w.env.declare(k.Last().Str(), list(elem))
		} else {
			w.eval(k)
		}
	}
}
