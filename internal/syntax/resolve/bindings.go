package resolve

import (
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// binder holds the binding facts that give a receiver its types (T027):
// the assignments and declarations of a name in a function or at module
// level, and the values and annotations a type gives its fields. The
// resolver uses it for typed receivers (spec 005: their call reaches each
// effective type's method, never one picked by name) and the linker for
// outbound calls (one candidate per bound type).
type binder struct {
	r        *resolver
	assigns  []map[int][]syntax.Assign           // by file, then FromSymbol
	locals   []map[int]map[string][]syntax.Local // by file, FromSymbol, then name
	fields   map[classKey][]fieldBinding         // by the type whose field is bound
	outside  map[outsideKey]bool                 // fields assigned through another object
	ctor     map[classKey][]scope                // C#: the scopes of a type's primary-constructor parameters
	children map[classKey][]classKey             // the project's subtypes of a type
	pyFiles  map[string]map[string]int           // project -> Python module -> file
	globals  map[string][]syntax.Reference       // project -> its C# `global using` directives
}

// fieldBinding is one binding of a field: a Field fact, or (C#) an Assign
// of a member to a name it does not declare. sym is the symbol that binds
// it, whose parameters a value may name.
type fieldBinding struct {
	file int
	sym  int
	// at is the symbol the binding sits in (its fact's FromSymbol), where
	// the value's names are evaluated (spec 011); sym is -1 for an object
	// initializer's binding, whose value names no parameter of the type.
	at    int
	name  string
	value *syntax.Expr
	union []string
	typ   string // a C# declarator's declared type (Field.Type)
	// declares: typ is the field's declared type (a Field fact), not only a
	// hint for a target-typed `new()`.
	declares bool
	// init: value is the initializer of a C# field, property or event
	// declarator (`IRepo _r = repo;`, `IRepo R { get; } = repo;`), where
	// primary-constructor parameters are never hidden by members.
	init bool
}

// scope is a binding scope: symbol sym of file file (-1: module level).
type scope struct{ file, sym int }

// outsideKey names a field by language, project and name: an assignment
// through another object (`x.f = v`) may bind any field so named.
type outsideKey struct{ lang, project, name string }

func newBinder(r *resolver, order []int) *binder {
	b := &binder{
		r:        r,
		assigns:  make([]map[int][]syntax.Assign, len(r.files)),
		locals:   make([]map[int]map[string][]syntax.Local, len(r.files)),
		fields:   map[classKey][]fieldBinding{},
		outside:  map[outsideKey]bool{},
		ctor:     map[classKey][]scope{},
		children: map[classKey][]classKey{},
		pyFiles:  map[string]map[string]int{},
		globals:  map[string][]syntax.Reference{},
	}
	subs := make([]classKey, 0, len(r.bases))
	for k := range r.bases {
		subs = append(subs, k)
	}
	sort.Slice(subs, func(i, j int) bool {
		x, y := subs[i], subs[j]
		return strings.Join([]string{x.lang, x.project, x.pkg, x.chain}, "\x00") < strings.Join([]string{y.lang, y.project, y.pkg, y.chain}, "\x00")
	})
	for _, k := range subs {
		for _, base := range r.bases[k] {
			b.children[base] = appendKey(b.children[base], k)
		}
	}
	for _, fi := range order {
		f := &r.files[fi]
		b.assigns[fi] = map[int][]syntax.Assign{}
		for _, a := range f.Assigns {
			if a.Aug {
				continue // spec 011 fact; receiver typing ignores it
			}
			b.assigns[fi][a.FromSymbol] = append(b.assigns[fi][a.FromSymbol], a)
		}
		b.locals[fi] = map[int]map[string][]syntax.Local{}
		for _, v := range f.Locals {
			if v.Ref || v.FromSymbol < 0 && !v.Declared {
				continue // spec 011 facts; receiver typing ignores them
			}
			if b.locals[fi][v.FromSymbol] == nil {
				b.locals[fi][v.FromSymbol] = map[string][]syntax.Local{}
			}
			b.locals[fi][v.FromSymbol][v.Name] = append(b.locals[fi][v.FromSymbol][v.Name], v)
		}
		b.addCtorScopes(fi)
		if f.Language == "csharp" {
			for _, imp := range r.imports[fi] {
				if imp.Global {
					proj := b.fileProject(fi)
					b.globals[proj] = append(b.globals[proj], imp)
				}
			}
		}
		for _, fd := range f.Fields {
			if fd.Aug || fd.Ref {
				continue // spec 011 fact; receiver typing ignores it
			}
			fb := fieldBinding{file: fi, sym: fd.FromSymbol, at: fd.FromSymbol, name: fd.Name, value: fd.Value, union: fd.Union, typ: fd.Type,
				declares: fd.Owner == "", init: fd.Owner == "" && b.declarator(fi, fd.FromSymbol, fd.Name)}
			switch {
			case fd.Outside:
				b.outside[outsideKey{f.Language, b.fileProject(fi), fd.Name}] = true
			case fd.Owner != "":
				// `new T { X = v }`: the field is T's; the binding names no
				// parameter of T's members.
				fb.sym = -1
				for _, e := range b.projectTypes(b.fileCtx(fi, fd.FromSymbol), boundType{file: fi, name: fd.Owner, origin: originCtor}) {
					k := typeKey(e.lang, e.sym)
					b.fields[k] = append(b.fields[k], fb)
				}
			default:
				if k, ok := b.owner(fi, fd.FromSymbol); ok {
					b.fields[k] = append(b.fields[k], fb)
				}
			}
		}
		if f.Language == "csharp" {
			// `x = v` in a member that declares no x sets a field.
			for _, a := range f.Assigns {
				if a.Aug || a.FromSymbol < 0 || len(b.locals[fi][a.FromSymbol][a.Target]) > 0 {
					continue
				}
				if k, ok := b.owner(fi, a.FromSymbol); ok {
					v := a.Value
					b.fields[k] = append(b.fields[k], fieldBinding{file: fi, sym: a.FromSymbol, at: a.FromSymbol, name: a.Target, value: &v})
				}
			}
		}
		if f.Language == "python" && f.Package != "" {
			proj := b.fileProject(fi)
			if b.pyFiles[proj] == nil {
				b.pyFiles[proj] = map[string]int{}
			}
			if _, dup := b.pyFiles[proj][f.Package]; !dup {
				b.pyFiles[proj][f.Package] = fi
			}
		}
	}
	return b
}

// addCtorScopes records the C# types of file fi that have primary-
// constructor parameters: Locals whose FromSymbol is the type itself. The
// C# extractor records a type-scoped Local only for a parameter of the
// type's parameter list (it walks no base-list arguments, where a pattern
// would bind one), so every such Local is taken as a primary-constructor
// parameter.
func (b *binder) addCtorScopes(fi int) {
	f := &b.r.files[fi]
	if f.Language == "python" {
		return // a Python class body's names are no method's
	}
	syms := make([]int, 0, len(b.locals[fi]))
	for sym := range b.locals[fi] {
		if sym >= 0 && sym < len(f.Symbols) && typeKinds[f.Symbols[sym].Kind] {
			syms = append(syms, sym)
		}
	}
	sort.Ints(syms)
	for _, sym := range syms {
		k := typeKey(f.Language, &f.Symbols[sym])
		b.ctor[k] = append(b.ctor[k], scope{fi, sym})
	}
}

// primary returns the scopes of the primary-constructor parameters named
// name that member sym of file fi sees (C#): those of its type, unless a
// member variable of the type or its bases is so named, which hides them in
// a member body (a method, constructor, or a property or event accessor)
// but not in an initializer (init).
func (b *binder) primary(fi, sym int, name string, init bool) []scope {
	f := &b.r.files[fi]
	if f.Language == "python" || sym < 0 || sym >= len(f.Symbols) {
		return nil
	}
	s := &f.Symbols[sym]
	if typeKinds[s.Kind] || s.Receiver == "" {
		return nil
	}
	k := classKey{f.Language, s.Project, s.Package, s.Receiver}
	var out []scope
	for _, p := range b.ctor[k] {
		if len(b.locals[p.file][p.sym][name]) > 0 {
			out = append(out, p)
		}
	}
	if len(out) == 0 || (!init && b.memberVariable(k, name)) {
		return nil
	}
	return out
}

// fieldDeclarator reports whether symbol sym of file fi is a C# field
// declarator: code under it is its initializer. Property and event bodies
// are member bodies: their accessors see members first.
func (b *binder) fieldDeclarator(fi, sym int) bool {
	f := &b.r.files[fi]
	return f.Language != "python" && sym >= 0 && sym < len(f.Symbols) && f.Symbols[sym].Kind == "field"
}

// declarator reports whether a Field fact of name in symbol sym of file fi
// is the initializer of a C# field, property or event declarator: the
// symbol is that variable itself.
func (b *binder) declarator(fi, sym int, name string) bool {
	f := &b.r.files[fi]
	if f.Language == "python" || sym < 0 || sym >= len(f.Symbols) {
		return false
	}
	s := &f.Symbols[sym]
	return variableKinds[s.Kind] && s.Name == name
}

// fileProject is file fi's project: FileResult.Project, else its first
// symbol's.
func (b *binder) fileProject(fi int) string {
	f := &b.r.files[fi]
	if f.Project != "" {
		return f.Project
	}
	for i := range f.Symbols {
		if f.Symbols[i].Project != "" {
			return f.Symbols[i].Project
		}
	}
	return ""
}

// fileCtx is the context of symbol sym of file fi, or of the file's module
// level (sym -1), for resolving a type name written there.
func (b *binder) fileCtx(fi, sym int) refCtx {
	f := &b.r.files[fi]
	if sym >= 0 && sym < len(f.Symbols) {
		src := &f.Symbols[sym]
		return refCtx{file: fi, lang: f.Language, project: src.Project, src: src}
	}
	proj := b.fileProject(fi)
	src := &parser.Symbol{Package: f.Package, Project: proj, Language: f.Language}
	return refCtx{file: fi, lang: f.Language, project: proj, src: src}
}

// owner is the type whose field a binding in symbol sym of file fi binds:
// the symbol itself when it is a type, else its receiver.
func (b *binder) owner(fi, sym int) (classKey, bool) {
	f := &b.r.files[fi]
	if sym < 0 || sym >= len(f.Symbols) {
		return classKey{}, false
	}
	s := &f.Symbols[sym]
	if typeKinds[s.Kind] {
		return typeKey(f.Language, s), true
	}
	if s.Receiver == "" {
		return classKey{}, false
	}
	return classKey{f.Language, s.Project, s.Package, s.Receiver}, true
}

// boundType is a type a binding gives a receiver, named as written in file.
type boundType struct {
	file   int
	name   string
	origin typeOrigin
}

// typeOrigin says how a binding gave a receiver a type (spec 005 R2).
type typeOrigin uint8

const (
	// originCtor: a value the name holds, built by a constructor.
	originCtor typeOrigin = iota
	// originDeclared: a declaration: a declared type (Local.Type,
	// Field.Type, or a typed parameter's or local's type a field takes as
	// a value, vals) or a union annotation's member.
	originDeclared
)

// bound is what a receiver's bindings give it.
type bound struct {
	types []boundType
	// unknown: a binding of unknown type (a parameter, a loop or with
	// target, a factory call).
	unknown bool
	// union: a union annotation bounds the name's values, the unknown ones
	// included.
	union bool
	// literal: a binding to a literal or a builtin collection (a number, a
	// string, a dict or list display, dict(), a C# array): a known type that
	// is no library's and no project's (I-1).
	literal bool
	// decl: the declared types of the name (spec 005 FR-004), never in
	// types: Local.Type, and Field.Type across the field's hierarchy. An
	// untyped value or an outside assignment does not remove them.
	decl []boundType
	// vals: the types of values typed by a declaration (a typed parameter
	// or local a field is assigned): known values for effective(), unknown
	// in today's view (types, unknown).
	vals []boundType
	// opaque: a value of unknown type for effective(): unknown, less the
	// values vals types.
	opaque bool
}

// markUnknown records a value of unknown type in both views.
func (s *bound) markUnknown() {
	s.unknown = true
	s.opaque = true
}

// byValue reports research R2 case 1: every value the name may hold has a
// known type (a constructor, a literal, a typed parameter or local a field
// is assigned) and at least one is a constructor or such a typed name; a
// union annotation's members beside them stay (today's types). Literals
// alone are not case 1: a declaration then types the name, else today's
// answer stands (FR-009).
func (s bound) byValue() bool {
	if s.opaque {
		return false
	}
	if len(s.vals) > 0 {
		return true
	}
	for _, t := range s.types {
		if t.origin == originCtor {
			return true
		}
	}
	return false
}

// byDecl reports research R2 case 2: the name is typed by its
// declarations, its values being no proof of a type.
func (s bound) byDecl() bool { return !s.byValue() && len(s.decl) > 0 }

// effective returns the types a call on the receiver uses (FR-004,
// research R2): case 1, the value types (today's types, spec 004 already
// uses them, plus vals); case 2, the declared types with a union
// annotation's members; else today's types. Case 1 with no vals and case 3
// return today's types as they are; otherwise each type once.
func (s bound) effective() []boundType {
	var out []boundType
	seen := map[boundType]bool{}
	add := func(ts []boundType, only func(boundType) bool) {
		for _, t := range ts {
			if only(t) && !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	all := func(boundType) bool { return true }
	switch {
	case s.byValue():
		if len(s.vals) == 0 {
			return s.types
		}
		add(s.types, all)
		add(s.vals, all)
	case s.byDecl():
		add(s.decl, all)
		add(s.types, func(t boundType) bool { return t.origin == originDeclared })
	default:
		return s.types
	}
	return out
}

// effTyped reports whether effective() bounds every value the name may
// hold: R2 cases 1 and 2, or today's typed() (a union annotation bounds the
// unknown values).
func (s bound) effTyped() bool { return s.byValue() || s.byDecl() || s.typed() }

// typed reports whether every value the receiver may hold has a known
// type: at least one type or literal, and no unknown value outside a union
// annotation.
func (s bound) typed() bool { return (len(s.types) > 0 || s.literal) && (!s.unknown || s.union) }

// pyBuiltinValues are the Python builtins whose call builds a builtin
// value (I-1): `dict()`, `list()`, `str(x)` hold no library's type.
var pyBuiltinValues = set("dict", "list", "set", "frozenset", "tuple", "str", "bytes", "bytearray",
	"int", "float", "complex", "bool")

// addValue adds the types value v builds (decl: a C# typed local's or
// field's declared type, for a target-typed `new()`): one per constructor,
// both branches of a conditional, none for None or null, a literal for a
// literal, a string or a Python builtin value. Any other value is unknown.
func (s *bound) addValue(lang string, fi int, v syntax.Expr, decl string) {
	switch v.Kind {
	case syntax.ExprNull:
		return
	case syntax.ExprCond:
		if len(v.Args) == 0 {
			s.markUnknown()
		}
		for _, br := range v.Args {
			s.addValue(lang, fi, br, decl)
		}
		return
	case syntax.ExprLiteral, syntax.ExprConcat, syntax.ExprString:
		s.literal = true
		return
	case syntax.ExprCall:
		if lang == "python" && v.Recv == nil && pyBuiltinValues[v.Text] {
			s.literal = true
			return
		}
	}
	t, ctor := ctorType(lang, v, decl)
	if !ctor || t == "" {
		s.markUnknown()
		return
	}
	s.types = append(s.types, boundType{file: fi, name: t, origin: originCtor})
}

func (s *bound) addUnion(fi int, members []string) {
	if len(members) == 0 {
		return
	}
	s.union = true
	for _, m := range members {
		s.types = append(s.types, boundType{file: fi, name: m, origin: originDeclared})
	}
}

// local returns the bindings of name in scope sym of file fi (a function,
// or -1 for module level), flow-insensitively: every assignment wherever
// it sits (a loop carries a later one back to the call), every declaration
// and other binding, and its declared types. A C# primary-constructor
// parameter the scope sees adds its bindings when the scope declares no
// local of that name.
func (b *binder) local(fi, sym int, name string) bound {
	return b.localIn(fi, sym, name, b.fieldDeclarator(fi, sym))
}

// localIn is local with init saying whether the code sits in an
// initializer (see primary).
func (b *binder) localIn(fi, sym int, name string, init bool) bound {
	var s bound
	lang := b.r.files[fi].Language
	for _, a := range b.assigns[fi][sym] {
		if a.Target == name {
			s.addValue(lang, fi, a.Value, a.Type)
		}
	}
	own := b.locals[fi][sym][name]
	s.addLocals(fi, own)
	if len(own) == 0 {
		// A C# primary-constructor parameter, unless a local of the
		// member shadows it.
		for _, p := range b.primary(fi, sym, name, init) {
			s.addLocals(p.file, b.locals[p.file][p.sym][name])
		}
	}
	return s
}

// addLocals adds the bindings Locals vs of file fi give a name: an unknown
// value unless a declaration, a union annotation's members, a declared
// type.
func (s *bound) addLocals(fi int, vs []syntax.Local) {
	for _, v := range vs {
		if !v.Declared {
			s.markUnknown()
		}
		s.addUnion(fi, v.Union)
		s.addDecl(fi, v.Type)
	}
}

func (s *bound) addDecl(fi int, t string) {
	if t != "" {
		s.decl = append(s.decl, boundType{file: fi, name: t, origin: originDeclared})
	}
}

// field returns the bindings of field name across type k, the project's
// bases of k and its subtypes: the methods of k and of its bases see the
// field whatever subtype the object is, and a subtype may reassign it.
// An assignment through another object to a field so named adds a value
// nobody typed; it leaves the field's declared types (Field.Type, across
// the hierarchy) in place.
func (b *binder) field(k classKey, name string) bound {
	var s bound
	for _, ck := range b.hierarchy(k) {
		for _, fb := range b.fields[ck] {
			if fb.name != name {
				continue
			}
			if fb.value != nil {
				b.addFieldValue(&s, ck.lang, fb, *fb.value)
			}
			s.addUnion(fb.file, fb.union)
			if fb.declares {
				s.addDecl(fb.file, fb.typ)
			}
		}
	}
	if b.outside[outsideKey{k.lang, k.project, name}] {
		s.markUnknown()
	}
	return s
}

// hierarchy returns k, its bases (transitively) and its subtypes
// (transitively), each once, k first.
func (b *binder) hierarchy(k classKey) []classKey {
	seen := map[classKey]bool{}
	var out []classKey
	walk := func(start []classKey, next func(classKey) []classKey) {
		for level := start; len(level) > 0; {
			var more []classKey
			for _, ck := range level {
				if seen[ck] {
					continue
				}
				seen[ck] = true
				out = append(out, ck)
				more = append(more, next(ck)...)
			}
			level = more
		}
	}
	walk([]classKey{k}, func(ck classKey) []classKey { return b.r.bases[ck] })
	walk(b.children[k], func(ck classKey) []classKey { return b.children[ck] })
	return out
}

// addFieldValue adds the types a field binding's value v gives the field:
// a parameter (or other local) of the binding symbol it names gives that
// local's types, a union annotation's members included (A4); a local with
// no known type, or with an unknown value beside its types, adds an
// unknown value. A local typed by its declaration (a parameter's type,
// spec 005) gives its effective types as known values of the field (vals),
// never as the field's declaration. A C# primary-constructor parameter
// counts as a local of the member (its initializer, for a declarator's
// Field). Any other value is as bound.addValue.
func (b *binder) addFieldValue(s *bound, lang string, fb fieldBinding, v syntax.Expr) {
	switch v.Kind {
	case syntax.ExprCond:
		if len(v.Args) == 0 {
			s.markUnknown()
		}
		for _, br := range v.Args {
			b.addFieldValue(s, lang, fb, br)
		}
		return
	case syntax.ExprName:
		init := fb.init || b.fieldDeclarator(fb.file, fb.sym)
		if v.Recv == nil && fb.sym >= 0 && b.isLocalIn(fb.file, fb.sym, v.Text, init) {
			ls := b.localIn(fb.file, fb.sym, v.Text, init)
			s.types = append(s.types, ls.types...)
			s.literal = s.literal || ls.literal
			if !ls.typed() {
				s.unknown = true // today's view: a parameter's value is unknown
			}
			switch {
			case ls.byDecl():
				// The local's declaration bounds the local, not the field:
				// its types are known values of the field (spec 005 R2).
				s.vals = append(s.vals, ls.effective()...)
			case !ls.typed():
				s.opaque = true
			}
			return
		}
	}
	s.addValue(lang, fb.file, v, fb.typ)
}

// moduleName returns the module-level bindings of name in Python module
// mod of the caller's project, when the project has that module's file.
func (b *binder) moduleName(project, mod, name string) (bound, bool) {
	fi, ok := b.pyFiles[project][mod]
	if !ok {
		return bound{}, false
	}
	return b.local(fi, -1, name), true
}

// ctxIn is c moved to file fi (a binding's file), whose imports name the
// binding's types: a module-level source of that file and c's project.
func (b *binder) ctxIn(c refCtx, fi int) refCtx {
	if fi == c.file {
		return c
	}
	f := &b.r.files[fi]
	src := &parser.Symbol{Package: f.Package, Project: c.project, Language: f.Language}
	return refCtx{file: fi, lang: f.Language, project: c.project, src: src}
}

// projectTypes returns the project's types a bound type names, as the
// resolver's qualifier step finds them from the binding's file.
func (b *binder) projectTypes(c refCtx, t boundType) []*entry {
	if !dottedName(t.name) {
		return nil
	}
	cc := b.ctxIn(c, t.file)
	tname, prefix := splitLast(t.name)
	types, _ := b.r.steps(cc, tname, filter{kinds: qualifierTypeKinds, where: pathSuffix(prefix)}, false)
	return types
}

// declaredTypes returns the project's types a declared type names
// (spec 005 research R4), looked up from the binding's file without the
// project-wide step: a declared name imported from a library never lands
// on a same-named project type (FR-006). Python: a name whose first
// segment an import binds resolves only through that import, following the
// re-exports of the project's own modules (atPath); nothing there means a
// type outside the project. Otherwise the file, the module and the import
// step (star imports, their re-exports followed), where a bare name is a
// top-level class and `A.T` the class T nested in A (a nested type is no
// module member). C#, in the compiler's order: the types nested in the
// enclosing class (its bases searched) and in its outer classes; the
// file's top-level types; the top-level types of the enclosing namespace
// and its parents nearest first (the global namespace last); then a using
// alias (global ones included), which resolves only through itself (the
// facts do not say whether an alias sits inside a namespace block, so
// every alias is taken at the file's, the global namespace's, level); then
// the namespaces of the file's `using` directives and the project's
// `global using` directives. A qualified C# name must sit at its path
// below one of those classes or namespaces (`Data.Repo` from namespace
// Acme.Web is Acme.Data.Repo). A binding in another file than the call has
// no enclosing class known: its nested types are not searched (a miss,
// never a guess).
func (b *binder) declaredTypes(c refCtx, t boundType) []*entry {
	return b.declaredIn(c, t, qualifierTypeKinds)
}

// declaredIn is declaredTypes for the symbols of kinds a name may denote
// (its last segment; the segments before it name types, modules or
// namespaces as in declaredTypes).
func (b *binder) declaredIn(c refCtx, t boundType, kinds map[string]bool) []*entry {
	if !dottedName(t.name) {
		return nil
	}
	cc := b.ctxIn(c, t.file)
	imps := b.r.imports[cc.file]
	if cc.lang == "csharp" {
		imps = append(append([]syntax.Reference(nil), imps...), b.globals[cc.project]...)
	}
	// through returns the types at the paths an import or alias binds,
	// Python re-exports of the project's own modules followed.
	through := func(paths []string) []*entry {
		var out []*entry
		for _, p := range paths {
			out = append(out, b.atPath(cc, p, kinds, map[string]bool{}, 0)...)
		}
		return dedupe(out)
	}
	paths, bound := boundPathsIn(cc, t.name, imps)
	tname, prefix := splitLast(t.name)
	f := filter{kinds: kinds, where: pathSuffix(prefix)}
	if cc.lang == "python" {
		if bound {
			return through(paths)
		}
		f.where = func(e *entry) bool { return e.sym.Receiver == prefix }
		types, step := b.r.steps(cc, tname, f, false)
		if step == StepFile || step == StepModule {
			return types
		}
		if step == StepProject {
			types = nil
		}
		// The file's star imports, a package's re-exports followed: no name
		// binds, so each star import's module is tried for the class.
		for _, imp := range imps {
			if imp.Name == "*" && imp.Imported != "" && !imp.Nested {
				types = append(types, b.atPath(cc, join(join(imp.Imported, prefix), tname), kinds, map[string]bool{}, 0)...)
			}
		}
		return dedupe(types)
	}
	var all []*entry
	for _, e := range b.r.byName[nameKey{cc.lang, cc.project, tname}] {
		if f.ok(e) {
			all = append(all, e)
		}
	}
	if k, ok := enclosing(cc); ok {
		segs := strings.Split(t.name, ".")
		for ; ; k.chain, _ = splitLastPrefix(k.chain) {
			if got := b.nestedIn(k, segs, kinds); len(got) > 0 {
				return got
			}
			if !strings.Contains(k.chain, ".") {
				break
			}
		}
	}
	if got := keep(all, func(e *entry) bool { return e.file == cc.file && e.sym.Receiver == "" }); len(got) > 0 {
		return got
	}
	// A top-level type of namespace ns, or a qualified name's type at its
	// path below ns.
	in := func(ns string) func(*entry) bool {
		return func(e *entry) bool { return e.path() == join(ns, prefix) }
	}
	for ns := cc.src.Package; ; ns, _ = splitLastPrefix(ns) {
		if got := keep(all, in(ns)); len(got) > 0 {
			return got
		}
		if ns == "" {
			break
		}
	}
	if bound {
		return through(paths)
	}
	var got []*entry
	for _, imp := range imps {
		if imp.Name == "" && !imp.Static && imp.Imported != "" {
			got = append(got, keep(all, in(imp.Imported))...)
		}
	}
	return dedupe(got)
}

// maxReexportHops bounds the chain of Python re-exports atPath follows.
const maxReexportHops = 8

// atPath returns the symbols of kinds at dotted path p (its last segment
// the name), as the import step finds them (atPaths). A Python path with
// none there is followed, as Python follows it, through the binding the
// path's module makes of the name (reexported): `from pkg import Store`
// with pkg/__init__.py's `from .db.store import Store` names
// pkg.db.store.Store. seen guards cycles; hops bounds the chain. Only the
// project's own module files are followed, so a library path stays outside
// the project (FR-006).
func (b *binder) atPath(c refCtx, p string, kinds map[string]bool, seen map[string]bool, hops int) []*entry {
	tname, at := splitLast(p)
	got := b.r.atPaths(c, tname, []string{at}, filter{kinds: kinds})
	if len(got) > 0 || c.lang != "python" || hops >= maxReexportHops || seen[p] {
		return got
	}
	seen[p] = true
	var out []*entry
	for _, q := range b.reexported(c.project, p) {
		out = append(out, b.atPath(c, q, kinds, seen, hops+1)...)
	}
	return dedupe(out)
}

// reexported returns the paths Python path p denotes through a binding in
// the project's own module file it runs through: the longest prefix m of p
// that is a module file of the project, whose module-level import binds the
// segment X after it (`from a import Y [as X]`, `import a.b as X`), or,
// when m defines or assigns no X itself, its star imports (`from a import
// *`). The segments after X follow the binding's path. A function-level
// import is no module attribute.
func (b *binder) reexported(project, p string) []string {
	segs := strings.Split(p, ".")
	for k := len(segs) - 1; k >= 1; k-- {
		m := strings.Join(segs[:k], ".")
		fi, ok := b.pyFiles[project][m]
		if !ok {
			continue
		}
		var imps []syntax.Reference
		for _, imp := range b.r.imports[fi] {
			if !imp.Nested {
				imps = append(imps, imp)
			}
		}
		x, rest := segs[k], strings.Join(segs[k+1:], ".")
		if paths, bound := boundPathsIn(refCtx{lang: "python"}, join(x, rest), imps); bound {
			return paths
		}
		if b.definesAt(fi, project, x) {
			return nil
		}
		var out []string
		for _, imp := range imps {
			if imp.Name == "*" && imp.Imported != "" {
				out = append(out, join(join(imp.Imported, x), rest))
			}
		}
		return out
	}
	return nil
}

// definesAt reports whether Python file fi binds name at module level
// itself: a top-level symbol, an assignment or another binding.
func (b *binder) definesAt(fi int, project, name string) bool {
	for _, e := range b.r.byName[nameKey{"python", project, name}] {
		if e.file == fi && e.sym.Receiver == "" {
			return true
		}
	}
	return b.assigned(fi, -1, name) || b.declaredAt(fi, -1, name)
}

// nestedIn returns the C# symbols of kinds a path segs names inside class
// k: each segment before the last a type nested in the previous one, the
// bases of each searched nearest first.
func (b *binder) nestedIn(k classKey, segs []string, kinds map[string]bool) []*entry {
	level := []classKey{k}
	var found []*entry
	for i, seg := range segs {
		f := filter{kinds: qualifierTypeKinds}
		if i == len(segs)-1 {
			f.kinds = kinds
		}
		found = b.r.walk(level, seg, f)
		if len(found) == 0 {
			return nil
		}
		level = make([]classKey, 0, len(found))
		for _, e := range found {
			level = appendKey(level, typeKey(e.lang, e.sym))
		}
	}
	return found
}

// receiver returns the bindings of a call's receiver when it is a name
// whose bindings the binder knows: a local, a module-level name of the
// file, or a field (`self.x`, `this.x`, a C# field by its bare name).
func (b *binder) receiver(c refCtx, ref syntax.Reference) (bound, bool) {
	q := ref.Qualifier
	if q == "" {
		return bound{}, false
	}
	first, rest, dotted := strings.Cut(q, ".")
	switch first {
	case "self", "this":
		if !dotted || strings.Contains(rest, ".") {
			return bound{}, false
		}
		k, ok := enclosing(c)
		if !ok {
			return bound{}, false
		}
		return b.field(k, rest), true
	}
	if dotted {
		return bound{}, false
	}
	if b.isLocal(c.file, ref.FromSymbol, q) {
		return b.local(c.file, ref.FromSymbol, q), true
	}
	if c.lang == "python" {
		if b.assigned(c.file, -1, q) || len(b.locals[c.file][-1][q]) > 0 {
			return b.local(c.file, -1, q), true
		}
		return bound{}, false
	}
	if k, ok := enclosing(c); ok && b.memberVariable(k, q) {
		return b.field(k, q), true
	}
	return bound{}, false
}

// assigned reports whether name is assigned in scope sym of file fi (a
// function, or -1 for module level).
func (b *binder) assigned(fi, sym int, name string) bool {
	for _, a := range b.assigns[fi][sym] {
		if a.Target == name {
			return true
		}
	}
	return false
}

// declaredAt reports whether scope sym of file fi (-1: module level) has a
// Local of name: a declaration or other binding that is no assignment.
func (b *binder) declaredAt(fi, sym int, name string) bool {
	return len(b.locals[fi][sym][name]) > 0
}

// isLocal reports whether name is bound inside function sym: a parameter, a
// loop, with or catch target, a declaration, a name a Python function
// assigns anywhere (a C# assignment may set a field), or a C#
// primary-constructor parameter of its type that no member hides.
func (b *binder) isLocal(fi, sym int, name string) bool {
	return b.isLocalIn(fi, sym, name, b.fieldDeclarator(fi, sym))
}

// isLocalIn is isLocal with init saying whether the code sits in an
// initializer (see primary).
func (b *binder) isLocalIn(fi, sym int, name string, init bool) bool {
	if sym < 0 {
		return false
	}
	if len(b.locals[fi][sym][name]) > 0 {
		return true
	}
	if b.r.files[fi].Language == "python" {
		return b.assigned(fi, sym, name)
	}
	return len(b.primary(fi, sym, name, init)) > 0
}

// memberVariable reports whether name is a field, property or event of C#
// type k or its bases.
func (b *binder) memberVariable(k classKey, name string) bool {
	return k.lang != "python" && len(b.r.walk([]classKey{k}, name, filter{kinds: variableKinds})) > 0
}

// callOutcome is how typedCandidates decided a call, for the diagnostic
// counts (Stats, FR-013). The caller turns it into a bucket once the final
// candidate set, the ambiguity cap included, is known.
type callOutcome int

const (
	outByName   callOutcome = iota // not typed: the name-based steps decide
	outTyped                       // the receiver's types gave the candidates
	outOutside                     // typed, no edge: a type is outside the project
	outKept                        // typed, today's answer kept (FR-008)
	outDispatch                    // typed, the call goes to the declared type's abstract method (spec 012)
	outMissing                     // typed, the project type has no such method
)

// typedCandidates is the resolver's candidate set for a call whose receiver
// is typed (spec 005 research R3): its effective types come from a
// declaration or a constructor (bound.effective, research R2), one type or
// several. Each type, a constructor's included, is looked up as a declared
// type is (declaredTypes, research R4: no project-wide step, so a library
// class never lands on a same-named project class, FR-006) and walked, its
// project bases nearest first, for the call's method. Outcomes, in this
// order:
//   - a type is a project interface, its walk finds only abstract methods
//     (Symbol.Abstract), or it is outside the project and a project type
//     derives from it (outsideBase): today's answer (FR-008,
//     todayCandidates);
//   - a type is outside the project: no candidate, so no edge (FR-006,
//     research R5);
//   - a project type's hierarchy has no such method: no candidate, so no
//     edge, never a fallback to the name-based steps;
//   - except, in C#, for either of the two above when today's candidates
//     are all extension methods (extensionCall): today's answer (FR-008);
//   - else the walks' methods, one edge each (step class).
//
// A Python factory value counts as an unknown value (unfactor). A receiver
// with no effective type (untyped, or bound to literals only) keeps
// today's answer (FR-009). ok is false when the name-based steps decide.
// The outcome says which statistics bucket the call belongs to once its
// candidates are final (FR-013, callOutcome).
func (b *binder) typedCandidates(c refCtx, ref syntax.Reference, f filter) ([]*entry, bool, callOutcome) {
	if ref.Kind != syntax.RefCall || ref.IsConstructor {
		return nil, false, outByName
	}
	s, ok := b.receiver(c, ref)
	if !ok {
		return nil, false, outByName
	}
	eff := b.unfactor(c, s)
	ts := eff.effective()
	if !eff.effTyped() || len(ts) == 0 {
		cands, ok := b.todayCandidates(c, ref, s, f)
		return cands, ok, outByName
	}
	kept := func() ([]*entry, bool, callOutcome) {
		cands, ok := b.todayCandidates(c, ref, s, f)
		return cands, ok, outKept
	}
	var found []*entry
	outside, missing := false, false
	for _, t := range ts {
		types := b.declaredTypes(c, t)
		if len(types) == 0 {
			if b.outsideBase(c, t) {
				return kept() // FR-008: an outside type the project derives from
			}
			outside = true
			continue
		}
		var starts []classKey
		for _, e := range types {
			if e.sym.Kind == "interface" {
				return kept() // FR-008: a project interface
			}
			starts = appendKey(starts, typeKey(e.lang, e.sym))
		}
		got := b.r.walk(starts, ref.Name, f)
		switch {
		case len(got) == 0:
			missing = true
		case allAbstract(got):
			return kept() // FR-008: no body to dispatch to
		default:
			found = append(found, got...)
		}
	}
	if (outside || missing) && b.extensionCall(c, ref, s, f) {
		return kept() // FR-008: C# binds the call to an extension method
	}
	switch {
	case outside:
		return nil, true, outOutside
	case missing:
		return nil, true, outMissing
	}
	return dedupe(found), true, outTyped
}

// extensionCall reports a C# call whose today's candidates (todayCandidates
// on the today view s, else the name-based steps) are all extension
// methods: the compiler binds a receiver whose type is outside the project,
// or lacks the method, to an extension method, so today's answer is kept
// (FR-008). Any other candidate leaves the typed outcome standing.
func (b *binder) extensionCall(c refCtx, ref syntax.Reference, s bound, f filter) bool {
	if c.lang != "csharp" {
		return false
	}
	cands, ok := b.todayCandidates(c, ref, s, f)
	if !ok {
		cands, _ = b.r.candidates(c, ref)
	}
	return allExtension(cands)
}

// allExtension reports whether every entry of es is a C# extension method.
func allExtension(es []*entry) bool {
	for _, e := range es {
		if !e.sym.Extension {
			return false
		}
	}
	return len(es) > 0
}

// outsideBase reports whether t, a type outside the project, has the simple
// name of a base reference of a type in the caller's project that resolved
// to no project type (research R5): it may be an interface or abstract base
// implemented here, so today's name match is kept (FR-008) until spec 006.
func (b *binder) outsideBase(c refCtx, t boundType) bool {
	name, _ := splitLast(t.name)
	return b.r.outsideBases[projKey{c.lang, c.project}][name]
}

// allAbstract reports whether every method of es is abstract: a member
// with no body to dispatch to (research R6).
func allAbstract(es []*entry) bool {
	for _, e := range es {
		if !e.sym.Abstract {
			return false
		}
	}
	return len(es) > 0
}

// unfactor returns s with every Python constructor value whose name
// resolves to a project function and no project type (a factory, research
// R2) taken as a value of unknown type: the extractor's constructor hint
// is only a naming heuristic. The name is looked up as the typed step
// looks up types (research R4), so an import binding it decides.
func (b *binder) unfactor(c refCtx, s bound) bound {
	if c.lang != "python" {
		return s
	}
	var kept []boundType
	factory := false
	for _, t := range s.types {
		if t.origin == originCtor && b.factory(c, t) {
			factory = true
			continue
		}
		kept = append(kept, t)
	}
	if !factory {
		return s
	}
	s.types = kept
	s.markUnknown()
	return s
}

// factory reports whether constructor value t names a project function and
// no project type, both looked up as declaredTypes looks up a type.
func (b *binder) factory(c refCtx, t boundType) bool {
	return len(b.declaredTypes(c, t)) == 0 && len(b.declaredIn(c, t, factoryKinds)) > 0
}

// factoryKinds are the kinds a Python capitalised call names when it is a
// factory rather than a class.
var factoryKinds = set("func")

// todayCandidates is the answer before spec 005, from the receiver's
// today's view (bound.types, projectTypes): a receiver bound to two or
// more types of the project (T027) gets each type's members named like the
// call, its bases searched; a type outside the project, or one whose
// hierarchy has no such member, leaves the call with no candidate. ok is
// false when the receiver is not bound to two or more types; the
// name-based steps then decide.
func (b *binder) todayCandidates(c refCtx, ref syntax.Reference, s bound, f filter) ([]*entry, bool) {
	if len(s.types) < 2 {
		return nil, false
	}
	keys := map[string]bool{}
	var found []*entry
	for _, t := range s.types {
		types := b.projectTypes(c, t)
		if len(types) == 0 {
			return nil, b.distinct(c, s.types) >= 2 // a type outside the project
		}
		var starts []classKey
		for _, e := range types {
			starts = append(starts, typeKey(e.lang, e.sym))
			keys[e.sym.Scip] = true
		}
		got := b.r.walk(starts, ref.Name, f)
		if len(got) == 0 {
			return nil, b.distinct(c, s.types) >= 2
		}
		found = append(found, got...)
	}
	if len(keys) < 2 {
		return nil, false // one type, however it is written: the steps decide
	}
	return dedupe(found), true
}

// distinct counts the distinct types of ts as today's view names them: the
// project's type a name resolves to (projectTypes), else the name as
// written.
func (b *binder) distinct(c refCtx, ts []boundType) int {
	keys := map[string]bool{}
	for _, t := range ts {
		keys[b.typeKey(c, t)] = true
	}
	return len(keys)
}

// typeKey identifies a bound type: the SCIP ids of the project's types it
// names (projectTypes), else the name as written.
func (b *binder) typeKey(c refCtx, t boundType) string {
	return typeKeyOf(b.projectTypes(c, t), t)
}

// typeKeyOf identifies bound type t by the project's types it names.
func typeKeyOf(types []*entry, t boundType) string {
	if len(types) == 0 {
		return "name:" + t.name
	}
	ids := make([]string, 0, len(types))
	for _, e := range types {
		ids = append(ids, e.sym.Scip)
	}
	sort.Strings(ids)
	return "project:" + strings.Join(ids, ",")
}

// ctorType returns the type path a constructor value builds: C# `new
// T(...)` or target-typed `T x = new(...)` (decl T), Python `T(...)` with a
// capitalised T (the extractor's constructor hint). ctor is false for any
// other value.
func ctorType(lang string, v syntax.Expr, decl string) (string, bool) {
	if v.Kind != syntax.ExprCall {
		return "", false
	}
	if lang == "python" {
		if v.Text == "" || !upper(v.Text) {
			return "", false
		}
	} else {
		if !v.New {
			return "", false
		}
		if v.Text == "" {
			return decl, true
		}
	}
	if v.Recv == nil {
		return v.Text, true
	}
	head, ok := exprChain(v.Recv)
	if !ok {
		return "", true
	}
	return head + "." + v.Text, true
}
