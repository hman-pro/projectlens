package dataaccess

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// maxProjectHops bounds how many projects one name is followed through.
const maxProjectHops = 3

// maxAncestors bounds a class's method resolution order, itself included. A
// class with more ancestors, or one that derives from itself, has no known
// order: what depends on it is not shown, never guessed.
const maxAncestors = 128

// maxReadings bounds the readings of the source one question is asked in
// (agreed).
const maxReadings = 32

// maxVisits bounds the steps of following one name to its definitions, in
// imports, modules and bindings looked at. A name that needs more is unseen.
// A package that stars its submodules costs about eleven steps for each of
// them when they star a base module that stars django.db.models, and two when
// they star nothing: 3000 reaches a name behind some 270 submodules of the
// first kind, or 1500 of the second.
const maxVisits = 3000

// limits are the budgets of one question; a test lowers them.
type limits struct {
	names  int // maxVisits
	method int // maxMethodWork
}

var defaultLimits = limits{names: maxVisits, method: maxMethodWork}

// maxWork bounds the work of one question in all its readings together, in
// classes looked at and entries merged into resolution orders. An answer cut
// short by it is not shown. Only work that a choice may change is counted
// (pyClass.lineVaries): the rest is done once for the whole member, within
// maxAncestors for each class, and counting it would let an answer depend on
// the questions asked before. Two candidates over twenty ancestors take about
// a thousand units.
const maxWork = 20_000

// qname is a qualified name inside one project of the member.
type qname struct{ project, name string }

// pyClass is one Python class of the member, model or not (a manager and a
// nested Meta are classes too), or the stand-in for a base outside it (see
// outsideClass), which has only names and opaque.
type pyClass struct {
	fc     *fileCtx                  // nil for a stand-in
	sym    int                       // index into fc.f.Symbols
	qual   string                    // <module>.<Class>[.<Nested>]
	fields map[string][]syntax.Field // class-body bindings by name, in source order
	metas  []*pyClass                // the Meta classes in its body: more than one are alternatives
	owner  *pyClass                  // for a Meta class: the class whose body holds it
	local  bool                      // it lies in a function: no other scope can name it

	written [][]string // the dotted names in the base list, in order
	// madeBases are the bases written as X.from_queryset(Q), by position in
	// written; computed: another base is a call, which nobody follows.
	madeBases map[int]*pyClass
	computed  bool
	// made: X.from_queryset(Q) makes the class; queries names Q, nil when it
	// has no name. It has no symbol.
	made    bool
	queries []string
	methods map[string][]int // the functions in its body, by name
	bases   []baseRef        // what each of them denotes

	names  []string // stand-in: the names it may have
	opaque bool     // stand-in: nobody can say what it defines

	// Set by classify, before any question: whether a choice may change the
	// resolution order, and whether the order depends on itself or on one
	// that does.
	lineVaries, cyclic bool

	// Memos, only of what is the same in every reading.
	model    *djangoModel
	abstract *abstractFlag // world.abstract
	line     []*pyClass    // world.linear
	lined    bool
	texts    map[string]textValue // djangoIndex.field
}

type textValue struct {
	value string
	ok    bool
}

// constKey asks for the one string a qualified name holds. The depth is part
// of the question: maxAliasDepth ends a chain of names.
type constKey struct {
	name  qname
	depth int
}

type abstractFlag struct{ value, ok bool }

func (c *pyClass) isOutside() bool { return c.fc == nil }

// denoted is what a dotted name may denote: any of the member's classes, or
// one of the names outside it. opaque is false when every outside name is a
// class known to carry no model options (optionless).
type denoted struct {
	classes []*pyClass
	outside []string
	opaque  bool
	// unseen: following the name did not come to an end (maxVisits, a cycle
	// of imports), so it may be anything. No outside name says so: the only
	// one at hand is the asker's own, which means something else there.
	unseen bool
	// alias holds the classes and outside names known through a variable
	// (`Alias = Order`), not named by an import.
	alias map[any]bool
}

