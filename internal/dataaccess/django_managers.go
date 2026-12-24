package dataaccess

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// Managers and query sets a project defines (research R4): which class a
// manager is of, and which definition a step of its chain calls.

// ormManager is a manager of a model, or a query set (query). There is one
// for each class, so equal ones are the same pointer. One that is not known
// and has neither cls nor qs is of a class nobody can see: its methods have
// Django's names and no certain direction.
type ormManager struct {
	known bool               // Django's own class
	extra map[string]ormStep // what a known one adds to djangoSteps
	query bool               // a query set rather than a manager
	cls   *pyClass           // the project's class
	qs    *ormManager        // of a manager: its query sets, nil for Django's own
	// either: a query set that may be of two kinds; a step is known where
	// both have the same.
	either [2]*ormManager
}

var (
	unseenManager = &ormManager{}
	unseenQuery   = &ormManager{query: true}
	plainManager  = &ormManager{known: true}
	plainQuery    = &ormManager{known: true, query: true}
)

// djangoInternals are methods of Django's query sets and managers that the
// project's own methods call; no step of a chain outside them.
var djangoInternals = func() map[string]ormStep {
	m := map[string]ormStep{}
	steps(m, ormStep{gives: ormQuery}, false, "_clone _chain __class__")
	steps(m, ormStep{dir: DirRead}, false, "_fetch_all _iterator __iter__ __len__ __bool__ __getitem__")
	steps(m, ormStep{dir: DirWrite}, false, "_insert _batched_insert")
	steps(m, ormStep{}, false, `__init__ __new__ __eq__ __hash__ __repr__ __getstate__ __setstate__ __reduce__ __deepcopy__
		contribute_to_class deconstruct check resolve_expression _add_hints _has_filters _merge_sanity_check
		_not_support_combined_queries _validate_values_are_expressions _prepare_for_bulk_create`)
	return m
}()

// djangoMethod is a method Django gives every manager and query set.
func djangoMethod(name string) (ormStep, bool) {
	st, ok := djangoSteps[name]
	if !ok {
		st, ok = djangoInternals[name]
	}
	return st, ok
}

// --- classes made by from_queryset ---

// stripped is e without the type arguments behind it (`Manager["Order"]`).
func stripped(e *syntax.Expr) *syntax.Expr {
	for e != nil && e.Kind == syntax.ExprSubscript {
		e = e.Recv
	}
	return e
}

// calleeOf is the dotted name a call calls, type arguments left out:
// `Q["Order"].as_manager()`, `Manager["Order"]()`.
func calleeOf(e *syntax.Expr) ([]string, bool) {
	if e.Text == "" {
		return genericName(e.Recv)
	}
	if e.Recv == nil {
		return []string{e.Text}, true
	}
	head, ok := genericName(e.Recv)
	return append(head, e.Text), ok
}

func genericName(e *syntax.Expr) ([]string, bool) { return dotted(stripped(e)) }

// madeClass reads `X.from_queryset(Q)`: the manager class X it extends, and
// the query-set class Q, nil when that is no name.
func madeClass(e *syntax.Expr) (base, queries []string, ok bool) {
	if e == nil || e.Kind != syntax.ExprCall || e.Text != "from_queryset" || e.Recv == nil {
		return nil, nil, false
	}
	if base, ok = genericName(e.Recv); !ok {
		return nil, nil, false
	}
	for i := range e.Args {
		if a := &e.Args[i]; a.Key == "queryset_class" || i == 0 && a.Key == "" {
			queries, _ = genericName(a)
		}
	}
	return base, queries, true
}

// addMade records the class `base.from_queryset(queries)` makes.
func (ix *djangoIndex) addMade(fc *fileCtx, name string, base, queries []string) *pyClass {
	c := &pyClass{
		fc: fc, sym: -1, qual: joinDot(fc.f.Package, name), fields: map[string][]syntax.Field{},
		written: [][]string{base}, made: true, queries: queries,
	}
	ix.all = append(ix.all, c)
	return c
}

