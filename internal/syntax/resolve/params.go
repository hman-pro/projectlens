package resolve

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// Parameters (spec 011 FR-004, research R6, R7, R8): a parameter takes the
// arguments at every call site of its function in the member, followed up
// to MaxHops hops. Anything that may call the function with arguments the
// member's code does not show (a library base, a decorator, the function
// escaping as a value, a construction the index does not see) opens the
// set.

// MaxHops bounds the parameter call sites followed from a query.
const MaxHops = 3

// inertBases are base names outside the project that call none of a
// subtype's methods.
var inertBases = map[string]map[string]bool{
	"python": set("object", "ABC", "Protocol", "Generic"),
	"csharp": set("object", "Object"),
}

// paramIndex holds what the parameter rule needs beyond the call index,
// built on first use.
type paramIndex struct {
	entries map[*parser.Symbol]*entry
	types   map[classKey][]*entry // the type entries of each type
	sites   map[*entry][]callRef  // each candidate's call references
	// called: by language and called name, the projects with a call of it.
	called map[langName]map[string]bool
	// Names used as a value, not called (a callee is followed by `(`):
	//   - values: in a recorded expression, a name that is no local of its
	//     scope, or an attribute of a receiver other than self/this;
	//   - attrs: in the source text, after a dot whose receiver is not
	//     self/this, or quoted;
	//   - bare: C# names not after a dot (recorded or in the source);
	//   - members: by type, its self/this attributes and C# bare names
	//     (recorded or in its source), Python bare names in its body;
	//   - generics: C# names in a type argument or typeof(...);
	//   - plain: names of call references that are no constructor
	//     reference (a Python class called by a lowercase name).
	values, attrs, bare, generics, plain map[langName]bool
	members                              map[memberKey]bool
	// thisInit: C# types with a constructor that chains `this(...)`.
	thisInit map[classKey]bool
	// newTyped: C# type names built by a target-typed `new(...)` with
	// arguments; newUntyped: projects with one of no known type.
	newTyped   map[langName]bool
	newUntyped map[string]bool
	// dynNew: Python types with a method that builds cls(...),
	// type(x)(...) or x.__class__(...).
	dynNew map[classKey]bool
	// dynCall: Python types with a method that reads getattr(self, name)
	// of a computed name; dynAll: getattr(x, name) of another object.
	dynCall map[classKey]bool
	dynAll  bool
	// anyRecv: by language and name, the untyped call references whose
	// receiver the resolver does not follow, so they may run any method so
	// named: a computed receiver (`f().m()`, `new T().M()`), or (Python)
	// an object a project module binds and another imports
	// (`from m import obj; obj.m()`).
	anyRecv map[langName][]callRef
}

// memberKey names member name of type k.
type memberKey struct {
	k    classKey
	name string
}

// bindID returns the id of a query's Bind (0 for none).
func (ev *evaluator) bindID(b map[string]ArgRef) int {
	if len(b) == 0 {
		return 0
	}
	names := make([]string, 0, len(b))
	for n := range b {
		names = append(names, n)
	}
	sort.Strings(names)
	var k strings.Builder
	for _, n := range names {
		r := b[n]
		fmt.Fprintf(&k, "%s\x00%s\x00%d:%d\x01", n, r.File, r.Pos.Line, r.Pos.Col)
	}
	if id, ok := ev.bindIDs[k.String()]; ok {
		return id
	}
	ev.binds = append(ev.binds, b)
	ev.bindIDs[k.String()] = len(ev.binds)
	return len(ev.binds)
}

