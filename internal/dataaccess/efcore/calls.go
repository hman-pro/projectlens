package efcore

import (
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// effect is what a known method does to the query it is called on.
type effect int

const (
	_        effect = iota
	keeps           // reads; the items stay the same rows
	projects        // reads; the items are something else
	single          // runs the query and gives one item
	lists           // runs it and gives a list
	keyed           // runs it and gives a dictionary
	scalar          // runs it and gives a value
	writes          // changes the table
	attaches        // makes its argument a loaded row
	raw             // starts from SQL text
	passes          // neither reads nor writes: the set as something else
)

// methodEffects are the methods of EF Core, LINQ and linq2db on a set or a
// query, without "Async" (research R6).
var methodEffects = func() map[string]effect {
	m := map[string]effect{}
	for e, names := range map[effect]string{
		keeps: `Where OrderBy OrderByDescending ThenBy ThenByDescending Order OrderDescending Skip SkipLast SkipWhile Take TakeLast TakeWhile
			Distinct DistinctBy Reverse Include ThenInclude AsNoTracking AsNoTrackingWithIdentityResolution AsTracking AsSplitQuery AsSingleQuery
			IgnoreQueryFilters IgnoreAutoIncludes TagWith TagWithCallSite DefaultIfEmpty Append Prepend
			Union UnionBy Concat Intersect IntersectBy Except ExceptBy AsAsyncEnumerable AsEnumerable`,
		projects: `Select SelectMany GroupBy Join GroupJoin LeftJoin RightJoin OfType Cast Zip Index Chunk`,
		single:   `First FirstOrDefault Single SingleOrDefault Last LastOrDefault ElementAt ElementAtOrDefault Find MinBy MaxBy`,
		lists:    `ToList ToArray ToHashSet`,
		keyed:    `ToDictionary ToLookup`,
		scalar:   `Count LongCount Any All Sum Average Min Max Contains Load SequenceEqual ForEach Aggregate AggregateBy CountBy`,
		writes: `Add AddRange Update UpdateRange Remove RemoveRange ExecuteUpdate ExecuteDelete
			Insert InsertOrUpdate InsertOrReplace InsertWithIdentity InsertWithInt32Identity InsertWithInt64Identity InsertWithOutput Delete DeleteWithOutput
			UpdateWithOutput Merge MergeInto MergeWithOutput BulkCopy BulkInsert BulkInsertOrUpdate BulkInsertOrUpdateOrDelete BulkUpdate
			BulkDelete BulkMerge BulkSynchronize BatchDelete BatchUpdate`,
		attaches: `Attach AttachRange`,
		raw:      `FromSql FromSqlRaw FromSqlInterpolated`,
		passes:   `AsQueryable ToLinqToDB ToLinqToDBTable Set Value Using UsingTarget UsingSource OnTargetKey On`,
	} {
		for _, n := range strings.Fields(names) {
			m[n] = e
		}
	}
	return m
}()

// contextWrites are the write methods of a context itself (FR-012), and of the
// bulk packages, which take a list.
var contextWrites = map[string]bool{
	"Add": true, "AddRange": true, "Update": true, "UpdateRange": true, "Remove": true, "RemoveRange": true,
	"Insert": true, "InsertOrReplace": true, "InsertWithIdentity": true, "Delete": true, "BulkCopy": true, "BulkInsert": true, "BulkInsertOrUpdate": true,
	"BulkInsertOrUpdateOrDelete": true, "BulkUpdate": true, "BulkDelete": true, "BulkMerge": true, "BulkSynchronize": true,
}

// services are the methods that resolve a service by its type argument.
var services = map[string]bool{
	"GetRequiredService": true, "GetService": true, "GetRequiredKeyedService": true, "GetKeyedService": true, "CreateInstance": true,
	"GetServiceOrCreateInstance": true, "Resolve": true,
}

func syncName(name string) string { return strings.TrimSuffix(name, "Async") }

// lambdaValues gives the values the parameters of the i-th argument get, when
// it is a lambda.
type lambdaValues func(i int) []*value

func (w *walker) args(n *syntax.Node, vals lambdaValues) []*value {
	return w.lambdas(n, w.plain(n), vals)
}

func argList(n *syntax.Node) []arg {
	list := n.Child("arguments")
	if list == nil {
		list = n.Of("argument_list")
	}
	return args(list)
}

// plain evaluates the arguments that are no lambdas, for which it leaves nil.
func (w *walker) plain(n *syntax.Node) []*value {
	list := argList(n)
	out := make([]*value, len(list))
	for i, a := range list {
		switch {
		case a.node.Is("lambda_expression", "anonymous_method_expression"):
		case a.mode == "out":
			w.target(a.node, nil)
		default:
			out[i] = w.eval(a.node)
		}
	}
	return out
}

// lambdas evaluates the others: what their parameters get can depend on the
// plain ones.
func (w *walker) lambdas(n *syntax.Node, out []*value, vals lambdaValues) []*value {
	for i, a := range argList(n) {
		if a.node.Is("lambda_expression", "anonymous_method_expression") {
			var in []*value
			if vals != nil {
				in = vals(i)
			}
			out[i] = w.lambda(a.node, in)
		}
	}
	return out
}

func each(vals ...*value) lambdaValues { return func(int) []*value { return vals } }

// invocation evaluates a call.
func (w *walker) invocation(n *syntax.Node) *value {
	fn := n.Child("function")
	switch {
	case fn.Is("member_access_expression"):
		return w.callOn(w.eval(fn.Child("expression")), fn.Child("name"), n)
	case fn.Is("member_binding_expression"):
		return w.callOn(w.cond, fn.Child("name"), n)
	case fn.Is("conditional_access_expression") && fn.Last().Is("member_binding_expression"): // a?.B()
		return w.callOn(w.eval(fn.Child("condition")), fn.Last().Child("name"), n)
	case !fn.Is("identifier", "generic_name"):
		v := w.eval(fn)
		w.args(n, nil)
		if v.is(kFunc) {
			return v.result
		}
		return nil
	}
	name := dotted(fn)
	if v, ok := w.env.get(name); ok {
		w.unresolved(w.args(n, nil))
		if v.is(kFunc) {
			return v.result
		}
		return nil
	}
	if name == "nameof" {
		if a := argNodes(n); len(a) == 1 {
			d := dotted(a[0])
			return &value{kind: kString, str: d[strings.LastIndexByte(d, '.')+1:]}
		}
	}
	for t := w.self; t != nil; {
		v := w.enclosing(t)
		if ms, _ := w.r.c.methods(*t, name); len(ms) > 0 {
			return w.callOn(v, fn, n)
		}
		if m, ok := w.memberOf(v, name, fn); ok && m.is(kFunc) {
			w.args(n, nil)
			return m.result
		}
		if v.is(kContext) && v.isEF(name) {
			return w.callOn(v, fn, n)
		}
		if t.typ.outer == nil {
			break
		}
		o := w.r.c.instance(t.typ.outer)
		t = &o
	}
	return w.unknownCall(nil, name, fn, n)
}

// isEF reports a method every context has.
func (v *value) isEF(name string) bool {
	switch s := syncName(name); s {
	case "Set", "Entry", "Attach", "AttachRange", "Find":
		return true
	default:
		return contextWrites[s]
	}
}

// callOn evaluates `v.name(...)`.
func (w *walker) callOn(v *value, nameNode, n *syntax.Node) *value {
	name := dotted(nameNode)
	switch name {
	case "ConfigureAwait", "GetAwaiter", "GetResult", "AsTask", "WaitAsync":
		w.args(n, nil)
		return v
	}
	switch {
	case v.is(kQuery):
		return w.queryCall(v, name, nameNode, n)
	case v.is(kContext):
		if r, ok := w.contextCall(v, name, nameNode, n); ok {
			return r
		}
	case v.is(kEntry), v.is(kEntryAll):
		return w.entryCall(v, name, nameNode, n)
	case v.is(kFactory):
		if s := syncName(name); s == "CreateDbContext" {
			w.args(n, nil)
			return v.result
		}
	case v.is(kModel), v.is(kEntity):
		return w.builderCall(v, name, nameNode, n)
	case v.is(kFunc) && name == "Invoke":
		w.args(n, nil)
		return v.result
	}
	if v != nil && v.in.typ != nil {
		if r, ok := w.methodOn(v, name, nameNode, n); ok {
			return r
		}
	}
	return w.unknownCall(v, name, nameNode, n)
}

// callArgs are the evaluated arguments of a call: without its lambdas, and all.
type callArgs struct{ plain, all []*value }

// methodOn calls a method the member defines on a type of its own: what it
// declares to return. Its body is read only for what it does to a loaded row
// it is called on, and for the model builder.
func (w *walker) methodOn(v *value, name string, nameNode, n *syntax.Node) (*value, bool) {
	return w.methodWith(v, name, nameNode, n, nil)
}

// methodWith is methodOn with the arguments already evaluated, when given.
func (w *walker) methodWith(v *value, name string, nameNode, n *syntax.Node, given *callArgs) (*value, bool) {
	c := w.r.c
	ms, in := c.methods(v.in, name)
	if len(ms) == 0 {
		if m, ok := w.memberOf(v, name, nameNode); ok && m.is(kFunc) {
			if given == nil {
				w.args(n, nil)
			}
			return m.result, true
		}
		return nil, false
	}
	var plain, vals []*value
	if given != nil {
		plain, vals = given.plain, slices.Clone(given.plain)
	} else {
		vals = w.plain(n)
		plain = slices.Clone(vals)
	}
	if v.super && w.baseCalls != nil {
		w.callsBase(v.in, name, argList(n), vals)
	}
	fit := w.overloads(ms, in, vals)
	m := fit[0]
	s := w.withTypeArgs(m, c.memberScope(m, in), nameNode)
	if given != nil {
		vals = given.all
	} else {
		vals = w.lambdas(n, vals, w.delegateArgs(m, s, n))
	}
	if w.mapping != nil {
		if holdsBuilder(vals) {
			if len(fit) > 1 {
				w.unresolved(vals)
				return nil, true
			}
			return w.enter(m, in, v, s, vals, n), true
		}
		w.mapping.renames(m)
	}
	if got, ok := w.useCall(v, name, nameNode, n, plain); ok {
		if got == nil {
			got = w.r.valueOf(c.ref(m.typeNode, s))
		}
		return got.tupled(c.ref(m.typeNode, s)), true
	}
	if v.was != nil {
		if got, ok := w.methodWith(v.was, name, nameNode, n, &callArgs{plain, vals}); ok {
			return got, true
		}
	}
	if v.is(kObject) && v.tracked && w.r.mutates(v.in, m) {
		via := m
		w.changed(v, nameNode.Line, n, via)
	}
	got := w.r.valueOf(c.ref(m.typeNode, s))
	for _, o := range fit[1:] {
		if !sameResult(got, w.r.valueOf(c.ref(o.typeNode, w.withTypeArgs(o, c.memberScope(o, in), nameNode)))) {
			return nil, true
		}
	}
	return got, true
}

// sameResult reports two results by type that hold the same.
func sameResult(a, b *value) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.kind == b.kind && a.ent == b.ent && a.generic == b.generic && a.isSet == b.isSet && a.dict == b.dict &&
		slices.Equal(a.ctxs, b.ctxs) && sameResult(a.elem, b.elem) && sameResult(a.result, b.result)
}

