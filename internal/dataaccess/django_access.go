package dataaccess

import (
	"cmp"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// Reasons of ORMResult.Unattached (data-model.md).
const (
	missUnknownModel    = "unknown_model"
	missNoTableName     = "no_table_name"
	missAbstractModel   = "abstract_model"
	missTooManyModels   = "too_many_models"
	missUnknownInstance = "unknown_instance"
)

// Bounds. What lies beyond one is unknown: never guessed, and an access
// through it is not reported.
const (
	// maxNesting bounds the enclosing scopes a name is looked up in.
	maxNesting = 64
	// maxVariables bounds how many variables one value is followed through.
	maxVariables = 100
	// maxAlternatives bounds what one expression may denote.
	maxAlternatives = 64
	// maxRounds bounds how often a variable bound to itself
	// (`qs = qs.first()`) is read again.
	maxRounds = 4
	// maxImports bounds the imports one function has for one name.
	maxImports = 16
)

const (
	djangoGetUser   = "django.contrib.auth.get_user_model"
	djangoUserName  = "django.conf.settings.AUTH_USER_MODEL"
	djangoAnonymous = "django.contrib.auth.models.AnonymousUser"
)

// ormKind is what an expression holds, as far as queries care.
type ormKind int

const (
	ormOver    ormKind = iota // nothing a query continues from
	ormClass                  // the model class
	ormQuery                  // a manager or query set
	ormRows                   // a list or iterator of instances
	ormPair                   // (instance, created)
	ormRow                    // an instance
	ormRowOrQs                // a subscript of a query set: an instance or a slice
)

// ormStep is a method of a manager or query set: its direction ("" when it
// touches no table) and what it returns.
type ormStep struct {
	dir   string
	gives ormKind
	plain bool // it returns a query set or iterator whose items are no instances
}

func steps(into map[string]ormStep, s ormStep, async bool, names string) {
	for _, n := range strings.Fields(names) {
		into[n] = s
		if async {
			into["a"+n] = s
		}
	}
}

// djangoSteps are the methods of Django's Manager and QuerySet (FR-007).
var djangoSteps = func() map[string]ormStep {
	m := map[string]ormStep{}
	steps(m, ormStep{dir: DirRead, gives: ormQuery}, false, `all filter exclude annotate alias order_by reverse
		distinct none fetch_mode union intersection difference select_related prefetch_related extra defer only using
		select_for_update complex_filter get_queryset db_manager`)
	steps(m, ormStep{dir: DirRead, gives: ormQuery, plain: true}, false, "values values_list dates datetimes")
	steps(m, ormStep{dir: DirRead, gives: ormRows}, true, "iterator")
	steps(m, ormStep{dir: DirRead, gives: ormRow}, true, "get first last latest earliest")
	steps(m, ormStep{dir: DirRead}, true, "count exists contains aggregate explain in_bulk")
	steps(m, ormStep{dir: DirWrite, gives: ormRow}, true, "create")
	steps(m, ormStep{dir: DirWrite, gives: ormRows}, true, "bulk_create")
	steps(m, ormStep{dir: DirWrite}, true, "update bulk_update delete")
	steps(m, ormStep{dir: DirWrite}, false, "_update _raw_delete")
	steps(m, ormStep{dir: DirReadWrite, gives: ormPair}, true, "get_or_create update_or_create")
	// The SQL of raw() is not read: it may do anything.
	steps(m, ormStep{dir: DirReference, gives: ormRows}, false, "raw")
	steps(m, ormStep{gives: ormRow}, false, "model") // the class: a new instance
	return m
}()

// Methods of the managers Django gives its own models.
var (
	djangoNaturalSteps = func() map[string]ormStep {
		m := map[string]ormStep{}
		steps(m, ormStep{dir: DirRead, gives: ormRow}, true, "get_by_natural_key")
		steps(m, ormStep{}, false, "normalize_email make_random_password clear_cache encode")
		return m
	}()
	djangoUserSteps = func() map[string]ormStep {
		m := maps.Clone(djangoNaturalSteps)
		steps(m, ormStep{dir: DirWrite, gives: ormRow}, true, "create_user create_superuser")
		steps(m, ormStep{dir: DirRead, gives: ormQuery}, false, "with_perm")
		return m
	}()
	djangoTypeSteps = func() map[string]ormStep {
		m := maps.Clone(djangoNaturalSteps)
		steps(m, ormStep{dir: DirRead, gives: ormRow}, false, "get_for_model get_for_id get_current")
		steps(m, ormStep{dir: DirRead}, false, "get_for_models")
		return m
	}()
	djangoLogSteps = func() map[string]ormStep {
		m := map[string]ormStep{}
		steps(m, ormStep{dir: DirWrite}, false, "log_action log_actions save")
		steps(m, ormStep{}, false, "encode")
		return m
	}()
)

// djangoOwnManagers are the extra methods of `objects` on Django's models, and
// on the abstract ones for the member's models that derive from them.
var djangoOwnManagers = map[string]map[string]ormStep{
	djangoUser: djangoUserSteps,
	"django.contrib.auth.models.AbstractUser":                  djangoUserSteps,
	"django.contrib.auth.models.Group":                         djangoNaturalSteps,
	"django.contrib.auth.models.Permission":                    djangoNaturalSteps,
	"django.contrib.contenttypes.models.ContentType":           djangoTypeSteps,
	"django.contrib.sites.models.Site":                         djangoTypeSteps,
	"django.contrib.admin.models.LogEntry":                     djangoLogSteps,
	"django.contrib.sessions.models.Session":                   djangoLogSteps,
	"django.contrib.sessions.base_session.AbstractBaseSession": djangoLogSteps,
}

// djangoManagers are Django's manager and query-set classes, with the extra
// methods each has.
var djangoManagers = map[string]map[string]ormStep{
	"django.db.models.Manager":                      nil,
	"django.db.models.manager.Manager":              nil,
	"django.db.models.manager.BaseManager":          nil,
	"django.contrib.gis.db.models.Manager":          nil,
	"django.db.models.QuerySet":                     nil,
	"django.db.models.query.QuerySet":               nil,
	"django.contrib.auth.models.UserManager":        djangoUserSteps,
	"django.contrib.auth.models.BaseUserManager":    djangoNaturalSteps,
	"django.contrib.auth.base_user.BaseUserManager": djangoNaturalSteps,
}

// managerNames are the attributes that are a manager on every model.
var managerNames = map[string]bool{"objects": true, "_default_manager": true, "_base_manager": true}

// instanceWrites are Django's methods that change the row of an instance.
var instanceWrites = map[string]bool{"save": true, "asave": true, "delete": true, "adelete": true}

// scalarTypes are the built-in types whose values have no method a query set
// or an instance has.
var scalarTypes = map[string]bool{"int": true, "float": true, "bool": true, "complex": true, "str": true, "bytes": true}

// ormManager is a manager of a model. Only of Django's own (known) are the
// methods and their directions certain; extra holds what it adds to
// djangoSteps.
type ormManager struct {
	known bool
	extra map[string]ormStep
}

// ormAlt is one thing an expression may hold, with the access its chain has
// made so far.
type ormAlt struct {
	kind  ormKind
	model *djangoModel
	mgr   *ormManager // of a query
	plain bool        // a query whose items are no instances (values)

	named    bool   // the code names the model, rather than a variable or type
	dir      string // the direction so far, "" when no step made an access
	unsure   bool   // the direction is DirReference for want of a known method
	instance bool   // the last deciding step was one of an instance
	via      string // the project method the direction comes from (T010)
	viaScip  string
}

// ormValue is everything an expression may hold. The zero value is a thing
// known to be nothing of a model's.
type ormValue struct {
	alts []ormAlt
	// unknown: a binding nobody can read may give something else.
	unknown bool
	// unseen: the name may be something the member does not show.
	unseen bool
	many   bool // more than maxAlternatives: alts are only some
	void   bool // None and the like: says nothing about a variable
	// missed: a manager chain on a model nobody can tell.
	missed bool
	// userFunc: it is, or beside something unseen may be, Django's
	// get_user_model itself.
	userFunc bool
}

// other reports a value known to hold nothing of a model's.
func (v *ormValue) other() bool {
	return len(v.alts) == 0 && !v.unknown && !v.unseen && !v.void && !v.many
}

func (v *ormValue) add(a ormAlt) {
	for i := range v.alts {
		b := &v.alts[i]
		if b.kind == a.kind && b.model == a.model && b.plain == a.plain && b.mgr == a.mgr && b.dir == a.dir {
			b.named = b.named && a.named
			return
		}
	}
	if len(v.alts) >= maxAlternatives {
		v.many = true
		return
	}
	v.alts = append(v.alts, a)
}

// merge adds what another binding of the same name may hold.
func (v *ormValue) merge(o ormValue) {
	for _, a := range o.alts {
		v.add(a)
	}
	v.unknown = v.unknown || o.unknown
	v.unseen = v.unseen || o.unseen
	v.many = v.many || o.many
	v.userFunc = v.userFunc || o.userFunc
}

// mergeAll is what a name with these bindings may hold: a thing known to be
// no model's beside a model's makes it unknown, None says nothing.
func mergeAll(vs []ormValue) ormValue {
	var out ormValue
	others, voids := 0, 0
	for i := range vs {
		switch v := &vs[i]; {
		case v.void:
			voids++
		case v.other():
			others++
		case len(v.alts) == 0 && !v.many: // something nobody can read
			out.unknown = true
		default:
			out.merge(*v)
		}
	}
	if len(out.alts) > 0 && others > 0 {
		out.unknown = true
	}
	out.void = voids > 0 && voids == len(vs)
	return out
}

// chainStep is one step of a receiver chain: a name, or "[]".
type chainStep struct {
	name   string
	called bool
	args   []syntax.Expr // when the tree holds the step
}

// chainOf returns the steps of e, root first. A root that is no name (a
// conditional, say) is returned beside them. lost is true when the tree does
// not hold the root and there is no Spine.
func chainOf(e *syntax.Expr) (out []chainStep, root *syntax.Expr, lost bool) {
	if len(e.Spine) > 0 {
		out = make([]chainStep, len(e.Spine))
		for i, s := range e.Spine {
			out[i] = chainStep{name: s.Name, called: s.Called}
		}
		return out, nil, false
	}
	depth := 1
	for ; e != nil; e, depth = e.Recv, depth+1 {
		switch {
		case e.Kind == syntax.ExprName, e.Kind == syntax.ExprAttr:
			out = append(out, chainStep{name: e.Text})
		case e.Kind == syntax.ExprCall && e.Text != "":
			out = append(out, chainStep{name: e.Text, called: true, args: e.Args})
		case e.Kind == syntax.ExprSubscript:
			out = append(out, chainStep{name: "[]", args: e.Args})
		default:
			slices.Reverse(out)
			return out, e, e.Kind == syntax.ExprOther && depth >= syntax.MaxExprDepth
		}
	}
	slices.Reverse(out)
	return out, nil, false
}

// --- scopes ---

// nameBinding is one binding of a name in one scope: exactly one of expr,
// local, class and imported is set; none for a function definition.
type nameBinding struct {
	line     int
	expr     *syntax.Expr
	local    *syntax.Local
	class    int // symbol index of a class definition, -1 for none
	imported *syntax.Reference
}

type scopeName struct {
	sym  int // -1: the module
	name string
}

// scopeValue is the memo of valueOf.
type scopeValue struct {
	ormValue
	done bool
	self bool // read while it was computed
}

type classKey struct {
	fc   *fileCtx
	path string
}

// fileScopes are the names one file binds, by the function, class or module
// that binds them.
type fileScopes struct {
	r      *accessReader
	fc     *fileCtx
	module *fileCtx // fc without the imports inside functions
	parent []int    // enclosing function or class of each symbol, -1 for none
	bound  map[scopeName][]nameBinding
	// plain holds the names some binding gives a value, rather than an import
	// or, at module level, a class.
	plain map[scopeName]bool
	// elsewhere are names a global or nonlocal statement of a function makes
	// one with those of the scopes around it.
	elsewhere map[scopeName]bool
	values    map[scopeName]*scopeValue
	active    []scopeName // the variables being evaluated, innermost last
	imports   map[scopeName]*fileCtx
	classes   map[classKey]ormValue
	supers    map[int]ormValue
	wildcards bool // the module has wildcard imports
}

func (r *accessReader) scopes(fc *fileCtx) *fileScopes {
	f := fc.f
	s := &fileScopes{
		r: r, fc: fc, parent: symbolParents(f), bound: map[scopeName][]nameBinding{}, elsewhere: map[scopeName]bool{}, plain: map[scopeName]bool{},
		values: map[scopeName]*scopeValue{}, imports: map[scopeName]*fileCtx{}, classes: map[classKey]ormValue{}, supers: map[int]ormValue{},
	}
	bind := func(sym int, name string, b nameBinding) {
		k := scopeName{sym, name}
		s.bound[k] = append(s.bound[k], b)
		if b.imported == nil && (b.class < 0 || sym >= 0) {
			s.plain[k] = true
		}
	}
	children := map[int][]int{}
	for i, sym := range f.Symbols {
		b := nameBinding{line: sym.LineStart, class: -1}
		switch {
		case typeKinds[sym.Kind]:
			b.class = i
		case sym.Kind != "func" && sym.Kind != "method":
			continue // a module variable: its assignment binds it
		}
		children[s.parent[i]] = append(children[s.parent[i]], i)
		bind(s.parent[i], sym.Name, b)
	}
	s.module = &fileCtx{f: f}
	for i := range fc.imports {
		imp := &fc.imports[i]
		sym := -1
		if imp.Nested {
			sym = enclosingAt(f, children, imp.Line)
		} else {
			s.module.imports = append(s.module.imports, *imp)
			s.wildcards = s.wildcards || imp.Name == "*"
		}
		bind(sym, imp.Name, nameBinding{line: imp.Line, class: -1, imported: imp})
	}
	for i := range f.Assigns {
		a := &f.Assigns[i]
		bind(a.FromSymbol, a.Target, nameBinding{line: a.Line, class: -1, expr: &a.Value})
	}
	for i := range f.Locals {
		if l := &f.Locals[i]; l.Ref {
			for at, n := l.FromSymbol, 0; at >= 0 && n < maxNesting; at, n = s.parent[at], n+1 {
				s.elsewhere[scopeName{at, l.Name}] = true
			}
			s.elsewhere[scopeName{-1, l.Name}] = true
		} else {
			bind(l.FromSymbol, l.Name, nameBinding{line: l.Line, class: -1, local: l})
		}
	}
	for i := range f.Fields {
		// A class body's own names.
		if fd := &f.Fields[i]; !fd.Outside && fd.Value != nil && fd.FromSymbol >= 0 && typeKinds[f.Symbols[fd.FromSymbol].Kind] {
			bind(fd.FromSymbol, fd.Name, nameBinding{line: fd.Line, class: -1, expr: fd.Value})
		}
	}
	return s
}

// symbolParents finds the function or class each symbol lies in. Symbols come
// in source order, an outer one before those inside it.
func symbolParents(f *syntax.FileResult) []int {
	out := make([]int, len(f.Symbols))
	var open []int
	for i, s := range f.Symbols {
		for len(open) > 0 && s.LineStart > f.Symbols[open[len(open)-1]].LineEnd {
			open = open[:len(open)-1]
		}
		out[i] = -1
		if len(open) > 0 {
			out[i] = open[len(open)-1]
		}
		if typeKinds[s.Kind] || s.Kind == "func" || s.Kind == "method" {
			open = append(open, i)
		}
	}
	return out
}

// enclosingAt is the innermost function or class that holds line.
func enclosingAt(f *syntax.FileResult, children map[int][]int, line int) int {
	at := -1
	for {
		in := children[at]
		i := sort.Search(len(in), func(i int) bool { return f.Symbols[in[i]].LineStart > line }) - 1
		if i < 0 || f.Symbols[in[i]].LineEnd < line {
			return at
		}
		at = in[i]
	}
}

func (s *fileScopes) isClass(sym int) bool { return typeKinds[s.fc.f.Symbols[sym].Kind] }

// lookup finds the scope that binds name for code in sym, -1 for the module
// or none. As in Python, a class body's names are seen in the body only.
func (s *fileScopes) lookup(sym int, name string) (scope int, ok bool) {
	at := sym
	for n := 0; at >= 0; n++ {
		if n == maxNesting {
			return -1, false
		}
		s.r.work++
		if (at == sym || !s.isClass(at)) && len(s.bound[scopeName{at, name}]) > 0 {
			return at, true
		}
		at = s.parent[at]
	}
	return -1, true
}

// valueOf is what name holds in the scope that binds it, over all its
// bindings there: the facts carry no control flow.
func (s *fileScopes) valueOf(k scopeName) ormValue {
	if v := s.values[k]; v != nil {
		if v.done {
			return v.ormValue
		}
		if s.active[len(s.active)-1] == k { // qs = qs.filter(...)
			v.self = true
			known := v.ormValue
			known.void = len(known.alts) == 0 // for now: the other bindings say
			return known
		}
		return ormValue{unknown: true} // two variables that hold each other
	}
	if len(s.active) >= maxVariables {
		return ormValue{unknown: true}
	}
	v := &scopeValue{}
	s.values[k] = v
	s.active = append(s.active, k)
	for round := 0; ; round++ {
		next := s.bindings(k)
		settled := !v.self || len(next.alts) == len(v.alts) && next.unknown == v.unknown
		v.ormValue = next
		if settled {
			break
		}
		if round == maxRounds {
			v.unknown = true
			break
		}
	}
	if v.self && v.void {
		v.ormValue = ormValue{unknown: true}
	}
	s.active = s.active[:len(s.active)-1]
	v.done = true
	return v.ormValue
}

func (s *fileScopes) bindings(k scopeName) ormValue {
	bs := s.bound[k]
	vs := make([]ormValue, 0, len(bs)+1)
	if s.elsewhere[k] {
		vs = append(vs, ormValue{unknown: true})
	}
	// `x: Order = load()`: the declaration says what the value is.
	// A later `x = load()` does not change it, though another model does.
	declared := map[int]bool{}
	var typed []ormValue
	for _, b := range bs {
		if b.local != nil && b.local.Declared {
			if v := s.typed(k.sym, b.local); len(v.alts) > 0 {
				typed = append(typed, v)
				declared[b.line] = true
			}
		}
	}
	imports := false
	for _, b := range bs {
		s.r.work++
		switch {
		case b.imported != nil, b.class >= 0 && k.sym < 0:
			if !imports { // all at once: a fallback has several
				vs = append(vs, s.classRef(s.importer(k), []string{k.name}))
			}
			imports = true
		case b.class >= 0:
			vs = append(vs, classValue(s.r, s.r.ix.classAt(s.fc, b.class)))
		case b.expr != nil:
			if !declared[b.line] {
				vs = append(vs, held(s.eval(b.expr, k.sym)))
			}
		case b.local == nil:
			vs = append(vs, ormValue{}) // a function
		case !b.local.Declared:
			vs = append(vs, s.local(k.sym, b.local))
		}
	}
	if len(typed) > 0 {
		for _, v := range vs {
			if len(v.alts) > 0 {
				v.unknown = false
				typed = append(typed, v)
			}
		}
		if s.elsewhere[k] {
			typed = append(typed, ormValue{unknown: true})
		}
		return mergeAll(typed)
	}
	if len(vs) == 0 {
		return ormValue{unknown: true}
	}
	return mergeAll(vs)
}

// held is v as a variable holds it: the model is no longer named, and a new
// chain starts.
func held(v ormValue) ormValue {
	out := ormValue{unknown: v.unknown || v.missed, unseen: v.unseen, many: v.many, void: v.void}
	for _, a := range v.alts {
		if a.kind == ormOver {
			out.unknown = true
			continue
		}
		out.add(ormAlt{kind: a.kind, model: a.model, mgr: a.mgr, plain: a.plain})
	}
	return out
}

// local is what a parameter or a loop, with or tuple target holds.
func (s *fileScopes) local(sym int, l *syntax.Local) ormValue {
	switch {
	case l.From != nil:
		return itemOf(s.eval(l.From, sym), l.FromKind)
	case l.Param < 0 || l.Variadic || sym < 0:
		return ormValue{unknown: true}
	case l.Param == 0:
		if v, ok := s.receiver(sym, l.Name); ok {
			return v
		}
	}
	// The type and the default are written outside the function.
	v := s.typed(s.parent[sym], l)
	if l.Default != nil && l.Type == "" && l.Union == nil {
		v = mergeAll([]ormValue{v, held(s.eval(l.Default, s.parent[sym]))})
	}
	return v
}

// itemOf is an item of what v holds: any (FromIter) or the first of a pair
// (FromFirst).
func itemOf(v ormValue, kind string) ormValue {
	out := ormValue{unknown: v.unknown || v.missed || len(v.alts) == 0, unseen: v.unseen, many: v.many}
	for _, a := range v.alts {
		ok := kind == syntax.FromFirst && a.kind == ormPair ||
			kind == syntax.FromIter && !a.plain && (a.kind == ormQuery || a.kind == ormRows || a.kind == ormRowOrQs)
		if !ok {
			out.unknown = true
			continue
		}
		out.add(ormAlt{kind: ormRow, model: a.model})
	}
	return out
}

// receiver is what the first parameter of method sym holds: an instance or
// the class whose body the method lies in. ok is false for a plain function
// or a static method.
func (s *fileScopes) receiver(sym int, name string) (v ormValue, ok bool) {
	m := s.fc.f.Symbols[sym]
	if m.Kind != "method" || s.parent[sym] < 0 || !s.isClass(s.parent[sym]) {
		return v, false
	}
	decorators, _, _ := strings.Cut(m.Signature, "def ")
	if strings.Contains(decorators, "@staticmethod") {
		return v, false
	}
	v = classValue(s.r, s.r.ix.classAt(s.fc, s.parent[sym]))
	class := name == "cls" || strings.Contains(decorators, "@classmethod") ||
		m.Name == "__new__" || m.Name == "__init_subclass__" || m.Name == "__class_getitem__"
	for i := range v.alts {
		// The class at run time may be a subclass: the model is not named.
		v.alts[i].named = false
		if !class {
			v.alts[i].kind = ormRow
		}
	}
	return v, true
}

// typed is what a parameter or variable with a declared type holds, the
// annotation read in scope sym.
func (s *fileScopes) typed(sym int, l *syntax.Local) ormValue {
	types := l.Union
	if l.Type != "" {
		types = []string{l.Type}
	}
	if len(types) == 0 {
		return ormValue{unknown: true}
	}
	vs := make([]ormValue, 0, len(types))
	for _, t := range types {
		if scalarTypes[t] {
			if at, ok := s.lookup(sym, t); ok && len(s.bound[scopeName{at, t}]) == 0 {
				vs = append(vs, ormValue{void: true}) // like a number written out
				continue
			}
		}
		parts := strings.Split(t, ".")
		steps := make([]chainStep, len(parts))
		for i, p := range parts {
			steps[i].name = p
		}
		v, n := s.root(steps, sym)
		if n != len(parts) {
			v = ormValue{unknown: true}
		}
		out := ormValue{unknown: v.unknown, unseen: v.unseen, many: v.many, void: v.void}
		for _, a := range v.alts {
			if a.kind == ormClass {
				out.add(ormAlt{kind: ormRow, model: a.model})
			}
		}
		if len(out.alts) == 0 && v.unseen {
			out = ormValue{unknown: true}
		}
		vs = append(vs, out)
	}
	return mergeAll(vs)
}

// importer is the file as the name k sees it: a name that only imports bind
// is followed through them alone, one of the module that has other bindings
// or may come from a wildcard through the whole module.
func (s *fileScopes) importer(k scopeName) *fileCtx {
	if k.sym < 0 && (s.wildcards || s.plain[k] || len(s.bound[k]) == 0) {
		return s.module
	}
	if fc := s.imports[k]; fc != nil {
		return fc
	}
	fc := &fileCtx{f: s.fc.f}
	s.imports[k] = fc
	type written struct{ module, member string }
	seen := map[written]bool{}
	for _, b := range s.bound[k] {
		s.r.work++
		if b.imported == nil {
			if k.sym < 0 { // a class of the module beside its imports
				s.imports[k] = s.module
				return s.module
			}
			continue
		}
		if w := (written{b.imported.Imported, b.imported.Member}); !seen[w] {
			seen[w] = true
			fc.only = append(fc.only, *b.imported)
		}
		if len(fc.only) > maxImports {
			fc.crowded = true
			break
		}
	}
	return fc
}

// --- classes ---

// classValue is the class c itself.
func classValue(r *accessReader, c *pyClass) ormValue {
	switch {
	case c == nil:
		return ormValue{unknown: true}
	case c.model != nil:
		return ormValue{alts: []ormAlt{{kind: ormClass, model: c.model, named: true}}}
	}
	// A class of an unseen library may be a model.
	return ormValue{unseen: !r.ancestry(c).complete}
}

// classRef is what a dotted name of the module, or of an import, holds when
// it is a class; unseen when nobody can tell.
func (s *fileScopes) classRef(fc *fileCtx, parts []string) ormValue {
	k := classKey{fc, strings.Join(parts, ".")}
	v, ok := s.classes[k]
	if ok {
		return v
	}
	switch {
	case fc.crowded:
		v.unseen = true
	case fc.only == nil:
		v = s.r.classesValue(fc.f.Project, s.r.ix.classesAt(fc, parts))
	default:
		others := false
		for i := range fc.only {
			t := s.r.imported(fc, fc.only[i:i+1], parts)
			others = others || t.other()
			v.void = v.void || t.void
			v.merge(t)
		}
		v.settle(others)
	}
	s.classes[k] = v
	return v
}

type importKey struct {
	project string
	to      rxName
}

// imported is what a dotted name holds through one import. All functions and
// files of a project that import the same thing share the answer.
func (r *accessReader) imported(fc *fileCtx, one []syntax.Reference, parts []string) ormValue {
	k := importKey{fc.f.Project, importedName(one[0], parts)}
	v, ok := r.imports[k]
	if !ok {
		v = r.classesValue(fc.f.Project, r.ix.classesAt(&fileCtx{f: fc.f, only: one}, parts))
		r.imports[k] = v
	}
	return v
}

// classesValue is what a name of project that denotes d holds.
func (r *accessReader) classesValue(project string, d denoted) (v ormValue) {
	inner := !slices.ContainsFunc(d.classes, func(c *pyClass) bool { return !c.local })
	others := false
	v.unseen = d.unseen
	for _, c := range d.classes {
		if c.local { // a function's own class: this name does not reach it
			v.unseen = v.unseen || inner
			continue
		}
		cv := classValue(r, c)
		others = others || cv.other()
		for i := range cv.alts {
			cv.alts[i].named = !d.alias[c]
		}
		v.merge(cv)
	}
	for _, q := range d.outside {
		switch m := r.ix.builtins[q]; {
		case m != nil:
			v.add(ormAlt{kind: ormClass, model: m, named: !d.alias[q]})
		case q == djangoAnonymous:
			v.void = true // its save() and delete() raise
		case q == djangoUserName:
			v.merge(r.userModel(project))
		case q == djangoGetUser:
			v.userFunc = true
		default:
			is, sure := r.userVariable(project, q)
			if is {
				v.merge(r.userModel(project))
			}
			v.unseen = v.unseen || !is || !sure
		}
	}
	if v.userFunc && len(d.classes) > 0 {
		v.unseen = true
	}
	v.settle(others)
	return v
}

// settle ends the reading of a name; others: it may also be a class that is
// no model.
func (v *ormValue) settle(others bool) {
	if len(v.alts) > 0 {
		v.unseen = v.unseen || others
		v.void = false
	}
}

// userModel is get_user_model() in project.
func (r *accessReader) userModel(project string) ormValue {
	v, ok := r.users[project]
	if !ok {
		for _, m := range r.ix.userModels(project) {
			v.add(ormAlt{kind: ormClass, model: m})
		}
		v.unseen = len(v.alts) == 0
		r.users[project] = v
	}
	return v
}

// userVariable reports a module-level variable of project that only ever
// holds get_user_model(); sure is false when that function may also be one
// nobody can see.
func (r *accessReader) userVariable(project, q string) (is, sure bool) {
	k := qname{project, q}
	v, ok := r.userVars[k]
	if !ok {
		v.is, v.sure = r.readUserVariable(r.ix.values[k])
		r.userVars[k] = v
	}
	return v.is, v.sure
}

type userVariable struct{ is, sure bool }

func (r *accessReader) readUserVariable(vals []boundValue) (is, sure bool) {
	seen := map[classKey]bool{} // a binding written again is read once
	sure = true
	for _, v := range vals {
		r.work++
		e := v.expr
		if v.in != nil || v.aug || e.Kind != syntax.ExprCall || e.Text != "get_user_model" {
			return false, false
		}
		parts := []string{e.Text}
		if e.Recv != nil {
			head, ok := dotted(e.Recv)
			if !ok {
				return false, false
			}
			parts = append(head, e.Text)
		}
		k := classKey{v.fc, strings.Join(parts, ".")}
		if seen[k] {
			continue
		}
		seen[k] = true
		d := r.ix.classesAt(v.fc, parts)
		if !slices.Contains(d.outside, djangoGetUser) {
			return false, false
		}
		sure = sure && len(d.outside) == 1 && len(d.classes) == 0 && !d.unseen
	}
	return len(vals) > 0, sure
}

// root evaluates the start of a chain written in scope sym: a variable, or
// the dotted name of a class. It returns how many steps that took.
func (s *fileScopes) root(steps []chainStep, sym int) (ormValue, int) {
	first := steps[0]
	at, ok := s.lookup(sym, first.name)
	if !ok {
		return ormValue{unknown: true}, 1
	}
	k := scopeName{at, first.name}
	if len(s.bound[k]) == 0 && first.called {
		switch {
		case first.name == "super":
			return s.super(sym), 1
		case first.name == "type" && len(first.args) == 1:
			return classOf(s.eval(&first.args[0], sym)), 1
		}
	}
	if !s.plain[k] { // a class or module, whose attributes may be classes
		v, n := s.dottedClass(s.importer(k), steps)
		if s.elsewhere[k] {
			v.unseen = true
		}
		return v, n
	}
	v := s.valueOf(k)
	if at < 0 {
		v = moduleValue(v, sym >= 0)
	}
	if first.called {
		v = called(v)
	}
	return v, 1
}

// moduleValue is a module-level variable for the code that reads it. A class
// it may hold is a name like any other, which may also be something unseen.
// Query sets and instances are followed in the module's own code only.
func moduleValue(v ormValue, inside bool) ormValue {
	out := ormValue{unseen: v.unseen, many: v.many, void: v.void}
	for _, a := range v.alts {
		if a.kind == ormClass {
			out.add(a)
		}
	}
	switch {
	case len(out.alts) == len(v.alts) && len(v.alts) > 0:
		out.unseen = out.unseen || v.unknown
		return out
	case inside:
		out.unknown = len(v.alts) > 0 || v.unknown
		return out
	}
	return v
}

// dottedClass finds the shortest prefix of steps that names a class.
func (s *fileScopes) dottedClass(fc *fileCtx, steps []chainStep) (ormValue, int) {
	var parts []string
	for i, st := range steps {
		if st.name == "[]" {
			break
		}
		parts = append(parts, st.name)
		s.r.work++
		v := s.classRef(fc, parts)
		if st.called && v.userFunc {
			u := s.r.userModel(s.fc.f.Project)
			// A function of that name nobody can see may return any model.
			u.unseen = u.unseen || v.unseen || len(v.alts) > 0
			return u, i + 1
		}
		if !v.unseen || len(v.alts) > 0 {
			if st.called {
				v = called(v)
			}
			return v, i + 1
		}
		if st.called || fc.crowded {
			break
		}
	}
	return ormValue{unseen: true}, 1
}

// called is a call of v: a class gives an instance.
func called(v ormValue) ormValue {
	out := v
	out.alts = nil
	for _, a := range v.alts {
		if a.kind != ormClass {
			out.unknown = true
			continue
		}
		a.kind = ormRow
		out.add(a)
	}
	return out
}

// classOf is the class of v: type(v) and v.__class__.
func classOf(v ormValue) ormValue {
	out := ormValue{unknown: v.unknown || len(v.alts) == 0, unseen: v.unseen, many: v.many}
	for _, a := range v.alts {
		if a.kind != ormRow {
			out.unknown = true
			continue
		}
		out.add(ormAlt{kind: ormClass, model: a.model})
	}
	return out
}

// super is super() in sym: the instance, of whose methods only Django's
// matter.
func (s *fileScopes) super(sym int) ormValue {
	v, ok := s.supers[sym]
	if !ok {
		v = s.readSuper(sym)
		s.supers[sym] = v
	}
	return v
}

func (s *fileScopes) readSuper(sym int) ormValue {
	for n := 0; sym >= 0 && n < maxNesting; n++ {
		if s.isClass(sym) {
			break
		}
		if v, ok := s.receiver(sym, ""); ok {
			return v
		}
		sym = s.parent[sym]
	}
	return ormValue{unknown: true}
}

// --- managers ---

type ancestry struct {
	line     []*pyClass // stand-ins for classes outside the member included
	complete bool
}

func (r *accessReader) ancestry(c *pyClass) ancestry {
	a, ok := r.lines[c]
	if !ok {
		a.line = r.ix.newWorld(&budget{left: maxWork}, nil).linear(c)
		a.complete = a.line != nil && !c.lineVaries && !slices.ContainsFunc(a.line, func(c *pyClass) bool { return c.opaque })
		r.lines[c] = a
	}
	return a
}

type managerKey struct {
	model *djangoModel
	name  string
}

// manager is the manager a model has under a name, nil when it is none.
func (r *accessReader) manager(m *djangoModel, name string) *ormManager {
	k := managerKey{m, name}
	mgr, ok := r.managers[k]
	if !ok {
		mgr = r.findManager(m, name)
		r.managers[k] = mgr
	}
	return mgr
}

// findManager reads the model's class body and its bases'. A manager that is
// not certainly Django's own is not known: T010 looks its methods up, and
// r.step is where it does.
func (r *accessReader) findManager(m *djangoModel, name string) *ormManager {
	unknown := &ormManager{}
	if m.cls == nil {
		if managerNames[name] {
			return &ormManager{known: true, extra: djangoOwnManagers[m.qual]}
		}
		return nil
	}
	a := r.ancestry(m.cls)
	if name == "_default_manager" || name == "_base_manager" {
		// The first manager declared, unless Meta names another.
		if !a.complete {
			return unknown
		}
		for _, c := range a.line {
			for _, meta := range c.metas {
				if len(meta.fields["default_manager_name"])+len(meta.fields["base_manager_name"]) > 0 {
					return unknown
				}
			}
			if name == "_base_manager" {
				continue
			}
			if !c.isOutside() && r.ownManagers(c) {
				return unknown
			}
		}
		return &ormManager{known: true}
	}
	extra := map[string]ormStep(nil)
	for i, c := range a.line {
		if c.isOutside() {
			if c.opaque {
				break
			}
			for _, q := range c.names {
				if own := djangoOwnManagers[q]; own != nil && extra == nil {
					extra = own
				}
			}
			continue
		}
		if len(c.fields[name]) == 0 {
			continue
		}
		mgr := r.declared(c, name)
		if mgr != nil && i > 0 && m.cls.lineVaries {
			return unknown
		}
		return mgr
	}
	switch {
	case name != "objects":
		return nil
	case !a.complete:
		return unknown // a base nobody can read may declare it
	}
	return &ormManager{known: true, extra: extra}
}

// ownManagers reports whether c's body declares, or may declare, a manager
// that is not certainly Django's own.
func (r *accessReader) ownManagers(c *pyClass) bool {
	own, ok := r.owns[c]
	if !ok {
		for field := range c.fields {
			mgr := r.declared(c, field)
			own = own || mgr != nil && !mgr.known || mgr == nil && r.maybeManager(c, field)
		}
		r.owns[c] = own
	}
	return own
}

// maybeManager reports whether c's body binds field, which is not known to be
// a manager, to a call of something nobody can see: it may make one.
func (r *accessReader) maybeManager(c *pyClass, field string) bool {
	return slices.ContainsFunc(c.fields[field], func(fd syntax.Field) bool { return r.unseenCall(c, fd.Value) })
}

func (r *accessReader) unseenCall(c *pyClass, e *syntax.Expr) bool {
	if e.Kind != syntax.ExprCall {
		return false
	}
	parts, ok := dotted(e.Recv)
	if e.Text == "" || e.Recv != nil && !ok {
		return true // the callee is itself computed
	}
	parts = append(parts, e.Text)
	if len(parts) == 1 && r.ix.unbound(c.fc, e.Text) {
		return false // property() and the like
	}
	d := r.ix.classesAt(c.fc, parts)
	return d.unseen || d.opaque || slices.ContainsFunc(d.classes, func(k *pyClass) bool { return !r.ancestry(k).complete })
}

// maybeHeld reports whether an attribute of model m, which is no known
// manager, may be one.
func (r *accessReader) maybeHeld(m *djangoModel, name string) bool {
	if m.cls == nil {
		return false
	}
	for _, c := range r.ancestry(m.cls).line {
		if len(c.fields[name]) > 0 {
			return r.maybeManager(c, name)
		}
	}
	return false
}

type declaredKey struct {
	cls  *pyClass
	name string
}

// declared is the manager class c's body binds to name, nil when the value is
// none.
func (r *accessReader) declared(c *pyClass, name string) *ormManager {
	k := declaredKey{c, name}
	mgr, ok := r.fields[k]
	if !ok {
		mgr = r.readDeclared(c, name)
		r.fields[k] = mgr
	}
	return mgr
}

func (r *accessReader) readDeclared(c *pyClass, name string) *ormManager {
	var out *ormManager
	for i := range c.fields[name] {
		fd := &c.fields[name][i]
		mgr := r.managerExpr(c, fd.Value)
		if mgr == nil && name == "objects" {
			mgr = &ormManager{} // whatever it is, the project's own
		}
		if i > 0 && (mgr == nil || !mgr.known) {
			mgr = &ormManager{}
		}
		out = mgr
		if out != nil && !out.known {
			break
		}
	}
	return out
}

// managerExpr reads the value of a class-body field: a call of a manager
// class, Manager.from_queryset(Q)() or Q.as_manager().
func (r *accessReader) managerExpr(c *pyClass, e *syntax.Expr) *ormManager {
	steps, root, _ := chainOf(e)
	if e.Kind != syntax.ExprCall {
		return nil
	}
	if root != nil { // Manager.from_queryset(Q)(): the callee is a call
		if inner := e.Recv; e.Text == "" && inner != nil && inner.Kind == syntax.ExprCall && inner.Text == "from_queryset" {
			return &ormManager{}
		}
		return nil
	}
	parts := make([]string, 0, len(steps))
	for i, st := range steps {
		if st.name == "[]" || st.called && i < len(steps)-1 {
			return nil
		}
		parts = append(parts, st.name)
	}
	if n := len(parts) - 1; n > 0 && parts[n] == "as_manager" {
		parts = parts[:n]
	}
	d := r.ix.classesAt(c.fc, parts)
	for _, k := range d.classes {
		if r.isManager[k] {
			return &ormManager{}
		}
	}
	for _, q := range d.outside {
		if extra, ok := djangoManagers[q]; ok {
			return &ormManager{known: len(d.classes)+len(d.outside) == 1 && !d.unseen, extra: extra}
		}
	}
	return nil
}

// --- chains ---

// accessReader finds the accesses of one member.
type accessReader struct {
	ix        *djangoIndex
	cap       int
	isManager map[*pyClass]bool
	managers  map[managerKey]*ormManager
	fields    map[declaredKey]*ormManager // memo of declared
	owns      map[*pyClass]bool           // memo of ownManagers
	lines     map[*pyClass]ancestry
	users     map[string]ormValue
	userVars  map[qname]userVariable // memo of userVariable
	imports   map[importKey]ormValue // memo of imported
	accesses  []TableAccess
	missed    map[string]int
	builtins  map[*djangoModel]bool // Django's own models that are accessed
	work      int                   // steps, bindings, scopes and names looked at, for tests
	joined    int                   // starts another chain continues, for tests
}

func newAccessReader(ix *djangoIndex, ambiguityCap int) *accessReader {
	return &accessReader{
		ix: ix, cap: ambiguityCap, managers: map[managerKey]*ormManager{}, fields: map[declaredKey]*ormManager{}, owns: map[*pyClass]bool{}, lines: map[*pyClass]ancestry{},
		users: map[string]ormValue{}, userVars: map[qname]userVariable{}, imports: map[importKey]ormValue{}, missed: map[string]int{}, builtins: map[*djangoModel]bool{},
		isManager: ix.derives(func(q string) bool { _, ok := djangoManagers[q]; return ok }),
	}
}

// read looks at every file. Accesses come out in a fixed order whatever the
// order of the files.
func (r *accessReader) read() {
	before := r.ix.visits
	for _, fc := range r.ix.files {
		r.readFile(fc)
	}
	r.work += r.ix.visits - before
	slices.SortStableFunc(r.accesses, func(a, b TableAccess) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.FromSymbol, b.FromSymbol),
			cmp.Compare(a.Table, b.Table), cmp.Compare(a.Direction, b.Direction), cmp.Compare(a.Class, b.Class),
			cmp.Compare(a.ViaScip, b.ViaScip))
	})
}