// baseRef is one written base: its candidates are alternatives, only one of
// which is the base. ofMeta marks `X.Meta`: the candidates are those of X.
type baseRef struct {
	denoted
	ofMeta  bool
	standIn *pyClass // for the outside names and what is unseen, nil when there is neither
}

// candidates is how many classes the base may be.
func (b *baseRef) candidates() int {
	if b.standIn != nil {
		return len(b.classes) + 1
	}
	return len(b.classes)
}

// boundValue is an expression bound to a module-level or class-body name.
type boundValue struct {
	fc   *fileCtx
	in   *pyClass // the class whose body binds it, nil at module level
	expr *syntax.Expr
	aug  bool
}

// plainModules are the standard-library modules (typing_extensions beside
// them) whose classes are common mixins, and the builtin types under
// "builtins": a class of theirs carries no Django option.
var plainModules = map[string]bool{
	"abc": true, "builtins": true, "collections": true, "contextlib": true, "dataclasses": true,
	"datetime": true, "enum": true, "functools": true, "logging": true, "numbers": true,
	"threading": true, "types": true, "typing": true, "typing_extensions": true, "uuid": true,
}

// builtinTypes are the builtins a class may name as a base.
var builtinTypes = map[string]bool{
	"object": true, "dict": true, "list": true, "set": true, "frozenset": true, "tuple": true,
	"str": true, "bytes": true, "int": true, "float": true, "Exception": true,
}

// optionless reports a class outside the member that sets no table name or
// app label: Django's own, its type stubs', or a standard-library one.
func optionless(q string) bool {
	top, _, _ := strings.Cut(q, ".")
	return top == "django" || top == "django_stubs_ext" || plainModules[top]
}

// --- names ---

var (
	allComment = regexp.MustCompile(`#[^\n]*`)
	allLiteral = regexp.MustCompile(`^__all__\s*(?::[^=]*)?=\s*(?:\[((?:\s*(?:"\w*"|'\w*')\s*,)*\s*(?:"\w*"|'\w*')?\s*)\]|\(((?:\s*(?:"\w*"|'\w*')\s*,)+\s*(?:"\w*"|'\w*')?\s*)\))\s*;?\s*$`)
	allName    = regexp.MustCompile(`\w+`)
)

// literalAll reads a module's __all__, when its one binding is a list or tuple
// of plain strings and nothing else in the module names it. The facts do not
// show whether that binding stands under a condition.
func literalAll(fc *fileCtx) (map[string]bool, bool) {
	f := fc.f
	n := 0
	for i := range f.Assigns {
		if a := &f.Assigns[i]; a.Target == "__all__" {
			if n++; a.Aug || n > 1 {
				return nil, false
			}
		}
	}
	if n == 0 || slices.ContainsFunc(f.Uses, func(u syntax.Use) bool { return u.Name == "__all__" }) ||
		slices.ContainsFunc(f.Locals, func(l syntax.Local) bool { return l.Name == "__all__" && !l.Declared }) ||
		slices.ContainsFunc(fc.imports, func(r syntax.Reference) bool { return r.Name == "__all__" }) {
		return nil, false
	}
	for i := range f.Calls {
		if e := f.Calls[i].Expr.Recv; e != nil && e.Kind == syntax.ExprName && e.Text == "__all__" {
			return nil, false
		}
	}
	i := slices.IndexFunc(f.Symbols, func(s parser.Symbol) bool { return s.Name == "__all__" && s.Receiver == "" })
	if i < 0 {
		return nil, false
	}
	m := allLiteral.FindStringSubmatch(allComment.ReplaceAllString(f.Symbols[i].Body, ""))
	if m == nil {
		return nil, false
	}
	names := map[string]bool{}
	for _, name := range allName.FindAllString(m[1]+m[2], -1) {
		names[name] = true
	}
	return names, true
}