// overloads are the methods that a call with these arguments can mean: those
// that take as many and fit best by type. It is never empty.
func (w *walker) overloads(ms []*member, in instance, vals []*value) []*member {
	var out []*member
	best := -1
	for _, m := range ms {
		switch score := w.score(m, in, vals); {
		case score < 0 || score < best:
		case score == best:
			out = append(out, m)
		default:
			best, out = score, []*member{m}
		}
	}
	if len(out) == 0 {
		for _, m := range ms {
			if accepts(m, len(vals), 0) {
				out = append(out, m)
			}
		}
	}
	if len(out) == 0 {
		return ms[:1]
	}
	return out
}

// score says how well a method fits a call with these arguments, -1 when it
// does not.
func (w *walker) score(m *member, in instance, vals []*value) int {
	if !accepts(m, len(vals), 0) {
		return -1
	}
	score := 0
	s := w.r.c.memberScope(m, in)
	for i, p := range params(m.node.Child("parameters")) {
		if i >= len(vals) || p.variadic || p.typeNode == nil {
			break
		}
		f := w.r.fit(vals[i], w.r.c.ref(p.typeNode, s))
		if f < 0 {
			return -1
		}
		score += f
	}
	return score
}

// fit says how well an argument fits a parameter's type: -1 when it does not,
// 0 when nothing is known, more for the closer type.
func (r *reader) fit(v *value, t tref) int {
	if v == nil {
		return 0
	}
	open := t.param != "" || t.name == "object" || t.name == "dynamic"
	switch v.kind {
	case kModel, kEntity:
		if !open && !r.extends(v, t) {
			return -1
		}
		if v.kind == kEntity && !open && v.of != nil && len(t.args) == 1 {
			if e := r.valueOf(t.args[0]); e.is(kObject) && !e.generic && e.ent == v.of.ent {
				return 3
			}
		} else if v.kind == kModel && !open {
			return 3
		}
		return 1
	case kString, kUnclear:
		switch {
		case t.name == "string" || t.name == "String":
			return 3
		case open:
			return 1
		}
		return -1
	case kObject:
		if v.generic || open {
			return 1
		}
		x := r.valueOf(t)
		switch {
		case x == nil:
			return -1 // int, string
		case x.is(kObject) && x.ent == v.ent:
			return 3
		case x.is(kObject) && x.ent != nil && r.c.isBase(x.ent.typ, v.ent):
			return 2
		case x.is(kObject) && v.in.typ != nil && x.in.typ != nil:
			return -1
		}
		return 0
	case kQuery, kContext:
		if open {
			return 1
		}
		x := r.valueOf(t)
		if x == nil {
			return -1
		}
		if x.kind == v.kind && r.extends(v, t) {
			return 2
		}
	}
	return 0
}