// readFile takes each chain once, at its outermost call.
func (r *accessReader) readFile(fc *fileCtx) {
	s := r.scopes(fc)
	chains := &fileChains{s: s, used: map[scopeName]*variableUse{}}
	lost := map[int]int{}  // by symbol: chains without a readable root
	begun := map[int]int{} // chains read whose first call has further calls
	for i := range fc.f.Calls {
		c := &fc.f.Calls[i]
		if c.Inner {
			continue
		}
		steps, root, cut := chainOf(&c.Expr)
		if cut {
			lost[c.FromSymbol]++
			continue
		}
		v, started := s.chain(steps, root, c.FromSymbol)
		if started && calls(steps) > 1 {
			begun[c.FromSymbol]++
		}
		chains.add(r.end(fc, c, v), steps, root)
	}
	chains.join()
	chains.flush()
	if len(lost) == 0 {
		return
	}
	// A chain longer than MaxSpineSteps has no spine, but its first call is
	// recorded as an Inner call of its own. Those no read chain accounts for
	// belong to the lost ones.
	for i := range fc.f.Calls {
		c := &fc.f.Calls[i]
		if !c.Inner || lost[c.FromSymbol] == 0 {
			continue
		}
		steps, root, cut := chainOf(&c.Expr)
		if cut || calls(steps) != 1 {
			continue
		}
		if _, started := s.chain(steps, root, c.FromSymbol); started {
			if begun[c.FromSymbol] > 0 {
				begun[c.FromSymbol]--
				continue
			}
			lost[c.FromSymbol]--
			r.missed[missUnknownModel]++
		}
	}
}