// parameter is a parameter l of scope s: a frame of s binds it to a call's
// argument (a call result's candidate); else the query's Bind binds it on
// the query's own scope (wrapper hop 1, research R8); else its call sites
// in the member give its values.
func (ev *evaluator) parameter(s at, l syntax.Local) result {
	var r result
	switch {
	case s.frame > 0:
		fr := &ev.frames[s.frame-1]
		if got, ok := fr.params[l.Name]; ok && fr.file == s.file && fr.sym == s.sym {
			return got
		}
		r = openResult(ReasonUnknownBinding) // bound implicitly (self, cls)
	case s.bind > 0 && s.hops == 0:
		if ref, ok := ev.binds[s.bind-1][l.Name]; ok {
			r = ev.argument(ref)
			break
		}
		fallthrough
	default:
		r = ev.callSites(s, l)
	}
	r = r.withForm(formParameter, l.Name)
	r.foreign = true
	return r
}

// argument is the value of the call-site argument at ref, evaluated in its
// call's scope one hop from the query: open ambiguous_call when no call or
// several calls hold an argument there.
func (ev *evaluator) argument(ref ArgRef) result {
	v := ev.v
	fi, ok := v.byPath[ref.File]
	if !ok || len(v.args[fi][ref.Pos]) != 1 {
		return openResult(ReasonAmbiguousCall)
	}
	hit := v.args[fi][ref.Pos][0]
	c := v.r.files[fi].Calls[hit.call]
	s := at{file: fi, sym: c.FromSymbol, init: v.b.fieldDeclarator(fi, c.FromSymbol), hops: 1}
	return ev.expr(s, c.Expr.Args[hit.arg])
}

// callSites is the union of the arguments that the call sites of the
// function at s give its parameter l, each evaluated in its call's scope
// one hop further. Open: past MaxHops, a variadic parameter, a function
// something unseen may call (paramOpen), a call site that binds nothing or
// cannot be found; no call site is open no_call_site.
func (ev *evaluator) callSites(s at, l syntax.Local) result {
	v := ev.v
	if s.hops >= MaxHops || l.Variadic || s.sym < 0 {
		return openResult(ReasonUnknownBinding)
	}
	pi := v.params()
	f := &v.r.files[s.file]
	fn, ok := pi.entries[&f.Symbols[s.sym]]
	if !ok {
		return openResult(ReasonNoCallSite)
	}
	if ev.paramOpen(fn) {
		return openResult(ReasonUnknownBinding)
	}
	refs := ev.siteRefs(fn)
	if len(refs) == 0 {
		return openResult(ReasonNoCallSite)
	}
	var rs []result
	seen := map[[2]int]bool{}
	for _, cr := range refs {
		calls := v.siteCalls(cr)
		if len(calls) == 0 {
			return openResult(ReasonUnknownBinding) // a reference with no call fact
		}
		for _, sc := range calls {
			if seen[[2]int{cr.c.file, sc.key}] {
				continue
			}
			seen[[2]int{cr.c.file, sc.key}] = true
			c := sc.c
			cs := at{file: cr.c.file, sym: c.FromSymbol, init: v.b.fieldDeclarator(cr.c.file, c.FromSymbol), hops: s.hops + 1}
			r, ok := ev.bindParam(cs, argsOf(c.Expr), s.file, s.sym, ev.siteOffset(fn, cr, c.Expr), l)
			if !ok {
				r = openResult(ReasonUnknownBinding) // the receiver (self)
			}
			rs = append(rs, r)
		}
	}
	return union(rs)
}