// accepts reports whether m can be called with n arguments, the first skip
// parameters given otherwise.
func accepts(m *member, n, skip int) bool {
	ps := params(m.node.Child("parameters"))
	required := 0
	for i, p := range ps {
		if i < skip {
			continue
		}
		if p.variadic {
			return n >= required
		}
		if last := p.node.Last(); last == nil || last.Field != "" || last.Kind == "modifier" {
			required++
		}
	}
	return n >= required && n <= len(ps)-skip
}

// withTypeArgs binds the type arguments written at a call.
func (w *walker) withTypeArgs(m *member, s scope, nameNode *syntax.Node) scope {
	targs := typeArgs(nameNode)
	l := m.node.Of("type_parameter_list")
	if l == nil || len(targs) != len(l.Children) {
		return s
	}
	binds := make(map[string]tref, len(s.binds))
	for k, v := range s.binds {
		binds[k] = v
	}
	for i, p := range l.Children {
		binds[p.Child("name").Str()] = w.typeRef(targs[i])
	}
	s.binds = binds
	return s
}

// delegateArgs types the parameters of lambdas by the delegate type the method
// declares for them.
func (w *walker) delegateArgs(m *member, s scope, n *syntax.Node) lambdaValues {
	ps := params(m.node.Child("parameters"))
	if m.extension() && len(args(n.Child("arguments"))) < len(ps) {
		ps = ps[1:]
	}
	return func(i int) []*value {
		if i >= len(ps) {
			return nil
		}
		return w.r.delegateParams(w.r.c.ref(ps[i].typeNode, s))
	}
}