// tracer follows one dotted name to its definitions.
type tracer struct {
	ix    *djangoIndex
	has   func(qname) bool // the name is a definition looked for
	final func(qname) bool // it replaces what the same module imports under the name
	memo  map[traceKey]bool
	found []qname
	dead  []string        // targets of explicit imports that lead to no definition
	open  []string        // the same for wildcards and for modules that hide the import
	seen  map[string]bool // what dead and open hold, each under its own prefix
	// budget is shared by all searches of one question. Once it is spent
	// the name is unseen: what was found by then is no answer.
	budget *visits
}

// ask starts the budget of one question; end counts what it used.
func (ix *djangoIndex) ask() *visits { return &visits{left: ix.limits.names} }

func (ix *djangoIndex) end(b *visits) { ix.visits += ix.limits.names - b.left }

// note adds q to dead or open, once.
func (t *tracer) note(list *[]string, prefix, q string) {
	if key := prefix + q; !t.seen[key] {
		t.seen[key] = true
		*list = append(*list, q)
	}
}

func (t *tracer) addDead(q string) { t.note(&t.dead, "dead ", q) }
func (t *tracer) addOpen(q string) { t.note(&t.open, "open ", q) }

type traceKey struct {
	project string
	n       rxName
}

func addNew[T comparable](s []T, v T) []T {
	if slices.Contains(s, v) {
		return s
	}
	return append(s, v)
}

// visit follows n and reports whether it leads to a definition or to a dead
// import already recorded. A definition hides the wildcard imports of its
// module but not an explicit import of the same name: a fallback
// (try/except, if/else) has both, and either may be the one.
func (t *tracer) visit(project string, n rxName, depth, hops int) bool {
	key := traceKey{project, n}
	if led, ok := t.memo[key]; ok {
		return led
	}
	if depth > maxReexportDepth {
		return false
	}
	t.memo[key] = true // a cycle adds nothing
	k := qname{project, n.q}
	if !t.budget.take(1 + len(t.ix.classes[k]) + len(t.ix.values[k])) {
		return false
	}
	has := t.has(k)
	led := has
	if has {
		t.found = addNew(t.found, k)
	}
	if !has || !t.final(k) {
		t.ix.rx.step(project, n, t.budget, func(to rxName, by rxStep) {
			wildcard := by.name == "*"
			if wildcard && has {
				return
			}
			if t.visit(project, to, depth+1, hops) {
				led = true
				return
			}
			// `from pkg.names import T` reaches the module pkg.names even
			// when pkg itself imports something called names.
			submodule := (depth > 0 || hops > 0) && t.ix.rx.modules[[2]string{project, joinDot(by.module, by.name)}]
			if wildcard || submodule {
				t.addOpen(to.q)
				return
			}
			t.addDead(to.q)
			led = true
		})
	}
	if !led && hops < maxProjectHops && !t.ix.owns(k) {
		top, _, _ := strings.Cut(n.q, ".")
		for _, p := range t.ix.projects[top] {
			if p != project && t.visit(p, rxName{q: n.q}, 0, hops+1) {
				led = true
			}
		}
	}
	t.memo[key] = led
	return led
}

// segments counts the parts of a dotted module path.
func segments(module string) int {
	if module == "" {
		return 0
	}
	return strings.Count(module, ".") + 1
}

// importedName is what a dotted name that import r binds stands for.
func importedName(r syntax.Reference, parts []string) rxName {
	path, rest := strings.Join(parts, "."), strings.Join(parts[1:], ".")
	switch {
	case r.Name == "*":
		return rxName{joinDot(r.Imported, path), segments(r.Imported)}
	case r.Member != "":
		return rxName{joinDot(r.Imported, r.Member, rest), segments(r.Imported)}
	case r.Imported != r.Name && !strings.HasPrefix(r.Imported, r.Name+"."):
		return rxName{q: joinDot(r.Imported, rest)} // import a.b as x
	}
	return rxName{q: path} // import a.b binds a
}