func calls(steps []chainStep) int {
	n := 0
	for _, s := range steps {
		if s.called {
			n++
		}
	}
	return n
}

// eval is what an expression in scope sym holds.
func (s *fileScopes) eval(e *syntax.Expr, sym int) ormValue {
	switch e.Kind {
	case syntax.ExprNull, syntax.ExprString:
		return ormValue{void: true}
	case syntax.ExprLiteral:
		// A number has no method a query set or instance has; a list or
		// dict does.
		return ormValue{void: e.Text != "", unknown: e.Text == ""}
	case syntax.ExprCond:
		vs := make([]ormValue, len(e.Args))
		for i := range e.Args {
			vs[i] = s.eval(&e.Args[i], sym)
		}
		return mergeAll(vs)
	case syntax.ExprName, syntax.ExprAttr, syntax.ExprCall, syntax.ExprSubscript:
		steps, root, _ := chainOf(e)
		v, _ := s.chain(steps, root, sym)
		return v
	}
	return ormValue{unknown: true}
}

// chain follows steps from their root. started reports whether the first call
// was one of a manager or query set.
func (s *fileScopes) chain(steps []chainStep, root *syntax.Expr, sym int) (v ormValue, started bool) {
	n := 0
	switch {
	case root != nil && root.Kind == syntax.ExprCond:
		v = s.eval(root, sym)
	case root != nil || len(steps) == 0:
		v = ormValue{unknown: true}
	default:
		v, n = s.root(steps, sym)
	}
	first := calls(steps[:n]) == 0
	for i := n; i < len(steps); i++ {
		st := steps[i]
		s.r.work++
		if len(v.alts) == 0 {
			if v.void {
				return v, false
			}
			if !managerNames[st.name] || st.called {
				v = ormValue{unknown: true}
				continue
			}
			// The model is unknown: a manager only if a query follows.
			v.missed = !v.other() && queried(steps[i+1:])
			return v, first && v.missed
		}
		if !st.called && queried(steps[i+1:]) && s.r.maybeManagers(v, st) {
			// Its manager, or another table's: nobody can tell.
			return ormValue{missed: true}, first
		}
		if st.called && first {
			first = false
			started = slices.ContainsFunc(v.alts, func(a ormAlt) bool { return a.kind == ormQuery })
		}
		v = s.r.apply(v, st)
	}
	return v, started
}