// delegateParams are the values a delegate type gives its parameters.
func (r *reader) delegateParams(t tref) []*value {
	if t.name == "Expression" && len(t.args) == 1 {
		t = t.args[0]
	}
	in := t.args
	if t.name == "Func" && len(in) > 0 {
		in = in[:len(in)-1]
	} else if t.name != "Action" {
		return nil
	}
	var out []*value
	for _, a := range in {
		out = append(out, r.valueOf(a))
	}
	return out
}

// unknownCall is a call of a method the reader cannot see: an extension method
// of the member, or a library's. A written type argument says what it gives.
func (w *walker) unknownCall(v *value, name string, nameNode, n *syntax.Node) *value {
	if v != nil {
		if m, in := w.extension(v, name, n); m != nil {
			s := w.withTypeArgs(m, w.r.c.memberScope(m, in), nameNode)
			w.args(n, w.delegateArgs(m, s, n))
			return w.r.valueOf(w.r.c.ref(m.typeNode, s))
		} else if in.typ != nil {
			w.args(n, nil)
			return nil
		}
	}
	// A list passed with a lambda (`Parallel.ForEach(rows, r => ...)`) gives
	// the lambda its items.
	vals := w.plain(n)
	vals = w.lambdas(n, vals, func(i int) []*value {
		if i > 0 && vals[0].is(kQuery) {
			return []*value{vals[0].elem.copy()}
		}
		return nil
	})
	w.unresolved(vals)
	if w.mapping != nil {
		if name == "SetTableName" || name == "SetSchema" {
			w.mapping.renamed = true
		}
		if v == nil { // an extension of the member on something unknown
			for _, f := range w.r.c.ext[name] {
				w.r.c.load(f)
				w.mapping.renames(f.extMembers[name]...)
			}
		}
	}
	targs := typeArgs(nameNode)
	if len(targs) != 1 {
		return nil
	}
	r := w.r.valueOf(w.typeRef(targs[0]))
	if r.is(kContext) && !services[name] || r.is(kQuery) && r.typed {
		return nil
	}
	return r
}