// search follows a dotted name of fc's module to the definitions has accepts:
// through the module's own imports and, project by project, the re-exports
// behind them (pyReexports). A project is left only for a name none of its
// modules holds.
func (ix *djangoIndex) search(fc *fileCtx, parts []string, budget *visits, has, final func(qname) bool) *tracer {
	t := &tracer{ix: ix, has: has, final: final, memo: map[traceKey]bool{}, seen: map[string]bool{}, budget: budget}
	project, pkg := fc.f.Project, fc.f.Package
	path := strings.Join(parts, ".")
	own := qname{project, joinDot(pkg, path)}
	hasOwn := false
	if fc.only == nil {
		// The rows of the module are its `from` imports.
		t.visit(project, rxName{q: own.name, from: segments(pkg)}, 0, 0)
		if budget.spent {
			return t
		}
		hasOwn = has(own)
		if hasOwn && final(own) {
			return t
		}
	}
	follow := func(r syntax.Reference) {
		if r.Name == "*" && hasOwn {
			return
		}
		to := importedName(r, parts)
		if t.visit(project, to, 0, 0) {
			return
		}
		if r.Name == "*" {
			t.addOpen(to.q)
		} else {
			t.addDead(to.q)
		}
	}
	for _, r := range fc.only {
		follow(r)
	}
	for _, nested := range []bool{false, true} {
		if nested && len(t.found)+len(t.dead) > 0 {
			break // an import inside a function binds no name of the module
		}
		for r := range fc.importsOf(parts[0]) {
			if !budget.take(1) {
				return t
			}
			// `from` imports are rows already, except in a module without a
			// name (an __init__.py at the root).
			row := r.Member != "" || r.Name == "*"
			if r.Nested == nested && (r.Name == "*" || r.Name == parts[0]) && (nested || !row || pkg == "") {
				follow(r)
			}
		}
	}
	return t
}

// owns reports whether a module of k's project holds (or would hold) the
// name, so that no other project's module of the same name is asked.
func (ix *djangoIndex) owns(k qname) bool {
	parent := parentOf(k.name)
	if ix.rx.modules[[2]string{k.project, parent}] {
		return true
	}
	for p := parent; p != ""; p = parentOf(p) {
		if ix.plain[qname{k.project, p}] {
			return true
		}
	}
	return false
}

// resolveClass returns what a dotted name denotes in fc, module-level aliases
// (`Base = models.Model`) followed. not is left out: the class whose base is
// being resolved (`class Order(Order)`). A name that takes more than
// maxVisits steps to follow is unseen.
func (ix *djangoIndex) resolveClass(fc *fileCtx, parts []string, not *pyClass) denoted {
	budget := ix.ask()
	defer ix.end(budget)
	d := ix.follow(fc, parts, not, 0, budget)
	if budget.spent {
		return denoted{unseen: true, opaque: true}
	}
	return d
}