var (
	basePlain = regexp.MustCompile(`^[\w.]+\s*(\[.*\])?$`)
	baseMade  = regexp.MustCompile(`^([A-Za-z_][\w.]*)(?:\[.*?\])?\.from_queryset\(\s*(?:queryset_class\s*=\s*)?([A-Za-z_][\w.]*)(?:\[[^()]*\])?\s*(?:,[^()]*)?\)$`)
	baseKey   = regexp.MustCompile(`^(\w+\s*=[^=]|\*\*)`)
)

// addMadeBases completes the bases of c. The facts hold only those that are
// names; the class's signature shows where a call stands between them.
func (ix *djangoIndex) addMadeBases(c *pyClass) {
	s := c.fc.f.Symbols[c.sym]
	args := baseList(s.Signature, s.Name)
	if !slices.ContainsFunc(args, func(a string) bool { return !basePlain.MatchString(a) }) {
		return
	}
	var written [][]string
	made := map[int]*pyClass{}
	rest := c.written
	for _, a := range args {
		switch m := baseMade.FindStringSubmatch(a); {
		case baseKey.MatchString(a):
		case basePlain.MatchString(a) && len(rest) > 0:
			written, rest = append(written, rest[0]), rest[1:]
		case m != nil:
			made[len(written)] = ix.addMade(c.fc, s.Name+".<base>", strings.Split(m[1], "."), strings.Split(m[2], "."))
			written = append(written, nil)
		default:
			c.computed = true
		}
	}
	if len(rest) > 0 { // the signature reads otherwise than the facts
		c.computed = true
		return
	}
	c.written, c.madeBases = written, made
}

// baseList splits the base list of `class Name(...)`, which its decorators
// come before.
func baseList(sig, name string) (out []string) {
	head := "class " + name
	i := strings.LastIndex(sig, head)
	if i < 0 {
		return nil
	}
	sig = sig[i+len(head):]
	depth, start := 0, -1
	var quote byte
	for i := 0; i < len(sig); i++ {
		ch := sig[i]
		switch {
		case quote != 0:
			if ch == '\\' {
				i++
			} else if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
		case ch == '(' && depth == 0 && start < 0:
			depth, start = 1, i+1
		case ch == '(' || ch == '[' || ch == '{':
			depth++
		case ch == ')' || ch == ']' || ch == '}':
			if depth--; depth == 0 && start >= 0 {
				if a := strings.TrimSpace(sig[start:i]); a != "" {
					out = append(out, a)
				}
				return out
			}
		case ch == ',' && depth == 1 && start >= 0:
			if a := strings.TrimSpace(sig[start:i]); a != "" {
				out = append(out, a)
			}
			start = i + 1
		}
	}
	return nil
}

// addMadeNames gives the module-level names and class-body values of fc that
// hold a class made by from_queryset their class. A name that another binding
// gives something unreadable stays unseen.
func (ix *djangoIndex) addMadeNames(fc *fileCtx) {
	f := fc.f
	unsure := map[string]bool{}
	for i := range f.Assigns {
		a := &f.Assigns[i]
		if _, _, made := madeClass(&a.Value); a.FromSymbol < 0 && !made {
			if _, name := dotted(&a.Value); !name || a.Aug {
				unsure[a.Target] = true
			}
		}
	}
	for i := range f.Assigns {
		a := &f.Assigns[i]
		if a.FromSymbol >= 0 || unsure[a.Target] || a.Aug {
			continue
		}
		if base, queries, ok := madeClass(&a.Value); ok {
			c := ix.addMade(fc, a.Target, base, queries)
			k := qname{f.Project, c.qual}
			ix.classes[k] = append(ix.classes[k], c)
		}
	}
	for i := range f.Fields {
		fd := &f.Fields[i]
		if fd.Outside || fd.Value == nil || fd.Value.Kind != syntax.ExprCall || fd.Value.Text != "" {
			continue
		}
		if base, queries, ok := madeClass(fd.Value.Recv); ok { // Manager.from_queryset(Q)()
			ix.made[fd.Value.Recv] = ix.addMade(fc, fd.Name+".<made>", base, queries)
		}
	}
}

// --- which class a manager is of ---

