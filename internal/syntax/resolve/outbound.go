package resolve

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// Outbound call modes (outbound_calls.mode, spec 004 research R2).
const (
	// ModeQualified: the call names its target's module or namespace (an
	// import binding, a using, a fully qualified path or a local built with
	// a constructor of an imported type).
	ModeQualified = "qualified"
	// ModeMember: a call on a receiver without a type; the target is any
	// type's member in one of the file's external imports.
	ModeMember = "member"
)

// Outbound is a call the resolver leaves external whose target could be in
// another project of the workspace (research R2). One per call site.
type Outbound struct {
	Language   string
	SourceScip string // "" for module-level code: File is the source
	File       string
	// Name is the called simple name; for a Python name imported under an
	// alias (`from m import f as g; g()`) it is the imported name f.
	Name string
	Line int
	Mode string // ModeQualified or ModeMember
	// Targets are "<module or namespace>:<receiver chain>", sorted: "m:" a
	// module-level function, "m:T" a member of type T, "m:*" (member mode)
	// a member of any type in m.
	Targets []string
	// LocalCandidates (member mode only, FR-003) is the number of the
	// project's own same-named methods: those only the project-wide step
	// found (an in-project edge may exist for them). A qualified call names
	// its module or type, so the project's methods are never its candidates.
	LocalCandidates int
}

// Reexport is one module-level Python `from … import …` of a module: Module
// makes Name importable as TargetModule's TargetName (research R3). A
// wildcard import has Name and TargetName "*".
type Reexport struct {
	Module, Name, TargetModule, TargetName, File string
	Line                                         int
}

// callKey matches a call reference to its Call fact.
type callKey struct {
	from, line int
	name       string
}

// linker computes outbound calls and re-exports beside the edge resolution.
// It reads the resolver's indexes and never changes a candidate set.
type linker struct {
	r           *resolver
	order       []int
	fileProject []string                            // by file index
	pyModules   map[string]map[string]bool          // project -> its modules and their package prefixes
	pyFiles     map[string]map[string]bool          // project -> its modules that are files (a module or __init__.py)
	csSpaces    map[string]map[string]bool          // project -> namespaces that declare symbols
	csSuffixes  map[string]map[string]bool          // project -> every dotted suffix of those namespaces
	globals     map[string][]syntax.Reference       // C# project -> its `global using` directives
	calls       []map[callKey][]*syntax.Expr        // by file: receivers of the Call facts
	assigns     []map[int][]syntax.Assign           // by file, then FromSymbol
	locals      []map[int]map[string][]syntax.Local // by file, FromSymbol, then name: parameters, loop, with and catch targets, declarations
	members     map[int][]string                    // by file: member-mode targets
	fileImps    map[int][]syntax.Reference          // by file: imports plus the project's global usings
	out         []Outbound
}

func newLinker(r *resolver, order []int) *linker {
	l := &linker{
		r:           r,
		order:       order,
		fileProject: make([]string, len(r.files)),
		pyModules:   map[string]map[string]bool{},
		pyFiles:     map[string]map[string]bool{},
		csSpaces:    map[string]map[string]bool{},
		csSuffixes:  map[string]map[string]bool{},
		globals:     map[string][]syntax.Reference{},
		calls:       make([]map[callKey][]*syntax.Expr, len(r.files)),
		assigns:     make([]map[int][]syntax.Assign, len(r.files)),
		locals:      make([]map[int]map[string][]syntax.Local, len(r.files)),
		members:     map[int][]string{},
		fileImps:    map[int][]syntax.Reference{},
	}
	add := func(m map[string]map[string]bool, project, name string) {
		if m[project] == nil {
			m[project] = map[string]bool{}
		}
		m[project][name] = true
	}
	for _, fi := range order {
		f := &r.files[fi]
		proj := f.Project
		if proj == "" {
			for i := range f.Symbols {
				if p := f.Symbols[i].Project; p != "" {
					proj = p
					break
				}
			}
		}
		l.fileProject[fi] = proj
		switch f.Language {
		case "python":
			// A module and every package above it are the project's.
			for p := f.Package; p != ""; p, _ = splitLastPrefix(p) {
				add(l.pyModules, proj, p)
			}
			if f.Package != "" {
				add(l.pyFiles, proj, f.Package)
			}
		case "csharp":
			for i := range f.Symbols {
				if s := &f.Symbols[i]; s.Package != "" && !l.csSpaces[s.Project][s.Package] {
					add(l.csSpaces, s.Project, s.Package)
					for suf := s.Package; ; {
						add(l.csSuffixes, s.Project, suf)
						_, rest, more := strings.Cut(suf, ".")
						if !more {
							break
						}
						suf = rest
					}
				}
			}
			for _, imp := range r.imports[fi] {
				if imp.Global {
					l.globals[proj] = append(l.globals[proj], imp)
				}
			}
		}
		l.calls[fi] = map[callKey][]*syntax.Expr{}
		for _, c := range f.Calls {
			k := callKey{c.FromSymbol, c.Line, c.Expr.Text}
			l.calls[fi][k] = append(l.calls[fi][k], c.Expr.Recv)
		}
		l.assigns[fi] = map[int][]syntax.Assign{}
		for _, a := range f.Assigns {
			l.assigns[fi][a.FromSymbol] = append(l.assigns[fi][a.FromSymbol], a)
		}
		l.locals[fi] = map[int]map[string][]syntax.Local{}
		for _, v := range f.Locals {
			if l.locals[fi][v.FromSymbol] == nil {
				l.locals[fi][v.FromSymbol] = map[string][]syntax.Local{}
			}
			l.locals[fi][v.FromSymbol][v.Name] = append(l.locals[fi][v.FromSymbol][v.Name], v)
		}
	}
	return l
}

