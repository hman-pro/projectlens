package dataaccess

import (
	"iter"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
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
	// only, when set, are the imports of one name in one function: a name is
	// followed through them alone (djangoIndex.search).
	only []syntax.Reference
	// crowded: there are more of them than maxImports, so the name is unseen.
	crowded bool
	// byName holds the positions in imports by bound name ("*" for a
	// wildcard); importsOf fills it.
	byName map[string][]int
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
		if a.Aug {
			continue
		}
		fc.assigns[a.FromSymbol] = append(fc.assigns[a.FromSymbol], a)
	}
	return fc
}

// importsOf returns the imports that may bind name, wildcards included, in
// source order.
func (fc *fileCtx) importsOf(name string) iter.Seq[syntax.Reference] {
	if fc.byName == nil {
		fc.byName = map[string][]int{}
		for i, r := range fc.imports {
			fc.byName[r.Name] = append(fc.byName[r.Name], i)
		}
	}
	return func(yield func(syntax.Reference) bool) {
		for i := range inOrder(fc.byName[name], fc.byName["*"]) {
			if !yield(fc.imports[i]) {
				return
			}
		}
	}
}

// inOrder yields two ascending lists of positions as one, without copying
// them: a caller may stop early.
func inOrder(a, b []int) iter.Seq[int] {
	return func(yield func(int) bool) {
		a, b := a, b
		for len(a) > 0 || len(b) > 0 {
			var next int
			switch {
			case len(b) == 0 || len(a) > 0 && a[0] < b[0]:
				next, a = a[0], a[1:]
			case len(a) == 0 || b[0] < a[0]:
				next, b = b[0], b[1:]
			default: // the same list twice
				next, a, b = a[0], a[1:], b[1:]
			}
			if !yield(next) {
				return
			}
		}
	}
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

// names lists the qualified names a dotted path may denote in sym's scope
// (qualifiedCandidates), in Python each followed through the project's
// re-export chains: a catalog or access class imported from a module that
// only imported it is that catalog or class (research R3, in-project too).
func (r *recogniser) names(fc *fileCtx, sym int, parts []string) []string {
	qs := fc.qualifiedCandidates(sym, parts)
	if fc.f.Language != "python" || r.rx == nil || len(r.rx.rows) == 0 {
		return qs
	}
	var out []string
	for _, q := range qs {
		out = append(out, r.rx.expand(fc.f.Project, q)...)
	}
	return out
}

// maxReexportDepth caps how many re-exports one name is followed through
// (research R3, as the query-time join does).
const maxReexportDepth = 8

// pyReexports are a member's Python re-exports (resolve.Reexports), followed
// only inside the project that holds them.
type pyReexports struct {
	rows map[[2]string][]resolve.Reexport // (project, module) -> its re-exports
	// named holds, by (project, module, bound name), the positions in rows.
	named map[[3]string][]int
	// hidden holds (project, qualified name) of each type its module does
	// not export (a literal __all__ leaves it out): no wildcard carries it.
	hidden map[[2]string]bool
	// exports holds, by (project, module), the names of a literal __all__:
	// no wildcard carries another one, imported names included. Only the
	// ORM step fills it (djangoIndex); Recognise goes by hidden alone.
	exports map[[2]string]map[string]bool
	// modules holds (project, module) of each Python file; defined holds
	// (project, module, name) of each module-level definition or assignment.
	modules map[[2]string]bool
	defined map[[3]string]bool
	bound   map[[3]string]boundName // (project, module, name) -> binds' answer
	memo    map[[2]string][]string  // (project, name) -> expand's answer
	steps   int                     // rewrites applied, for tests
}

func newPyReexports(files []syntax.FileResult) *pyReexports {
	rx := &pyReexports{
		rows: map[[2]string][]resolve.Reexport{}, named: map[[3]string][]int{}, hidden: map[[2]string]bool{},
		modules: map[[2]string]bool{}, defined: map[[3]string]bool{},
		bound: map[[3]string]boundName{}, memo: map[[2]string][]string{},
	}
	byProject := map[string][]syntax.FileResult{}
	for i := range files {
		f := &files[i]
		if f.Language != "python" {
			continue
		}
		byProject[f.Project] = append(byProject[f.Project], *f)
		rx.modules[[2]string{f.Project, f.Package}] = true
		for _, s := range f.Symbols {
			if typeKinds[s.Kind] && !s.Exported {
				rx.hidden[[2]string{f.Project, joinDot(s.Package, s.Receiver, s.Name)}] = true
			}
			if s.Receiver == "" {
				rx.defined[[3]string{f.Project, s.Package, s.Name}] = true
			}
		}
		for _, a := range f.Assigns {
			if a.Aug {
				continue
			}
			if a.FromSymbol < 0 {
				rx.defined[[3]string{f.Project, f.Package, a.Target}] = true
			}
		}
	}
	// Per project: Reexports keeps one row per module, name and target, and
	// two projects may each hold that module.
	for project, fs := range byProject {
		for _, re := range resolve.Reexports(fs) {
			k := [2]string{project, re.Module}
			n := [3]string{project, re.Module, re.Name}
			rx.named[n] = append(rx.named[n], len(rx.rows[k]))
			rx.rows[k] = append(rx.rows[k], re)
		}
	}
	return rx
}

// rxName is a name under expansion: rewrites split it only after its first
// from segments, the module it was rewritten into (0: any split).
type rxName struct {
	q    string
	from int
}

// expand returns q and every qualified name q denotes through the project's
// re-exports, breadth first, with a visited set (a cycle stops) and at most
// maxReexportDepth re-exports followed.
//
// As in the query-time join (internal/datalink/reexport.go), a rewritten
// name keeps its module apart from the rest: it is looked up in the target
// module or below, never split again above it. So every name is a target
// module, one name and a suffix of q: the answer is bounded by the
// re-exports, not exponential in the wildcards (a wildcard used to rewrite
// pkg.sub.X to pkg.tm.sub.X, and that again, one segment per re-export).
func (rx *pyReexports) expand(project, q string) []string {
	key := [2]string{project, q}
	if out, ok := rx.memo[key]; ok {
		return out
	}
	start := rxName{q: q}
	seen := map[rxName]bool{start: true}
	named := map[string]bool{q: true}
	out := []string{q}
	frontier := []rxName{start}
	for depth := 1; depth <= maxReexportDepth && len(frontier) > 0; depth++ {
		var next []rxName
		for _, n := range frontier {
			for _, t := range rx.rewrite(project, n) {
				if seen[t] {
					continue
				}
				seen[t] = true
				next = append(next, t)
				if !named[t.q] {
					named[t.q] = true
					out = append(out, t.q)
				}
			}
		}
		frontier = next
	}
	rx.memo[key] = out
	return out
}

// rewrite follows one re-export: for each split of n into a module (at or
// below n.from segments), a name and the rest, the module's import of that
// name (`from tm import tn as name` -> tm.tn.rest) or its wildcard imports
// (`from tm import *` -> tm.name.rest, only for a name tm binds, never a
// private or unexported name).
func (rx *pyReexports) rewrite(project string, n rxName) []rxName {
	var out []rxName
	rx.step(project, n, nil, func(to rxName, _ rxStep) { out = append(out, to) })
	return out
}

// rxStep is the import statement behind one rewrite: the name bound in the
// module ("*" for a wildcard) and that module.
type rxStep struct{ module, name string }

// visits is what is left of the steps one question may take (maxVisits). Nil
// is no bound.
type visits struct {
	left  int
	spent bool // more were needed: the answer is cut short
}

// take uses n steps and reports whether there were as many.
func (v *visits) take(n int) bool {
	if v == nil {
		return true
	}
	if v.spent || n > v.left {
		v.spent = true
		return false
	}
	v.left -= n
	return true
}

// step calls yield for each rewrite of n (see rewrite), until budget is
// spent.
func (rx *pyReexports) step(project string, n rxName, budget *visits, yield func(to rxName, by rxStep)) {
	rx.steps++
	segs := strings.Split(n.q, ".")
	for k := max(n.from, 1); k < len(segs); k++ {
		mod, name, rest := strings.Join(segs[:k], "."), segs[k], strings.Join(segs[k+1:], ".")
		rows := rx.rows[[2]string{project, mod}]
		if len(rows) == 0 {
			continue
		}
		for i := range inOrder(rx.named[[3]string{project, mod, name}], rx.named[[3]string{project, mod, "*"}]) {
			if !budget.take(1) {
				return
			}
			re := rows[i]
			from := strings.Count(re.TargetModule, ".") + 1
			switch {
			case re.Name == "*":
				if !rx.wildcardCarries(project, re.TargetModule, name, budget) {
					continue
				}
				yield(rxName{joinDot(re.TargetModule, name, rest), from}, rxStep{mod, "*"})
			case re.Name == name:
				yield(rxName{joinDot(re.TargetModule, re.TargetName, rest), from}, rxStep{mod, name})
			}
		}
	}
}

// boundName is an answer of binds and the modules it looked at. A question
// with a budget pays for them whether or not the answer is remembered, so
// what it is told does not depend on the questions before it.
type boundName struct {
	yes  bool
	cost int
}

// wildcardCarries reports whether `from module import *` carries name: a
// public, exported name the module binds (defines, assigns or re-exports,
// in turn through its own wildcards). A submodule of the importing package
// is not bound by the module, so it is never rewritten through a wildcard.
// A module outside the project's files binds names nobody can see: any
// public name is taken. False when budget is spent.
func (rx *pyReexports) wildcardCarries(project, module, name string, budget *visits) bool {
	if strings.HasPrefix(name, "_") || rx.keeps(project, module, name) {
		return false
	}
	key := [3]string{project, module, name}
	b, ok := rx.bound[key]
	if ok {
		return budget.take(b.cost) && b.yes
	}
	b.yes = rx.binds(project, module, name, map[string]bool{}, budget, &b.cost)
	if budget != nil && budget.spent {
		return false // cut short: no answer to remember
	}
	rx.bound[key] = b
	return b.yes
}

// keeps reports whether module's __all__ leaves name out.
func (rx *pyReexports) keeps(project, module, name string) bool {
	if rx.hidden[[2]string{project, joinDot(module, name)}] {
		return true
	}
	all, ok := rx.exports[[2]string{project, module}]
	return ok && !all[name]
}

// binds reports whether module binds name; visited stops a wildcard cycle.
// It adds the modules and wildcards it looks at to cost, and gives up when
// budget is spent.
func (rx *pyReexports) binds(project, module, name string, visited map[string]bool, budget *visits, cost *int) bool {
	*cost++
	if !budget.take(1) {
		return false
	}
	if !rx.modules[[2]string{project, module}] {
		return true
	}
	if rx.defined[[3]string{project, module, name}] || len(rx.named[[3]string{project, module, name}]) > 0 {
		return true
	}
	if visited[module] {
		return false
	}
	visited[module] = true
	rows := rx.rows[[2]string{project, module}]
	for _, i := range rx.named[[3]string{project, module, "*"}] {
		*cost++
		if !budget.take(1) {
			return false
		}
		if re := rows[i]; !rx.keeps(project, re.TargetModule, name) &&
			rx.binds(project, re.TargetModule, name, visited, budget, cost) {
			return true
		}
	}
	return false
}

// resolveCatalog returns the declared catalog a dotted expression names, or
// nil when none or more than one match.
func (r *recogniser) resolveCatalog(fc *fileCtx, sym int, e *syntax.Expr) *catalog {
	parts, ok := dotted(e)
	if !ok {
		return nil
	}
	var found *catalog
	for _, q := range r.names(fc, sym, parts) {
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
	for _, q := range r.names(fc, sym, parts) {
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