// objectOf is the manager an instance of class c is.
func (r *accessReader) objectOf(c *pyClass) *ormManager {
	m := r.objects[c]
	if m == nil {
		m = &ormManager{cls: c, qs: r.declaredQueries(c)}
		r.objects[c] = m
	}
	return m
}

// queriesOf are the query sets of class c, and asManager what
// `c.as_manager()` gives.
func (r *accessReader) queriesOf(c *pyClass) *ormManager {
	m := r.querySets[c]
	if m == nil {
		m = &ormManager{query: true, cls: c}
		r.querySets[c] = m
	}
	return m
}

func (r *accessReader) asManager(c *pyClass) *ormManager {
	m := r.asManagers[c]
	if m == nil {
		m = &ormManager{qs: r.queriesOf(c)}
		if r.along(c, nil, "as_manager").place != nowhere {
			m = unseenManager // the project's own as_manager, or an unseen one
		}
		r.asManagers[c] = m
	}
	return m
}

// managerOf is the manager a call of what d denotes gives, or of its
// as_manager; nil when it is none.
func (r *accessReader) managerOf(d denoted, as bool) *ormManager {
	one := len(d.classes)+len(d.outside) == 1 && !d.unseen
	for _, k := range d.classes {
		switch {
		case !r.isManager[k]:
		case !one:
			return unseenManager
		case as:
			return r.asManager(k)
		default:
			return r.objectOf(k)
		}
	}
	for _, q := range d.outside {
		if extra, ok := djangoManagers[q]; ok {
			if !one {
				return unseenManager
			}
			return r.ownManager(q, extra)
		}
	}
	return nil
}

// queryClass is the query set whose class a dotted name in fc denotes.
func (r *accessReader) queryClass(fc *fileCtx, parts []string) *ormManager {
	if len(parts) == 0 {
		return unseenQuery
	}
	return r.queriesNamed(r.ix.classesAt(fc, parts))
}

func (r *accessReader) queriesNamed(d denoted) *ormManager {
	if len(d.classes)+len(d.outside) != 1 || d.unseen {
		return unseenQuery
	}
	for _, k := range d.classes {
		if r.isManager[k] {
			return r.queriesOf(k)
		}
	}
	for _, q := range d.outside {
		if _, ok := djangoManagers[q]; ok {
			return plainQuery
		}
	}
	return unseenQuery
}

// declaredQueries are the query sets of manager class c: those of the
// nearest class in its line that from_queryset made or that sets
// _queryset_class.
func (r *accessReader) declaredQueries(c *pyClass) *ormManager {
	qs, ok := inEveryReading(r, c, r.queriesAlong)
	if !ok {
		return unseenQuery
	}
	return qs
}

func (r *accessReader) queriesAlong(line []*pyClass) *ormManager {
	for _, k := range line {
		if fds := k.fields["_queryset_class"]; len(fds) > 0 {
			parts, ok := genericName(fds[0].Value)
			if !ok || len(fds) > 1 {
				return unseenQuery
			}
			return r.queryClass(k.fc, parts)
		}
		if k.made {
			return r.queryClass(k.fc, k.queries)
		}
		if k.unreadable() {
			return unseenQuery
		}
		if slices.ContainsFunc(k.names, isDjangoManager) {
			return plainQuery
		}
	}
	return unseenQuery
}

func isDjangoManager(q string) bool { _, ok := djangoManagers[q]; return ok }

// managerExpr reads the value of a class-body field: a call of a manager
// class, Manager.from_queryset(Q)() or Q.as_manager().
func (r *accessReader) managerExpr(c *pyClass, e *syntax.Expr) *ormManager {
	if e.Kind != syntax.ExprCall {
		return nil
	}
	if made := r.ix.made[e.Recv]; e.Text == "" && made != nil {
		if !r.isManager[made] {
			return unseenManager
		}
		return r.objectOf(made)
	}
	parts, ok := calleeOf(e)
	if !ok {
		return nil
	}
	as := len(parts) > 1 && parts[len(parts)-1] == "as_manager"
	if as {
		parts = parts[:len(parts)-1]
	}
	return r.managerOf(r.ix.classesAt(c.fc, parts), as)
}