// paramOpen reports whether something the member's code does not show may
// call fn: a library base of its type (any type up from it), a Python
// decorator that may wrap or register it or a module rebinding of it, a
// call of its name in another project of the member, fn escaping as a
// value, or a construction of its type the index does not see.
func (ev *evaluator) paramOpen(fn *entry) bool {
	v, pi := ev.v, ev.v.params()
	sym := fn.sym
	py := fn.lang == "python"
	ctor := sym.Kind == "constructor" || typeKinds[sym.Kind] || (py && sym.Name == "__init__")
	var owner classKey
	hasOwner := false
	switch {
	case typeKinds[sym.Kind]:
		owner, hasOwner = typeKey(fn.lang, sym), true
	case sym.Receiver != "":
		owner, hasOwner = classKey{fn.lang, fn.project, sym.Package, sym.Receiver}, true
	}
	if hasOwner && ev.libraryAbove(owner) {
		return true
	}
	if py {
		// Python syntax calls a dunder method; getattr of a computed name
		// may call any method or function.
		if strings.HasPrefix(sym.Name, "__") && strings.HasSuffix(sym.Name, "__") && sym.Name != "__init__" || pi.dynAll {
			return true
		}
		if hasOwner {
			for _, ck := range v.b.hierarchy(owner) {
				if pi.dynCall[ck] {
					return true
				}
			}
		}
		for _, d := range decorators(sym) {
			if !plainDecorators[d] {
				return true
			}
		}
		if sym.Receiver == "" && ev.moduleRebinds(fn.file, sym.Name) {
			return true
		}
	}
	names := []string{sym.Name}
	if ctor && hasOwner {
		simple, _ := splitLast(owner.chain)
		names = append(names, simple)
	}
	for _, n := range names {
		for p := range pi.called[langName{fn.lang, n}] {
			if p != fn.project {
				return true
			}
		}
	}
	if !ctor {
		// fn escapes as a value: whoever calls it is not seen.
		k := langName{fn.lang, sym.Name}
		if pi.values[k] || pi.attrs[k] || !py && strings.Contains(" "+sym.Signature+" ", " static ") && pi.bare[k] {
			return true
		}
		if hasOwner {
			for _, ck := range v.b.hierarchy(owner) {
				if pi.members[memberKey{ck, sym.Name}] {
					return true
				}
			}
		}
		return false
	}
	simple, _ := splitLast(owner.chain)
	k := langName{fn.lang, simple}
	if pi.values[k] {
		return true // the type escapes as a value: built where it is not seen
	}
	if py {
		if pi.plain[k] {
			return true
		}
		for _, ck := range v.b.hierarchy(owner) {
			if pi.dynNew[ck] {
				return true
			}
		}
		return false
	}
	// C#: a subtype runs a constructor through its base(...) initializer,
	// written or implicit; this(...) chains one; a target-typed new(...),
	// dependency injection or reflection builds the type unseen.
	if len(v.b.children[owner]) > 0 || pi.thisInit[owner] || pi.generics[k] || pi.newTyped[k] || pi.newUntyped[fn.project] {
		return true
	}
	for _, t := range v.crossSubs[k] {
		if t != owner {
			return true
		}
	}
	return false
}

// libraryAbove reports whether k or a type up from it has a base outside
// the project (or found only by a guess) that may call its methods.
func (ev *evaluator) libraryAbove(k classKey) bool {
	v := ev.v
	seen := map[classKey]bool{}
	var up func(k classKey) bool
	up = func(k classKey) bool {
		if seen[k] {
			return false
		}
		seen[k] = true
		for _, n := range v.unresolvedBases[k] {
			if !inertBases[k.lang][n] {
				return true
			}
		}
		for _, bk := range v.r.bases[k] {
			if up(bk) {
				return true
			}
		}
		return false
	}
	return up(k)
}

