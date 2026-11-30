package dataaccess

import (
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// typeKinds are the symbol kinds that declare a type (C# and Python).
var typeKinds = map[string]bool{
	"class": true, "struct": true, "record": true, "interface": true, "enum": true,
}

// selfNames are receivers that mean the enclosing instance or class.
var selfNames = map[string]bool{"self": true, "cls": true, "this": true, "base": true}

// fileCtx is one file under recognition.
type fileCtx struct {
	f       *syntax.FileResult
	imports []syntax.Reference
	assigns map[int][]syntax.Assign // by FromSymbol, in source order
	// catalogFile marks a file that defines a declared catalog: its own
	// definitions beside the class (partition-key or index tables)
	// contribute nothing (rule 1).
	catalogFile bool
}

func newFileCtx(f *syntax.FileResult) *fileCtx {
	fc := &fileCtx{f: f, assigns: map[int][]syntax.Assign{}}
	for _, r := range f.Refs {
		if r.Kind == syntax.RefImport {
			fc.imports = append(fc.imports, r)
		}
	}
	for _, a := range f.Assigns {
		fc.assigns[a.FromSymbol] = append(fc.assigns[a.FromSymbol], a)
	}
	return fc
}

func joinDot(parts ...string) string {
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(p)
	}
	return b.String()
}

// hasDottedPrefix reports whether name is prefix or lies under it.
func hasDottedPrefix(name, prefix string) bool {
	return prefix != "" && (name == prefix || strings.HasPrefix(name, prefix+"."))
}

// namespace is the module (Python) or namespace (C#) that encloses sym.
func (fc *fileCtx) namespace(sym int) string {
	if sym >= 0 && sym < len(fc.f.Symbols) {
		return fc.f.Symbols[sym].Package
	}
	return fc.f.Package
}

// enclosingClass is the qualified class that encloses sym ("" outside any
// class): Python `<module>.<Class>[.<Nested>]`, C# `<Namespace>.<Class>[...]`.
func (fc *fileCtx) enclosingClass(sym int) string {
	if sym < 0 || sym >= len(fc.f.Symbols) {
		return ""
	}
	s := fc.f.Symbols[sym]
	chain := s.Receiver
	if typeKinds[s.Kind] {
		chain = joinDot(s.Receiver, s.Name)
	}
	if chain == "" {
		return ""
	}
	return joinDot(s.Package, chain)
}

// dotted returns the name path of a name or attr chain (`a.b.C` -> a, b, C).
func dotted(e *syntax.Expr) ([]string, bool) {
	switch {
	case e == nil:
		return nil, false
	case e.Kind == syntax.ExprName:
		return []string{e.Text}, true
	case e.Kind == syntax.ExprAttr:
		head, ok := dotted(e.Recv)
		if !ok {
			return nil, false
		}
		return append(head, e.Text), true
	}
	return nil, false
}

// qualifiedCandidates lists the qualified names a dotted path may denote in
// sym's scope: the same module or namespace (and, in C#, enclosing types and
// namespaces), imports, usings and using aliases.
func (fc *fileCtx) qualifiedCandidates(sym int, parts []string) []string {
	path := strings.Join(parts, ".")
	rest := strings.Join(parts[1:], ".")
	var out []string
	if fc.f.Language == "csharp" {
		for _, scope := range []string{fc.enclosingClass(sym), fc.namespace(sym)} {
			for p := scope; p != ""; p = parentOf(p) {
				out = append(out, p+"."+path)
			}
		}
		out = append(out, path)
		for _, r := range fc.imports {
			switch r.Name {
			case "":
				out = append(out, joinDot(r.Imported, path))
			case parts[0]:
				out = append(out, joinDot(r.Imported, rest))
			}
		}
		return out
	}
	out = append(out, joinDot(fc.f.Package, path))
	for _, r := range fc.imports {
		switch {
		case r.Name == "*":
			out = append(out, joinDot(r.Imported, path))
		case r.Name != parts[0]:
		case r.Member != "":
			out = append(out, joinDot(r.Imported, r.Member, rest))
		case r.Imported == r.Name || strings.HasPrefix(r.Imported, r.Name+"."):
			out = append(out, path) // import a.b binds a
		default:
			out = append(out, joinDot(r.Imported, rest)) // import a.b as x
		}
	}
	return out
}

func parentOf(q string) string {
	if i := strings.LastIndexByte(q, '.'); i >= 0 {
		return q[:i]
	}
	return ""
}