// defaultManager is _default_manager: the first manager in the body of the
// nearest class that declares one.
func (r *accessReader) defaultManager(line []*pyClass) *ormManager {
	for _, c := range line {
		if c.isOutside() {
			continue
		}
		m, ok := r.firsts[c]
		if !ok {
			m = r.firstManager(c)
			r.firsts[c] = m
		}
		if m != nil {
			return m
		}
	}
	return plainManager
}

func (r *accessReader) firstManager(c *pyClass) *ormManager {
	var first *ormManager
	var at syntax.Field
	for name, fds := range c.fields {
		m := r.declared(c, name)
		if m == nil && r.maybeManager(c, name) {
			m = unseenManager
		}
		if m != nil && (first == nil || cmp.Or(cmp.Compare(fds[0].Line, at.Line), cmp.Compare(name, at.Name)) < 0) {
			first, at = m, fds[0]
		}
	}
	if first != nil && !r.ix.isModel[c] {
		return unseenManager // Django reads the managers of models only
	}
	return first
}

// --- which definition a step calls ---

// place says where a method was found.
type place int

const (
	nowhere place = iota
	inProject
	inDjango
	hidden // a class nobody can read comes first, or the definition is unreadable
)

type found struct {
	place place
	def   *methodDef // inProject
	step  ormStep    // inDjango
}

type findKey struct {
	cls, after *pyClass
	name       string
}

// along looks method name up in class c's resolution order, behind the class
// after when that is set (super()).
func (r *accessReader) along(c, after *pyClass, name string) found {
	k := findKey{c, after, name}
	f, ok := r.finds[k]
	if !ok {
		f = r.findAlong(c, after, name)
		r.finds[k] = f
	}
	return f
}

func (r *accessReader) findAlong(c, after *pyClass, name string) found {
	f, ok := inEveryReading(r, c, func(line []*pyClass) found { return r.findIn(line, after, name) })
	if !ok {
		return found{place: hidden}
	}
	return f
}

func (r *accessReader) findIn(line []*pyClass, after *pyClass, name string) found {
	from := 0
	if after != nil {
		from = slices.Index(line, after) + 1
	}
	if line == nil || after != nil && from == 0 {
		return found{place: hidden}
	}
	for i, k := range line[from:] {
		rest := line[from+i:] // k included
		r.work++
		for _, q := range k.names {
			extra, manager := djangoManagers[q]
			if !manager {
				continue
			}
			if slices.ContainsFunc(rest, (*pyClass).unreadable) {
				// One of them may derive from Django's class, and then comes
				// first.
				return found{place: hidden}
			}
			if st, ok := extra[name]; ok {
				return found{place: inDjango, step: st}
			}
			if st, ok := djangoMethod(name); ok {
				return found{place: inDjango, step: st}
			}
		}
		if k.isOutside() && !k.opaque {
			continue
		}
		if def, ok := r.defined(k, name); ok {
			if def == nil || private(name) && r.definedTwice(rest[1:], name) {
				return found{place: hidden}
			}
			return found{place: inProject, def: def}
		}
		if k.unreadable() {
			return found{place: hidden}
		}
	}
	return found{}
}

// private names belong to the class that writes them.
func private(name string) bool {
	return strings.HasPrefix(name, "__") && !strings.HasSuffix(name, "__")
}

func (r *accessReader) definedTwice(rest []*pyClass, name string) bool {
	return slices.ContainsFunc(rest, func(c *pyClass) bool {
		return !c.isOutside() && (len(c.methods[name]) > 0 || len(c.fields[name]) > 0)
	})
}

// calledStep is what one step of a chain calls: a method of the project (def),
// or one of Django's (step, when known). next are the query sets that follow.
type calledStep struct {
	known bool
	step  ormStep
	def   *methodDef
	mgr   *ormManager // whose method def is
	next  *ormManager
}