// unresolved handles values that go to code the reader does not see.
func (w *walker) unresolved(vals []*value) {
	if w.mapping != nil {
		w.mapping.passed(vals)
	}
}

// extension finds the member's extension method that v.name(...) calls.
func (w *walker) extension(v *value, name string, n *syntax.Node) (*member, instance) {
	c := w.r.c
	count := len(args(n.Child("arguments")))
	var got *member
	var owner instance
	for _, f := range c.ext[name] {
		c.load(f)
		for _, m := range f.extMembers[name] {
			if !accepts(m, count, 1) || got != nil && (got.f.project == w.s.f.project || f.project != w.s.f.project) {
				continue
			}
			in := c.instance(m.owner)
			if w.r.extends(v, c.ref(params(m.node.Child("parameters"))[0].typeNode, c.memberScope(m, in))) {
				got, owner = m, in
			}
		}
	}
	return got, owner
}

// extends reports whether an extension method for type r applies to v.
func (r *reader) extends(v *value, t tref) bool {
	if t.param != "" {
		return len(t.bounds) == 0 || r.extends(v, t.bounds[0])
	}
	switch v.kind {
	case kModel:
		return t.name == "ModelBuilder"
	case kEntity:
		if t.name != "EntityTypeBuilder" && t.name != "OwnedNavigationBuilder" || v.of == nil {
			return false
		}
		e := r.valueOf(tref{name: "List", args: t.args}).elem
		return !e.is(kObject) || e.generic || e.ent == v.of.ent || e.ent != nil && r.c.isBase(e.ent.typ, v.of.ent)
	}
	x := r.valueOf(t)
	switch {
	case x == nil:
		return false
	case v.kind == kQuery && x.kind == kQuery:
		a, b := v.elem, x.elem
		if !a.is(kObject) || !b.is(kObject) || b.generic || a.generic {
			return true
		}
		return a.ent == b.ent || a.ent != nil && b.ent != nil && b.ent.typ != nil && r.c.isBase(b.ent.typ, a.ent)
	case v.kind == kObject && x.kind == kObject:
		return x.ent == v.ent || v.ent != nil && x.ent != nil && x.ent.typ != nil && r.c.isBase(x.ent.typ, v.ent)
	}
	return v.kind == x.kind
}

// isBase reports whether e's class derives from t.
func (c *code) isBase(t *typ, e *entity) bool {
	return t != nil && e != nil && e.typ != nil && c.derives(e.typ, t)
}

// enter walks the body of a project method for its caller and returns what it
// gives.
func (w *walker) enter(m *member, in instance, recv *value, s scope, vals []*value, n *syntax.Node) *value {
	limit := maxMethodDepth
	if w.mapping != nil {
		limit = maxMappingDepth
	}
	stack := w.stack()
	if len(stack) >= limit || w.spent() {
		return nil
	}
	var of *mapping
	for _, x := range vals {
		if x.is(kEntity) {
			of = x.of
		}
	}
	for i, x := range stack { // in mapping code, once for each builder
		if x == m && (w.mapping == nil || w.call.builders[i] == of) {
			return nil
		}
	}
	call := &methodCall{via: m, root: w.sink, line: nameLine(n), stack: append(stack[:len(stack):len(stack)], m)}
	if w.call != nil {
		call.via, call.root, call.line = w.call.via, w.call.root, w.call.line
		call.builders = w.call.builders
	}
	call.builders = append(call.builders[:len(call.builders):len(call.builders)], of)
	self := in
	if recv != nil && recv.super && w.self != nil {
		self = *w.self
	} else if recv != nil && recv.in.typ != nil && w.r.c.derives(recv.in.typ, in.typ) {
		self = recv.in // a virtual call goes to the object's own class
	}
	sub := &walker{r: w.r, s: s, self: &self, env: newEnv(nil, false), sink: newSink(), call: call, mapping: w.mapping, maybe: w.maybe, steps: w.steps}
	sub.declareParams(m.node.Child("parameters"), vals)
	return merge(sub.eval(m.node.Child("body")), sub.rets)
}