// queried reports whether steps go on with a query of Django's.
func queried(steps []chainStep) bool {
	if len(steps) == 0 || !steps[0].called {
		return false
	}
	_, query := djangoSteps[steps[0].name]
	_, user := djangoUserSteps[steps[0].name]
	return query || user
}

// maybeManagers reports whether attribute st of v, a model class, may be a
// manager while none is known to be.
func (r *accessReader) maybeManagers(v ormValue, st chainStep) bool {
	maybe := false
	for i := range v.alts {
		a := &v.alts[i]
		if a.kind != ormClass || r.manager(a.model, st.name) != nil {
			return false
		}
		maybe = maybe || r.maybeHeld(a.model, st.name)
	}
	return maybe
}

// apply takes one step from everything v may hold. Where only some of it has
// the step, the variable holds one of those there: `qs = qs.first()` leaves
// qs an instance or a query set, and only the instance has save().
func (r *accessReader) apply(v ormValue, st chainStep) ormValue {
	has := make([]bool, len(v.alts))
	some := false
	for i := range v.alts {
		has[i] = r.has(&v.alts[i], st)
		some = some || has[i]
	}
	out := v
	out.alts = nil
	for i, a := range v.alts {
		if some && !has[i] && a.dir == "" {
			continue
		}
		if a, ok := r.follow(a, st); ok {
			out.add(a)
		}
	}
	if len(out.alts) == 0 {
		return ormValue{unknown: true}
	}
	return out
}