// splitLastPrefix returns the dotted prefix of p ("a.b" for "a.b.c", "" for "a").
func splitLastPrefix(p string) (string, bool) {
	if i := strings.LastIndex(p, "."); i >= 0 {
		return p[:i], true
	}
	return "", false
}

// moduleCtx is the context of a module-level call (FromSymbol -1): a source
// with the file's package and project and no SCIP id, so it yields outbound
// calls but never an edge.
func (l *linker) moduleCtx(fi int, ref syntax.Reference) (refCtx, bool) {
	if ref.Kind != syntax.RefCall || ref.FromSymbol != -1 || ref.Name == "" {
		return refCtx{}, false
	}
	f := &l.r.files[fi]
	proj := l.fileProject[fi]
	src := &parser.Symbol{Package: f.Package, Project: proj, Language: f.Language}
	return refCtx{file: fi, lang: f.Language, project: proj, src: src}, true
}

// call records the outbound call of one call reference, if any, given the
// in-project candidates. A candidate set decided by the class, file, module
// or import step is the project's own call: never outbound. One found only
// by the project-wide step is counted in a member-mode row's
// LocalCandidates (FR-003); a qualified row never counts it.
func (l *linker) call(c refCtx, ref syntax.Reference, cands []*entry, step string) {
	if ref.IsConstructor {
		return // a constructor is not a helper call
	}
	if len(cands) > 0 && step != StepProject {
		return
	}
	for _, row := range l.classify(c, ref) {
		if len(row.targets) == 0 {
			continue
		}
		local := 0
		if row.mode == ModeMember {
			local = max(len(cands), row.local)
		}
		l.out = append(l.out, Outbound{
			Language:        c.lang,
			SourceScip:      c.src.Scip,
			File:            l.r.files[c.file].Path,
			Name:            row.name,
			Line:            ref.Line,
			Mode:            row.mode,
			Targets:         sortedUnique(row.targets),
			LocalCandidates: local,
		})
	}
}

type row struct {
	name, mode string
	targets    []string
	local      int // member mode: the project's same-named methods, when the resolver's steps did not count them
}

