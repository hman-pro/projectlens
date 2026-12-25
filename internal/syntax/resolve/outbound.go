package resolve

import (
	"slices"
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
	// BoundTypes is the number of types the receiver's bindings give it,
	// when two or more (T027): a constructor per binding, a branch of a
	// conditional, a member of a union annotation, one more for a value of
	// unknown type beside known ones. Every bound type is a candidate, so
	// such a call links to no single definition. 0 otherwise.
	BoundTypes int
	// Declared marks a qualified row typed by a declaration (spec 005
	// research R7). The data-link join drops it, and it pins nothing, when
	// every definition it matches is abstract; its fallback row at the same
	// site then decides. Set only for a receiver typed by its
	// declarations (linker.withDecl); a constructor-typed row never is.
	Declared bool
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
	b           *binder
	order       []int
	fileProject []string                      // by file index
	pyModules   map[string]map[string]bool    // project -> its modules and their package prefixes
	pyFiles     map[string]map[string]bool    // project -> its modules that are files (a module or __init__.py)
	csSpaces    map[string]map[string]bool    // project -> namespaces that declare symbols
	csSuffixes  map[string]map[string]bool    // project -> every dotted suffix of those namespaces
	globals     map[string][]syntax.Reference // C# project -> its `global using` directives
	calls       []map[callKey][]*syntax.Expr  // by file: receivers of the Call facts
	members     map[int][]string              // by file: member-mode targets
	fileImps    map[int][]syntax.Reference    // by file: imports plus the project's global usings
	out         []Outbound
}

func newLinker(r *resolver, b *binder, order []int) *linker {
	l := &linker{
		r:           r,
		b:           b,
		order:       order,
		fileProject: make([]string, len(r.files)),
		pyModules:   map[string]map[string]bool{},
		pyFiles:     map[string]map[string]bool{},
		csSpaces:    map[string]map[string]bool{},
		csSuffixes:  map[string]map[string]bool{},
		globals:     map[string][]syntax.Reference{},
		calls:       make([]map[callKey][]*syntax.Expr, len(r.files)),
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
		// A module no import reaches is no other member's.
		row.targets = slices.DeleteFunc(slices.Clone(row.targets), func(t string) bool { return strings.HasPrefix(t, syntax.Unreached) })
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
			BoundTypes:      row.bound,
			Declared:        row.declared,
		})
	}
}

type row struct {
	name, mode string
	targets    []string
	local      int // member mode: the project's same-named methods, when the resolver's steps did not count them
	bound      int // Outbound.BoundTypes
	declared   bool
}