// siteRefs returns the call references that may run fn: those whose
// candidates hold fn or a method fn overrides (a definition of its name up
// from its type), those of its name on a receiver the resolver does not
// follow (a method), and for a Python __init__ those that build a subtype
// declaring no __init__ of its own. They are sorted by file path and
// reference, so the first open reason does not depend on file order.
func (ev *evaluator) siteRefs(fn *entry) []callRef {
	v, pi := ev.v, ev.v.params()
	out := append([]callRef(nil), pi.sites[fn]...)
	if fn.sym.Receiver != "" && fn.sym.Kind != "constructor" {
		if fn.sym.Name != "__init__" {
			out = append(out, pi.anyRecv[langName{fn.lang, fn.sym.Name}]...)
		}
		owner := classKey{fn.lang, fn.project, fn.sym.Package, fn.sym.Receiver}
		py := fn.lang == "python"
		if py && fn.sym.Name == "__init__" {
			seen := map[classKey]bool{}
			var down func(k classKey)
			down = func(k classKey) {
				for _, ck := range v.b.children[k] {
					if seen[ck] || ev.declares(ck, "__init__") {
						continue
					}
					seen[ck] = true
					for _, te := range pi.types[ck] {
						out = append(out, pi.sites[te]...)
					}
					down(ck)
				}
			}
			down(owner)
		} else {
			seen := map[classKey]bool{owner: true}
			var up func(k classKey)
			up = func(k classKey) {
				for _, bk := range v.r.bases[k] {
					if seen[bk] {
						continue
					}
					seen[bk] = true
					for _, e := range v.r.members[bk] {
						if e.sym.Name == fn.sym.Name && callableKinds[e.sym.Kind] && e.sym.Kind != "constructor" {
							out = append(out, pi.sites[e]...)
						}
					}
					up(bk)
				}
			}
			up(owner)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := v.r.files[out[i].c.file].Path, v.r.files[out[j].c.file].Path
		if a != b {
			return a < b
		}
		return out[i].ref < out[j].ref
	})
	return out
}

// declares reports whether type k declares a member named n.
func (ev *evaluator) declares(k classKey, n string) bool {
	for _, e := range ev.v.r.members[k] {
		if e.sym.Name == n {
			return true
		}
	}
	return false
}

// siteCall is a call fact of a call site; key tells it apart in its file
// (a Calls index, or -1-i for Constructions[i]).
type siteCall struct {
	key int
	c   syntax.Call
}

// siteCalls returns the call facts of reference cr (a C# constructor
// reference's are constructions): same scope, line and called name, those
// whose receiver is written as the reference's qualifier when any is.
func (v *ValueIndex) siteCalls(cr callRef) []siteCall {
	f := &v.r.files[cr.c.file]
	ref := f.Refs[cr.ref]
	facts, idx, news := f.Calls, v.scopeCalls[cr.c.file][ref.FromSymbol], false
	if ref.IsConstructor && f.Language == "csharp" {
		facts, idx, news = f.Constructions, v.scopeNews[cr.c.file][ref.FromSymbol], true
	}
	var all, same []siteCall
	for _, ci := range idx {
		c := facts[ci]
		if c.Line != ref.Line || c.Expr.Text != ref.Name {
			continue
		}
		sc := siteCall{key: ci, c: c}
		if news {
			sc.key = -1 - ci
		}
		all = append(all, sc)
		if q, ok := qualifierOf(c.Expr.Recv, f.Language); ok && q == ref.Qualifier {
			same = append(same, sc)
		}
	}
	if len(same) > 0 {
		return same
	}
	return all
}

// siteOffset is the number of leading parameters of fn call e binds
// implicitly through reference cr: a Python method's self through an
// instance or a construction (not through its type), cls for a
// classmethod, none for a staticmethod; a C# extension method's `this`
// parameter on an instance call.
func (ev *evaluator) siteOffset(fn *entry, cr callRef, e syntax.Expr) int {
	ref := ev.v.r.files[cr.c.file].Refs[cr.ref]
	switch {
	case fn.lang != "python":
		return ev.offset(fn, e.Recv != nil && !ev.byType(cr, ref))
	case fn.sym.Kind != "method":
		return 0
	case ref.IsConstructor || fn.sym.Name == "__init__" && ref.Name != "__init__":
		return 1 // a construction binds self
	case ref.Qualifier == "self" || ref.Qualifier == "super()":
		return ev.offset(fn, true)
	case ref.Qualifier == "cls":
		return ev.offset(fn, false)
	}
	return ev.offset(fn, e.Recv != nil && !ev.byType(cr, ref))
}

