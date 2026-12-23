package resolve

import (
	"regexp"
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// Value sets (spec 011, research R1, R3, R6): the values an HTTP call's URL
// argument may hold, computed from the binder's indexes of a resolution
// pass.

// ValueQuery asks for the value set of one call argument.
type ValueQuery struct {
	File string     // FileResult.Path
	Arg  syntax.Pos // position of the URL argument's value (Call.ArgPos)
	// Bind is wrapper hop 1 (research R8): parameter name -> call-site
	// argument.
	Bind map[string]ArgRef
}

// ArgRef is an argument's value position in a file.
type ArgRef struct {
	File string
	Pos  syntax.Pos
}

// PartKind is the kind of one part of a value.
type PartKind uint8

// Part kinds (research R3).
const (
	PartLit    PartKind = iota // literal text
	PartLeaf                   // an expression the member's bindings do not explain
	PartOpaque                 // any text (`*`)
)

// Part is one part of a value.
type Part struct {
	Kind PartKind
	// Text is a PartLit's literal text (may be "") or a PartLeaf's
	// syntax.Expr.String().
	Text string
	// Call marks a PartLeaf that is a call (library or unresolved): a
	// whole-value leaf httpeval cannot resolve is then open library_call.
	Call bool
}

// Value is one value: its parts in order.
type Value struct{ Parts []Part }

// ValueSet is the answer to one ValueQuery.
type ValueSet struct {
	Closed bool
	Reason string  // the open reason when !Closed (Reason* constants)
	Values []Value // closed only: 1..MaxValues, deduplicated, sorted
	// Form is the first form followed from the URL expression: "local",
	// "field", "parameter", "call_result", or "" when none (literals and
	// leaves only); FormName is that form's name.
	Form     string
	FormName string
	// OwnLocal: closed, and nothing but literals, leaves, constants,
	// module-level names and the call's own function locals were followed.
	OwnLocal bool
}

// MaxValues bounds a closed set (FR-007).
const MaxValues = 16

// Open reasons.
const (
	ReasonUnknownBinding = "unknown_binding"
	ReasonLibraryCall    = "library_call"
	ReasonNoCallSite     = "no_call_site"
	ReasonTooManyValues  = "too_many_values"
	ReasonAmbiguousCall  = "ambiguous_call"
)

// Forms (ValueSet.Form).
const (
	formLocal      = "local"
	formField      = "field"
	formParameter  = "parameter"
	formCallResult = "call_result"
)

// ValueIndex answers value-set queries over the facts of one resolution
// pass. It is not safe for concurrent use: it builds its indexes lazily,
// and the resolver it reads fills its level cache lazily; keep it on one
// goroutine.
type ValueIndex struct {
	r *resolver
	b *binder

	// through: the calls on interface, abstract and outside types, by
	// language and called name (spec 012 research R6).
	through map[langName][]throughCall

	built  bool
	byPath map[string]int
	args   []map[syntax.Pos][]argAt // by file: the call arguments starting at a position
	// Writes of no recorded value, which the binder leaves out (receiver
	// typing ignores them): augmented assignments and C# out/ref and
	// deconstruction writes of a name in a scope (written) or of a field of
	// a type (unvalued).
	written  []map[int]map[string]bool // by file, FromSymbol, then name
	unvalued map[classKey]map[string]bool
	// escaped: by file, the Python names a function declares `global` or
	// `nonlocal`, written from a scope the evaluator does not follow.
	escaped []map[string]bool
	// outside: fields of any type of the member that may be bound through
	// another object (an Outside field, an object initializer of a type of
	// another project or outside the member), by language and name. The
	// binder's own set is per project.
	outside map[langName]bool
	consts  map[constKey]string // class-body string constants
	// crossSubs: by language and simple name, the types whose base list
	// names a type of that name that their project does not have: they may
	// derive from a type of another project of the member, which the
	// resolver's hierarchy does not link.
	crossSubs map[langName][]classKey
	// unresolvedBases: by type, the simple names of its bases its project
	// does not have, or has only by a project-wide name match (a guess);
	// typesBySimple: every declared type by language and simple name.
	// Together they link a type to a base in another project. guessed: by
	// type, the bases found only by that project-wide match, which may not
	// be the base at all.
	unresolvedBases map[classKey][]string
	typesBySimple   map[langName][]classKey
	guessed         map[classKey]map[classKey]bool
	// memberWrites: by C# type and name, the member scopes of the type that
	// assign or write a name they do not declare (a field, or a captured
	// primary-constructor parameter).
	memberWrites map[classKey]map[string][]scope
	// getters: C# properties with a getter body (a Return under them).
	getters map[*parser.Symbol]bool
	// calls: every call reference's final candidates, filled by the
	// resolution run (research R7).
	calls map[refKey][]callRef
	// scopeCalls: by file and FromSymbol, the indexes of its calls;
	// returns: each symbol's Returns; symIndex: each symbol's index in its
	// file (call results).
	scopeCalls []map[int][]int
	scopeNews  []map[int][]int // by file and FromSymbol, its constructions
	returns    map[*parser.Symbol][]syntax.Return
	symIndex   map[*parser.Symbol]int
	typeKinds  map[classKey]string // each declared type's kind
	pi         *paramIndex         // the parameter rule's index, built on first use
}

// enclosingNamespace reports whether C# looks a base of a type declared
// in namespace ns of file fi up among cands without a guess: a candidate in
// ns itself, or in the innermost enclosing namespace that holds one when
// no using sits inside a namespace declaration of the file (such a using
// is looked at before the outer namespaces).
func (v *ValueIndex) enclosingNamespace(fi int, ns string, cands []*entry) bool {
	nested := false
	for _, imp := range v.r.imports[fi] {
		nested = nested || imp.Nested
	}
	return innerNamespace(v.r.files[fi].Language, nested, ns, cands)
}

// refKey finds the references of a syntax.Call: same file, enclosing
// symbol, line and called name.
type refKey struct {
	file, from, line int
	name             string
}

// callRef is one call reference and its final candidates: after
// typed-receiver narrowing, and mapped to the constructors for a
// constructor reference (the call's edges' targets, before the cap).
type callRef struct {
	c       refCtx
	ref     int    // index into the file's Refs
	qual    string // the reference's Qualifier
	cands   []*entry
	step    string
	outcome callOutcome
}

// valueCtx is the context of a call reference that has no edge context:
// module-level code, or a source symbol without a SCIP id.
func valueCtx(b *binder, fi int, ref syntax.Reference) (refCtx, bool) {
	if ref.Name == "" || ref.FromSymbol < -1 || ref.FromSymbol >= len(b.r.files[fi].Symbols) {
		return refCtx{}, false
	}
	return b.fileCtx(fi, ref.FromSymbol), true
}

// record keeps reference ri of file fi with its final candidates.
func (v *ValueIndex) record(c refCtx, ri int, ref syntax.Reference, cands []*entry, step string, outcome callOutcome) {
	k := refKey{c.file, ref.FromSymbol, ref.Line, ref.Name}
	v.calls[k] = append(v.calls[k], callRef{c: c, ref: ri, qual: ref.Qualifier, cands: cands, step: step, outcome: outcome})
}

// throughCall is one dispatched call: what a method below its declared types
// may be run by, whatever candidates the name match gave.
type throughCall struct {
	types   []classKey
	outside bool // a declared type lies outside the project
	cands   []*entry
}

func (v *ValueIndex) recordThrough(ref syntax.Reference, lang string, x dispatched, cands []*entry) {
	t := throughCall{outside: len(x.targets) > 0, cands: cands}
	for _, e := range x.types {
		t.types = append(t.types, typeKey(e.lang, e.sym))
	}
	if v.through == nil {
		v.through = map[langName][]throughCall{}
	}
	k := langName{lang, ref.Name}
	v.through[k] = append(v.through[k], t)
}

// callRefs returns the references of call c of file fi: nil when none
// matches (the call has no project candidate). Several references on one
// line with the call's name all match.
func (v *ValueIndex) callRefs(fi int, c syntax.Call) []callRef {
	return v.calls[refKey{fi, c.FromSymbol, c.Line, c.Expr.Text}]
}

// langName names a field by language and name, member-wide.
type langName struct{ lang, name string }

// argAt is argument arg of call call of a file.
type argAt struct{ call, arg int }

// constKey names a class-body constant: Class qualified as
// syntax.Constant.Class.
type constKey struct{ lang, project, class, name string }

// build indexes the facts the evaluator needs beyond the binder's.
func (v *ValueIndex) build() {
	if v.built {
		return
	}
	v.built = true
	files := v.r.files
	v.byPath = make(map[string]int, len(files))
	v.args = make([]map[syntax.Pos][]argAt, len(files))
	v.written = make([]map[int]map[string]bool, len(files))
	v.escaped = make([]map[string]bool, len(files))
	v.unvalued = map[classKey]map[string]bool{}
	v.outside = map[langName]bool{}
	v.consts = map[constKey]string{}
	v.crossSubs = map[langName][]classKey{}
	v.unresolvedBases = map[classKey][]string{}
	v.typesBySimple = map[langName][]classKey{}
	v.guessed = map[classKey]map[classKey]bool{}
	v.getters = map[*parser.Symbol]bool{}
	v.buildCalls()
	for k := range v.r.classes {
		simple, _ := splitLast(k.chain)
		v.typesBySimple[langName{k.lang, simple}] = append(v.typesBySimple[langName{k.lang, simple}], k)
	}
	for fi := range files {
		f := &files[fi]
		if _, dup := v.byPath[f.Path]; !dup {
			v.byPath[f.Path] = fi
		}
		v.args[fi] = map[syntax.Pos][]argAt{}
		for ci, c := range f.Calls {
			for ai, p := range c.ArgPos {
				if ai < len(c.Expr.Args) {
					v.args[fi][p] = append(v.args[fi][p], argAt{ci, ai})
				}
			}
		}
		proj := v.b.fileProject(fi)
		v.written[fi] = map[int]map[string]bool{}
		v.escaped[fi] = map[string]bool{}
		for _, a := range f.Assigns {
			if a.Aug {
				v.write(fi, a.FromSymbol, a.Target)
			}
		}
		for _, l := range f.Locals {
			switch {
			case !l.Ref && l.FromSymbol < 0 && !l.Declared:
				// A module-level loop, with, comprehension or lambda
				// binder: the name's value there is unknown.
				v.write(fi, -1, l.Name)
			case !l.Ref:
			case f.Language == "python":
				v.escaped[fi][l.Name] = true
			default:
				v.write(fi, l.FromSymbol, l.Name)
			}
		}
		for _, fd := range f.Fields {
			switch {
			case fd.Outside:
				v.outside[langName{f.Language, fd.Name}] = true
			case fd.Aug || fd.Ref:
				if k, ok := v.b.owner(fi, fd.FromSymbol); ok {
					v.markUnvalued(k, fd.Name)
				}
			case fd.Owner != "":
				// `new T { X = v }` with T no type of this project: another
				// project's or the member's outside (the binder drops it).
				t := boundType{file: fi, name: fd.Owner, origin: originCtor}
				if len(v.b.projectTypes(v.b.fileCtx(fi, fd.FromSymbol), t)) == 0 {
					v.outside[langName{f.Language, fd.Name}] = true
				}
			}
		}
		for _, ref := range f.Refs {
			if ref.Kind != syntax.RefBase {
				continue
			}
			c, ok := v.r.ctx(fi, ref)
			if !ok {
				continue
			}
			// A base found only by a project-wide name match (no file,
			// module, import or namespace match) may be outside the project,
			// as an unresolved one is (value sets only; edges keep it).
			cands, step := v.r.candidates(c, ref)
			if len(cands) > 0 && (step != StepProject || v.enclosingNamespace(fi, c.src.Package, cands)) {
				continue
			}
			k, t := langName{c.lang, ref.Name}, typeKey(c.lang, c.src)
			v.crossSubs[k] = appendKey(v.crossSubs[k], t)
			v.unresolvedBases[t] = append(v.unresolvedBases[t], ref.Name)
			for _, e := range cands {
				if v.guessed[t] == nil {
					v.guessed[t] = map[classKey]bool{}
				}
				v.guessed[t][typeKey(e.lang, e.sym)] = true
			}
		}
		for _, ret := range f.Returns {
			if ret.FromSymbol >= 0 && ret.FromSymbol < len(f.Symbols) && f.Symbols[ret.FromSymbol].Kind == "property" {
				v.getters[&f.Symbols[ret.FromSymbol]] = true
			}
		}
		for _, c := range f.Constants {
			k := constKey{f.Language, proj, c.Class, c.Name}
			if _, dup := v.consts[k]; !dup {
				v.consts[k] = c.Value
			}
		}
	}
	v.buildMemberWrites()
}

// buildMemberWrites fills memberWrites from the assignments and the
// writes of no recorded value of every C# member scope.
func (v *ValueIndex) buildMemberWrites() {
	v.memberWrites = map[classKey]map[string][]scope{}
	add := func(fi, sym int, name string) {
		if sym < 0 || v.b.declaredAt(fi, sym, name) {
			return
		}
		k, ok := v.b.owner(fi, sym)
		if !ok {
			return
		}
		if v.memberWrites[k] == nil {
			v.memberWrites[k] = map[string][]scope{}
		}
		v.memberWrites[k][name] = append(v.memberWrites[k][name], scope{fi, sym})
	}
	for fi := range v.r.files {
		f := &v.r.files[fi]
		if f.Language != "csharp" {
			continue
		}
		for _, a := range f.Assigns {
			add(fi, a.FromSymbol, a.Target)
		}
		for sym, names := range v.written[fi] {
			for name := range names {
				add(fi, sym, name)
			}
		}
	}
}

// write records a write of no recorded value to name in scope sym of file
// fi. In C# a member that does not declare the name writes a field, as the
// binder takes `x = v` there.
func (v *ValueIndex) write(fi, sym int, name string) {
	if v.written[fi][sym] == nil {
		v.written[fi][sym] = map[string]bool{}
	}
	v.written[fi][sym][name] = true
	if v.r.files[fi].Language == "csharp" && sym >= 0 && !v.b.isLocal(fi, sym, name) {
		if k, ok := v.b.owner(fi, sym); ok {
			v.markUnvalued(k, name)
		}
	}
}

func (v *ValueIndex) markUnvalued(k classKey, name string) {
	if v.unvalued[k] == nil {
		v.unvalued[k] = map[string]bool{}
	}
	v.unvalued[k][name] = true
}

// ValueSets returns one value set per query, in the same order (research
// R6).
func (v *ValueIndex) ValueSets(qs []ValueQuery) []ValueSet {
	out := make([]ValueSet, len(qs))
	if v == nil {
		for i := range out {
			out[i] = ValueSet{Reason: ReasonAmbiguousCall}
		}
		return out
	}
	v.build()
	ev := &evaluator{v: v, memo: map[any]result{}, stack: map[any]bool{}, frameIDs: map[frameKey]int{}, targets: map[targetsKey]targetsOf{},
		bindIDs: map[string]int{}}
	for i, q := range qs {
		out[i] = ev.query(q)
	}
	return out
}

// evaluator evaluates the queries of one ValueSets call; results are
// memoised per name scope (and frame), per field and per call-result
// candidate and bound arguments.
type evaluator struct {
	v     *ValueIndex
	memo  map[any]result
	stack map[any]bool
	// frames holds the parameter bindings of call-result evaluations; frame
	// id i is frames[i-1]. frameIDs finds a frame by candidate and
	// bindings.
	frames   []frame
	frameIDs map[frameKey]int
	targets  map[targetsKey]targetsOf
	// binds holds the queries' Bind maps; bind id i is binds[i-1].
	// bindIDs finds one by its rendering.
	binds   []map[string]ArgRef
	bindIDs map[string]int
}

// scopeName and fieldName are the memo and cycle keys.
type (
	scopeName struct {
		file, sym         int
		init              bool
		frame, hops, bind int
		name              string
	}
	fieldName struct {
		k    classKey
		name string
		hops int
	}
)

// at is where an expression is evaluated: symbol sym of file file (-1:
// module level); init says the code is a C# declarator's initializer (see
// binder.primary); frame, when not 0, is the evaluator frame binding the
// parameters of sym (a call result's candidate); hops counts the parameter
// call sites entered from the query (MaxHops); bind, when not 0, is the
// query's Bind, set only on the query's own scope.
type at struct {
	file, sym   int
	init        bool
	frame, hops int
	bind        int
}

// val is one value under evaluation. bare marks a literal or other
// expression that is the whole value: opaque as a part of a value, open as
// a whole. null marks null or None: no value as a whole, and as a part
// (nullPart) the empty string in C# and opaque in Python.
type val struct {
	parts []Part
	bare  bool
	null  bool
}

// result is a set of values under evaluation, or an open set.
type result struct {
	vals     []val
	open     bool
	reason   string
	form     string
	formName string
	// foreign: a field, parameter or call result was followed.
	foreign bool
}

func openResult(reason string) result { return result{open: true, reason: reason} }

func litResult(s string) result {
	return result{vals: []val{{parts: []Part{{Kind: PartLit, Text: s}}}}}
}

func bareResult() result { return result{vals: []val{{parts: []Part{{Kind: PartOpaque}}, bare: true}}} }

func leafResult(e syntax.Expr, call bool) result {
	e.Key = ""
	return result{vals: []val{{parts: []Part{{Kind: PartLeaf, Text: e.String(), Call: call}}}}}
}

// withForm sets the result's form: the form just followed comes before
// any form its values followed.
func (r result) withForm(form, name string) result {
	r.form, r.formName = form, name
	return r
}

// argExpr finds the one call argument of file starting at pos (a query's
// Arg, a Bind's ArgRef): its call's scope and its expression. ok is false
// when no call or several calls hold an argument there.
func (v *ValueIndex) argExpr(file string, pos syntax.Pos) (at, syntax.Expr, bool) {
	fi, ok := v.byPath[file]
	if !ok || len(v.args[fi][pos]) != 1 {
		return at{}, syntax.Expr{}, false
	}
	hit := v.args[fi][pos][0]
	c := v.r.files[fi].Calls[hit.call]
	return at{file: fi, sym: c.FromSymbol, init: v.b.fieldDeclarator(fi, c.FromSymbol)}, c.Expr.Args[hit.arg], true
}

// query evaluates one query: the argument of the one call in File whose
// argument starts at Arg, in the call's scope.
func (ev *evaluator) query(q ValueQuery) ValueSet {
	s, arg, ok := ev.v.argExpr(q.File, q.Arg)
	if !ok {
		return ValueSet{Reason: ReasonAmbiguousCall}
	}
	s.bind = ev.bindID(q.Bind)
	r := ev.expr(s, arg)
	if !r.open {
		// A null whole value adds no value.
		kept := r.vals[:0:0]
		for _, x := range r.vals {
			if !x.null {
				kept = append(kept, x)
			}
		}
		r.vals = kept
		if len(r.vals) == 0 {
			r.open, r.reason = true, ReasonUnknownBinding // an empty set is open
		}
		for _, x := range r.vals {
			if x.bare {
				r.open, r.reason = true, ReasonUnknownBinding
			}
		}
	}
	vs := ValueSet{Form: r.form, FormName: r.formName}
	if r.open {
		vs.Reason = r.reason
		return vs
	}
	vs.Closed, vs.OwnLocal = true, !r.foreign
	vs.Values = make([]Value, len(r.vals))
	for i, x := range r.vals {
		vs.Values[i] = Value{Parts: x.parts}
	}
	return vs
}

// expr evaluates e at s.
func (ev *evaluator) expr(s at, e syntax.Expr) result {
	lang := ev.v.r.files[s.file].Language
	switch e.Kind {
	case syntax.ExprString:
		return litResult(e.Text)
	case syntax.ExprLiteral:
		if e.Text != "" {
			// A number or boolean: as a part, its text as a string renders
			// it; as the whole value, no URL (bare).
			return result{vals: []val{{parts: []Part{{Kind: PartLit, Text: e.Text}}, bare: true}}}
		}
	case syntax.ExprNull:
		return result{vals: []val{{null: true}}}
	case syntax.ExprCond:
		if len(e.Args) == 0 {
			return bareResult()
		}
		rs := make([]result, len(e.Args))
		for i, br := range e.Args {
			rs[i] = ev.expr(s, br)
		}
		return union(rs)
	case syntax.ExprConcat:
		rs := make([]result, len(e.Args))
		for i, p := range e.Args {
			rs[i] = ev.expr(s, p)
		}
		return product(rs, lang)
	case syntax.ExprName:
		return ev.name(s, e)
	case syntax.ExprAttr:
		if e.Recv != nil && e.Recv.Kind == syntax.ExprName && e.Recv.Recv == nil && e.Recv.Text == selfName(lang) {
			if k, ok := ev.v.b.owner(s.file, s.sym); ok {
				return ev.member(k, e.Text, s.hops)
			}
		}
		return leafResult(e, false)
	case syntax.ExprCall:
		if f, ok := formatConcat(lang, e); ok {
			return ev.expr(s, f)
		}
		if lang == "python" && e.Recv == nil && pyBuiltinValues[e.Text] {
			return bareResult() // str(x): a computed value
		}
		return ev.callResult(s, e)
	}
	return bareResult() // a literal, a lookup or any other expression
}

func selfName(lang string) string {
	if lang == "python" {
		return "self"
	}
	return "this"
}

// name evaluates a bare name at s: a local of the function, else (Python)
// open when an enclosing function binds it, else a module-level name of the
// file; (C#) a setter's `value`, else a constant or field of the enclosing
// type; else a leaf.
func (ev *evaluator) name(s at, e syntax.Expr) result {
	v, b, n := ev.v, ev.v.b, e.Text
	py := v.r.files[s.file].Language == "python"
	// A Python function that augments a name binds it.
	local := s.sym >= 0 && (b.isLocalIn(s.file, s.sym, n, s.init) || (py && v.written[s.file][s.sym][n]))
	if py && v.escaped[s.file][n] {
		// `global n` or `nonlocal n` somewhere in the file: written from a
		// scope not followed.
		r := openResult(ReasonUnknownBinding)
		if local {
			r = r.withForm(formLocal, n)
		}
		return r
	}
	if local {
		r := ev.scoped(s, n, true)
		if py && ev.functionImports(s, n) {
			r = union([]result{r, leafResult(e, false)})
		}
		return r
	}
	if py {
		if ev.enclosingBinds(s, n) {
			return openResult(ReasonUnknownBinding) // a closure's variable
		}
		if b.assigned(s.file, -1, n) || b.declaredAt(s.file, -1, n) || v.written[s.file][-1][n] {
			if v.outside[langName{"python", n}] {
				return openResult(ReasonUnknownBinding) // `m.n = v` from another module
			}
			r := ev.scoped(at{file: s.file, sym: -1, hops: s.hops}, n, false)
			if ev.moduleImports(s.file, n) || ev.functionImports(s, n) {
				// Also bound by an import (`try: from m import n` / `except
				// ImportError: n = v`, a star import): the imported name too.
				r = union([]result{r, leafResult(e, false)})
			}
			return r
		}
		if !ev.moduleBinds(s.file, n) {
			// Bound by a module-level loop, with, comprehension or lambda
			// parameter (no fact lists them), or by nothing written.
			return openResult(ReasonUnknownBinding)
		}
		return leafResult(e, false)
	}
	if n == "value" && ev.accessor(s) {
		// The implicit parameter of a set, init, add or remove accessor: an
		// assignment's value, not a call's argument.
		r := openResult(ReasonUnknownBinding).withForm(formParameter, n)
		r.foreign = true
		return r
	}
	if k, ok := b.owner(s.file, s.sym); ok && ev.inHierarchy(k, n) {
		return ev.member(k, n, s.hops)
	}
	return leafResult(e, false)
}

// functionImports reports whether an import inside the Python function at
// s, or inside a function enclosing it, binds n.
func (ev *evaluator) functionImports(s at, n string) bool {
	f := &ev.v.r.files[s.file]
	if s.sym < 0 || s.sym >= len(f.Symbols) {
		return false
	}
	in := &f.Symbols[s.sym]
	for _, imp := range ev.v.r.imports[s.file] {
		if !imp.Nested || imp.Name != n {
			continue
		}
		for i := range f.Symbols {
			o := &f.Symbols[i]
			if (o.Kind == "func" || o.Kind == "method") && o.LineStart <= in.LineStart && o.LineEnd >= in.LineEnd &&
				imp.Line >= o.LineStart && imp.Line <= o.LineEnd {
				return true
			}
		}
	}
	return false
}

// accessor reports whether C# code at s may sit in an accessor with an
// implicit `value` parameter: a property's or event's body, or a type's
// (indexer accessors carry the type as their symbol).
func (ev *evaluator) accessor(s at) bool {
	f := &ev.v.r.files[s.file]
	if s.sym < 0 || s.sym >= len(f.Symbols) {
		return false
	}
	k := f.Symbols[s.sym].Kind
	return k == "property" || k == "event" || typeKinds[k]
}

// enclosingBinds reports whether a Python function enclosing the function
// at s binds n.
func (ev *evaluator) enclosingBinds(s at, n string) bool {
	f := &ev.v.r.files[s.file]
	if s.sym < 0 || s.sym >= len(f.Symbols) {
		return false
	}
	in := &f.Symbols[s.sym]
	for i := range f.Symbols {
		o := &f.Symbols[i]
		if i == s.sym || (o.Kind != "func" && o.Kind != "method") || o.LineStart > in.LineStart || o.LineEnd < in.LineEnd {
			continue
		}
		if ev.v.b.isLocal(s.file, i, n) || ev.v.written[s.file][i][n] {
			return true
		}
	}
	return false
}

// scoped evaluates the bindings of name n in scope s: a function's
// parameter (form parameter) or other local (form local), or a Python
// module-level name (no form).
func (ev *evaluator) scoped(s at, n string, local bool) result {
	key := scopeName{s.file, s.sym, s.init, s.frame, s.hops, s.bind, n}
	if r, ok := ev.memo[key]; ok {
		return r
	}
	if ev.stack[key] {
		return openResult(ReasonUnknownBinding) // a cycle
	}
	ev.stack[key] = true
	r, param := ev.bindings(s, n)
	delete(ev.stack, key)
	switch {
	case param:
		r = r.withForm(formParameter, n)
	case local:
		r = r.withForm(formLocal, n)
	}
	ev.memo[key] = r
	return r
}

// bindings is the union of every value scope s gives name n: its
// assignments (order ignored) and its other bindings. A parameter follows
// the parameter hook, a declaration adds nothing, any other binding and an
// augmented assignment make the set open, and so does no value at all.
// param reports that n is a parameter.
func (ev *evaluator) bindings(s at, n string) (r result, param bool) {
	b := ev.v.b
	var rs []result
	for _, a := range b.assigns[s.file][s.sym] {
		if a.Target == n {
			rs = append(rs, ev.expr(s, a.Value))
		}
	}
	addLocals := func(ls at, vs []syntax.Local) {
		for _, l := range vs {
			switch {
			case l.Param >= 0:
				param = true
				rs = append(rs, ev.parameter(ls, l))
			case l.Declared:
			default:
				rs = append(rs, openResult(ReasonUnknownBinding))
			}
		}
	}
	own := b.locals[s.file][s.sym][n]
	addLocals(s, own)
	if len(own) == 0 && s.sym >= 0 {
		for _, p := range b.primary(s.file, s.sym, n, s.init) {
			if !s.init && (ev.recordWritten(p, n) || ev.paramWritten(s, p, n)) {
				// Read in a member body: another member may have assigned
				// the captured parameter, or (a positional record's
				// property) `with` or an object initializer changed it.
				return openResult(ReasonUnknownBinding), true
			}
			addLocals(at{file: p.file, sym: p.sym, hops: s.hops}, b.locals[p.file][p.sym][n])
		}
	}
	if ev.v.written[s.file][s.sym][n] {
		return openResult(ReasonUnknownBinding), param
	}
	return nonEmpty(union(rs)), param
}

// paramWritten reports whether a member scope of the type at p other than
// s assigns or writes primary-constructor parameter n without declaring
// it: the captured parameter then holds that value in every member.
func (ev *evaluator) paramWritten(s at, p scope, n string) bool {
	f := &ev.v.r.files[p.file]
	k := typeKey(f.Language, &f.Symbols[p.sym])
	for _, w := range ev.v.memberWrites[k][n] {
		if w != (scope{s.file, s.sym}) {
			return true
		}
	}
	return false
}

// recordWritten reports whether primary-constructor parameter n of the
// type at p is a positional record property that a binding other than the
// constructor may set, as a field so named is: a `with` or other binding
// through another object, an object initializer, a write in the type's
// hierarchy, or a type linked to it across projects.
func (ev *evaluator) recordWritten(p scope, n string) bool {
	v, b := ev.v, ev.v.b
	f := &v.r.files[p.file]
	k := typeKey(f.Language, &f.Symbols[p.sym])
	if v.typeKinds[k] != "record" {
		return false
	}
	if v.outside[langName{k.lang, n}] || ev.crossBinds(k, n) {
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

// nonEmpty makes a closed result without values open.
func nonEmpty(r result) result {
	if !r.open && len(r.vals) == 0 {
		r.open, r.reason = true, ReasonUnknownBinding
	}
	return r
}

// inHierarchy reports whether C# type k's hierarchy binds or declares a
// member variable named n.
func (ev *evaluator) inHierarchy(k classKey, n string) bool {
	b := ev.v.b
	if b.memberVariable(k, n) || ev.crossBinds(k, n) {
		return true
	}
	for _, ck := range b.hierarchy(k) {
		if ev.v.unvalued[ck][n] {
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

// member evaluates member n of type k: a class constant's literal, else the
// field rule; hops are the hops so far.
func (ev *evaluator) member(k classKey, n string, hops int) result {
	if r, ok := ev.constant(k, n); ok {
		return r
	}
	return ev.field(k, n, hops)
}

// constant returns the literal of class-body constant n of k or its bases
// when its declaration is the only binding of n in k's hierarchy.
func (ev *evaluator) constant(k classKey, n string) (result, bool) {
	v, b := ev.v, ev.v.b
	owners := map[classKey]string{}
	seen := map[classKey]bool{}
	for level := []classKey{k}; len(level) > 0; {
		var next []classKey
		for _, ck := range level {
			if seen[ck] {
				continue
			}
			seen[ck] = true
			if c, ok := v.consts[constKey{ck.lang, ck.project, join(ck.pkg, ck.chain), n}]; ok {
				owners[ck] = c
			}
			next = append(next, v.r.bases[ck]...)
		}
		level = next
	}
	if len(owners) == 0 || v.outside[langName{k.lang, n}] || ev.crossBinds(k, n) || ev.pyShadowed(k, n) {
		return result{}, false
	}
	var rs []result
	for _, ck := range b.hierarchy(k) {
		if v.unvalued[ck][n] {
			return result{}, false
		}
		for _, fb := range b.fields[ck] {
			if fb.name != n {
				continue
			}
			c, ok := owners[ck]
			if !ok || fb.value == nil || fb.value.Kind != syntax.ExprString || fb.value.Text != c || !ev.declaration(fb) {
				return result{}, false
			}
		}
		if c, ok := owners[ck]; ok {
			rs = append(rs, litResult(c))
		}
	}
	return union(rs), true
}

// declaration reports whether field binding fb is a class-body binding
// (Python) or a declarator's initializer (C#).
func (ev *evaluator) declaration(fb fieldBinding) bool {
	f := &ev.v.r.files[fb.file]
	if f.Language == "python" {
		return fb.sym >= 0 && fb.sym < len(f.Symbols) && typeKinds[f.Symbols[fb.sym].Kind]
	}
	return fb.init
}

// field evaluates field n of type k: every valued binding across k's
// hierarchy, each in its binding symbol's scope. A binding through another
// object, an augmented binding or no valued binding makes the set open.
func (ev *evaluator) field(k classKey, n string, hops int) result {
	key := fieldName{k, n, hops}
	if r, ok := ev.memo[key]; ok {
		return r
	}
	if ev.stack[key] {
		return openResult(ReasonUnknownBinding) // a cycle
	}
	ev.stack[key] = true
	r := ev.fieldBindings(k, n, hops).withForm(formField, n)
	delete(ev.stack, key)
	r.foreign = true
	ev.memo[key] = r
	return r
}

func (ev *evaluator) fieldBindings(k classKey, n string, hops int) result {
	v, b := ev.v, ev.v.b
	if v.outside[langName{k.lang, n}] || ev.crossBinds(k, n) || ev.pyShadowed(k, n) {
		return openResult(ReasonUnknownBinding)
	}
	hier := b.hierarchy(k)
	for _, ck := range hier {
		if v.unvalued[ck][n] {
			return openResult(ReasonUnknownBinding)
		}
		for _, e := range v.r.members[ck] {
			if e.sym.Name == n && v.getters[e.sym] {
				return openResult(ReasonUnknownBinding) // a computed property
			}
		}
	}
	var rs []result
	for _, ck := range hier {
		for _, fb := range b.fields[ck] {
			if fb.name != n {
				continue
			}
			if fb.value == nil {
				if ev.uninitialized(fb) && !ev.v.ctorAssigned(ck, n) {
					rs = append(rs, result{vals: []val{{null: true}}})
				}
				continue
			}
			s := at{file: fb.file, sym: fb.at, init: fb.init || b.fieldDeclarator(fb.file, fb.at), hops: hops}
			rs = append(rs, ev.expr(s, *fb.value))
		}
	}
	return nonEmpty(union(rs))
}

// pyShadowed reports whether Python member n of type k may hold a value
// its field bindings do not show: a type of k's hierarchy defines a method
// (a property included) named n, or n is bound in a class body of the
// hierarchy while a type of it may get a constructor the member's code does
// not show, which takes each class-body name as a keyword (a dataclass,
// pydantic model, attrs class, NamedTuple, or a metaclass's __call__): a
// class decorator, a base outside the type's project that is not inert, a
// class argument other than a base name (builtClassArgs), or an
// __init_subclass__.
func (ev *evaluator) pyShadowed(k classKey, n string) bool {
	if k.lang != "python" {
		return false
	}
	v := ev.v
	synth, body := false, false
	for _, ck := range v.b.hierarchy(k) {
		for _, e := range v.r.members[ck] {
			if e.sym.Name == n {
				return true
			}
			if e.sym.Name == "__init_subclass__" {
				synth = true // it may give every subclass a constructor
			}
		}
		for _, base := range v.unresolvedBases[ck] {
			if !inertBases[ck.lang][base] {
				synth = true
			}
		}
		for _, te := range v.params().types[ck] {
			if len(decorators(te.sym)) > 0 || builtClassArgs(te.sym) {
				synth = true
			}
			if len(v.b.locals[te.file][v.symIndex[te.sym]][n]) > 0 {
				body = true // a class-body annotation without a value
			}
		}
		for _, fb := range v.b.fields[ck] {
			if fb.name == n && ev.declaration(fb) {
				body = true
			}
		}
	}
	return synth && body
}

// builtClassArgs reports whether Python class s's argument list, read from
// its signature (the base references keep only names), holds an argument
// other than a base name (`B`, `m.B`, `B[T]`): a keyword such as
// `metaclass=M` (but `metaclass=ABCMeta`), a call such as
// `six.with_metaclass(M, B)`, or `*a` / `**kw`.
func builtClassArgs(s *parser.Symbol) bool {
	sig := s.Signature
	i := strings.Index(sig, "class "+s.Name+"(")
	if i < 0 {
		return false
	}
	args := sig[i+len("class "+s.Name+"("):]
	depth, start := 0, 0
	var parts []string
	for j, r := range args {
		switch r {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				parts = append(parts, args[start:j])
				args = ""
			}
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, args[start:j])
				start = j + 1
			}
		}
		if args == "" {
			break
		}
	}
	for _, a := range parts {
		a = strings.Join(strings.Fields(a), "")
		switch {
		case a == "", a == "metaclass=ABCMeta", a == "metaclass=abc.ABCMeta":
		case !baseArg.MatchString(a):
			return true
		}
	}
	return false
}

// baseArg is a class argument naming a base: a dotted name, optionally
// subscripted.
var baseArg = regexp.MustCompile(`^[A-Za-z_][\w.]*(\[.*\])?$`)

// uninitialized reports whether fb declares a C# field or auto-property
// without an initializer: it holds null until assigned.
func (ev *evaluator) uninitialized(fb fieldBinding) bool {
	f := &ev.v.r.files[fb.file]
	if f.Language != "csharp" || !fb.init || fb.sym < 0 || fb.sym >= len(f.Symbols) {
		return false
	}
	k := f.Symbols[fb.sym].Kind
	return k == "field" || k == "property"
}

// crossBinds reports whether a type linked to k's hierarchy across projects
// of the member binds, declares or writes member n: the resolver's
// hierarchy stays within a project. It walks up (in-project bases, and
// types of another project named by a base the project does not have) from
// every type of hierarchy(k), and down (in-project subtypes, and types of
// another project whose base names it) from k only, walking up again from
// each subtype reached: an instance of any of those is a k, while k's
// siblings (down from k's bases) never are.
func (ev *evaluator) crossBinds(k classKey, n string) bool {
	v, b := ev.v, ev.v.b
	hier := b.hierarchy(k)
	in := make(map[classKey]bool, len(hier))
	for _, ck := range hier {
		in[ck] = true
	}
	type step struct {
		k  classKey
		up bool
	}
	seen := map[step]bool{}
	var walk func(x classKey, up bool) bool
	walk = func(x classKey, up bool) bool {
		var next []classKey
		if up {
			next = append(next, v.r.bases[x]...)
			for _, name := range v.unresolvedBases[x] {
				for _, t := range v.typesBySimple[langName{x.lang, name}] {
					if t.project != x.project {
						next = append(next, t)
					}
				}
			}
		} else {
			next = append(next, b.children[x]...)
			simple, _ := splitLast(x.chain)
			for _, t := range v.crossSubs[langName{x.lang, simple}] {
				if t.project != x.project {
					next = append(next, t)
				}
			}
		}
		for _, nx := range next {
			if seen[step{nx, up}] {
				continue
			}
			seen[step{nx, up}] = true
			if (!in[nx] && v.bindsMember(nx, n)) || walk(nx, up) || (!up && walk(nx, true)) {
				return true
			}
		}
		return false
	}
	for _, ck := range hier {
		if walk(ck, true) {
			return true
		}
	}
	return walk(k, false)
}

// bindsMember reports whether type k binds, declares or writes member n.
func (v *ValueIndex) bindsMember(k classKey, n string) bool {
	if v.unvalued[k][n] {
		return true
	}
	for _, fb := range v.b.fields[k] {
		if fb.name == n {
			return true
		}
	}
	for _, e := range v.r.members[k] {
		if e.sym.Name == n {
			return true
		}
	}
	return false
}

// union is the union of rs: open when one is (the first open reason), else
// their values deduplicated and sorted, open when more than MaxValues. The
// form is the first one followed.
func union(rs []result) result {
	var out result
	for _, r := range rs {
		if out.form == "" {
			out.form, out.formName = r.form, r.formName
		}
		out.foreign = out.foreign || r.foreign
		if r.open && !out.open {
			out.open, out.reason = true, r.reason
		}
		out.vals = append(out.vals, r.vals...)
	}
	if out.open {
		out.vals = nil
		return out
	}
	out.vals = normalize(out.vals)
	if len(out.vals) > MaxValues {
		out.open, out.reason, out.vals = true, ReasonTooManyValues, nil
	}
	return out
}

// product is the concatenation of rs: every combination of one value of
// each, in order, open when one is or when more than MaxValues result. A
// null part is nullPart(lang).
func product(rs []result, lang string) result {
	out := result{vals: []val{{}}}
	for _, r := range rs {
		if out.form == "" {
			out.form, out.formName = r.form, r.formName
		}
		out.foreign = out.foreign || r.foreign
		if r.open && !out.open {
			out.open, out.reason = true, r.reason
		}
	}
	if out.open {
		out.vals = nil
		return out
	}
	for _, r := range rs {
		next := make([]val, 0, len(out.vals)*len(r.vals))
		for _, a := range out.vals {
			for _, p := range r.vals {
				pp := p.parts
				if p.null {
					pp = []Part{nullPart(lang)}
				}
				parts := make([]Part, 0, len(a.parts)+len(pp))
				parts = append(append(parts, a.parts...), pp...)
				next = append(next, val{parts: parts})
			}
		}
		out.vals = normalize(next)
		if len(out.vals) > MaxValues {
			out.open, out.reason, out.vals = true, ReasonTooManyValues, nil
			return out
		}
	}
	return out
}

// nullPart is null as a part of a string: C# concatenation and
// interpolation give "", Python an error or "None".
func nullPart(lang string) Part {
	if lang == "csharp" {
		return Part{Kind: PartLit}
	}
	return Part{Kind: PartOpaque}
}

// normalize merges adjacent literal parts of each value (an empty literal
// stays only as a value's single part), then sorts and deduplicates the
// values.
func normalize(vs []val) []val {
	seen := map[string]bool{}
	out := make([]val, 0, len(vs))
	for _, x := range vs {
		if !x.null {
			x.parts = mergeLits(x.parts)
		}
		k := valKey(x)
		if !seen[k] {
			seen[k] = true
			out = append(out, x)
		}
	}
	sort.Slice(out, func(i, j int) bool { return valKey(out[i]) < valKey(out[j]) })
	return out
}

func mergeLits(ps []Part) []Part {
	out := make([]Part, 0, len(ps))
	for _, p := range ps {
		if p.Kind == PartLit {
			if p.Text == "" {
				continue
			}
			if n := len(out); n > 0 && out[n-1].Kind == PartLit {
				out[n-1].Text += p.Text
				continue
			}
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		out = append(out, Part{Kind: PartLit})
	}
	return out
}

// valKey renders a value for sorting and deduplication.
func valKey(x val) string {
	var b strings.Builder
	for _, p := range x.parts {
		b.WriteByte('0' + byte(p.Kind))
		if p.Call {
			b.WriteByte('!')
		}
		b.WriteString(p.Text)
		b.WriteByte(0)
	}
	if x.bare {
		b.WriteByte('#')
	}
	if x.null {
		b.WriteByte('~')
	}
	return b.String()
}

// formatConcat interprets Python `"...".format(args)` and C#
// `string.Format("...", args)` as a concatenation: each `{}`, `{0}` or
// `{name}` placeholder (a format spec or alignment dropped) becomes its
// argument, or an opaque part when no argument matches or a `*x` argument
// comes at or before its position; `{{` and `}}` are braces. ok is false
// for any other call, a malformed template or C# named arguments.
func formatConcat(lang string, e syntax.Expr) (syntax.Expr, bool) {
	var tmpl string
	var args []syntax.Expr
	switch {
	case lang == "python" && e.Text == "format" && e.Recv != nil && e.Recv.Kind == syntax.ExprString:
		tmpl, args = e.Recv.Text, e.Args
	case lang == "csharp" && e.Text == "Format" && e.Recv != nil && e.Recv.Kind == syntax.ExprName &&
		(e.Recv.Text == "string" || e.Recv.Text == "String") && len(e.Args) > 0 && e.Args[0].Kind == syntax.ExprString:
		tmpl, args = e.Args[0].Text, e.Args[1:]
	default:
		return syntax.Expr{}, false
	}
	var pos []syntax.Expr
	kw := map[string]syntax.Expr{}
	splat := -1 // the position of the first `*x` argument
	for _, a := range args {
		switch {
		case lang == "csharp" && a.Key != "":
			return syntax.Expr{}, false // named arguments: not interpreted
		case a.Key != "":
			kw[a.Key] = a
		case a.Kind == syntax.ExprOther && a.Text == "**":
			// keywords only; an explicit keyword cannot also come from it
		case a.Kind == syntax.ExprOther && a.Text == "*":
			if splat < 0 {
				splat = len(pos)
			}
			pos = append(pos, a)
		default:
			pos = append(pos, a)
		}
	}
	// positional returns the argument at position i: opaque from a `*x`
	// argument on, whose length is unknown.
	positional := func(i int) (syntax.Expr, bool) {
		if i >= len(pos) || (splat >= 0 && i >= splat) {
			return syntax.Expr{}, false
		}
		return pos[i], true
	}
	opaque := syntax.Expr{Kind: syntax.ExprOther}
	out := syntax.Expr{Kind: syntax.ExprConcat}
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			out.Args = append(out.Args, syntax.Expr{Kind: syntax.ExprString, Text: lit.String()})
			lit.Reset()
		}
	}
	next := 0
	for i := 0; i < len(tmpl); i++ {
		c := tmpl[i]
		switch {
		case (c == '{' || c == '}') && i+1 < len(tmpl) && tmpl[i+1] == c:
			lit.WriteByte(c)
			i++
		case c == '}':
			return syntax.Expr{}, false
		case c == '{':
			end := strings.IndexByte(tmpl[i:], '}')
			if end < 0 {
				return syntax.Expr{}, false
			}
			field := tmpl[i+1 : i+end]
			i += end
			spec := false // a format spec, conversion or alignment: any text
			if j := strings.IndexAny(field, ":!,"); j >= 0 {
				field, spec = field[:j], true
			}
			field = strings.TrimSpace(field)
			arg := opaque
			switch {
			case field == "":
				if a, ok := positional(next); ok {
					arg = a
				}
				next++
			case isDigits(field):
				if a, ok := positional(atoi(field)); ok {
					arg = a
				}
			default:
				if a, ok := kw[field]; ok {
					arg = a
				}
			}
			arg.Key = ""
			if spec {
				arg = opaque
			}
			flush()
			out.Args = append(out.Args, arg)
		default:
			lit.WriteByte(c)
		}
	}
	flush()
	return out, true
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func atoi(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		n = n*10 + int(s[i]-'0')
		if n > 1<<20 {
			return n
		}
	}
	return n
}