// stepOf finds the method name of the manager or query set a holds. A method
// Django gives a manager calls the one of that name of its query set.
func (r *accessReader) stepOf(a *ormAlt, name string, ask asking) calledStep {
	m := a.mgr
	out := calledStep{mgr: m, next: m}
	after := a.after
	if m == unseenManager || m == unseenQuery {
		out.step = djangoSteps[name]
		return out
	}
	if !m.query {
		if name == "_queryset_class" && m.cls != nil {
			return calledStep{known: true, step: ormStep{dir: DirRead, gives: ormQuery}, next: m.declared()}
		}
		out.next = r.nextQueries(a, ask)
		if m.cls != nil {
			f := r.along(m.cls, after, name)
			_, own := djangoMethod(name)
			switch {
			case f.place == inProject:
				out.def = f.def
				return out
			case f.place == hidden:
				out.step = djangoSteps[name]
				return out
			case f.place == inDjango && !own: // only this manager has it
				out.known, out.step = true, f.step
				return out
			}
		}
		if own, ok := m.extra[name]; ok {
			out.known, out.step = true, own
			return out
		}
		switch name {
		case "get_queryset":
			out.known, out.step = true, djangoSteps[name]
			if after != nil {
				out.next = m.declared() // Django's own, whatever overrides it
			}
			return out
		case "db_manager", "__class__":
			out.known, out.step, out.next = true, ormStep{dir: DirRead, gives: ormQuery}, m
			return out
		}
		m, after = out.next, nil
		out.mgr = m
	}
	out.def, out.step, out.known = r.queryStep(m, after, name)
	return out
}

type eitherKey struct {
	mgr   *ormManager
	after *pyClass
	name  string
}

// eitherStep is the answer of queryStep for a query set of two kinds.
type eitherStep struct {
	def   *methodDef
	step  ormStep
	known bool
}

// queryStep finds method name on query set m: a definition of the project's,
// or a step whose direction is known or not.
func (r *accessReader) queryStep(m *ormManager, after *pyClass, name string) (*methodDef, ormStep, bool) {
	if m.either[0] != nil {
		k := eitherKey{m, after, name}
		out, ok := r.shared[k]
		if !ok {
			r.work++
			def, st, known := r.queryStep(m.either[0], after, name)
			out = eitherStep{def, st, known}
			if def, st, known = r.queryStep(m.either[1], after, name); out != (eitherStep{def, st, known}) {
				out = eitherStep{step: djangoSteps[name]}
			}
			r.shared[k] = out
		}
		return out.def, out.step, out.known
	}
	if m.cls != nil {
		switch f := r.along(m.cls, after, name); f.place {
		case inProject:
			return f.def, ormStep{}, false
		case hidden:
			return nil, djangoSteps[name], false
		}
	}
	st, known := djangoMethod(name)
	return nil, st, known && m != unseenQuery
}

// eitherOf is a query set that may be a or b.
func (r *accessReader) eitherOf(a, b *ormManager) *ormManager {
	if a == b {
		return a
	}
	k := [2]*ormManager{a, b}
	m := r.eithers[k]
	if m == nil {
		m = &ormManager{query: true, either: k}
		r.eithers[k] = m
	}
	return m
}

// declared are the query sets a manager has when nothing overrides
// get_queryset.
func (m *ormManager) declared() *ormManager {
	if m.qs == nil {
		return plainQuery
	}
	return m.qs
}

// nextQueries are the query sets manager a gives: those the project's
// get_queryset returns when its body shows them, else the declared ones.
func (r *accessReader) nextQueries(a *ormAlt, ask asking) *ormManager {
	m := a.mgr
	if m.cls == nil {
		return m.declared()
	}
	switch f := r.along(m.cls, nil, "get_queryset"); f.place {
	case hidden:
		return unseenQuery
	case inProject:
		if ret := r.returns(methodKey{def: f.def, mgr: m, model: a.model}, ask); ret.query && ret.mgr.query {
			return ret.mgr
		}
		return unseenQuery
	}
	return m.declared()
}

// instanceMethod is the method of the project that name calls on an instance
// a, nil when there is none anybody can read.
func (r *accessReader) instanceMethod(a *ormAlt, name string) *methodDef {
	if a.model.cls == nil || instanceWrites[name] {
		return nil
	}
	return r.along(a.model.cls, a.after, name).def
}
