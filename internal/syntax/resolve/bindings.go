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
// resolver uses it for receivers bound to several types (their call
// reaches each type's method, never one picked by name) and the linker for
// outbound calls (one candidate per bound type).
type binder struct {
	r        *resolver
	assigns  []map[int][]syntax.Assign           // by file, then FromSymbol
	locals   []map[int]map[string][]syntax.Local // by file, FromSymbol, then name
	fields   map[classKey][]fieldBinding         // by the type whose field is bound
	outside  map[outsideKey]bool                 // fields assigned through another object
	children map[classKey][]classKey             // the project's subtypes of a type
	pyFiles  map[string]map[string]int           // project -> Python module -> file
}

// fieldBinding is one binding of a field: a Field fact, or (C#) an Assign
// of a member to a name it does not declare. sym is the symbol that binds
// it, whose parameters a value may name.
type fieldBinding struct {
	file  int
	sym   int
	name  string
	value *syntax.Expr
	union []string
	typ   string // a C# declarator's declared type (Field.Type)
}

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
		children: map[classKey][]classKey{},
		pyFiles:  map[string]map[string]int{},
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
			b.assigns[fi][a.FromSymbol] = append(b.assigns[fi][a.FromSymbol], a)
		}
		b.locals[fi] = map[int]map[string][]syntax.Local{}
		for _, v := range f.Locals {
			if b.locals[fi][v.FromSymbol] == nil {
				b.locals[fi][v.FromSymbol] = map[string][]syntax.Local{}
			}
			b.locals[fi][v.FromSymbol][v.Name] = append(b.locals[fi][v.FromSymbol][v.Name], v)
		}
		for _, fd := range f.Fields {
			fb := fieldBinding{file: fi, sym: fd.FromSymbol, name: fd.Name, value: fd.Value, union: fd.Union, typ: fd.Type}
			switch {
			case fd.Outside:
				b.outside[outsideKey{f.Language, b.fileProject(fi), fd.Name}] = true
			case fd.Owner != "":
				// `new T { X = v }`: the field is T's; the binding names no
				// parameter of T's members.
				fb.sym = -1
				for _, e := range b.projectTypes(b.fileCtx(fi, fd.FromSymbol), boundType{fi, fd.Owner}) {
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
				if a.FromSymbol < 0 || len(b.locals[fi][a.FromSymbol][a.Target]) > 0 {
					continue
				}
				if k, ok := b.owner(fi, a.FromSymbol); ok {
					v := a.Value
					b.fields[k] = append(b.fields[k], fieldBinding{file: fi, sym: a.FromSymbol, name: a.Target, value: &v})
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
	file int
	name string
}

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
}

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
			s.unknown = true
		}
		for _, br := range v.Args {
			s.addValue(lang, fi, br, decl)
		}
		return
	case syntax.ExprLiteral, syntax.ExprString:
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
		s.unknown = true
		return
	}
	s.types = append(s.types, boundType{fi, t})
}

func (s *bound) addUnion(fi int, members []string) {
	if len(members) == 0 {
		return
	}
	s.union = true
	for _, m := range members {
		s.types = append(s.types, boundType{fi, m})
	}
}

// local returns the bindings of name in scope sym of file fi (a function,
// or -1 for module level), flow-insensitively: every assignment wherever
// it sits (a loop carries a later one back to the call), every declaration
// and other binding.
func (b *binder) local(fi, sym int, name string) bound {
	var s bound
	lang := b.r.files[fi].Language
	for _, a := range b.assigns[fi][sym] {
		if a.Target == name {
			s.addValue(lang, fi, a.Value, a.Type)
		}
	}
	for _, v := range b.locals[fi][sym][name] {
		if !v.Declared {
			s.unknown = true
		}
		s.addUnion(fi, v.Union)
	}
	return s
}

// field returns the bindings of field name across type k, the project's
// bases of k and its subtypes: the methods of k and of its bases see the
// field whatever subtype the object is, and a subtype may reassign it.
// An assignment through another object to a field so named adds a value
// nobody typed.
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
		}
	}
	if b.outside[outsideKey{k.lang, k.project, name}] {
		s.unknown = true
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
// unknown value. Any other value is as bound.addValue.
func (b *binder) addFieldValue(s *bound, lang string, fb fieldBinding, v syntax.Expr) {
	switch v.Kind {
	case syntax.ExprCond:
		if len(v.Args) == 0 {
			s.unknown = true
		}
		for _, br := range v.Args {
			b.addFieldValue(s, lang, fb, br)
		}
		return
	case syntax.ExprName:
		if v.Recv == nil && fb.sym >= 0 && b.isLocal(fb.file, fb.sym, v.Text) {
			ls := b.local(fb.file, fb.sym, v.Text)
			s.types = append(s.types, ls.types...)
			s.literal = s.literal || ls.literal
			if !ls.typed() {
				s.unknown = true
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

// isLocal reports whether name is bound inside function sym: a parameter, a
// loop, with or catch target, a declaration, or a name a Python function
// assigns anywhere (a C# assignment may set a field).
func (b *binder) isLocal(fi, sym int, name string) bool {
	if sym < 0 {
		return false
	}
	if len(b.locals[fi][sym][name]) > 0 {
		return true
	}
	return b.r.files[fi].Language == "python" && b.assigned(fi, sym, name)
}

// memberVariable reports whether name is a field, property or event of C#
// type k or its bases.
func (b *binder) memberVariable(k classKey, name string) bool {
	return k.lang != "python" && len(b.r.walk([]classKey{k}, name, filter{kinds: variableKinds})) > 0
}

// typedCandidates is the resolver's candidate set for a call whose receiver
// is bound to two or more types of the project (T027): each type's members
// named like the call, its bases searched. A type outside the project, or
// one whose hierarchy has no such member, leaves the call with no
// candidate: the call may land anywhere, so no edge is a guess. ok is false
// when the receiver is not bound to two or more types; the name-based
// steps then decide, as before.
func (b *binder) typedCandidates(c refCtx, ref syntax.Reference, f filter) ([]*entry, bool) {
	if ref.Kind != syntax.RefCall || ref.IsConstructor {
		return nil, false
	}
	s, ok := b.receiver(c, ref)
	if !ok || len(s.types) < 2 {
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

// distinct counts the distinct types of ts: the project's type a name
// resolves to, else the name as written.
func (b *binder) distinct(c refCtx, ts []boundType) int {
	keys := map[string]bool{}
	for _, t := range ts {
		keys[b.typeKey(c, t)] = true
	}
	return len(keys)
}

// typeKey identifies a bound type: the SCIP ids of the project's types it
// names, else the name as written.
func (b *binder) typeKey(c refCtx, t boundType) string {
	types := b.projectTypes(c, t)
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