// has reports whether Django gives a the step.
func (r *accessReader) has(a *ormAlt, st chainStep) bool {
	_, method := djangoSteps[st.name]
	switch a.kind {
	case ormClass:
		return !st.called && r.manager(a.model, st.name) != nil
	case ormQuery:
		return st.name == "[]" || st.called && method
	case ormRows, ormPair:
		return st.name == "[]"
	case ormRow:
		return st.called && instanceWrites[st.name] || !st.called && st.name == "__class__"
	case ormRowOrQs:
		return st.name == "[]" || st.called && (method || instanceWrites[st.name]) || !st.called && st.name == "__class__"
	}
	return false
}

// follow takes one step from a; ok is false when nothing of a's model is left
// and no access was made.
func (r *accessReader) follow(a ormAlt, st chainStep) (ormAlt, bool) {
	over := func() (ormAlt, bool) {
		a.kind = ormOver
		return a, a.dir != ""
	}
	switch a.kind {
	case ormClass:
		if st.called {
			return over() // a class method: what it returns is not known
		}
		if a.mgr = r.manager(a.model, st.name); a.mgr == nil {
			return over()
		}
		a.kind = ormQuery
		return a, true
	case ormRow, ormRowOrQs:
		switch {
		case st.called && instanceWrites[st.name]:
			a.dir, a.unsure, a.instance = DirWrite, false, true
			a.via, a.viaScip = "", ""
			return over()
		case !st.called && st.name == "__class__":
			a.kind, a.named = ormClass, false
			return a, true
		case a.kind == ormRowOrQs && st.name == "[]":
			return a, true
		case a.kind == ormRowOrQs && st.called:
			// A slice cannot be changed: these are the instance's own.
			if s, ok := djangoSteps[st.name]; ok && s.dir == DirRead {
				return r.query(a, st.name)
			}
		}
		// An attribute is a field or relation (FR-011). A method of the
		// project's model is T010's (FR-009).
		return over()
	case ormRows:
		if st.name == "[]" {
			a.kind = ormRow
			return a, !a.plain
		}
	case ormPair:
		if st.name == "[]" && len(st.args) == 1 && st.args[0].Kind == syntax.ExprLiteral && st.args[0].Text == "0" {
			a.kind = ormRow
			return a, true
		}
	case ormQuery:
		switch {
		case st.name == "[]" && a.plain:
			// A dict or a tuple.
		case st.name == "[]":
			a.kind = ormRowOrQs // qs[:5] reads as ExprOther, as qs[i-1] does
			if len(st.args) == 1 && st.args[0].Kind != syntax.ExprOther {
				a.kind = ormRow
			}
			return a, true
		case st.called:
			return r.query(a, st.name)
		}
	}
	return over()
}