// classify applies research R2 to a call the project leaves unresolved (or
// resolves only project-wide). Way 5 (member mode) takes only a receiver
// whose value comes from outside the function: a module-level name (of this
// file, or imported from a module of the project), a field or `self.x` /
// `this.x` attribute. A parameter or a function-local name without a
// constructor has no type until spec 005; linking it would be a guess.
func (l *linker) classify(c refCtx, ref syntax.Reference) []row {
	py := c.lang == "python"
	q, ok := l.qualifier(c.file, ref)
	if !ok {
		return nil // a receiver that is no name chain (a call result, a subscript)
	}
	qualified := func(ts []string) []row { return []row{{name: ref.Name, mode: ModeQualified, targets: ts}} }
	member := func() []row { return []row{{name: ref.Name, mode: ModeMember, targets: l.memberTargets(c)}} }

	if q == "" {
		if py {
			return l.pyBound(c, ref.Name) // a bare name bound by `from m import x`
		}
		var ts []string // a bare C# call: `using static N.T;`
		for _, imp := range l.imports(c) {
			if imp.Static && imp.Name == "" {
				ts = append(ts, l.pathTargets(c, imp.Imported, 1, true)...)
			}
		}
		return qualified(ts)
	}

	first, rest, dotted := strings.Cut(q, ".")
	switch first {
	case "self", "cls", "this", "base", "super()":
		if !dotted {
			return nil // the enclosing class's own business
		}
		if strings.Contains(rest, ".") {
			return nil // self.x.y.m(): an attribute of an untyped attribute
		}
		return member() // self.x.m(), this.users.M()
	}
	if l.isLocal(c.file, ref.FromSymbol, first) {
		// A parameter, loop, with or catch target or an assigned local
		// shadows an import, a module-level name and a field.
		if dotted {
			return nil // an attribute of a local
		}
		if types, ok := l.bindingTypes(c, ref.FromSymbol, q); ok {
			return qualified(l.typesTargets(c, types)) // way 3: a constructor local
		}
		return nil // a local without a type (spec 005)
	}
	if py {
		if attrs, own := l.ownModuleName(c, q); own {
			if attrs != 1 {
				return nil // an attribute of a module-level name, or the project's own class
			}
			// from <project module> import v; v.m(): a module-level name of
			// the project without a type (no module <module>.v exists).
			return []row{{name: ref.Name, mode: ModeMember, targets: l.memberTargets(c), local: l.ownMethods(c, ref.Name)}}
		}
	}
	if ts, bound := l.boundTargets(c, q, !py); bound {
		rows := qualified(ts) // an import or using alias pins the module
		if py {
			// from m import obj; obj.f(): obj may be an object m binds,
			// not a module or a type. The member row over m is used only
			// when the qualified targets name nothing defined (datalink).
			if ts := l.objectTargets(c, q); len(ts) > 0 {
				rows = append(rows, row{name: ref.Name, mode: ModeMember, targets: ts, local: l.ownMethods(c, ref.Name)})
			}
		}
		return rows
	}
	if !py && csharpBuiltinTypes[q] {
		return nil
	}
	if l.inProjectPath(c, q) {
		return nil // an in-project type or namespace
	}
	if !dotted {
		if ref.FromSymbol >= 0 && l.assigned(c.file, ref.FromSymbol, q) {
			// A C# field or property the function sets (a Python name
			// the function assigns is its local): it also holds the
			// values set elsewhere, so it has no type (T027).
			if l.memberVariable(c, q) {
				return member() // way 5: a field
			}
			return nil
		}
		if l.assigned(c.file, -1, q) {
			if types, ok := l.bindingTypes(c, -1, q); ok {
				return qualified(l.typesTargets(c, types)) // way 3: a module-level name built by constructors
			}
			return member() // way 5: a module-level name
		}
		if l.memberVariable(c, q) {
			return member() // way 5: a C# field or property (this.x)
		}
		if py || !upper(q) {
			return nil // an unassigned name (spec 005)
		}
		return qualified(l.usingTargets(c, q)) // C# Type.Method
	}
	// A dotted receiver chain not bound by an import.
	if py {
		return nil // Python binds every module by import: an attribute of a variable
	}
	if l.variable(c, ref, first) || !upper(first) {
		return nil // an attribute of a variable, field or parameter
	}
	return qualified(l.pathTargets(c, q, 1, true)) // fully qualified A.B.Type.M()
}

// qualifier is the call's qualifier, from the reference or, when the C#
// extractor left it empty for a complex receiver, from the Call fact's
// receiver chain. ok is false for a receiver that is no name chain.
func (l *linker) qualifier(fi int, ref syntax.Reference) (string, bool) {
	if ref.Qualifier != "" {
		return ref.Qualifier, true
	}
	recvs, ok := l.calls[fi][callKey{ref.FromSymbol, ref.Line, ref.Name}]
	if !ok {
		return "", true // no facts: the reference is all there is
	}
	for _, r := range recvs {
		if r == nil {
			return "", true
		}
	}
	for _, r := range recvs {
		if s, ok := exprChain(r); ok {
			return s, true
		}
	}
	return "", false
}