// classify applies research R2 to a call the project leaves unresolved (or
// resolves only project-wide). Way 5 (member mode) takes only a receiver
// whose value comes from outside the function: a module-level name (of this
// file, or imported from a module of the project), a field or `self.x` /
// `this.x` attribute. A parameter or a function-local name without a
// declared type or a constructor has no type; linking it would be a guess.
// A receiver typed by its declarations also gets a Declared qualified row
// (spec 005 research R7, withDecl).
func (l *linker) classify(c refCtx, ref syntax.Reference) []row {
	py := c.lang == "python"
	q, ok := l.qualifier(c.file, ref)
	if !ok {
		return nil // a receiver that is no name chain (a call result, a subscript)
	}
	qualified := func(ts []string) []row { return []row{{name: ref.Name, mode: ModeQualified, targets: ts}} }
	member := func() []row { return []row{{name: ref.Name, mode: ModeMember, targets: l.memberTargets(c)}} }

	if q == "" {
		if l.b.isLocal(c.file, ref.FromSymbol, ref.Name) {
			// A parameter, loop, with or catch target or a local named
			// like an imported function (or a `using static` method)
			// shadows it (FR-003): the callee is the function's own name.
			return nil
		}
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
		if first == "self" || first == "this" {
			return l.fieldMember(c, ref.Name, rest) // self.x.m(), this.users.M()
		}
		return member()
	}
	if l.b.isLocal(c.file, ref.FromSymbol, first) {
		// A parameter, loop, with or catch target or an assigned local
		// shadows an import, a module-level name and a field.
		if dotted {
			return nil // an attribute of a local
		}
		s := l.b.local(c.file, ref.FromSymbol, q)
		return l.withDecl(c, ref.Name, s, l.typed(c, ref.Name, s)) // way 3, or none
	}
	if py {
		if attrs, mod, name, own := l.ownModuleName(c, q); own {
			if attrs != 1 {
				return nil // an attribute of a module-level name, or the project's own class
			}
			// from <project module> import v; v.m(): a module-level name of
			// the project without a type (no module <module>.v exists).
			r := row{name: ref.Name, mode: ModeMember, targets: l.memberTargets(c), local: l.ownMethods(c, ref.Name)}
			s, ok := l.b.moduleName(c.project, mod, name)
			if !ok {
				return []row{r}
			}
			if s.typed() {
				// Built by constructors (or a literal) in its module: the
				// types that module binds, never this file's imports (I-1).
				return l.withDecl(c, ref.Name, s, l.typed(c, ref.Name, s))
			}
			r.bound = l.boundCount(c, s)
			return l.withDecl(c, ref.Name, s, []row{r})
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
		if ref.FromSymbol >= 0 && l.b.assigned(c.file, ref.FromSymbol, q) {
			// A C# field or property the function sets (a Python name
			// the function assigns is its local): it also holds the
			// values set elsewhere, so it has no type of its own (T027).
			if l.memberVariable(c, q) {
				return l.fieldMember(c, ref.Name, q) // way 5: a field
			}
			return nil
		}
		if l.b.assigned(c.file, -1, q) {
			s := l.b.local(c.file, -1, q)
			if s.typed() {
				return l.withDecl(c, ref.Name, s, l.typed(c, ref.Name, s)) // way 3: a module-level name built by constructors
			}
			rows := member() // way 5: a module-level name
			rows[0].bound = l.boundCount(c, s)
			return l.withDecl(c, ref.Name, s, rows)
		}
		if py && l.b.declaredAt(c.file, -1, q) {
			// A Python module-level name declared without a value
			// (`store: UserStore`) had no row before spec 005 (an
			// unassigned name): typed by its declaration it gets the
			// Declared row alone, as a parameter does; otherwise none.
			return l.withDecl(c, ref.Name, l.b.local(c.file, -1, q), nil)
		}
		if l.memberVariable(c, q) {
			return l.fieldMember(c, ref.Name, q) // way 5: a C# field or property (this.x)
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
func (l *linker) ownModuleName(c refCtx, q string) (attrs int, mod, name string, own bool) {
	first, rest, _ := strings.Cut(q, ".")
	n := 0
	for _, imp := range l.imports(c) {
		if imp.Name == "" || imp.Name == "*" || imp.Name != first || imp.Imported == "" {
			continue
		}
		p, _ := l.boundPath(c, imp, rest)
		if l.pyDefined(c, p) {
			return 0, "", "", false // a module of the project
		}
		m := p
		for m != "" && !l.pyFiles[c.project][m] {
			m, _ = splitLastPrefix(m)
		}
		if m == "" {
			return 0, "", "", false // not inside a module file of the project
		}
		after := strings.TrimPrefix(p, m+".")
		k := segments(after)
		if head, _, _ := strings.Cut(after, "."); l.r.classes[classKey{c.lang, c.project, m, head}] {
			k = 0
		}
		if n > 0 && k != attrs {
			return 0, "", "", false
		}
		attrs, n = k, n+1
		mod, name = m, after
	}
	return attrs, mod, name, n > 0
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
	case py: // import a.b [as c]
		denoted = imp.ModuleBound()
		floor = segments(denoted)
		if p := join(denoted, rest); p == imp.Imported || strings.HasPrefix(p, imp.Imported+".") {
			floor = segments(imp.Imported)
		}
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
// imported module or namespace, Python also "m.x:*" for `from m import x`
// (as imported() does in member mode). A namespace the project shares with
// other projects stays (M-1): a C# namespace is open, and a Python package
// the project has no file for may hold another member's modules, so a
// library type there is a candidate (the project's own same-named methods
// are counted too, which errs toward unresolved). A module file of the
// project is its own business.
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
			if !l.pyFiles[c.project][mod] {
				out = append(out, mod+":*")
			}
			if m := join(mod, imp.Member); imp.Member != "" && !l.pyFiles[c.project][mod] && !l.pyFiles[c.project][m] {
				out = append(out, m+":*")
			}
			continue
		}
		if imp.Name == "" && !imp.Static {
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

// typed is the way-3 row of a receiver whose bindings all have a known
// type: a qualified call over the targets of every bound type, with
// BoundTypes when there are two or more. The project's own type and a
// literal are candidates that no target names (a receiver bound to
// literals only has no row); a name that no import and no project type
// binds, or one that is no type name, leaves the receiver without a type
// (nil), as does an unknown value (spec 005).
func (l *linker) typed(c refCtx, name string, s bound) []row {
	if !s.typed() || len(s.types) == 0 {
		return nil
	}
	var targets []string
	for _, t := range s.types {
		if !dottedName(t.name) {
			return nil
		}
		ts := l.typeTargets(l.b.ctxIn(c, t.file), t.name)
		if len(ts) == 0 && len(l.b.projectTypes(c, t)) == 0 {
			return nil
		}
		targets = append(targets, ts...)
	}
	return []row{{name: name, mode: ModeQualified, targets: targets, bound: l.boundCount(c, s)}}
}

// fieldMember is the row of field name of the enclosing type: way 3 (typed)
// when every binding across the type has a known type, as for a local or a
// module-level name (I-1), else way 5 with the BoundTypes its bindings
// give it; a field typed by its declarations also gets its Declared row
// (withDecl).
func (l *linker) fieldMember(c refCtx, name, field string) []row {
	r := row{name: name, mode: ModeMember, targets: l.memberTargets(c)}
	k, ok := enclosing(c)
	if !ok {
		return []row{r}
	}
	s := l.b.field(k, field)
	if s.typed() {
		return l.withDecl(c, name, s, l.typed(c, name, s))
	}
	r.bound = l.boundCount(c, s)
	return l.withDecl(c, name, s, []row{r})
}

// fromDecl reports whether the effective types of s (research R2) come
// from declarations: case 2 (byDecl), or case 1 whose only typed values
// are typed parameters or locals a field is assigned (vals: `self.x = p`,
// `_x = p`, where R2 takes the parameter's declared type) with no
// constructor among them. A constructor value keeps today's row (case 1,
// research R7), as do literals alone and union annotations alone (FR-009).
func fromDecl(s bound) bool {
	if s.byDecl() {
		return true
	}
	if !s.byValue() || len(s.vals) == 0 {
		return false
	}
	for _, t := range s.types {
		if t.origin == originCtor {
			return false
		}
	}
	return true
}

// withDecl applies research R7 to a receiver with bindings s whose rows by
// today's rules are today. When its effective types come from declarations
// (fromDecl; a Python factory value is an unknown value, as for the
// resolver), its Declared qualified row (declaredRow) takes the place of
// today's qualified (way 3) row, and today's member (way 5) row stays at
// the same site: the data-link join falls back to it when the declared
// type's method has no body (FR-008). A parameter or function-local name
// has no member row, so it gets the Declared row alone. Otherwise, or when
// the declared types give no row (each is a project type, or one names
// nothing a target can), today's rows stand.
func (l *linker) withDecl(c refCtx, name string, s bound, today []row) []row {
	eff := l.b.unfactor(c, s)
	if !fromDecl(eff) {
		return today
	}
	d, ok := l.declaredRow(c, name, eff)
	if !ok {
		return today
	}
	out := []row{d}
	for _, r := range today {
		if r.mode == ModeMember {
			out = append(out, r)
		}
	}
	return out
}

// declaredRow is the Declared qualified row of a receiver typed by its
// declarations: the targets of each effective type that the R4 lookup
// (declaredTypes: no project-wide step, FR-006) finds outside the project.
// A project type is the project's own call, a candidate no target names;
// with no outside type there is no row. A type that names no target (a
// Python name no import binds, a C# keyword type) leaves the receiver
// without one (ok false). BoundTypes counts the distinct effective types
// when two or more.
func (l *linker) declaredRow(c refCtx, name string, s bound) (row, bool) {
	var targets []string
	keys := map[string]bool{}
	for _, t := range s.effective() {
		if !dottedName(t.name) {
			return row{}, false
		}
		if types := l.b.declaredTypes(c, t); len(types) > 0 {
			keys[typeKeyOf(types, t)] = true
			continue
		}
		ts := l.declTargets(l.b.ctxIn(c, t.file), t.name)
		if len(ts) == 0 {
			return row{}, false
		}
		keys["targets:"+strings.Join(sortedUnique(ts), ",")] = true
		targets = append(targets, ts...)
	}
	if len(targets) == 0 {
		return row{}, false
	}
	n := len(keys)
	if n < 2 {
		n = 0
	}
	return row{name: name, mode: ModeQualified, targets: targets, bound: n, declared: true}, true
}

// declTargets are the targets of a declared type t that the R4 lookup
// found outside the project: an import or alias binding pins the module; a
// C# name otherwise goes through the usings (a simple name) or is a path.
// Unlike typeTargets no project-wide type of the same name hides it
// (FR-006). A Python name no import binds, a C# keyword type and the
// extractor's array and tuple types name no library type.
func (l *linker) declTargets(c refCtx, t string) []string {
	if ts, bound := l.boundTargets(c, t, true); bound {
		return ts
	}
	if c.lang == "python" || csharpBuiltinTypes[t] || t == "System.Array" || t == "System.ValueTuple" {
		return nil
	}
	if !strings.Contains(t, ".") {
		return l.usingTargets(c, t)
	}
	return l.pathTargets(c, t, 1, true)
}

// boundCount is a receiver's BoundTypes: its distinct bound types (the
// project's type a name resolves to, else the targets it gives, else the
// name as written), one for its literals, one more for an unknown value
// beside known types that no union annotation bounds; 0 below two.
func (l *linker) boundCount(c refCtx, s bound) int {
	keys := map[string]bool{}
	for _, t := range s.types {
		k := l.b.typeKey(c, t)
		if strings.HasPrefix(k, "name:") && dottedName(t.name) {
			if ts := l.typeTargets(l.b.ctxIn(c, t.file), t.name); len(ts) > 0 {
				k = "targets:" + strings.Join(sortedUnique(ts), ",")
			}
		}
		keys[k] = true
	}
	if s.literal {
		keys["literal"] = true
	}
	n := len(keys)
	if n > 0 && s.unknown && !s.union {
		n++
	}
	if n < 2 {
		return 0
	}
	return n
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

// memberVariable reports whether name is a field, property or event of the
// enclosing C# type (or its bases).
func (l *linker) memberVariable(c refCtx, name string) bool {
	k, ok := enclosing(c)
	return ok && l.b.memberVariable(k, name)
}

// variable reports whether name is a local (an assignment in the function or
// file, a parameter, a loop, with or catch target) or a member variable of
// the enclosing type.
func (l *linker) variable(c refCtx, ref syntax.Reference, name string) bool {
	if l.b.isLocal(c.file, ref.FromSymbol, name) {
		return true
	}
	if (ref.FromSymbol >= 0 && l.b.assigned(c.file, ref.FromSymbol, name)) || l.b.assigned(c.file, -1, name) {
		return true
	}
	return l.memberVariable(c, name)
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
// name, mode, declared) with the union of their targets.
func (l *linker) outbound() []Outbound {
	type key struct {
		lang, file string
		line       int
		src, name  string
		mode       string
		declared   bool // a Declared row stays apart from another qualified row at its site (R7)
	}
	at := map[key]int{}
	var out []Outbound
	for _, o := range l.out {
		k := key{o.Language, o.File, o.Line, o.SourceScip, o.Name, o.Mode, o.Declared}
		if i, ok := at[k]; ok {
			out[i].Targets = sortedUnique(append(out[i].Targets, o.Targets...))
			out[i].LocalCandidates = max(out[i].LocalCandidates, o.LocalCandidates)
			out[i].BoundTypes = max(out[i].BoundTypes, o.BoundTypes)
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
		case a.Mode != b.Mode:
			return a.Mode < b.Mode
		}
		return !a.Declared && b.Declared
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
