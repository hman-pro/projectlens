package resolve

import (
	"sort"
	"strings"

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
// pass. It is not safe for concurrent use.
type ValueIndex struct {
	r *resolver
	b *binder

	built  bool
	byPath map[string]int
	args   []map[syntax.Pos][]argAt // by file: the call arguments starting at a position
	// Augmented bindings, which the binder leaves out (receiver typing
	// ignores them): of a name in a scope, of a field of a type, and of a
	// field through another object.
	augName    []map[int]map[string]bool // by file, FromSymbol, then name
	augField   map[classKey]map[string]bool
	augOutside map[outsideKey]bool
	consts     map[constKey]string // class-body string constants
}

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
	v.augName = make([]map[int]map[string]bool, len(files))
	v.augField = map[classKey]map[string]bool{}
	v.augOutside = map[outsideKey]bool{}
	v.consts = map[constKey]string{}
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
		v.augName[fi] = map[int]map[string]bool{}
		for _, a := range f.Assigns {
			if !a.Aug {
				continue
			}
			if v.augName[fi][a.FromSymbol] == nil {
				v.augName[fi][a.FromSymbol] = map[string]bool{}
			}
			v.augName[fi][a.FromSymbol][a.Target] = true
			// C#: `x += v` in a member that declares no x augments a field,
			// as the binder takes `x = v` there.
			if f.Language == "csharp" && a.FromSymbol >= 0 && len(v.b.locals[fi][a.FromSymbol][a.Target]) == 0 {
				if k, ok := v.b.owner(fi, a.FromSymbol); ok {
					v.markAugField(k, a.Target)
				}
			}
		}
		for _, fd := range f.Fields {
			switch {
			case !fd.Aug:
			case fd.Outside:
				v.augOutside[outsideKey{f.Language, proj, fd.Name}] = true
			default:
				if k, ok := v.b.owner(fi, fd.FromSymbol); ok {
					v.markAugField(k, fd.Name)
				}
			}
		}
		for _, c := range f.Constants {
			k := constKey{f.Language, proj, c.Class, c.Name}
			if _, dup := v.consts[k]; !dup {
				v.consts[k] = c.Value
			}
		}
	}
}

func (v *ValueIndex) markAugField(k classKey, name string) {
	if v.augField[k] == nil {
		v.augField[k] = map[string]bool{}
	}
	v.augField[k][name] = true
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
	ev := &evaluator{v: v, memo: map[any]result{}, stack: map[any]bool{}}
	for i, q := range qs {
		out[i] = ev.query(q)
	}
	return out
}

// evaluator evaluates the queries of one ValueSets call; results are
// memoised per name scope and per field.
type evaluator struct {
	v     *ValueIndex
	memo  map[any]result
	stack map[any]bool
}

// scopeName and fieldName are the memo and cycle keys.
type (
	scopeName struct {
		file, sym int
		init      bool
		name      string
	}
	fieldName struct {
		k    classKey
		name string
	}
)

// at is where an expression is evaluated: symbol sym of file file (-1:
// module level); init says the code is a C# declarator's initializer (see
// binder.primary).
type at struct {
	file, sym int
	init      bool
}