// exprChain renders a name/attribute chain ("a.b.c").
func exprChain(e *syntax.Expr) (string, bool) {
	switch {
	case e == nil:
		return "", false
	case e.Kind == syntax.ExprName:
		return e.Text, e.Text != ""
	case e.Kind == syntax.ExprAttr:
		head, ok := exprChain(e.Recv)
		return head + "." + e.Text, ok && e.Text != ""
	}
	return "", false
}

// imports are the file's import references plus, for C#, the project's
// `global using` directives.
func (l *linker) imports(c refCtx) []syntax.Reference {
	own := l.r.imports[c.file]
	if c.lang != "csharp" || len(l.globals[c.project]) == 0 {
		return own
	}
	if all, ok := l.fileImps[c.file]; ok {
		return all
	}
	all := append(append([]syntax.Reference(nil), own...), l.globals[c.project]...)
	l.fileImps[c.file] = all
	return all
}

// pyBound is the Python bare-call rule: a name bound by `from m import x [as
// y]` with m outside the project targets "m:" under the imported name.
func (l *linker) pyBound(c refCtx, name string) []row {
	var rows []row
	at := map[string]int{}
	for _, imp := range l.imports(c) {
		if imp.Name != name || imp.Member == "" || imp.Imported == "" || l.pyDefined(c, imp.Imported) {
			continue
		}
		i, ok := at[imp.Member]
		if !ok {
			i = len(rows)
			at[imp.Member] = i
			rows = append(rows, row{name: imp.Member, mode: ModeQualified})
		}
		rows[i].targets = append(rows[i].targets, imp.Imported+":")
	}
	return rows
}

// ownModuleName reports whether the Python qualifier q, bound by an import,
// denotes a name inside one of the project's own module files rather than a
// module: `from orders_svc.deps import db` then `db.m()` (orders_svc.deps.db
// is no module of the project). attrs is the number of segments after that
// module (1: a module-level name); a class the project defines there is
// the project's own business (attrs 0). Every binding of q's first segment
// must agree, else q is left to boundTargets.
func (l *linker) ownModuleName(c refCtx, q string) (attrs int, own bool) {
	first, rest, _ := strings.Cut(q, ".")
	n := 0
	for _, imp := range l.imports(c) {
		if imp.Name == "" || imp.Name == "*" || imp.Name != first || imp.Imported == "" {
			continue
		}
		p, _ := l.boundPath(c, imp, rest)
		if l.pyDefined(c, p) {
			return 0, false // a module of the project
		}
		mod := p
		for mod != "" && !l.pyFiles[c.project][mod] {
			mod, _ = splitLastPrefix(mod)
		}
		if mod == "" {
			return 0, false // not inside a module file of the project
		}
		after := strings.TrimPrefix(p, mod+".")
		k := segments(after)
		if head, _, _ := strings.Cut(after, "."); l.r.classes[classKey{c.lang, c.project, mod, head}] {
			k = 0
		}
		if n > 0 && k != attrs {
			return 0, false
		}
		attrs, n = k, n+1
	}
	return attrs, n > 0
}

// ownMethods counts the project's methods named name (FR-003): the
// candidates the project-wide step would find for an untyped receiver.
func (l *linker) ownMethods(c refCtx, name string) int {
	f := filter{kinds: callableKinds, memberOnly: true}
	n := 0
	for _, e := range l.r.byName[nameKey{c.lang, c.project, name}] {
		if f.ok(e) {
			n++
		}
	}
	return n
}

// boundTargets applies the import bindings of q's first segment to q,
// keeping how much of each bound path is certainly a module (the floor of
// the module/receiver split). needRecv drops the module-level split (a C#
// path, or a type).
func (l *linker) boundTargets(c refCtx, q string, needRecv bool) ([]string, bool) {
	first, rest, _ := strings.Cut(q, ".")
	var out []string
	bound := false
	for _, imp := range l.imports(c) {
		if imp.Name == "" || imp.Name == "*" || imp.Name != first || imp.Imported == "" {
			continue
		}
		bound = true
		p, floor := l.boundPath(c, imp, rest)
		out = append(out, l.pathTargets(c, p, floor, needRecv)...)
	}
	return out, bound
}