// nameLine is the line of the method name of a call.
func nameLine(call *syntax.Node) int {
	if n := calleeName(call); n != nil {
		return n.Line
	}
	return call.Line
}

func (w *walker) reads(q *value) {
	for _, r := range q.recs {
		r.read.set(w.via())
	}
}

func (w *walker) runs(q *value) {
	for _, r := range q.recs {
		r.run.set(w.via())
	}
}

// queryCall evaluates a method called on a set, a query or a list.
func (w *walker) queryCall(q *value, name string, nameNode, n *syntax.Node) *value {
	base := syncName(name)
	if name == "AsAsyncEnumerable" {
		base = name
	}
	elem := q.elem
	out := &value{kind: kQuery, recs: q.recs, elem: elem, dict: false}
	e, known := methodEffects[base]
	if !known || len(q.recs) == 0 && (e == writes || e == attaches || e == raw) {
		return w.otherQueryCall(q, name, nameNode, n)
	}
	switch e {
	case keeps:
		w.reads(q)
		vals := []*value{elem.copy()}
		if base == "ThenInclude" {
			vals = nil
		}
		for _, a := range w.args(n, each(vals...)) {
			if a.is(kQuery) { // Union, Concat, ...
				w.reads(a)
				out.recs = union(out.recs, a.recs)
				out.elem = merge(out.elem, a.elem)
			}
		}
		switch base {
		case "AsNoTracking", "AsNoTrackingWithIdentityResolution":
			out.elem = elem.untracked()
		case "AsTracking":
			out.elem = elem.track(true)
		}
		return out
	case projects:
		w.reads(q)
		w.project(q, out, base, nameNode, n)
		return out
	case passes:
		w.args(n, each(elem.copy()))
		out.isSet = q.isSet
		return out
	case raw:
		for _, r := range q.recs {
			r.raw = true
		}
		w.args(n, nil)
		return out
	case single:
		w.runs(q)
		w.args(n, each(elem.copy()))
		return elem.copy()
	case lists:
		w.runs(q)
		w.args(n, each(elem.copy()))
		return list(elem)
	case keyed:
		w.runs(q)
		vals := w.args(n, each(elem.copy()))
		d := &value{kind: kQuery, elem: elem, dict: true}
		if len(vals) > 1 {
			if l := argNodes(n)[1]; l.Is("lambda_expression") {
				d.elem = vals[1]
			}
		}
		if base == "ToLookup" {
			d.elem = list(d.elem)
		}
		return d
	case scalar:
		w.runs(q)
		w.args(n, each(elem.copy()))
		return nil
	case attaches:
		vals := w.args(n, nil)
		for _, a := range vals {
			attach(a, q.recs)
		}
		if len(vals) > 0 && q.isSet {
			return &value{kind: kEntry, row: vals[0], ctxs: q.recs[0].ctxs}
		}
		return nil
	case writes:
		vals := w.args(n, each(elem.copy()))
		if strings.HasPrefix(base, "Insert") && len(vals) > 1 && vals[0].is(kQuery) && vals[0].isSet && len(vals[0].recs) > 0 { // linq2db: from q into a set
			w.runs(q)
			q = vals[0]
		}
		if o := q.elem; !q.isSet && o.is(kObject) && len(o.from) == 0 && !o.generic && o.ent != nil {
			// The query went on to the rows of a relation.
			w.runs(q)
			a := access{line: nameNode.Line, ent: o.ent}
			for _, r := range q.recs {
				a.ctxs = union(a.ctxs, r.ctxs)
			}
			a.write.set(w.via())
			w.record(nameNode, a)
			return nil
		}
		for _, r := range w.written(q, n) {
			r.write.set(w.via())
		}
		if len(vals) > 0 && q.isSet {
			return &value{kind: kEntry, row: vals[0], ctxs: q.recs[0].ctxs}
		}
	}
	return nil
}

// attach makes an entity object, or the items of a list, loaded rows.
func attach(v *value, from []*access) {
	switch {
	case v.is(kObject):
		v.tracked, v.from = true, union(v.from, from)
	case v.is(kQuery):
		attach(v.elem, from)
	}
}