// byType reports whether reference ref's qualifier names a type, as
// written or through an import (the call goes through the type, not an
// instance).
func (ev *evaluator) byType(cr callRef, ref syntax.Reference) bool {
	v := ev.v
	q := ref.Qualifier
	if q == "" || q == "self" || q == "this" || q == "base" || q == "super()" {
		return false
	}
	first, _, _ := strings.Cut(q, ".")
	sym := ref.FromSymbol
	if sym >= 0 && v.b.isLocal(cr.c.file, sym, first) {
		return false
	}
	paths := []string{q}
	if bound, ok := v.r.boundPaths(cr.c, q); ok {
		paths = bound
	}
	for _, p := range paths {
		tname, prefix := splitLast(p)
		if types, _ := v.r.steps(cr.c, tname, filter{kinds: qualifierTypeKinds, where: pathSuffix(prefix)}, false); len(types) > 0 {
			return true
		}
	}
	return false
}

// params builds the parameter index on first use.
func (v *ValueIndex) params() *paramIndex {
	if v.pi != nil {
		return v.pi
	}
	pi := &paramIndex{
		entries: map[*parser.Symbol]*entry{}, types: map[classKey][]*entry{}, sites: map[*entry][]callRef{},
		called: map[langName]map[string]bool{}, values: map[langName]bool{}, attrs: map[langName]bool{},
		bare: map[langName]bool{}, generics: map[langName]bool{}, plain: map[langName]bool{}, members: map[memberKey]bool{},
		thisInit: map[classKey]bool{},
		newTyped: map[langName]bool{}, newUntyped: map[string]bool{}, dynNew: map[classKey]bool{},
		dynCall: map[classKey]bool{}, anyRecv: map[langName][]callRef{},
	}
	v.pi = pi
	for _, es := range v.r.byName {
		for _, e := range es {
			pi.entries[e.sym] = e
			if typeKinds[e.sym.Kind] {
				k := typeKey(e.lang, e.sym)
				pi.types[k] = append(pi.types[k], e)
			}
		}
	}
	for _, crs := range v.calls {
		for _, cr := range crs {
			for _, e := range cr.cands {
				pi.sites[e] = append(pi.sites[e], cr)
			}
			if cr.outcome == outByName && (v.computedRecv(cr) || cr.c.lang == "python" && len(cr.cands) == 0 && v.viaModule(cr)) {
				k := langName{cr.c.lang, v.r.files[cr.c.file].Refs[cr.ref].Name}
				pi.anyRecv[k] = append(pi.anyRecv[k], cr)
			}
		}
	}
	for fi := range v.r.files {
		v.indexParamFacts(fi)
	}
	return pi
}

// viaModule reports whether Python call reference cr's qualifier is
// bound by an import to a name a project module binds that is no module
// itself: an object of unknown type.
func (v *ValueIndex) viaModule(cr callRef) bool {
	q := cr.qual
	if q == "" {
		return false
	}
	paths, bound := v.r.boundPaths(cr.c, q)
	if !bound {
		return false
	}
	mods := v.b.pyFiles[cr.c.project]
	for _, p := range paths {
		for {
			last, prefix := splitLast(p)
			if prefix == "" || last == "" {
				break
			}
			if _, isMod := mods[p]; isMod {
				break
			}
			if _, ok := mods[prefix]; ok {
				return true
			}
			p = prefix
		}
	}
	return false
}

// computedRecv reports whether call reference cr has no qualifier while a
// call fact of it has a receiver: a computed one.
func (v *ValueIndex) computedRecv(cr callRef) bool {
	if cr.qual != "" {
		return false
	}
	for _, sc := range v.siteCalls(cr) {
		if sc.c.Expr.Recv != nil {
			return true
		}
	}
	return false
}