// boundPath is the dotted path an import binding gives q (its first
// segment bound by imp, rest the segments after it) and the number of
// leading segments that are certainly a module.
func (l *linker) boundPath(c refCtx, imp syntax.Reference, rest string) (p string, floor int) {
	py := c.lang == "python"
	denoted, floor := imp.Imported, 1
	switch {
	case imp.Member != "": // from m import x [as y]: x is a submodule or a name of m
		denoted, floor = join(imp.Imported, imp.Member), segments(imp.Imported)
	case py && firstSegment(imp.Imported) == imp.Name: // import a.b binds a
		denoted = imp.Name
		if p := join(denoted, rest); p == imp.Imported || strings.HasPrefix(p, imp.Imported+".") {
			floor = segments(imp.Imported)
		}
	case py: // import a.b as c
		floor = segments(imp.Imported)
	}
	return join(denoted, rest), floor
}

// objectTargets are the member-mode targets of a Python receiver bound by
// an import one segment past the certain module m: "m:*" and "m.x:*" for
// the object x that m may bind (`from shop_lib import main_db`). A path
// the project defines is its own business.
func (l *linker) objectTargets(c refCtx, q string) []string {
	first, rest, _ := strings.Cut(q, ".")
	var out []string
	for _, imp := range l.imports(c) {
		if imp.Name == "" || imp.Name == "*" || imp.Name != first || imp.Imported == "" {
			continue
		}
		p, floor := l.boundPath(c, imp, rest)
		m, _ := splitLastPrefix(p)
		if segments(p) != floor+1 || l.pyDefined(c, p) || l.pyDefined(c, m) {
			continue
		}
		out = append(out, m+":*", p+":*")
	}
	return out
}

// pathTargets splits a dotted path into "module:receiver" targets, the
// module taking at least floor segments; needRecv keeps only splits with a
// receiver. Splits the caller's project defines are dropped.
func (l *linker) pathTargets(c refCtx, p string, floor int, needRecv bool) []string {
	segs := strings.Split(p, ".")
	last := len(segs)
	if needRecv {
		last--
	}
	var out []string
	for k := max(floor, 1); k <= last; k++ {
		mod, recv := strings.Join(segs[:k], "."), strings.Join(segs[k:], ".")
		if c.lang == "python" {
			if l.pyDefined(c, mod) {
				continue
			}
		} else if l.r.classes[classKey{c.lang, c.project, mod, recv}] {
			continue
		}
		out = append(out, mod+":"+recv)
	}
	return out
}

// usingTargets is the C# `Type.Method` rule: one target per using namespace
// of the file, global usings included.
func (l *linker) usingTargets(c refCtx, typ string) []string {
	var out []string
	for _, imp := range l.imports(c) {
		if imp.Name != "" || imp.Static || imp.Imported == "" {
			continue
		}
		if !l.r.classes[classKey{c.lang, c.project, imp.Imported, typ}] {
			out = append(out, imp.Imported+":"+typ)
		}
	}
	return out
}

// typeTargets are the targets of a type path T for the members of T: an
// import-bound first segment pins the module, an in-project or unbound
// Python type yields nothing, a C# simple name goes through the usings.
func (l *linker) typeTargets(c refCtx, t string) []string {
	if t == "" {
		return nil
	}
	if ts, bound := l.boundTargets(c, t, true); bound {
		return ts
	}
	if c.lang == "python" || l.inProjectPath(c, t) {
		return nil
	}
	if !strings.Contains(t, ".") {
		return l.usingTargets(c, t)
	}
	return l.pathTargets(c, t, 1, true)
}

// memberTargets are the member-mode targets of a file: "m:*" for each
// imported module or namespace the project does not define, Python also
// "m.x:*" for `from m import x` (as imported() does in member mode).
func (l *linker) memberTargets(c refCtx) []string {
	if ts, ok := l.members[c.file]; ok {
		return ts
	}
	var out []string
	for _, imp := range l.imports(c) {
		mod := imp.Imported
		if mod == "" {
			continue
		}
		if c.lang == "python" {
			if l.pyDefined(c, mod) {
				continue
			}
			out = append(out, mod+":*")
			if imp.Member != "" {
				out = append(out, join(mod, imp.Member)+":*")
			}
			continue
		}
		if imp.Name == "" && !imp.Static && !l.csSpaces[c.project][mod] {
			out = append(out, mod+":*")
		}
	}
	out = sortedUnique(out)
	l.members[c.file] = out
	return out
}

// pyDefined reports whether the caller's project defines Python module or
// package m.
func (l *linker) pyDefined(c refCtx, m string) bool { return l.pyModules[c.project][m] }