// written is the set a write method changes: the one whose row the query
// selects, or the one an update names (FR-009).
func (w *walker) written(q *value, n *syntax.Node) []*access {
	if len(q.recs) < 2 {
		return q.recs
	}
	if q.elem.is(kObject) {
		return q.elem.from
	}
	for _, call := range find(n.Child("arguments"), "invocation_expression") {
		a := argNodes(call)
		if s := callName(call); s != "SetProperty" && s != "Set" || len(a) == 0 || !a[0].Is("lambda_expression") {
			continue
		}
		var row *value
		w.block(true, func() {
			if p := a[0].Child("parameters"); p.Is("implicit_parameter") {
				w.env.declare(p.Text, q.elem)
			} else if ps := params(p); len(ps) > 0 {
				w.env.declare(ps[0].name, q.elem)
			}
			row = w.eval(a[0].Child("body").Child("expression"))
		})
		if row.is(kObject) {
			return row.from
		}
	}
	return nil
}

// project works out the items of a query that selects something else.
func (w *walker) project(q, out *value, name string, nameNode, n *syntax.Node) {
	elem := q.elem
	switch name {
	case "Select":
		vals := w.args(n, each(elem.copy()))
		out.elem = nil
		if len(vals) > 0 {
			out.elem = vals[0]
		}
	case "SelectMany":
		var inner *value
		lambdas := func(i int) []*value {
			if i == 0 {
				return []*value{elem.copy()}
			}
			return []*value{elem.copy(), inner.copy()}
		}
		out.elem = nil
		for i, a := range argNodes(n) {
			var v *value
			if a.Is("lambda_expression") {
				v = w.lambda(a, lambdas(i))
			} else {
				v = w.eval(a)
			}
			if i == 0 && v.is(kQuery) {
				w.reads(v)
				out.recs = union(out.recs, v.recs)
				inner, out.elem = v.elem, v.elem
			} else if i > 0 {
				out.elem = v
			}
		}
	case "Join", "LeftJoin", "RightJoin", "GroupJoin":
		var inner *value
		out.elem = nil
		for i, a := range argNodes(n) {
			switch {
			case i == 0:
				if v := w.eval(a); v.is(kQuery) {
					w.reads(v)
					out.recs = union(out.recs, v.recs)
					inner = v.elem
				}
			case !a.Is("lambda_expression"):
				w.eval(a)
			case i == 1:
				w.lambda(a, []*value{elem.copy()})
			case i == 2:
				w.lambda(a, []*value{inner.copy()})
			default:
				second := inner.copy()
				if name == "GroupJoin" {
					second = list(inner)
				}
				out.elem = w.lambda(a, []*value{elem.copy(), second})
			}
		}
	case "GroupBy":
		w.args(n, each(elem.copy()))
		out.elem = list(elem)
	case "OfType", "Cast":
		w.args(n, nil)
		if t := typeArgs(nameNode); len(t) == 1 {
			out.elem = w.cast(elem, t[0])
		}
	default:
		w.args(n, each(elem.copy()))
		out.elem = nil
	}
}

// otherQueryCall is a method on neither list: one of the project, whose body
// says what it does (FR-011), a list's own, or one the reader does not know.
func (w *walker) otherQueryCall(q *value, name string, nameNode, n *syntax.Node) *value {
	if m, in := w.extension(q, name, n); m != nil {
		s := w.withTypeArgs(m, w.r.c.memberScope(m, in), nameNode)
		vals := w.args(n, w.delegateArgs(m, s, n))
		got := w.enter(m, in, nil, s, append([]*value{q}, vals...), n)
		if got == nil {
			got = w.r.valueOf(w.r.c.ref(m.typeNode, s))
			if got.is(kQuery) && len(got.recs) == 0 && len(q.recs) > 0 && queryType(w.r.c.ref(m.typeNode, s)) {
				got = &value{kind: kQuery, recs: q.recs}
			}
		}
		return got
	}
	elem := q.elem
	if name == "Into" { // linq2db: what follows writes the set it names
		if vals := w.args(n, nil); len(vals) > 0 && vals[0].is(kQuery) && vals[0].isSet && len(vals[0].recs) > 0 {
			w.runs(q)
			return vals[0]
		}
		return nil
	}
	if len(q.recs) == 0 {
		switch name {
		case "TryGetValue":
			for _, a := range args(n.Child("arguments")) {
				if a.mode == "out" {
					w.assignOut(a.node, elem.copy())
				} else {
					w.eval(a.node)
				}
			}
			return nil
		case "Add", "AddRange", "Insert", "Push", "Enqueue", "TryAdd":
			for _, a := range w.args(n, nil) {
				if a.is(kQuery) && name == "AddRange" {
					a = a.elem
				}
				if a.is(kObject) || a.is(kParts) {
					q.elem = merge(q.elem, a)
				}
			}
			return nil
		case "Find", "Pop", "Dequeue", "Peek", "GetValueOrDefault":
			w.args(n, each(elem.copy()))
			return elem.copy()
		}
	}
	w.unresolved(w.args(n, each(elem.copy())))
	return &value{kind: kQuery, recs: q.recs}
}