// follow is resolveClass, depth aliases in.
func (ix *djangoIndex) follow(fc *fileCtx, parts []string, not *pyClass, depth int, budget *visits) denoted {
	aliases := func(k qname) (out []boundValue) {
		if depth >= maxAliasDepth {
			return nil
		}
		for _, v := range ix.values[k] {
			if _, ok := dotted(v.expr); ok && v.in == nil && !v.aug {
				out = append(out, v)
			}
		}
		return out
	}
	declared := func(k qname, ok func(*pyClass) bool) bool {
		return slices.ContainsFunc(ix.classes[k], func(c *pyClass) bool { return c != not && ok(c) })
	}
	t := ix.search(fc, parts, budget,
		func(k qname) bool {
			return declared(k, func(*pyClass) bool { return true }) || len(aliases(k)) > 0
		},
		func(k qname) bool { // class Order(Order): the import is only its base
			return declared(k, func(c *pyClass) bool {
				return slices.ContainsFunc(c.written, func(b []string) bool { return len(b) == 1 && b[0] == lastSegment(k.name) })
			})
		})

	var d denoted
	outside := map[string]bool{}
	addOutside := func(q string) {
		if !outside[q] {
			outside[q] = true
			d.outside = append(d.outside, q)
		}
	}
	seen := map[*pyClass]bool{}
	add := func(cs []*pyClass) {
		for _, c := range cs {
			if c != not && !seen[c] {
				seen[c] = true
				d.classes = append(d.classes, c)
			}
		}
	}
	followed := map[string]bool{}
	if budget.spent {
		return d
	}
	for _, k := range t.found {
		add(ix.classes[k])
		for _, v := range aliases(k) {
			ps, _ := dotted(v.expr)
			to := v.fc.f.Path + ":" + strings.Join(ps, ".")
			if followed[to] {
				continue
			}
			followed[to] = true
			more := ix.follow(v.fc, ps, not, depth+1, budget)
			if budget.spent {
				return d
			}
			add(more.classes)
			if d.alias == nil {
				d.alias = map[any]bool{}
			}
			for _, c := range more.classes {
				d.alias[c] = true
			}
			for _, q := range more.outside {
				addOutside(q)
				d.alias[q] = true
			}
			d.opaque = d.opaque || more.opaque
			d.unseen = d.unseen || more.unseen
		}
	}
	for _, q := range t.dead {
		addOutside(q)
		d.opaque = d.opaque || !optionless(q)
	}
	if len(d.classes) > 0 || len(d.outside) > 0 || d.unseen {
		return d
	}
	// Nothing explicit binds the name: a builtin, or whatever a wildcard
	// import brings, one of Django's models if it can be one.
	if len(parts) == 1 && builtinTypes[parts[0]] {
		return denoted{outside: []string{"builtins." + parts[0]}}
	}
	if i := slices.IndexFunc(t.open, isDjangoModelName); i >= 0 {
		return denoted{outside: t.open[i : i+1]}
	}
	names := t.open
	if fc.only == nil {
		names = append(names, joinDot(fc.f.Package, strings.Join(parts, ".")))
	}
	if len(names) == 0 { // imports that lead back to themselves
		return denoted{unseen: true, opaque: true}
	}
	return denoted{outside: names, opaque: !slices.ContainsFunc(names, optionless)}
}