// inProjectPath reports whether q names a type of the caller's project (as
// the resolver's qualifier step finds it) or one of its C# namespaces.
func (l *linker) inProjectPath(c refCtx, q string) bool {
	tname, prefix := splitLast(q)
	if types, _ := l.r.steps(c, tname, filter{kinds: qualifierTypeKinds, where: pathSuffix(prefix)}, false); len(types) > 0 {
		return true
	}
	return c.lang != "python" && l.csSuffixes[c.project][q]
}

// assigned reports whether name is assigned in scope sym (a function, or
// -1 for module level).
func (l *linker) assigned(fi, sym int, name string) bool {
	for _, a := range l.assigns[fi][sym] {
		if a.Target == name {
			return true
		}
	}
	return false
}

// bindingTypes returns the types name may hold in scope sym (a function,
// or -1 for module level), flow-insensitively (T027): the type each
// constructor that a binding of the name builds, wherever the binding sits
// (a loop carries a later one back to the call), each branch of a
// conditional, and each member of a union annotation. None and null bind
// no type. ok is false when a binding has no constructor type (a
// parameter, a loop or with target, a factory call) or when no binding
// builds one (an annotation alone): the receiver has no type until spec
// 005, and a link on part of its types would be a guess (FR-002).
func (l *linker) bindingTypes(c refCtx, sym int, name string) (types []string, ok bool) {
	for _, a := range l.assigns[c.file][sym] {
		if a.Target == name && !l.valueTypes(c, a.Value, a.Type, &types) {
			return nil, false
		}
	}
	if len(types) == 0 {
		return nil, false
	}
	for _, v := range l.locals[c.file][sym][name] {
		if !v.Declared {
			return nil, false
		}
		types = append(types, v.Union...)
	}
	return sortedUnique(types), true
}

// valueTypes appends the types value v builds (decl: the declared type of
// a C# typed local, for a target-typed `new()`): one per constructor, both
// branches of a conditional, none for None or null. It reports false for
// any other value.
func (l *linker) valueTypes(c refCtx, v syntax.Expr, decl string, out *[]string) bool {
	switch v.Kind {
	case syntax.ExprNull:
		return true
	case syntax.ExprCond:
		for _, b := range v.Args {
			if !l.valueTypes(c, b, decl, out) {
				return false
			}
		}
		return len(v.Args) > 0
	}
	t, ctor := l.ctorType(c, v, decl)
	if !ctor || t == "" {
		return false
	}
	*out = append(*out, t)
	return true
}

// typesTargets are the targets of the members of each type. A type the
// targets cannot reach (the project's own, a name no import binds, no type
// name at all) gives nil for the whole set: its methods would be
// candidates no target names.
func (l *linker) typesTargets(c refCtx, types []string) []string {
	var out []string
	for _, t := range types {
		if !dottedName(t) {
			return nil
		}
		ts := l.typeTargets(c, t)
		if len(ts) == 0 {
			return nil
		}
		out = append(out, ts...)
	}
	return out
}

// dottedName reports whether s is a dotted chain of identifiers.
func dottedName(s string) bool {
	for _, seg := range strings.Split(s, ".") {
		if seg == "" {
			return false
		}
		for i, r := range seg {
			if r != '_' && !unicode.IsLetter(r) && (i == 0 || !unicode.IsDigit(r)) {
				return false
			}
		}
	}
	return true
}