// indexParamFacts adds file fi's facts to the parameter index.
func (v *ValueIndex) indexParamFacts(fi int) {
	pi := v.pi
	f := &v.r.files[fi]
	lang, proj := f.Language, v.b.fileProject(fi)
	for _, ref := range f.Refs {
		if ref.Kind != syntax.RefCall {
			continue
		}
		k := langName{lang, ref.Name}
		if pi.called[k] == nil {
			pi.called[k] = map[string]bool{}
		}
		pi.called[k][proj] = true
		if !ref.IsConstructor {
			pi.plain[k] = true
		}
	}
	val := func(sym int, e syntax.Expr) { v.valueNames(fi, sym, e, false) }
	for _, c := range f.Calls {
		v.valueNames(fi, c.FromSymbol, c.Expr, false)
		if lang == "csharp" && c.Expr.Text == "this" && c.Expr.Recv == nil && c.FromSymbol >= 0 {
			if s := &f.Symbols[c.FromSymbol]; s.Kind == "constructor" {
				pi.thisInit[classKey{lang, s.Project, s.Package, s.Receiver}] = true
			}
		}
		if lang == "python" && c.FromSymbol >= 0 && dynamicNew(c.Expr) {
			if k, ok := v.b.owner(fi, c.FromSymbol); ok {
				pi.dynNew[k] = true
			}
		}
		if e := c.Expr; lang == "python" && e.Text == "getattr" && e.Recv == nil && len(e.Args) >= 2 && e.Args[1].Kind != syntax.ExprString {
			k, ok := v.b.owner(fi, c.FromSymbol)
			if r := e.Args[0]; ok && r.Kind == syntax.ExprName && r.Recv == nil && r.Text == "self" {
				pi.dynCall[k] = true
			} else {
				pi.dynAll = true
			}
		}
	}
	for _, a := range f.Assigns {
		val(a.FromSymbol, a.Value)
		v.targetNew(proj, a.Type, a.Value)
	}
	for _, fd := range f.Fields {
		if fd.Value != nil {
			val(fd.FromSymbol, *fd.Value)
			v.targetNew(proj, fd.Type, *fd.Value)
		}
	}
	for _, r := range f.Returns {
		val(r.FromSymbol, r.Value)
		v.targetNew(proj, "", r.Value)
	}
	for _, l := range f.Locals {
		if l.Default != nil {
			val(l.FromSymbol, *l.Default)
		}
	}
	for _, c := range append(append([]syntax.Call(nil), f.Calls...), f.Constructions...) {
		for _, a := range c.Expr.Args {
			v.targetNew(proj, "", a)
		}
	}
	for _, c := range f.Constructions {
		v.valueNames(fi, c.FromSymbol, c.Expr, false)
	}
	for i := range f.Symbols {
		s := &f.Symbols[i]
		if lang == "python" {
			// A decorator is called with the function: an unseen call site.
			for _, d := range decorators(s) {
				d, _, _ = strings.Cut(d, "(")
				last, _ := splitLast(d)
				pi.values[langName{lang, last}] = true
			}
		}
		switch {
		case typeKinds[s.Kind]:
			k := typeKey(lang, s)
			v.tokens(lang, s.Body, &k)
		case s.Receiver == "":
			v.tokens(lang, s.Body, nil)
		}
	}
}

// dynamicNew reports whether Python call e builds an instance of a type it
// does not name: cls(...), type(x)(...), x.__class__(...).
func dynamicNew(e syntax.Expr) bool {
	switch {
	case e.Text == "cls" && e.Recv == nil, e.Text == "__class__":
		return true
	case e.Text == "" && e.Recv != nil && e.Recv.Kind == syntax.ExprCall && e.Recv.Text == "type":
		return true
	}
	return false
}