// query is a call of a manager or query-set method.
func (r *accessReader) query(a ormAlt, name string) (ormAlt, bool) {
	st, known := r.step(&a, name)
	switch {
	case !known:
		a.dir, a.unsure = DirReference, true
	case a.unsure: // behind a method nobody has read
	case st.dir != "":
		a.dir = st.dir
	}
	a.instance = false
	a.plain = a.plain || st.plain
	a.kind = st.gives
	if a.plain && a.kind != ormQuery && a.kind != ormRows {
		a.kind = ormOver // the first of values() is a dict
	}
	return a, a.kind != ormOver || a.dir != ""
}

// step looks a method up on a's manager. known is false when the direction is
// not certain: the manager is not Django's own, or the method is not. What it
// returns is given all the same when the name is Django's.
//
// This is the seam for T010: there an unknown method is found on the
// manager's classes, its direction comes from its body, and a.via and
// a.viaScip name it.
func (r *accessReader) step(a *ormAlt, name string) (st ormStep, known bool) {
	st, known = djangoSteps[name]
	if a.mgr == nil || !a.mgr.known {
		return st, false
	}
	if own, ok := a.mgr.extra[name]; ok {
		return own, true
	}
	return st, known
}

// --- result ---

// end is what a whole chain that holds v comes to.
func (r *accessReader) end(fc *fileCtx, c *syntax.Call, v ormValue) chainEnd {
	out := chainEnd{call: c}
	made := slices.DeleteFunc(slices.Clone(v.alts), func(a ormAlt) bool { return a.dir == "" })
	switch {
	case v.missed:
		out.reason = missUnknownModel
		return out
	case len(made) == 0:
		return out
	case v.unknown:
		last := &made[0]
		_, method := djangoSteps[c.Expr.Text]
		switch {
		case last.instance:
			out.reason = missUnknownInstance
		case method: // else it may be any object's method
			out.reason = missUnknownModel
		}
		return out
	}
	found := map[string]*TableAccess{}
	hidden := ""
	for i := range made {
		a := &made[i]
		if a.model.table == "" {
			if hidden = missNoTableName; a.model.abstract {
				hidden = missAbstractModel
			}
			continue
		}
		class := ClassInferred
		if a.named && !a.unsure && a.model.nameSource != NameDefault {
			class = ClassExtracted
		}
		t := found[a.model.table]
		if t == nil {
			found[a.model.table] = &TableAccess{
				File: fc.f.Path, FromSymbol: c.FromSymbol, Line: c.Line, Table: a.model.table,
				Direction: a.dir, Class: class, Via: a.via, ViaScip: a.viaScip,
			}
			continue
		}
		t.Direction = eitherDirection(t.Direction, a.dir)
		if class == ClassInferred {
			t.Class = class
		}
	}
	n := len(found)
	if n > 0 && (v.unseen || hidden != "") {
		n++ // the table nobody can name
	}
	switch {
	case v.many || n > 1 && n > r.cap:
		out.reason = missTooManyModels
		return out
	case n == 0:
		out.reason = hidden
		return out
	}
	for _, t := range found {
		if n > 1 {
			t.Class, t.Candidates = ClassAmbiguous, n
		}
		out.accesses = append(out.accesses, *t)
	}
	for i := range made {
		if m := made[i].model; m.cls == nil {
			out.builtins = append(out.builtins, m)
		}
	}
	return out
}

// eitherDirection joins the directions two readings of one call have.
func eitherDirection(a, b string) string {
	switch {
	case a == b:
		return a
	case a == DirReference || b == DirReference:
		return DirReference
	}
	return DirReadWrite
}