// ctorType returns the type path a constructor value builds: C# `new
// T(...)` or target-typed `T x = new(...)` (decl T), Python `T(...)` with a
// capitalised T (the extractor's constructor hint). ctor is false for any
// other value.
func (l *linker) ctorType(c refCtx, v syntax.Expr, decl string) (string, bool) {
	if v.Kind != syntax.ExprCall {
		return "", false
	}
	if c.lang == "python" {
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

// memberVariable reports whether name is a field, property or event of the
// enclosing C# type (or its bases).
func (l *linker) memberVariable(c refCtx, name string) bool {
	if c.lang == "python" {
		return false
	}
	k, ok := enclosing(c)
	return ok && len(l.r.walk([]classKey{k}, name, filter{kinds: variableKinds})) > 0
}

// variable reports whether name is a local (an assignment in the function or
// file, a parameter, a loop, with or catch target) or a member variable of
// the enclosing type.
func (l *linker) variable(c refCtx, ref syntax.Reference, name string) bool {
	if l.isLocal(c.file, ref.FromSymbol, name) {
		return true
	}
	if (ref.FromSymbol >= 0 && l.assigned(c.file, ref.FromSymbol, name)) || l.assigned(c.file, -1, name) {
		return true
	}
	return l.memberVariable(c, name)
}

// isLocal reports whether name is bound inside function sym: a parameter, a
// loop, with or catch target, a C# local declaration, or a name a Python
// function assigns anywhere (a C# assignment may set a field).
func (l *linker) isLocal(fi, sym int, name string) bool {
	if sym < 0 {
		return false
	}
	if len(l.locals[fi][sym][name]) > 0 {
		return true
	}
	if l.r.files[fi].Language != "python" {
		return false
	}
	for _, a := range l.assigns[fi][sym] {
		if a.Target == name {
			return true
		}
	}
	return false
}

var variableKinds = set("field", "property", "event", "const", "var")

func upper(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsUpper(r)
}

func segments(p string) int { return strings.Count(p, ".") + 1 }

func sortedUnique(xs []string) []string {
	if len(xs) == 0 {
		return xs
	}
	out := append([]string(nil), xs...)
	sort.Strings(out)
	j := 0
	for i := range out {
		if i == 0 || out[i] != out[j-1] {
			out[j] = out[i]
			j++
		}
	}
	return out[:j]
}

// outbound returns the recorded calls sorted, one row per (source, line,
// name, mode) with the union of their targets.
func (l *linker) outbound() []Outbound {
	type key struct {
		lang, file string
		line       int
		src, name  string
		mode       string
	}
	at := map[key]int{}
	var out []Outbound
	for _, o := range l.out {
		k := key{o.Language, o.File, o.Line, o.SourceScip, o.Name, o.Mode}
		if i, ok := at[k]; ok {
			out[i].Targets = sortedUnique(append(out[i].Targets, o.Targets...))
			out[i].LocalCandidates = max(out[i].LocalCandidates, o.LocalCandidates)
			continue
		}
		at[k] = len(out)
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Language != b.Language:
			return a.Language < b.Language
		case a.File != b.File:
			return a.File < b.File
		case a.Line != b.Line:
			return a.Line < b.Line
		case a.SourceScip != b.SourceScip:
			return a.SourceScip < b.SourceScip
		case a.Name != b.Name:
			return a.Name < b.Name
		}
		return a.Mode < b.Mode
	})
	return out
}

// reexports returns the re-exports of the resolved files (Reexports).
func (l *linker) reexports() []Reexport { return Reexports(l.r.files) }

// Reexports returns every module-level `from … import …` of the Python files
// (research R3), one row per (module, name, target module, target name),
// the first occurrence in path order kept, sorted by that key. `__future__`
// imports are compiler directives, not names. It reads only the files'
// import references, so spec 003's recogniser follows the same rows.
func Reexports(files []syntax.FileResult) []Reexport {
	order := make([]int, len(files))
	for i := range files {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return files[order[a]].Path < files[order[b]].Path })
	seen := map[[4]string]bool{}
	var out []Reexport
	for _, fi := range order {
		f := &files[fi]
		if f.Language != "python" || f.Package == "" {
			continue
		}
		for _, imp := range f.Refs {
			if imp.Kind != syntax.RefImport || imp.Nested || imp.Imported == "" || imp.Imported == "__future__" {
				continue
			}
			var re Reexport
			switch {
			case imp.Name == "*":
				re = Reexport{Module: f.Package, Name: "*", TargetModule: imp.Imported, TargetName: "*"}
			case imp.Member != "" && imp.Name != "":
				re = Reexport{Module: f.Package, Name: imp.Name, TargetModule: imp.Imported, TargetName: imp.Member}
			default:
				continue // `import a.b [as c]` binds a module, not a re-exported name
			}
			k := [4]string{re.Module, re.Name, re.TargetModule, re.TargetName}
			if seen[k] {
				continue
			}
			seen[k] = true
			re.File, re.Line = f.Path, imp.Line
			out = append(out, re)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Module != b.Module:
			return a.Module < b.Module
		case a.Name != b.Name:
			return a.Name < b.Name
		case a.TargetModule != b.TargetModule:
			return a.TargetModule < b.TargetModule
		}
		return a.TargetName < b.TargetName
	})
	return out
}