// targetNew records a C# target-typed `new(...)` with arguments in e: its
// type is typ when e is the value itself, else unknown.
func (v *ValueIndex) targetNew(proj, typ string, e syntax.Expr) {
	if e.Kind == syntax.ExprCall && e.New && e.Text == "" {
		if len(e.Args) > 0 {
			if typ == "" {
				v.pi.newUntyped[proj] = true
			} else {
				simple, _ := splitLast(typ)
				v.pi.newTyped[langName{"csharp", simple}] = true
			}
		}
		typ = ""
	}
	if e.Recv != nil {
		v.targetNew(proj, "", *e.Recv)
	}
	for _, a := range e.Args {
		v.targetNew(proj, "", a)
	}
}

// valueNames records the names expression e at scope sym of file fi uses
// as a value: a name that is no local of the scope (in C# a member of the
// enclosing type, or a static one), an attribute (of its type for a
// self/this receiver); a call's callee is not a value, and neither is a
// name as a receiver (recv).
func (v *ValueIndex) valueNames(fi, sym int, e syntax.Expr, recv bool) {
	lang := v.r.files[fi].Language
	switch e.Kind {
	case syntax.ExprName:
		switch {
		case recv || sym >= 0 && v.b.isLocal(fi, sym, e.Text):
		case lang == "csharp":
			v.pi.bare[langName{lang, e.Text}] = true
			if k, ok := v.b.owner(fi, sym); ok {
				v.pi.members[memberKey{k, e.Text}] = true
			}
		default:
			v.pi.values[langName{lang, e.Text}] = true
		}
	case syntax.ExprAttr:
		if r := e.Recv; r != nil && r.Kind == syntax.ExprName && r.Recv == nil && r.Text == selfName(lang) {
			if k, ok := v.b.owner(fi, sym); ok {
				v.pi.members[memberKey{k, e.Text}] = true
				break
			}
		}
		v.pi.values[langName{lang, e.Text}] = true
	}
	if e.Recv != nil {
		v.valueNames(fi, sym, *e.Recv, true)
	}
	for _, a := range e.Args {
		v.valueNames(fi, sym, a, false)
	}
}

// tokens records the identifiers of source text src not followed by `(`:
// after `self.`/`this.`, or not after a dot, as members of type k when src
// is its body; else after a dot or quoted (attrs); C# ones not after a dot
// (bare). C# names in a type argument list or typeof(...) are generics.
func (v *ValueIndex) tokens(lang, src string, k *classKey) {
	pi := v.pi
	isID := func(c byte) bool {
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
	}
	back := func(i int) int { // the index before i skipping blanks
		for i--; i >= 0 && (src[i] == ' ' || src[i] == '\t'); i-- {
		}
		return i
	}
	self := selfName(lang)
	for i := 0; i < len(src); {
		c := src[i]
		if !isID(c) || c >= '0' && c <= '9' {
			i++
			continue
		}
		j := i
		for j < len(src) && isID(src[j]) {
			j++
		}
		name := src[i:j]
		n := j
		for n < len(src) && (src[n] == ' ' || src[n] == '\t') {
			n++
		}
		var next, prev byte
		if n < len(src) {
			next = src[n]
		}
		p := back(i)
		if p >= 0 {
			prev = src[p]
		}
		key := langName{lang, name}
		if next != '(' {
			switch {
			case prev == '.':
				// The receiver: self/this (a member of k), else any object.
				e := p
				for e > 0 && isID(src[e-1]) {
					e--
				}
				if k != nil && src[e:p] == self {
					pi.members[memberKey{*k, name}] = true
				} else {
					pi.attrs[key] = true
				}
			case prev == '"' || prev == '\'':
				pi.attrs[key] = true
			default:
				// C#: a method group of k, or (static) of any type; Python: a
				// class-body name of k.
				if lang == "csharp" {
					pi.bare[key] = true
				}
				if k != nil {
					pi.members[memberKey{*k, name}] = true
				}
			}
		}
		if lang == "csharp" && (prev == '<' || next == '>' || next == ',' && prev == ',' ||
			prev == '(' && strings.HasSuffix(strings.TrimRight(src[:i], " \t("), "typeof")) {
			pi.generics[key] = true
		}
		i = j
	}
}