func (w *walker) assignOut(n *syntax.Node, v *value) {
	if n.Kind == "identifier" {
		w.env.assign(n.Text, v)
		return
	}
	w.target(n, v)
}

// queryType reports a type a query goes on through.
func queryType(r tref) bool {
	if r.name == "Task" && len(r.args) == 1 {
		return false
	}
	return strings.HasSuffix(r.name, "Queryable") || r.name == "DbSet" || r.name == "IIncludableQueryable" || r.name == "IAsyncEnumerable"
}

// contextCall evaluates a method of EF Core on a context; ok is false for any
// other.
func (w *walker) contextCall(v *value, name string, nameNode, n *syntax.Node) (*value, bool) {
	base := syncName(name)
	targs := typeArgs(nameNode)
	switch {
	case (base == "Set" || base == "GetTable") && len(targs) == 1:
		r := w.typeRef(targs[0])
		elem := w.r.valueOf(r)
		if a := argNodes(n); len(a) == 1 && a[0].Kind == "string_literal" { // a shared-type entity
			elem = &value{kind: kObject, ent: w.r.named(entityName(a[0].Text))}
		}
		if r.outside || elem == nil {
			elem = &value{kind: kObject, generic: r.param != "" || r.outside}
		}
		elem = boundBy(elem, r)
		w.args(n, nil)
		return w.newSet(nameNode, elem, v.ctxs, v.sure), true
	case base == "Find" && len(targs) == 1:
		w.args(n, nil)
		q := w.newSet(nameNode, w.typed(targs[0]), v.ctxs, v.sure)
		w.runs(q)
		return q.elem, true
	case base == "Entry":
		vals := w.args(n, nil)
		if len(vals) == 0 {
			return nil, true
		}
		return &value{kind: kEntry, row: vals[0], ctxs: v.ctxs}, true
	case base == "Attach" || base == "AttachRange":
		if ms, _ := w.r.c.methods(v.in, name); len(ms) > 0 {
			return nil, false
		}
		vals := w.args(n, nil)
		for _, a := range vals {
			rec := &access{line: nameNode.Line, ctxs: v.ctxs}
			row := a
			if a.is(kQuery) {
				w.runs(a)
				row = a.elem
			}
			if row.is(kObject) {
				rec.of(row)
			}
			if w.call == nil || w.call.use {
				rec = w.sink.at(sinkKey{node: nameNode, ent: rec.ent, line: 2}, *rec)
			}
			attach(a, []*access{rec})
		}
		if len(vals) == 1 {
			return &value{kind: kEntry, row: vals[0], ctxs: v.ctxs}, true
		}
		return nil, true
	case contextWrites[base]:
		if ms, _ := w.r.c.methods(v.in, name); len(ms) > 0 {
			return nil, false
		}
		vals := w.args(n, nil)
		if strings.HasPrefix(base, "Bulk") { // options and lists: the list counts
			for _, a := range vals {
				if a.is(kQuery) {
					vals = []*value{a}
				}
			}
		}
		for _, a := range vals {
			row := a
			if a.is(kQuery) {
				w.runs(a)
				row = a.elem
			}
			if len(targs) == 1 && !row.is(kObject) {
				row = w.typed(targs[0])
			}
			w.rowWrite(&value{kind: kEntry, row: row, ctxs: v.ctxs}, nameNode, dirWrite)
		}
		if len(vals) == 1 {
			return &value{kind: kEntry, row: vals[0], ctxs: v.ctxs}, true
		}
		return nil, true
	}
	return nil, false
}

// entryCall evaluates a method on what Entry gives.
func (w *walker) entryCall(v *value, name string, nameNode, n *syntax.Node) *value {
	w.args(n, each(v.row.copy()))
	switch {
	case v.kind == kEntryAll && name == "SetValues":
		w.rowWrite(v, nameNode, dirWrite)
	case v.kind == kEntry && (name == "Property" || name == "Member" || name == "ComplexProperty"):
		return &value{kind: kEntryPart, row: v.row, ctxs: v.ctxs, sure: v.sure}
	}
	return nil
}