// resolveCatalog returns the declared catalog a dotted expression names, or
// nil when none or more than one match.
func (r *recogniser) resolveCatalog(fc *fileCtx, sym int, e *syntax.Expr) *catalog {
	parts, ok := dotted(e)
	if !ok {
		return nil
	}
	var found *catalog
	for _, q := range fc.qualifiedCandidates(sym, parts) {
		if ct := r.decl.catalogs[langKey(fc.f.Language, q)]; ct != nil {
			if found != nil && found != ct {
				return nil
			}
			found = ct
		}
	}
	return found
}

// resolveClass returns the declared access class a dotted expression names,
// or nil when none or more than one match.
func (r *recogniser) resolveClass(fc *fileCtx, sym int, parts []string) *accessClass {
	var found *accessClass
	for _, q := range fc.qualifiedCandidates(sym, parts) {
		if ac := r.decl.classes[langKey(fc.f.Language, q)]; ac != nil {
			if found != nil && found != ac {
				return nil
			}
			found = ac
		}
	}
	return found
}

// catalogMember returns the catalog and member an `attr` expression names.
// In Python, `<catalog>.<member>.value` (a plain Enum's stored value) names
// the member too.
func (r *recogniser) catalogMember(fc *fileCtx, sym int, e *syntax.Expr) (*catalog, string) {
	if e == nil || e.Kind != syntax.ExprAttr {
		return nil, ""
	}
	if ct := r.resolveCatalog(fc, sym, e.Recv); ct != nil {
		return ct, e.Text
	}
	if fc.f.Language == "python" && e.Text == "value" && e.Recv != nil && e.Recv.Kind == syntax.ExprAttr {
		if ct := r.resolveCatalog(fc, sym, e.Recv.Recv); ct != nil {
			return ct, e.Recv.Text
		}
	}
	return nil, ""
}

// binding is how a receiver relates to the declared access classes.
type binding struct {
	class *accessClass // the bound access class, or nil
	known bool         // true: bound to class (nil = a class that is not an access class)
}

// bindReceiver applies research R7 steps 1–3 to a receiver expression (nil
// for an unqualified call) at line in sym. Unknown receivers are unbound.
func (r *recogniser) bindReceiver(fc *fileCtx, sym, line int, recv *syntax.Expr, depth int) binding {
	if depth > maxAliasDepth {
		return binding{}
	}
	if recv == nil || (recv.Kind == syntax.ExprName && selfNames[recv.Text]) {
		enc := fc.enclosingClass(sym)
		if enc == "" {
			return binding{known: true} // a plain function call
		}
		return binding{class: r.decl.classes[langKey(fc.f.Language, enc)], known: true}
	}
	switch recv.Kind {
	case syntax.ExprAttr:
		outer := r.bindReceiver(fc, sym, line, recv.Recv, depth+1)
		if outer.class != nil {
			if q, ok := outer.class.inner[recv.Text]; ok {
				if ac := r.decl.classes[langKey(outer.class.lang, q)]; ac != nil {
					return binding{class: ac, known: true}
				}
			}
		}
	case syntax.ExprName:
		if a, ok := fc.assignment(sym, line, recv.Text); ok {
			if a.Value.Kind == syntax.ExprCall && a.Value.Text != "" {
				parts := []string{a.Value.Text}
				if a.Value.Recv != nil {
					head, ok := dotted(a.Value.Recv)
					if !ok {
						return binding{}
					}
					parts = append(head, a.Value.Text)
				}
				if ac := r.resolveClass(fc, a.FromSymbol, parts); ac != nil {
					return binding{class: ac, known: true}
				}
				return binding{}
			}
			return r.bindReceiver(fc, a.FromSymbol, a.Line, &a.Value, depth+1)
		}
	}
	return binding{}
}

// maxAliasDepth bounds alias chains (`a = b`, `b = MainDb()`).
const maxAliasDepth = 3

// assignment finds the assignment that gives name its value at line in sym:
// the last one at or before line in the same function, else (for a function)
// the last module-level one. Facts carry no parameters, so a parameter that
// shadows a module-level name binds to that module-level value: a known,
// accepted imprecision.
func (fc *fileCtx) assignment(sym, line int, name string) (syntax.Assign, bool) {
	var best syntax.Assign
	found := false
	for _, a := range fc.assigns[sym] {
		if a.Target == name && a.Line <= line && (!found || a.Line >= best.Line) {
			best, found = a, true
		}
	}
	if found || sym < 0 {
		return best, found
	}
	for _, a := range fc.assigns[-1] {
		if a.Target == name {
			best, found = a, true
		}
	}
	return best, found
}
