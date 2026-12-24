package dataaccess

import (
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// What a method of the project does to the table of the model it is called
// for, read from its body (research R4, FR-009 and FR-010). Its names are
// evaluated as everywhere else, with self standing for the manager, query set
// or instance of the call. Every answer is remembered under all it depends
// on, and has a budget of its own that remembered answers are charged to
// again, so none depends on the questions before it.

// methodDef is one definition of a method.
type methodDef struct {
	fc   *fileCtx
	sym  int      // the function's symbol
	cls  *pyClass // the class whose body holds it, nil for a function a class body names
	self bool     // its first parameter is what it is called on
	prop bool     // a property: read, not called
}

// name is how an access through the method shows it.
func (d *methodDef) name() (display, scip string) {
	s := d.fc.f.Symbols[d.sym]
	return joinDot(s.Receiver, s.Name), s.Scip
}

// defined is what class c's own body binds method name to; def is nil when
// that is unreadable, or several things.
func (r *accessReader) defined(c *pyClass, name string) (def *methodDef, ok bool) {
	k := declaredKey{c, name}
	if def, ok = r.defs[k]; ok {
		return def, true
	}
	if len(c.methods[name])+len(c.fields[name]) == 0 {
		return nil, false
	}
	r.defs[k] = nil // an alias of itself
	def = r.readDefined(c, name)
	r.defs[k] = def
	return def, true
}

func (r *accessReader) readDefined(c *pyClass, name string) *methodDef {
	var def *methodDef
	n := len(c.fields[name])
	for _, sym := range c.methods[name] {
		decorators, _, _ := strings.Cut(c.fc.f.Symbols[sym].Signature, "def ")
		if strings.Contains(decorators, "overload") || strings.Contains(decorators, ".setter") || strings.Contains(decorators, ".deleter") {
			continue
		}
		n++
		def = &methodDef{
			fc: c.fc, sym: sym, cls: c, prop: strings.Contains(decorators, "property"),
			self: !strings.Contains(decorators, "@staticmethod") && !strings.Contains(decorators, "@classmethod"),
		}
	}
	if n != 1 {
		return nil
	}
	if def != nil {
		return def
	}
	// update = update: a function, or another method of the class.
	parts, ok := dotted(c.fields[name][0].Value)
	if !ok || c.fields[name][0].Aug {
		return nil
	}
	if len(parts) == 1 && parts[0] != name {
		if def, ok := r.defined(c, parts[0]); ok {
			return def
		}
	}
	if fn, ok := r.ix.function(c.fc, parts); ok {
		return &methodDef{fc: fn.fc, sym: fn.sym, self: true}
	}
	return nil
}

// function is the one module-level function a dotted name in fc denotes.
func (ix *djangoIndex) function(fc *fileCtx, parts []string) (symRef, bool) {
	budget := ix.ask()
	defer ix.end(budget)
	t := ix.search(fc, parts, budget, func(k qname) bool { return len(ix.funcs[k]) > 0 }, func(qname) bool { return false })
	if budget.spent || len(t.dead) > 0 || len(t.found) != 1 || len(ix.funcs[t.found[0]]) != 1 {
		return symRef{}, false
	}
	return ix.funcs[t.found[0]][0], true
}

// methodKey is a method called on a manager or query set of a model, or on an
// instance (mgr nil).
type methodKey struct {
	def   *methodDef
	mgr   *ormManager
	model *djangoModel
}

// asking is who asks: how many methods deep it may still look for what a
// method returns, and the budget that pays, nil outside method bodies.
type asking struct {
	depth  int
	budget *visits
}

// --- bodies ---

// methodBody are the facts inside one function, nested functions included.
type methodBody struct {
	calls   []*syntax.Call
	loops   []*syntax.Local
	returns []*syntax.Return // its own only
}

func (s *fileScopes) body(sym int) *methodBody {
	if s.bodies == nil {
		s.bodies = s.readBodies()
	}
	if b := s.bodies[sym]; b != nil {
		return b
	}
	return &methodBody{}
}

func (s *fileScopes) readBodies() map[int]*methodBody {
	f := s.fc.f
	owner := make([]int, len(f.Symbols)) // the outermost function around each symbol, inside its class
	for i := range f.Symbols {
		owner[i] = i
		if p := s.parent[i]; p >= 0 && !s.isClass(p) && !s.isClass(i) {
			owner[i] = owner[p]
		}
	}
	out := map[int]*methodBody{}
	at := func(sym int) *methodBody {
		if out[sym] == nil {
			out[sym] = &methodBody{}
		}
		return out[sym]
	}
	for i := range f.Calls {
		if c := &f.Calls[i]; c.FromSymbol >= 0 && !c.Inner {
			b := at(owner[c.FromSymbol])
			b.calls = append(b.calls, c)
		}
	}
	for i := range f.Locals {
		if l := &f.Locals[i]; l.FromSymbol >= 0 && l.From != nil && l.FromKind == syntax.FromIter {
			b := at(owner[l.FromSymbol])
			b.loops = append(b.loops, l)
		}
	}
	for i := range f.Returns {
		if ret := &f.Returns[i]; ret.FromSymbol >= 0 {
			b := at(ret.FromSymbol)
			b.returns = append(b.returns, ret)
		}
	}
	return out
}

// scopesOf keeps the scopes of a file that holds methods asked for.
func (r *accessReader) scopesOf(fc *fileCtx) *fileScopes {
	s := r.scoped[fc]
	if s == nil {
		s = r.scopes(fc)
		r.scoped[fc] = s
	}
	return s
}

// within is s as the body of one method sees it. What a variable holds
// depends on the call, so nothing of that is shared.
func (s *fileScopes) within(k methodKey, ask asking) *fileScopes {
	s.body(k.def.sym)
	in := *s
	in.method, in.ask = &k, ask
	in.values, in.supers, in.active = map[scopeName]*scopeValue{}, map[int]ormValue{}, nil
	return &in
}

// self is what the method being read is called on: the manager, query set or
// instance, or for a class method of a model the class. ok is false when the
// first parameter is none of these.
func (s *fileScopes) self() (v ormValue, ok bool) {
	k := s.method
	a := ormAlt{kind: ormRow, model: k.model}
	switch {
	case k.def.self && k.mgr != nil:
		a.kind, a.mgr = ormQuery, k.mgr
	case !k.def.self && k.mgr != nil:
		return ormValue{unknown: true}, false
	case !k.def.self:
		a.kind = ormClass
	}
	return ormValue{alts: []ormAlt{a}}, true
}

// built is a query-set class called for a model: `OrderQuery(self.model)`.
func (s *fileScopes) built(class *ormManager, st chainStep, sym int) (ormValue, bool) {
	if class == nil || s.method == nil {
		return ormValue{}, false
	}
	for i := range st.args {
		if a := &st.args[i]; i == 0 && a.Key == "" || a.Key == "model" {
			v := s.eval(a, sym)
			if len(v.alts) == 1 && v.alts[0].kind == ormClass && !v.unknown && !v.unseen && !v.many {
				return ormValue{alts: []ormAlt{{kind: ormQuery, model: v.alts[0].model, mgr: class, dir: DirRead}}}, true
			}
		}
	}
	return ormValue{}, false
}

// --- what a method returns ---

type returnKey struct {
	methodKey
	depth int
}

// returned is what a method returns when that is a query set of its model;
// the zero value is anything else, or unknown.
type returned struct {
	query bool
	mgr   *ormManager
	plain bool
	cost  int
}

// returns reads the return statements of a method, following the project
// methods in them ask.depth deep.
func (r *accessReader) returns(k methodKey, ask asking) returned {
	if ask.depth == 0 {
		return returned{}
	}
	key := returnKey{k, ask.depth}
	ret, ok := r.returnsOf[key]
	if !ok {
		budget := &visits{left: r.ix.limits.method}
		ret = r.scopesOf(k.def.fc).within(k, asking{ask.depth - 1, budget}).readReturns()
		if budget.spent {
			ret = returned{}
		}
		ret.cost = 1 + r.ix.limits.method - budget.left
		r.work += ret.cost
		r.returnsOf[key] = ret
	}
	if !ask.budget.take(ret.cost) {
		return returned{}
	}
	return ret
}

func (s *fileScopes) readReturns() returned {
	k := s.method
	var vs []ormValue
	for _, ret := range s.body(k.def.sym).returns {
		if !s.tick(1) || ret.Yield {
			return returned{}
		}
		vs = append(vs, s.eval(&ret.Value, k.def.sym))
	}
	v := mergeAll(vs)
	if v.unknown || v.unseen || v.many {
		return returned{}
	}
	var out returned
	for i := range v.alts {
		a := &v.alts[i]
		if a.kind != ormQuery || !sameTable(a.model, k.model) {
			return returned{}
		}
		m := a.mgr
		if !m.query && len(v.alts) > 1 { // `return self` beside a query
			m = s.r.nextQueries(a, s.ask)
		}
		if i > 0 {
			m = s.r.eitherOf(out.mgr, m)
		}
		out.mgr = m
		out.query, out.plain = true, out.plain || a.plain
	}
	return out
}

func sameTable(a, b *djangoModel) bool { return a == b || a.table != "" && a.table == b.table }

// --- directions ---

// effect is what code does to a table: any of the bits.
type effect int

const (
	reads    effect = 1 << iota
	writes          // what a chain read to find the rows is no read of its own
	mayWrite        // something nobody can read is done to it
)

// passed is a project method a chain has gone through, with the direction
// Django's steps before it gave.
type passed struct {
	prev     *passed
	dir      string
	instance bool // dir is that of an instance's own step
	key      methodKey
}

func samePath(a, b *passed) bool {
	for a != b {
		if a == nil || b == nil || a.key != b.key || a.dir != b.dir || a.instance != b.instance {
			return false
		}
		a, b = a.prev, b.prev
	}
	return true
}

// outcome is what a chain has come to. nothing: a project method in it, and
// no step after, shows no access.
type outcome struct {
	effect   effect
	made     bool
	nothing  bool
	instance bool       // the last deciding step was one of an instance
	via      *methodDef // the project method that decides
}

func (o *outcome) django(dir string, instance bool) {
	if dir == "" {
		return
	}
	o.made, o.nothing, o.instance = true, false, instance
	switch dir {
	case DirRead:
		o.effect |= reads
	case DirReadWrite:
		o.effect = reads | writes
	case DirWrite:
		// The rows a read finds are written; what a method has written
		// before stays so.
		if o.effect&writes == 0 {
			o.effect = writes
		}
		if instance {
			o.via = nil
		}
	default:
		o.effect |= mayWrite
	}
}

func (o *outcome) project(k methodKey, e effect) {
	written := o.effect & writes
	if k.mgr == nil { // of an instance: only a write counts (FR-009)
		if e&writes != 0 {
			o.django(DirWrite, true)
			o.via = k.def
		}
		return
	}
	o.made, o.instance = true, false
	switch {
	case e&writes != 0:
		if written == 0 {
			o.effect = 0
		}
		o.effect |= e
		o.nothing, o.via = false, k.def
		return
	case e&(mayWrite|reads) != 0:
		o.effect |= e
		o.nothing = false
	default:
		o.nothing = true
	}
	if written == 0 {
		o.via = k.def
	}
}

// direction is "" when there is no access.
func (o *outcome) direction() string {
	switch {
	case !o.made:
		return ""
	case o.effect&writes != 0 && o.effect&reads != 0:
		return DirReadWrite
	case o.effect&writes != 0:
		return DirWrite
	case o.effect&mayWrite != 0 || o.nothing || o.effect == 0:
		return DirReference
	}
	return DirRead
}

// outcomeOf adds up the steps of a's chain; of says what a method does.
func outcomeOf(a *ormAlt, of func(methodKey) effect) (o outcome) {
	var path []*passed
	for p := a.through; p != nil; p = p.prev {
		path = append(path, p)
	}
	for _, p := range slices.Backward(path) {
		o.django(p.dir, p.instance)
		o.project(p.key, of(p.key))
	}
	o.django(a.dir, a.instance)
	return o
}

// methodFacts are what one method's body does to its model: the effect of all
// that calls no method of the project, and the chains that do.
type methodFacts struct {
	effect effect
	chains []ormAlt
	calls  []methodKey
	cost   int
	spent  bool // too long to read
}

func (r *accessReader) factsOf(k methodKey) *methodFacts {
	f := r.facts[k]
	if f == nil {
		budget := &visits{left: r.ix.limits.method}
		f = r.scopesOf(k.def.fc).within(k, asking{maxMethodDepth, budget}).readFacts()
		if budget.spent {
			f = &methodFacts{spent: true}
		}
		f.cost = 1 + r.ix.limits.method - budget.left
		r.work += f.cost
		r.facts[k] = f
	}
	return f
}

func (s *fileScopes) readFacts() *methodFacts {
	k, f := s.method, &methodFacts{}
	body := s.body(k.def.sym)
	called := map[methodKey]bool{}
	for _, c := range body.calls {
		if !s.tick(1) {
			return f
		}
		steps, root, cut := chainOf(&c.Expr)
		if cut || slices.ContainsFunc(steps, func(st chainStep) bool { return st.called && st.name == "cursor" }) {
			f.effect |= mayWrite // raw SQL, or a chain without a root
			continue
		}
		if s.mayWriteRow(c, steps, root) {
			f.effect |= mayWrite
			continue
		}
		v, _ := s.chain(steps, root, c.FromSymbol)
		sure := !v.unknown && !v.unseen && !v.many &&
			!slices.ContainsFunc(v.alts, func(a ormAlt) bool { return !sameTable(a.model, k.model) })
		for _, a := range v.alts {
			switch {
			case !a.made() || !sameTable(a.model, k.model):
			case !sure:
				f.effect |= mayWrite
			case a.through == nil:
				o := outcomeOf(&a, nil)
				f.effect |= o.effect
			case slices.ContainsFunc(f.chains, func(b ormAlt) bool { return b.dir == a.dir && samePath(b.through, a.through) }):
				s.tick(len(f.chains))
			default:
				s.tick(len(f.chains))
				f.chains = append(f.chains, a)
				for p := a.through; p != nil; p = p.prev {
					if !called[p.key] {
						called[p.key] = true
						f.calls = append(f.calls, p.key)
					}
				}
			}
		}
	}
	for _, l := range body.loops { // for order in self
		if !s.tick(1) {
			return f
		}
		for _, a := range s.eval(l.From, l.FromSymbol).alts {
			if a.kind == ormQuery && sameTable(a.model, k.model) {
				f.effect |= reads
			}
		}
	}
	return f
}

// mayWriteRow reports a write on a variable of the method that nobody can
// read, and that may hold a row or query set of the model: `row = self.newest()`,
// then `row.delete()`. A save() or delete() with positional arguments is
// another library's.
func (s *fileScopes) mayWriteRow(c *syntax.Call, steps []chainStep, root *syntax.Expr) bool {
	if root != nil || len(steps) < 2 || !slices.ContainsFunc(steps[1:], func(st chainStep) bool { return st.called && writing(st.name) }) {
		return false
	}
	k, ok := s.variable(steps[0], c.FromSymbol)
	if !ok || k.sym < 0 {
		return false
	}
	v := s.valueOf(k)
	if len(v.alts) > 0 || !v.unknown {
		return false
	}
	return v.lost || len(steps) == 2 && instanceWrites[steps[1].name] &&
		!slices.ContainsFunc(c.Expr.Args, func(a syntax.Expr) bool { return a.Key == "" && a.Text != "**" })
}

// effectOf is what method k does to its model, the project methods it calls
// included, maxMethodDepth deep. A cycle adds nothing: the answer is the
// least one that holds for all methods together.
func (r *accessReader) effectOf(k methodKey) effect {
	e, ok := r.effects[k]
	if !ok {
		e = r.readEffect(k)
		r.effects[k] = e
	}
	return e
}

// maxSettling bounds how often the methods of one question are added up.
const maxSettling = 16

func (r *accessReader) readEffect(top methodKey) effect {
	budget := &visits{left: r.ix.limits.method}
	depth := map[methodKey]int{top: 0}
	order := []methodKey{top}
	for i := 0; i < len(order); i++ {
		f := r.factsOf(order[i])
		if !budget.take(f.cost) {
			return mayWrite
		}
		if depth[order[i]] == maxMethodDepth || f.spent {
			continue
		}
		for _, k := range f.calls {
			if _, seen := depth[k]; !seen {
				depth[k] = depth[order[i]] + 1
				order = append(order, k)
			}
		}
	}
	effects := map[methodKey]effect{}
	of := func(k methodKey) effect {
		if _, seen := depth[k]; !seen {
			return mayWrite // deeper than anybody looks
		}
		return effects[k]
	}
	for range maxSettling {
		settled := true
		for _, k := range slices.Backward(order) {
			f := r.facts[k]
			e := f.effect
			if f.spent {
				e = mayWrite
			}
			for i := range f.chains {
				r.work++
				o := outcomeOf(&f.chains[i], of)
				e |= o.effect
			}
			if e != effects[k] {
				effects[k], settled = e, false
			}
		}
		if settled {
			return effects[top]
		}
	}
	return mayWrite
}