// text evaluates a string expression in the body of class in (nil: module
// level): a literal, or a name or class constant bound to one. None is "".
// ok is false for anything computed, bound to different values, or possibly
// imported from outside the member.
func (ix *djangoIndex) text(fc *fileCtx, in *pyClass, e *syntax.Expr, depth int) (string, bool) {
	ix.reads++
	switch e.Kind {
	case syntax.ExprString:
		// The literal is as written between its quotes.
		s := strings.NewReplacer(`\"`, `"`, `\'`, `'`).Replace(e.Text)
		return s, !strings.Contains(s, `\`)
	case syntax.ExprNull:
		return "", true
	}
	parts, ok := dotted(e)
	if !ok || depth >= maxAliasDepth {
		return "", false
	}
	var names []qname
	if in != nil && len(parts) == 1 {
		if k := (qname{fc.f.Project, joinDot(in.qual, parts[0])}); len(ix.values[k]) > 0 {
			names = []qname{k}
		}
	}
	if len(names) == 0 {
		budget := ix.ask()
		t := ix.search(fc, parts, budget,
			func(k qname) bool { return len(ix.values[k]) > 0 },
			func(qname) bool { return false })
		ix.end(budget)
		if budget.spent || len(t.dead) > 0 {
			return "", false
		}
		names = t.found
	}
	var out string
	for i, k := range names {
		s, ok := ix.constant(k, depth+1)
		if !ok || i > 0 && s != out {
			return "", false
		}
		out = s
	}
	return out, len(names) > 0
}

// constant is the one string the qualified name k holds.
func (ix *djangoIndex) constant(k qname, depth int) (string, bool) {
	key := constKey{k, depth}
	t, done := ix.consts[key]
	if !done {
		t.value, t.ok = ix.agree(ix.values[k], depth)
		ix.consts[key] = t
	}
	return t.value, t.ok
}

// agree is the one string all bindings of a name hold. A binding written
// again (`A = B` twice in one body) is read once.
func (ix *djangoIndex) agree(vals []boundValue, depth int) (string, bool) {
	type written struct {
		fc   *fileCtx
		in   *pyClass
		name string
	}
	var out string
	seen := map[written]bool{}
	for i, v := range vals {
		if parts, ok := dotted(v.expr); ok && !v.aug {
			w := written{v.fc, v.in, strings.Join(parts, ".")}
			if seen[w] {
				continue
			}
			seen[w] = true
		}
		s, ok := ix.text(v.fc, v.in, v.expr, depth)
		if !ok || v.aug || i > 0 && s != out {
			return "", false
		}
		out = s
	}
	return out, len(vals) > 0
}

// field is the string the class body c binds to name.
func (ix *djangoIndex) field(c *pyClass, name string) (string, bool) {
	if t, ok := c.texts[name]; ok {
		return t.value, t.ok
	}
	var vals []boundValue
	for _, fd := range c.fields[name] {
		vals = append(vals, boundValue{fc: c.fc, in: c, expr: fd.Value, aug: fd.Aug})
	}
	value, ok := ix.agree(vals, 0)
	if c.texts == nil {
		c.texts = map[string]textValue{}
	}
	c.texts[name] = textValue{value, ok}
	return value, ok
}

// flag is the boolean the class body c binds to name.
func (c *pyClass) flag(name string) (value, ok bool) {
	for i, fd := range c.fields[name] {
		v := fd.Value.Text == "True"
		if fd.Aug || fd.Value.Kind != syntax.ExprLiteral || !v && fd.Value.Text != "False" || i > 0 && v != value {
			return false, false
		}
		value = v
	}
	return value, true
}

// --- classes ---

func (ix *djangoIndex) resolveBases(c *pyClass) {
	for i, parts := range c.written {
		b := baseRef{}
		if made := c.madeBases[i]; made != nil {
			b.classes = []*pyClass{made}
			c.bases = append(c.bases, b)
			continue
		}
		if n := len(parts) - 1; n > 0 && parts[n] == "Meta" { // class Meta(Parent.Meta)
			// In the body of `class Order(Order)`, Order is still the import.
			b.denoted = ix.resolveClass(c.fc, parts[:n], c.owner)
			b.ofMeta = len(b.classes) > 0
		}
		if !b.ofMeta {
			b.denoted = ix.resolveClass(c.fc, parts, c)
		}
		if len(b.outside) > 0 || b.unseen {
			b.standIn = ix.outsideClass(b.outside, b.opaque)
		}
		c.bases = append(c.bases, b)
	}
}

// classify finds, for every class, whether a choice may change its resolution
// order, and whether the order depends on itself. It
// follows what linear and metaAlong ask, through every candidate, from the
// roots down.
func (ix *djangoIndex) classify() {
	type node struct {
		c    *pyClass
		meta bool // the Meta attribute, else the order
	}
	users := map[node][]node{}
	waits := map[node]int{}
	varies := map[node]bool{}
	for _, c := range ix.all {
		order, attr := node{c, false}, node{c, true}
		needs := func(n, on node) {
			users[on] = append(users[on], n)
			waits[n]++
		}
		needs(attr, order)
		for _, m := range c.metas {
			needs(attr, node{m, false})
		}
		varies[attr] = len(c.metas) > 1
		for i := range c.bases {
			b := &c.bases[i]
			varies[order] = varies[order] || b.candidates() > 1
			for _, p := range b.classes {
				needs(order, node{p, b.ofMeta})
				if !b.ofMeta {
					needs(attr, node{p, true})
				}
			}
		}
	}
	var ready []node
	for _, c := range ix.all {
		c.cyclic = true // until its order is reached
		if n := (node{c, false}); waits[n] == 0 {
			ready = append(ready, n)
		}
	}
	for len(ready) > 0 {
		n := ready[len(ready)-1]
		ready = ready[:len(ready)-1]
		if !n.meta {
			n.c.lineVaries, n.c.cyclic = varies[n], false
		}
		for _, u := range users[n] {
			varies[u] = varies[u] || varies[n]
			if waits[u]--; waits[u] == 0 {
				ready = append(ready, u)
			}
		}
	}
}

// outsideClass is the stand-in for a class outside the member that has one of
// names; equal arguments give the same stand-in.
func (ix *djangoIndex) outsideClass(names []string, opaque bool) *pyClass {
	key := fmt.Sprint(names, opaque)
	c := ix.outside[key]
	if c == nil {
		c = &pyClass{names: names, opaque: opaque}
		ix.outside[key] = c
	}
	return c
}

// derives returns the member's classes that reach, through any candidate of
// any base, a class whose qualified name satisfies is.
func (ix *djangoIndex) derives(is func(string) bool) map[*pyClass]bool {
	children := map[*pyClass][]*pyClass{}
	out := map[*pyClass]bool{}
	var queue []*pyClass
	reach := func(c *pyClass) {
		if !out[c] {
			out[c] = true
			queue = append(queue, c)
		}
	}
	for _, c := range ix.all {
		for _, b := range c.bases {
			if b.ofMeta {
				continue
			}
			if slices.ContainsFunc(b.outside, is) {
				reach(c)
			}
			for _, p := range b.classes {
				children[p] = append(children[p], c)
				if is(p.qual) { // the member's own copy of the class
					reach(c)
				}
			}
		}
	}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		for _, d := range children[c] {
			reach(d)
		}
	}
	return out
}

// world is one reading of the source: where a base or a Meta has several
// candidates, one of them. The first question about each makes the choice,
// and the reading keeps to it.
type world struct {
	ix     *djangoIndex
	budget *budget
	plan   []int       // the choices to make, in order; 0 beyond its end
	made   [][2]int    // the choices made: which, of how many
	picks  map[any]int // by what was asked about
	line   map[*pyClass][]*pyClass
	shared int // above 0: computing what is the same in every reading
}

// budget is what is left of maxWork for one question.
type budget struct {
	left  int
	spent bool // more was needed: the answer is cut short
}

func (ix *djangoIndex) newWorld(b *budget, plan []int) *world {
	return &world{ix: ix, budget: b, plan: plan, picks: map[any]int{}, line: map[*pyClass][]*pyClass{}}
}

// charge takes n units of work from the budget and reports whether it had
// them. Work whose result every reading shares is free.
func (w *world) charge(n int) bool {
	if w.shared > 0 {
		return true
	}
	if w.budget.spent || n > w.budget.left {
		w.budget.spent = true
		return false
	}
	w.budget.left -= n
	w.ix.work += n
	return true
}

// agreed asks f in every reading of the source and returns the first answer;
// ok is false when another differs, there are more than maxReadings, or
// maxWork does not suffice (first is then no answer at all).
func agreed[T comparable](ix *djangoIndex, f func(*world) T) (first T, ok bool) {
	var plan []int
	b := &budget{left: maxWork}
	for n := 0; n < maxReadings; n++ {
		w := ix.newWorld(b, plan)
		v := f(w)
		if n == 0 {
			first = v
		}
		if b.spent || v != first {
			return first, false
		}
		last := len(w.made) - 1
		for last >= 0 && w.made[last][0]+1 == w.made[last][1] {
			last--
		}
		if last < 0 {
			return first, true
		}
		plan = plan[:0:0]
		for _, m := range w.made[:last+1] {
			plan = append(plan, m[0])
		}
		plan[last]++
	}
	return first, false
}

// pick chooses one of n candidates for key.
func (w *world) pick(key any, n int) int {
	if n < 2 {
		return 0
	}
	if i, ok := w.picks[key]; ok {
		return i
	}
	i := 0
	if len(w.made) < len(w.plan) {
		i = w.plan[len(w.made)]
	}
	w.made = append(w.made, [2]int{i, n})
	w.picks[key] = i
	return i
}

// basesOf are c's bases in this reading, nil and false when the budget is
// spent.
func (w *world) basesOf(c *pyClass) ([]*pyClass, bool) {
	if !w.charge(1 + len(c.bases)) {
		return nil, false
	}
	var out []*pyClass
	for i := range c.bases {
		b := &c.bases[i]
		n := b.candidates()
		if n == 0 {
			continue
		}
		base := b.standIn
		if j := w.pick(b, n); j < len(b.classes) {
			base = b.classes[j]
		}
		if b.ofMeta && !base.isOutside() {
			meta, known := w.metaAlong(w.linear(base))
			if !known {
				meta = w.ix.outsideClass([]string{base.qual + ".Meta"}, true)
			}
			if base = meta; base == nil {
				continue
			}
		}
		out = addNew(out, base)
	}
	return out, true
}

// linear is Python's method resolution order of c, itself first (C3). Where
// Python would refuse the class, every class still comes before its bases,
// bases in written order. Nil when c has more than maxAncestors, derives
// from itself, or the budget is spent.
func (w *world) linear(c *pyClass) []*pyClass {
	switch {
	case c.isOutside():
		return []*pyClass{c}
	case c.cyclic || len(c.bases) >= maxAncestors:
		return nil
	case c.lined:
		return c.line
	case !c.lineVaries:
		w.shared++
		c.line, c.lined = w.linearise(c), true
		w.shared--
		return c.line
	}
	line, ok := w.line[c]
	if !ok {
		line = w.linearise(c)
		w.line[c] = line
	}
	return line
}

func (w *world) linearise(c *pyClass) []*pyClass {
	bases, ok := w.basesOf(c)
	if !ok {
		return nil
	}
	seqs := make([][]*pyClass, 0, len(bases)+1)
	entries := len(bases)
	for _, b := range bases {
		line := w.linear(b)
		if line == nil || len(line) >= maxAncestors {
			return nil
		}
		seqs = append(seqs, line)
		entries += len(line)
	}
	// Each class merged looks at the head of every list.
	if !w.charge(entries + min(entries, maxAncestors)*len(bases)) {
		return nil
	}
	out, ok := merge(c, append(seqs, bases))
	if !ok {
		out = w.inWrittenOrder(c)
	}
	if len(out) > maxAncestors {
		return nil
	}
	return out
}

// inWrittenOrder is linear's order for a class C3 has none for, nil when it
// would be too long or the budget is spent.
func (w *world) inWrittenOrder(c *pyClass) []*pyClass {
	var out []*pyClass
	seen := map[*pyClass]bool{}
	var visit func(*pyClass) bool
	visit = func(c *pyClass) bool {
		if seen[c] {
			return true
		}
		if len(seen) >= maxAncestors {
			return false
		}
		seen[c] = true
		if !c.isOutside() {
			bases, ok := w.basesOf(c)
			if !ok {
				return false
			}
			for _, b := range slices.Backward(bases) {
				if !visit(b) {
					return false
				}
			}
		}
		out = append(out, c)
		return true
	}
	if !visit(c) {
		return nil
	}
	slices.Reverse(out)
	return out
}

// merge is the C3 merge of seqs behind c, broken off above maxAncestors; ok
// is false when there is none.
func merge(c *pyClass, seqs [][]*pyClass) (out []*pyClass, ok bool) {
	out = append(out, c)
	if len(seqs) == 2 { // one base
		return append(out, seqs[0]...), true
	}
	inTail := map[*pyClass]int{}
	left := 0
	for _, s := range seqs {
		left += len(s)
		for i, x := range s {
			if i > 0 {
				inTail[x]++
			}
		}
	}
	for left > 0 && len(out) <= maxAncestors {
		i := slices.IndexFunc(seqs, func(s []*pyClass) bool { return len(s) > 0 && inTail[s[0]] == 0 })
		if i < 0 {
			return nil, false
		}
		next := seqs[i][0]
		out = append(out, next)
		for j, s := range seqs {
			if len(s) > 0 && s[0] == next {
				seqs[j] = s[1:]
				left--
				if len(s) > 1 {
					inTail[s[1]]--
				}
			}
		}
	}
	return out, true
}
