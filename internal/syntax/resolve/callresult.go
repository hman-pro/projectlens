package resolve

import (
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// Call results (spec 011 FR-005, research R6): a call whose reference has
// candidates the member's code settles is the union of every return of
// every candidate, each evaluated with its parameters bound to the call's
// arguments. A call with no such candidate is a leaf marked as a call.

// frame binds the parameters of symbol sym of file file, by name, to a
// call's argument values for one call-result evaluation.
type frame struct {
	file, sym int
	params    map[string]result
}

// frameKey identifies a frame: the candidate and its bound arguments
// rendered (resultKey), so equal bindings share memoised results.
type frameKey struct {
	cand *entry
	args string
	hops int
}

// candKey is the cycle key of a call-result candidate: a candidate
// reached again while it is evaluated (recursion) makes the set open.
type candKey struct{ cand *entry }

// targetsKey names a call reference (file, index in Refs) and the shape
// of the call expression it is evaluated for; its targets do not depend on
// the frame it is evaluated in.
type targetsKey struct {
	file, ref int
	bare, new bool
}

// targetsOf is a call reference's callTargets answer.
type targetsOf struct {
	ts []target
	d  dispatch
}

// target is a function or method a call may run; offset is the number of
// leading parameters the call binds implicitly (Python self or cls, the
// `this` parameter of a C# extension method called on its receiver).
type target struct {
	e      *entry
	offset int
}

// dispatch is how a call reference's targets are known.
type dispatch int

const (
	dispLeaf dispatch = iota // no candidate the member's code settles: a leaf
	dispOpen                 // a body the index does not see may run
	dispOK                   // the targets are every body the call may run
)

// buildCalls indexes what call results need: the calls of each scope, the
// returns of each symbol and each symbol's index.
func (v *ValueIndex) buildCalls() {
	files := v.r.files
	v.scopeCalls = make([]map[int][]int, len(files))
	v.scopeNews = make([]map[int][]int, len(files))
	v.returns = map[*parser.Symbol][]syntax.Return{}
	v.symIndex = map[*parser.Symbol]int{}
	v.typeKinds = map[classKey]string{}
	for fi := range files {
		f := &files[fi]
		for si := range f.Symbols {
			if s := &f.Symbols[si]; typeKinds[s.Kind] {
				v.typeKinds[typeKey(f.Language, s)] = s.Kind
			}
		}
		v.scopeCalls[fi] = map[int][]int{}
		for ci, c := range f.Calls {
			v.scopeCalls[fi][c.FromSymbol] = append(v.scopeCalls[fi][c.FromSymbol], ci)
		}
		v.scopeNews[fi] = map[int][]int{}
		for ci, c := range f.Constructions {
			v.scopeNews[fi][c.FromSymbol] = append(v.scopeNews[fi][c.FromSymbol], ci)
		}
		for si := range f.Symbols {
			v.symIndex[&f.Symbols[si]] = si
		}
		for _, ret := range f.Returns {
			if ret.FromSymbol >= 0 && ret.FromSymbol < len(f.Symbols) {
				s := &f.Symbols[ret.FromSymbol]
				v.returns[s] = append(v.returns[s], ret)
			}
		}
	}
}

// callResult is the value of call e at s that is no
// `.format`/`string.Format`: the union over the references of the call
// facts e is (same scope, same expression), each a leaf, open, or the union
// of its targets' returns. A call with no reference is a leaf marked as a
// call.
func (ev *evaluator) callResult(s at, e syntax.Expr) result {
	v := ev.v
	f := &v.r.files[s.file]
	seen := map[int]bool{}
	var rs []result
	leaves := true
	for _, ci := range v.scopeCalls[s.file][s.sym] {
		c := f.Calls[ci]
		if !exprMatches(e, c.Expr) {
			continue
		}
		for _, cr := range sameQualifier(v.callRefs(s.file, c), c.Expr, f.Language) {
			if seen[cr.ref] {
				continue
			}
			seen[cr.ref] = true
			r, leaf := ev.refResult(s, e, cr)
			leaves = leaves && leaf
			rs = append(rs, r)
		}
	}
	if leaves {
		return leafResult(e, true)
	}
	r := union(rs).withForm(formCallResult, e.Text)
	r.foreign = true
	return r
}

// sameQualifier keeps the references whose qualifier is call e's receiver
// as the extractors write it, so `self.url()` and `url()` on one line stay
// apart; when none is (a receiver written another way), it keeps them all.
func sameQualifier(crs []callRef, e syntax.Expr, lang string) []callRef {
	q, ok := qualifierOf(e.Recv, lang)
	if !ok || len(crs) < 2 {
		return crs
	}
	var out []callRef
	for _, cr := range crs {
		if cr.qual == q {
			out = append(out, cr)
		}
	}
	if len(out) == 0 {
		return crs
	}
	return out
}

// qualifierOf renders receiver r as a Reference.Qualifier: "" for none, a
// dotted name chain, "super()"; Python `cls` is "self". ok is false for
// any other receiver.
func qualifierOf(r *syntax.Expr, lang string) (string, bool) {
	if r == nil {
		return "", true
	}
	switch r.Kind {
	case syntax.ExprName:
		if lang == "python" && r.Text == "cls" {
			return "self", true
		}
		return r.Text, true
	case syntax.ExprAttr:
		if r.Recv == nil {
			return "", false
		}
		q, ok := qualifierOf(r.Recv, lang)
		if !ok || q == "" {
			return "", false
		}
		return q + "." + r.Text, true
	case syntax.ExprCall:
		if lang == "python" && r.Text == "super" && r.Recv == nil {
			return "super()", true
		}
	}
	return "", false
}

// exprMatches reports whether e, an expression as recorded inside another
// one, is the call fact expression c: equal down to where e was cut off
// (ExprOther matches any expression).
func exprMatches(e, c syntax.Expr) bool {
	if e.Kind == syntax.ExprOther {
		return true
	}
	if e.Kind != c.Kind || e.Text != c.Text || e.New != c.New || len(e.Args) != len(c.Args) || (e.Recv == nil) != (c.Recv == nil) {
		return false
	}
	if e.Recv != nil && !exprMatches(*e.Recv, *c.Recv) {
		return false
	}
	for i := range e.Args {
		if e.Args[i].Key != c.Args[i].Key || !exprMatches(e.Args[i], c.Args[i]) {
			return false
		}
	}
	return true
}

// refResult evaluates call e at s through reference cr: leaf reports that
// the reference settles no candidate.
func (ev *evaluator) refResult(s at, e syntax.Expr, cr callRef) (r result, leaf bool) {
	tk := targetsKey{cr.c.file, cr.ref, e.Recv == nil, e.New}
	got, ok := ev.targets[tk]
	if !ok {
		got.ts, got.d = ev.callTargets(s, e, cr)
		ev.targets[tk] = got
	}
	ts, d := got.ts, got.d
	switch d {
	case dispLeaf:
		return leafResult(e, true), true
	case dispOpen:
		return openResult(ReasonUnknownBinding), false
	}
	rs := make([]result, 0, len(ts))
	for _, t := range ts {
		rs = append(rs, ev.candidate(s, e, t))
	}
	return union(rs), false
}

// callTargets returns the bodies call e at s may run through reference cr.
//   - A typed receiver (spec 005): the receiver's project types, dispatched
//     (their methods, nearest first, and every override in a subtype).
//   - self/this, or a C# bare name: the enclosing type, dispatched; a C#
//     name the enclosing function binds (a local function, a delegate) is
//     a leaf.
//   - base/super(): the bases' methods, not dispatched.
//   - A Python bare name: the functions the file, module or an import step
//     found; a local name is a leaf, and one the module rebinds is open.
//   - A qualifier naming a type: its methods (static); naming an imported
//     module or a namespace: its functions.
//
// Anything else (a receiver of unknown type, a project-wide name match, a
// constructor) settles no candidate: a leaf.
func (ev *evaluator) callTargets(s at, e syntax.Expr, cr callRef) ([]target, dispatch) {
	v, b := ev.v, ev.v.b
	ref := v.r.files[cr.c.file].Refs[cr.ref]
	n, q := ref.Name, ref.Qualifier
	py := cr.c.lang == "python"
	if ref.IsConstructor || e.New {
		// An object, not a returned value, unless every candidate is a
		// Python factory function.
		if e.New || len(cr.cands) == 0 {
			return nil, dispLeaf
		}
		for _, c := range cr.cands {
			if c.sym.Kind != "func" {
				return nil, dispLeaf
			}
		}
	}
	if cr.outcome != outByName {
		starts, ok := ev.receiverTypes(cr.c, ref)
		if !ok {
			return nil, dispLeaf
		}
		return ev.dispatch(starts, n, true, false)
	}
	bare := e.Recv == nil
	if !bare && q == "" {
		return nil, dispLeaf // a computed receiver: `f().m()`
	}
	switch {
	case !py && bare, q == "this", py && q == "self":
		if bare && ev.localName(s, n) {
			return nil, dispLeaf
		}
		k, ok := b.owner(s.file, s.sym)
		if !ok {
			return nil, dispLeaf
		}
		return ev.dispatch([]classKey{k}, n, true, false)
	case q == "base", q == "super()":
		k, ok := b.owner(s.file, s.sym)
		if !ok {
			return nil, dispLeaf
		}
		if ev.crossBinds(k, n) {
			return nil, dispOpen
		}
		ts, d := ev.dispatch(v.r.bases[k], n, false, py && len(v.unresolvedBases[k]) > 0)
		return ts, d
	case py && bare:
		if ev.localName(s, n) {
			return nil, dispLeaf
		}
		if !trustedStep(cr.step) {
			return nil, dispLeaf
		}
		if ev.moduleRebinds(s.file, n) {
			return nil, dispOpen
		}
		return ev.functions(cr.cands, false)
	}
	// A qualified call: the qualifier's first name must not be a local.
	first, _, _ := strings.Cut(q, ".")
	if first == "this" || first == "self" || ev.localName(s, first) {
		return nil, dispLeaf
	}
	if _, bound := v.r.boundPaths(cr.c, q); bound {
		if !trustedStep(cr.step) {
			return nil, dispLeaf
		}
		return ev.functions(cr.cands, true)
	}
	tname, prefix := splitLast(q)
	if types, step := v.r.steps(cr.c, tname, filter{kinds: qualifierTypeKinds, where: pathSuffix(prefix)}, false); len(types) > 0 {
		if !trustedStep(step) {
			return nil, dispLeaf
		}
		var starts []classKey
		for _, t := range types {
			starts = appendKey(starts, typeKey(t.lang, t.sym))
		}
		ts, d := ev.dispatch(starts, n, false, false)
		for i := range ts {
			ts[i].offset = ev.offset(ts[i].e, false)
		}
		return ts, d
	}
	if g := (filter{kinds: callableKinds, where: pathSuffix(q)}); len(cr.cands) > 0 && trustedStep(cr.step) {
		for _, c := range cr.cands {
			if !g.ok(c) {
				return nil, dispLeaf // a variable's member, matched by name
			}
		}
		return ev.functions(cr.cands, true)
	}
	return nil, dispLeaf
}

// trustedStep reports whether a candidate set found by step is the call's:
// the project-wide step only matches a name the caller cannot see.
func trustedStep(step string) bool {
	return step == StepClass || step == StepFile || step == StepModule || step == StepImport
}

// functions returns candidates found by name (functions, or methods through
// a type path) as targets; byType says the call names their type or module.
func (ev *evaluator) functions(cands []*entry, byType bool) ([]target, dispatch) {
	if len(cands) == 0 {
		return nil, dispLeaf
	}
	ts := make([]target, 0, len(cands))
	for _, c := range cands {
		if !ev.hasBody(c) {
			return nil, dispOpen
		}
		ts = append(ts, target{e: c, offset: ev.offset(c, !byType)})
	}
	return ts, dispOK
}

// localName reports whether n is bound in the function at s or a function
// enclosing it (Python), so a call of n runs whatever value it holds.
func (ev *evaluator) localName(s at, n string) bool {
	v, b := ev.v, ev.v.b
	if s.sym >= 0 && (b.isLocalIn(s.file, s.sym, n, s.init) || v.written[s.file][s.sym][n]) {
		return true
	}
	if v.r.files[s.file].Language != "python" {
		return false
	}
	return v.escaped[s.file][n] || ev.enclosingBinds(s, n)
}

// moduleRebinds reports whether file fi's module level binds n other than
// by a def (an assignment, a declaration, a write, a `global n`) or any
// module of the member sets it from outside (`m.n = v`).
func (ev *evaluator) moduleRebinds(fi int, n string) bool {
	v, b := ev.v, ev.v.b
	return b.assigned(fi, -1, n) || b.declaredAt(fi, -1, n) || v.written[fi][-1][n] || v.escaped[fi][n] ||
		v.outside[langName{v.r.files[fi].Language, n}]
}

// receiverTypes returns the project types of a typed receiver (spec 005
// research R2, R4), false when it has none or one is outside the project.
func (ev *evaluator) receiverTypes(c refCtx, ref syntax.Reference) ([]classKey, bool) {
	b := ev.v.b
	s, ok := b.receiver(c, ref)
	if !ok {
		return nil, false
	}
	eff := b.unfactor(c, s)
	ts := eff.effective()
	if !eff.effTyped() || len(ts) == 0 {
		return nil, false
	}
	var out []classKey
	for _, t := range ts {
		types := b.declaredTypes(c, t)
		if len(types) == 0 {
			return nil, false
		}
		for _, e := range types {
			out = appendKey(out, typeKey(e.lang, e.sym))
		}
	}
	return out, true
}

// dispatch returns the methods named n a call on starts may run: the
// first definition on every path walking up from starts and, when virtual,
// every definition in a subtype. It is open when a type of another project of
// the member may define n, when a field of the hierarchy or a binding from
// outside may hold a callable named n, or when a base outside the project
// may define it first. In Python: any type on the walk (before the first
// definition of its path) or below that does not define n itself and has a
// base outside the project. In C#: such a class whose class base may be
// outside the project (classBaseOutside), wherever another path found a
// body; any other type with a base outside the project (an interface
// base) only when no body was found upward (a library class may implement
// an abstract or interface method, or define a virtual method a subtype
// overrides). baseUnresolved says the type above starts (super()) has a
// base outside the project. No definition at all is a leaf: a library
// method.
func (ev *evaluator) dispatch(starts []classKey, n string, virtual, baseUnresolved bool) ([]target, dispatch) {
	v, b := ev.v, ev.v.b
	if len(starts) == 0 {
		return nil, dispLeaf
	}
	lang := starts[0].lang
	py := lang == "python"
	f := filter{kinds: callableKinds, memberOnly: true}
	named := func(k classKey) []*entry {
		var out []*entry
		for _, e := range v.r.members[k] {
			if e.sym.Name == n && f.ok(e) {
				out = append(out, e)
			}
		}
		return out
	}
	lacking := baseUnresolved // a type that may take n from outside the project
	classLacking := false     // C#: a class whose class base is outside the project
	// Every upward path stops at its first definition; the union over the
	// paths holds whatever Python's MRO or C#'s lookup picks.
	var found []*entry
	visited := map[classKey]bool{}
	var up func(k classKey)
	up = func(k classKey) {
		if visited[k] {
			return
		}
		visited[k] = true
		if ms := named(k); len(ms) > 0 {
			found = append(found, ms...)
			return
		}
		switch {
		case !py && v.classBaseOutside(k):
			classLacking = true
		case len(v.unresolvedBases[k]) > 0:
			lacking = true
		}
		for _, bk := range v.r.bases[k] {
			up(bk)
		}
	}
	for _, k := range starts {
		up(k)
	}
	var down []*entry
	lackingDown := false
	if virtual {
		seen := map[classKey]bool{}
		for level := starts; len(level) > 0; {
			var next []classKey
			for _, k := range level {
				for _, ck := range b.children[k] {
					if seen[ck] {
						continue
					}
					seen[ck] = true
					switch ms := named(ck); {
					case len(ms) > 0:
						down = append(down, ms...)
					case !py && v.classBaseOutside(ck):
						classLacking = true
					case len(v.unresolvedBases[ck]) > 0:
						lackingDown = true
					}
					next = append(next, ck)
				}
			}
			level = next
		}
	}
	for _, k := range starts {
		if ev.crossBinds(k, n) || ev.fieldNamed(k, n) {
			return nil, dispOpen
		}
	}
	if len(found) == 0 && (len(down) == 0 || !py && !lacking && !classLacking) {
		// No definition: a library method, or in C# one a `using static`
		// or an extension brings (a subtype's method is not in scope).
		return nil, dispLeaf
	}
	var ts []target
	for _, e := range dedupe(append(found, down...)) {
		if ev.hasBody(e) {
			// A Python method found through self or a typed receiver binds
			// self; a C# member found in the hierarchy is called on it, so
			// an extension method (its static class's member) is called
			// bare and binds its `this` parameter explicitly.
			ts = append(ts, target{e: e, offset: ev.offset(e, py)})
		}
	}
	concrete := false
	for _, e := range found {
		concrete = concrete || ev.hasBody(e)
	}
	switch {
	case py && (lacking || lackingDown):
		return nil, dispOpen
	case !py && (classLacking || !concrete && (lacking || lackingDown)):
		return nil, dispOpen
	case len(ts) == 0:
		return nil, dispOpen // no body to run
	}
	return ts, dispOK
}

// classBaseOutside reports whether C# class or record k may derive from a
// class outside the project: it has a base its project does not have (or
// has only by a guess) and no base that is a class or record of the project
// found by more than a guess (a class has one class base; any other base is
// an interface).
func (v *ValueIndex) classBaseOutside(k classKey) bool {
	if kind := v.typeKinds[k]; (kind != "class" && kind != "record") || len(v.unresolvedBases[k]) == 0 {
		return false
	}
	for _, bk := range v.r.bases[k] {
		if kind := v.typeKinds[bk]; (kind == "class" || kind == "record") && !v.guessed[k][bk] {
			return false
		}
	}
	return true
}

// hasBody reports whether e may run when called: not abstract, or with a
// recorded return (a C# default interface method).
func (ev *evaluator) hasBody(e *entry) bool {
	return !e.sym.Abstract || len(ev.v.returns[e.sym]) > 0
}

// fieldNamed reports whether a type of k's hierarchy binds a field named
// n, or any object of the member may have one set from outside: a callable
// value would run instead of a method.
func (ev *evaluator) fieldNamed(k classKey, n string) bool {
	v, b := ev.v, ev.v.b
	if v.outside[langName{k.lang, n}] {
		return true
	}
	for _, ck := range b.hierarchy(k) {
		if v.unvalued[ck][n] {
			return true
		}
		for _, fb := range b.fields[ck] {
			if fb.name == n {
				return true
			}
		}
	}
	return false
}

// offset is the number of leading parameters of e a call binds
// implicitly. instance says the call has a receiver object that is not
// e's declaring type: it binds a Python method's self and a C# extension
// method's `this` parameter. A Python classmethod always binds cls, a
// staticmethod nothing.
func (ev *evaluator) offset(e *entry, instance bool) int {
	if e.lang != "python" {
		if e.sym.Extension && instance {
			return 1
		}
		return 0
	}
	if e.sym.Kind != "method" {
		return 0
	}
	for _, d := range decorators(e.sym) {
		switch d {
		case "staticmethod":
			return 0
		case "classmethod":
			return 1
		}
	}
	if instance {
		return 1
	}
	return 0
}

// decorators returns the decorator names of a Python symbol (without `@`),
// read from its signature.
func decorators(s *parser.Symbol) []string {
	var out []string
	for _, f := range strings.Fields(s.Signature) {
		if !strings.HasPrefix(f, "@") {
			break
		}
		out = append(out, strings.TrimPrefix(f, "@"))
	}
	return out
}

// plainDecorators leave a function's returned value as written. A
// decorator is named without its arguments (`@lru_cache(maxsize=8)` is
// lru_cache); any other decorator, with or without arguments, opens the
// set.
var plainDecorators = set("staticmethod", "classmethod", "abstractmethod", "abc.abstractmethod",
	"override", "typing.override", "typing_extensions.override", "cache", "functools.cache",
	"lru_cache", "functools.lru_cache", "wraps", "functools.wraps")

// candidate is the union of the returns of target t for call e at s: its
// parameters bound to the call's arguments. No return, a yield, a
// decorator that may replace the function, a module-level rebinding of a
// function, and recursion make the set open; `return None` adds nothing.
func (ev *evaluator) candidate(s at, e syntax.Expr, t target) result {
	v := ev.v
	c := t.e
	sym := v.symIndex[c.sym]
	f := &v.r.files[c.file]
	rets := v.returns[c.sym]
	if len(rets) == 0 {
		return openResult(ReasonUnknownBinding)
	}
	for _, ret := range rets {
		if ret.Yield {
			return openResult(ReasonUnknownBinding)
		}
	}
	if f.Language == "python" {
		for _, d := range decorators(c.sym) {
			if !plainDecorators[d] {
				return openResult(ReasonUnknownBinding)
			}
		}
		if c.sym.Receiver == "" && ev.moduleRebinds(c.file, c.sym.Name) {
			return openResult(ReasonUnknownBinding)
		}
	}
	ck := candKey{c}
	if ev.stack[ck] {
		return openResult(ReasonUnknownBinding) // recursion
	}
	params := ev.bind(s, e, c.file, sym, t.offset)
	fk := frameKey{c, paramsKey(params), s.hops}
	if r, ok := ev.memo[fk]; ok {
		return r
	}
	id, ok := ev.frameIDs[fk]
	if !ok {
		ev.frames = append(ev.frames, frame{file: c.file, sym: sym, params: params})
		id = len(ev.frames)
		ev.frameIDs[fk] = id
	}
	ev.stack[ck] = true
	in := at{file: c.file, sym: sym, frame: id, hops: s.hops}
	rs := make([]result, 0, len(rets))
	for _, ret := range rets {
		rs = append(rs, ev.expr(in, ret.Value))
	}
	delete(ev.stack, ck)
	r := union(rs)
	ev.memo[fk] = r
	return r
}

// bind binds the parameters of symbol sym of file fi to the arguments of
// call e at s (bindParam). A parameter before offset that nothing binds
// (Python self or cls) stays unbound.
func (ev *evaluator) bind(s at, e syntax.Expr, fi, sym, offset int) map[string]result {
	a := argsOf(e)
	out := map[string]result{}
	for name, ls := range ev.v.b.locals[fi][sym] {
		for _, l := range ls {
			if l.Param < 0 {
				continue
			}
			if r, ok := ev.bindParam(s, a, fi, sym, offset, l); ok {
				out[name] = r
			}
		}
	}
	return out
}

// callArgs are a call's arguments as binding reads them: positional ones,
// keyword ones by name, the position of the first `*x` (-1: none), whether
// a `**x` is present, and the receiver.
type callArgs struct {
	pos     []syntax.Expr
	kw      map[string]syntax.Expr
	splat   int
	kwSplat bool
	recv    *syntax.Expr
}

func argsOf(e syntax.Expr) callArgs {
	a := callArgs{kw: map[string]syntax.Expr{}, splat: -1, recv: e.Recv}
	for _, x := range e.Args {
		switch key := x.Key; {
		case x.Kind == syntax.ExprOther && x.Text == "**":
			a.kwSplat = true
		case key != "":
			x.Key = ""
			a.kw[key] = x
		case x.Kind == syntax.ExprOther && x.Text == "*":
			if a.splat < 0 {
				a.splat = len(a.pos)
			}
			a.pos = append(a.pos, x)
		default:
			a.pos = append(a.pos, x)
		}
	}
	return a
}

// bindParam is the value a call's arguments a at s give parameter l of
// symbol sym of file fi: by keyword, else by position after offset implicit
// ones, else the parameter's default. A variadic parameter, one a `*x` or
// `**x` argument may fill, and one with no argument and no default are
// open. Before offset, a C# extension method's `this` parameter is the
// call's receiver; ok is false for any other (Python self or cls).
func (ev *evaluator) bindParam(s at, a callArgs, fi, sym, offset int, l syntax.Local) (r result, ok bool) {
	i := l.Param - offset
	x, named := a.kw[l.Name]
	switch {
	case i < 0 && !named:
		if a.recv != nil && ev.v.r.files[fi].Symbols[sym].Extension {
			return ev.expr(s, *a.recv), true
		}
		return result{}, false
	case l.Variadic:
		return openResult(ReasonUnknownBinding), true
	case named:
		return ev.expr(s, x), true
	case a.splat >= 0 && i >= a.splat:
		return openResult(ReasonUnknownBinding), true
	case i < len(a.pos):
		return ev.expr(s, a.pos[i]), true
	case a.kwSplat:
		return openResult(ReasonUnknownBinding), true
	case l.Default != nil:
		return ev.defaultValue(fi, sym, *l.Default, s.hops), true
	}
	return openResult(ReasonUnknownBinding), true
}

// defaultScope is where a parameter default of symbol sym of file fi is
// evaluated: C# defaults are constants of the member's scope; a Python
// default is evaluated where the def is, in the enclosing function or
// class, else at module level.
func (ev *evaluator) defaultScope(fi, sym, hops int) at {
	f := &ev.v.r.files[fi]
	if f.Language != "python" {
		return at{file: fi, sym: sym, hops: hops}
	}
	in := &f.Symbols[sym]
	best := -1
	for i := range f.Symbols {
		o := &f.Symbols[i]
		if i == sym || o.LineStart > in.LineStart || o.LineEnd < in.LineEnd {
			continue
		}
		if o.Kind != "func" && o.Kind != "method" && !typeKinds[o.Kind] {
			continue
		}
		if best < 0 || o.LineStart >= f.Symbols[best].LineStart {
			best = i
		}
	}
	return at{file: fi, sym: best, hops: hops}
}

// defaultValue is parameter default d of symbol sym of file fi,
// evaluated in defaultScope. A Python method's default reads a name the
// class body binds before the def from the class body, and from the
// module too when the module may bind it (a class-body binding may sit
// under an `if`): a string or
// None there is its value. Anything else is open: another class-body
// value, the name inside a larger expression, or a class-body binding
// that records no value (an import, a loop or other local target, a def
// or class of that name).
func (ev *evaluator) defaultValue(fi, sym int, d syntax.Expr, hops int) result {
	s := ev.defaultScope(fi, sym, hops)
	f := &ev.v.r.files[fi]
	if f.Language != "python" || s.sym < 0 || !typeKinds[f.Symbols[s.sym].Kind] {
		return ev.expr(s, d)
	}
	names := map[string]bool{}
	exprNames(d, names)
	def := f.Symbols[sym].LineStart
	if ev.classBodyBinds(fi, s.sym, names, def) {
		return openResult(ReasonUnknownBinding)
	}
	var rs []result
	for _, fd := range f.Fields {
		if fd.FromSymbol != s.sym || fd.Outside || !names[fd.Name] || fd.Line >= def {
			continue
		}
		switch {
		case d.Kind != syntax.ExprName || fd.Value == nil || fd.Aug || fd.Ref:
			return openResult(ReasonUnknownBinding)
		case fd.Value.Kind == syntax.ExprString:
			rs = append(rs, litResult(fd.Value.Text))
		case fd.Value.Kind == syntax.ExprNull:
			rs = append(rs, result{vals: []val{{null: true}}})
		default:
			return openResult(ReasonUnknownBinding)
		}
	}
	if len(rs) > 0 && !ev.moduleBinds(fi, d.Text) {
		return union(rs) // no module value to fall back to
	}
	return union(append(rs, ev.expr(s, d))) // the module level's value
}

// moduleBinds reports whether Python file fi's module level may bind n:
// an assignment, declaration or other local binding, a write, a `global n`,
// a binding from another module, an import of n or a star import, a
// top-level def or class, or a builtin or module dunder.
func (ev *evaluator) moduleBinds(fi int, n string) bool {
	v := ev.v
	if ev.moduleRebinds(fi, n) || pyBuiltinNames[n] || strings.HasPrefix(n, "__") && strings.HasSuffix(n, "__") {
		return true
	}
	for _, imp := range v.r.imports[fi] {
		if imp.Name == n || imp.Name == "*" {
			return true
		}
	}
	f := &v.r.files[fi]
	for i := range f.Symbols {
		if s := &f.Symbols[i]; s.Name == n && s.Receiver == "" {
			return true
		}
	}
	return false
}

// moduleImports reports whether Python file fi's module level imports n
// by name or has a star import.
func (ev *evaluator) moduleImports(fi int, n string) bool {
	for _, imp := range ev.v.r.imports[fi] {
		if !imp.Nested && (imp.Name == n || imp.Name == "*") {
			return true
		}
	}
	return false
}

// pyBuiltinNames are the names Python's builtins module defines.
var pyBuiltinNames = set("ArithmeticError", "AssertionError", "AttributeError", "BaseException",
	"BaseExceptionGroup", "BlockingIOError", "BrokenPipeError", "BufferError", "BytesWarning",
	"ChildProcessError", "ConnectionAbortedError", "ConnectionError", "ConnectionRefusedError",
	"ConnectionResetError", "DeprecationWarning", "EOFError", "Ellipsis", "EncodingWarning",
	"EnvironmentError", "Exception", "ExceptionGroup", "False", "FileExistsError", "FileNotFoundError",
	"FloatingPointError", "FutureWarning", "GeneratorExit", "IOError", "ImportCycleError", "ImportError",
	"ImportWarning", "IndentationError", "IndexError", "InterruptedError", "IsADirectoryError", "KeyError",
	"KeyboardInterrupt", "LookupError", "MemoryError", "ModuleNotFoundError", "NameError", "None",
	"NotADirectoryError", "NotImplemented", "NotImplementedError", "OSError", "OverflowError",
	"PendingDeprecationWarning", "PermissionError", "ProcessLookupError", "PythonFinalizationError",
	"RecursionError", "ReferenceError", "ResourceWarning", "RuntimeError", "RuntimeWarning",
	"StopAsyncIteration", "StopIteration", "SyntaxError", "SyntaxWarning", "SystemError", "SystemExit",
	"TabError", "TimeoutError", "True", "TypeError", "UnboundLocalError", "UnicodeDecodeError",
	"UnicodeEncodeError", "UnicodeError", "UnicodeTranslateError", "UnicodeWarning", "UserWarning",
	"ValueError", "Warning", "ZeroDivisionError", "abs", "aiter", "all", "anext", "any", "ascii", "bin",
	"bool", "breakpoint", "bytearray", "bytes", "callable", "chr", "classmethod", "compile", "complex",
	"copyright", "credits", "delattr", "dict", "dir", "divmod", "enumerate", "eval", "exec", "exit",
	"filter", "float", "format", "frozendict", "frozenset", "getattr", "globals", "hasattr", "hash", "help",
	"hex", "id", "input", "int", "isinstance", "issubclass", "iter", "len", "license", "list", "locals",
	"map", "max", "memoryview", "min", "next", "object", "oct", "open", "ord", "pow", "print", "property",
	"quit", "range", "repr", "reversed", "round", "sentinel", "set", "setattr", "slice", "sorted",
	"staticmethod", "str", "sum", "super", "tuple", "type", "vars", "zip")

// classBodyBinds reports whether the body of Python class cls of file fi
// binds one of names before line def other than by a Field: a local
// (loop, with, walrus target), a nested import, or a def or class.
func (ev *evaluator) classBodyBinds(fi, cls int, names map[string]bool, def int) bool {
	f := &ev.v.r.files[fi]
	c := &f.Symbols[cls]
	for _, l := range f.Locals {
		if l.FromSymbol == cls && names[l.Name] && l.Line < def {
			return true
		}
	}
	for _, ref := range f.Refs {
		if ref.Kind == syntax.RefImport && names[ref.Name] && ref.Line >= c.LineStart && ref.Line < def && ref.Line <= c.LineEnd {
			return true
		}
	}
	chain := join(c.Receiver, c.Name)
	for i := range f.Symbols {
		o := &f.Symbols[i]
		if i != cls && names[o.Name] && o.Receiver == chain && o.Package == c.Package && o.LineStart < def {
			return true
		}
	}
	return false
}

// exprNames adds the bare names e reads to out.
func exprNames(e syntax.Expr, out map[string]bool) {
	if e.Kind == syntax.ExprName {
		out[e.Text] = true
	}
	if e.Recv != nil {
		exprNames(*e.Recv, out)
	}
	for _, a := range e.Args {
		exprNames(a, out)
	}
}

// paramsKey renders bound parameters for the memo key.
func paramsKey(ps map[string]result) string {
	names := make([]string, 0, len(ps))
	for n := range ps {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n)
		b.WriteByte('=')
		b.WriteString(resultKey(ps[n]))
		b.WriteByte(1)
	}
	return b.String()
}

// resultKey renders a result completely.
func resultKey(r result) string {
	var b strings.Builder
	if r.open {
		b.WriteString("open:" + r.reason)
	}
	b.WriteString("|" + r.form + ":" + r.formName)
	if r.foreign {
		b.WriteString("|f")
	}
	for _, x := range r.vals {
		b.WriteString("|" + valKey(x))
	}
	return b.String()
}