// val is one value under evaluation. bare marks a literal or other
// expression that is the whole value: opaque as a part of a value, open as
// a whole.
type val struct {
	parts []Part
	bare  bool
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

// query evaluates one query: the argument of the one call in File whose
// argument starts at Arg, in the call's scope.
func (ev *evaluator) query(q ValueQuery) ValueSet {
	v := ev.v
	fi, ok := v.byPath[q.File]
	if !ok || len(v.args[fi][q.Arg]) != 1 {
		return ValueSet{Reason: ReasonAmbiguousCall}
	}
	hit := v.args[fi][q.Arg][0]
	c := v.r.files[fi].Calls[hit.call]
	s := at{fi, c.FromSymbol, v.b.fieldDeclarator(fi, c.FromSymbol)}
	r := ev.expr(s, c.Expr.Args[hit.arg])
	if !r.open {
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
	case syntax.ExprNull:
		return result{} // adds no value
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
		return product(rs)
	case syntax.ExprName:
		return ev.name(s, e)
	case syntax.ExprAttr:
		if e.Recv != nil && e.Recv.Kind == syntax.ExprName && e.Recv.Recv == nil && e.Recv.Text == selfName(lang) {
			if k, ok := ev.v.b.owner(s.file, s.sym); ok {
				return ev.member(k, e.Text)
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

// callResult is the call-result hook (U7): a call that is no
// `.format`/`string.Format`. Until call results are followed it is a leaf
// marked as a call.
func (ev *evaluator) callResult(_ at, e syntax.Expr) result {
	return leafResult(e, true)
}

// parameter is the parameter hook (U8): a parameter l of scope s. Until
// call sites are followed it is open.
func (ev *evaluator) parameter(_ at, l syntax.Local) result {
	r := openResult(ReasonUnknownBinding).withForm(formParameter, l.Name)
	r.foreign = true
	return r
}

// name evaluates a bare name at s: a local of the function, else (Python) a
// module-level name of the file, else (C#) a constant or field of the
// enclosing type, else a leaf.
func (ev *evaluator) name(s at, e syntax.Expr) result {
	b, n := ev.v.b, e.Text
	py := ev.v.r.files[s.file].Language == "python"
	// A Python function that augments a name binds it.
	if s.sym >= 0 && (b.isLocalIn(s.file, s.sym, n, s.init) || (py && ev.v.augName[s.file][s.sym][n])) {
		return ev.scoped(s, n, true)
	}
	if py {
		if b.assigned(s.file, -1, n) || b.declaredAt(s.file, -1, n) || ev.v.augName[s.file][-1][n] {
			return ev.scoped(at{s.file, -1, false}, n, false)
		}
		return leafResult(e, false)
	}
	if k, ok := b.owner(s.file, s.sym); ok && ev.inHierarchy(k, n) {
		return ev.member(k, n)
	}
	return leafResult(e, false)
}

// scoped evaluates the bindings of name n in scope s: a function's
// parameter (form parameter) or other local (form local), or a Python
// module-level name (no form).
func (ev *evaluator) scoped(s at, n string, local bool) result {
	key := scopeName{s.file, s.sym, s.init, n}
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
			addLocals(at{p.file, p.sym, false}, b.locals[p.file][p.sym][n])
		}
	}
	if ev.v.augName[s.file][s.sym][n] {
		return openResult(ReasonUnknownBinding), param
	}
	return nonEmpty(union(rs)), param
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
	if b.memberVariable(k, n) {
		return true
	}
	for _, ck := range b.hierarchy(k) {
		if ev.v.augField[ck][n] {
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
// field rule.
func (ev *evaluator) member(k classKey, n string) result {
	if r, ok := ev.constant(k, n); ok {
		return r
	}
	return ev.field(k, n)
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
	if len(owners) == 0 || b.outside[outsideKey{k.lang, k.project, n}] || v.augOutside[outsideKey{k.lang, k.project, n}] {
		return result{}, false
	}
	var rs []result
	for _, ck := range b.hierarchy(k) {
		if v.augField[ck][n] {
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
func (ev *evaluator) field(k classKey, n string) result {
	key := fieldName{k, n}
	if r, ok := ev.memo[key]; ok {
		return r
	}
	if ev.stack[key] {
		return openResult(ReasonUnknownBinding) // a cycle
	}
	ev.stack[key] = true
	r := ev.fieldBindings(k, n).withForm(formField, n)
	delete(ev.stack, key)
	r.foreign = true
	ev.memo[key] = r
	return r
}

func (ev *evaluator) fieldBindings(k classKey, n string) result {
	v, b := ev.v, ev.v.b
	ok := outsideKey{k.lang, k.project, n}
	if b.outside[ok] || v.augOutside[ok] {
		return openResult(ReasonUnknownBinding)
	}
	hier := b.hierarchy(k)
	for _, ck := range hier {
		if v.augField[ck][n] {
			return openResult(ReasonUnknownBinding)
		}
	}
	var rs []result
	for _, ck := range hier {
		for _, fb := range b.fields[ck] {
			if fb.name != n || fb.value == nil {
				continue
			}
			s := at{fb.file, fb.at, fb.init || b.fieldDeclarator(fb.file, fb.at)}
			rs = append(rs, ev.expr(s, *fb.value))
		}
	}
	return nonEmpty(union(rs))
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
// each, in order, open when one is or when more than MaxValues result.
func product(rs []result) result {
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
				parts := make([]Part, 0, len(a.parts)+len(p.parts))
				parts = append(append(parts, a.parts...), p.parts...)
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

// normalize merges adjacent literal parts of each value (an empty literal
// stays only as a value's single part), then sorts and deduplicates the
// values.
func normalize(vs []val) []val {
	seen := map[string]bool{}
	out := make([]val, 0, len(vs))
	for _, x := range vs {
		x.parts = mergeLits(x.parts)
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
	return b.String()
}

// formatConcat interprets Python `"...".format(args)` and C#
// `string.Format("...", args)` as a concatenation: each `{}`, `{0}` or
// `{name}` placeholder (a format spec or alignment dropped) becomes its
// argument, or an opaque part when no argument matches; `{{` and `}}` are
// braces. ok is false for any other call or a malformed template.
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
	for _, a := range args {
		if a.Key != "" {
			kw[a.Key] = a
		} else {
			pos = append(pos, a)
		}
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
			if j := strings.IndexAny(field, ":!,"); j >= 0 {
				field = field[:j]
			}
			field = strings.TrimSpace(field)
			arg := opaque
			switch {
			case field == "":
				if next < len(pos) {
					arg = pos[next]
				}
				next++
			case isDigits(field):
				if n := atoi(field); n < len(pos) {
					arg = pos[n]
				}
			default:
				if a, ok := kw[field]; ok {
					arg = a
				}
			}
			arg.Key = ""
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
