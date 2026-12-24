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
// method returns, and the budget that pays, nil outside method bodies. An
// answer in paid was charged to it once already.
type asking struct {
	depth  int
	budget *visits
	paid   map[returnKey]bool
}

// --- bodies ---

// methodBody are the facts inside one function, nested functions included.
type methodBody struct {
	calls   []*syntax.Call
	loops   []*syntax.Local
	returns []*syntax.Return // its own only
	reads   []string         // the names it reads as `self.name`, not called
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
	for i := range f.Uses {
		if u := &f.Uses[i]; u.FromSymbol >= 0 && u.Self {
			b := at(owner[u.FromSymbol])
			b.reads = append(b.reads, u.Name)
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
	s.body(k.def.sym) // read once, for all copies
	s.namesSuper(k.def.sym)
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

// returned is what the return statements of a method show, None aside: each a
// query set of its model, each a row of it, or each something apart from the
// model (foreign: another model's, a relation, a number). All are false where
// nobody can read one of them or they differ.
type returned struct {
	query, row, foreign bool

	mgr   *ormManager
	plain bool

	// other: some return is neither a row nor a query set of the model, or
	// they are of both kinds.
	other bool
	// seq: some return is a list, tuple or dict of anything.
	seq bool
	// items: some return is a list of rows (ormRows) or a pair (ormPair).
	items ormKind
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
		ret = r.scopesOf(k.def.fc).within(k, asking{ask.depth - 1, budget, map[returnKey]bool{}}).readReturns()
		if budget.spent {
			ret = returned{}
		}
		ret.cost = 1 + r.ix.limits.method - budget.left
		r.work += ret.cost
		r.returnsOf[key] = ret
	}
	cost := ret.cost
	if ask.paid[key] {
		cost = 1
	}
	if !ask.budget.take(cost) {
		return returned{}
	}
	if ask.paid != nil {
		ask.paid[key] = true
	}
	return ret
}

func (s *fileScopes) readReturns() returned {
	k := s.method
	var out returned
	unread, rows, foreign, data := false, false, false, false
	var queries []ormAlt
	read := func(e *syntax.Expr) {
		v := s.eval(e, k.def.sym)
		if v.data || v.seq {
			data, out.seq = data || v.data, out.seq || v.seq
			return
		}
		if len(v.alts) == 0 {
			switch {
			case v.void:
			case v.unknown && v.apart && !v.unseen && !v.many:
				foreign = true
			default:
				unread = true
			}
			return
		}
		unread = unread || v.unknown || v.unseen || v.many
		for i := range v.alts {
			a := &v.alts[i]
			own := sameTable(a.model, k.model)
			switch {
			case a.kind == ormOver && a.apart:
				foreign = true
			case a.kind == ormOver && e.Kind == syntax.ExprCall && strings.HasSuffix(e.Text, "in_bulk"):
				out.seq = true // a dict of rows
			case a.kind == ormOver, own && a.kind == ormRowOrQs, !own && (a.model.table == "" || k.model.table == ""):
				unread = true
			case !own:
				foreign = true
			case a.kind == ormRow:
				rows = true
			case a.kind == ormQuery:
				queries = append(queries, *a)
				out.plain = out.plain || a.plain
			case a.kind == ormRows, a.kind == ormPair:
				data = data || out.items != ormOver && out.items != a.kind
				out.items = a.kind
			default: // the class
				data = true
			}
		}
	}
	for _, ret := range s.body(k.def.sym).returns {
		if !s.tick(1) || ret.Yield {
			return returned{}
		}
		for _, e := range branches(&ret.Value) {
			read(e)
		}
	}
	items, some := out.items != ormOver, len(queries) > 0
	switch {
	case unread || data || items || out.seq:
	case rows && !some && !foreign:
		return returned{row: true}
	case some && !rows && !foreign:
		out.query = true
		for i := range queries {
			m := queries[i].mgr
			if !m.query && len(queries) > 1 { // `return self` beside a query
				m = s.r.nextQueries(&queries[i], s.ask)
			}
			if i > 0 {
				m = s.r.eitherOf(out.mgr, m)
			}
			out.mgr = m
		}
		return out
	case foreign && !rows && !some:
		return returned{foreign: true}
	}
	return returned{other: data || foreign || rows && some || items && (rows || some), seq: out.seq, items: out.items}
}

// branches are the expressions e is one of: `a if x else b` is a or b.
func branches(e *syntax.Expr) []*syntax.Expr {
	if e.Kind != syntax.ExprCond {
		return []*syntax.Expr{e}
	}
	var out []*syntax.Expr
	for i := range e.Args {
		out = append(out, branches(&e.Args[i])...)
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
	maybe  []methodKey // methods the body may call, on something nobody can read or by handing them over
	calls  []methodKey
	cost   int
	spent  bool // too long to read
}

func (f *methodFacts) maybeCall(k methodKey) {
	if !slices.Contains(f.maybe, k) {
		f.maybe = append(f.maybe, k)
	}
}

func (r *accessReader) factsOf(k methodKey) *methodFacts {
	f := r.facts[k]
	if f == nil {
		budget := &visits{left: r.ix.limits.method}
		f = r.scopesOf(k.def.fc).within(k, asking{maxMethodDepth, budget, map[returnKey]bool{}}).readFacts()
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
		if s.explicit(f, c, steps, root) {
			continue
		}
		last := len(steps) - 1
		v, _ := s.walk(steps, root, c.FromSymbol, func(from *ormValue, i int) {
			args := steps[i].args
			if i == last {
				args = c.Expr.Args // a spine has none
			}
			if s.mayWrite(f, from, steps[i], args) && (root != nil || !s.shared(steps[:i], c.FromSymbol)) {
				f.effect |= mayWrite
			}
		})
		if v.missed && instanceWrites[c.Expr.Text] && bareArgs(c.Expr.Args) && (root != nil || !s.otherClass(steps, c.FromSymbol)) {
			f.effect |= mayWrite
		}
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
	for _, name := range body.reads {
		if !s.tick(1) {
			return f
		}
		s.handedOver(f, name)
	}
	for _, k := range f.maybe {
		if !s.tick(len(f.maybe)) {
			return f
		}
		if !called[k] {
			called[k] = true
			f.calls = append(f.calls, k)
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

// mayWrite looks at one step of a chain in the method's body, taken from v,
// for a write on something nobody can read that may be a row or query set of
// the model: `rows[0].delete()`. A relation of a row is none, nor is a save()
// or delete() with a positional argument (`cache.delete("x")`). update() and
// the like count where v is known to come from the model or to be a query set.
// A method of the model called on something lost is kept in f.maybe.
func (s *fileScopes) mayWrite(f *methodFacts, v *ormValue, st chainStep, args []syntax.Expr) bool {
	if !st.called {
		return false
	}
	unread := (v.unknown || v.unseen || v.many) && !v.apart
	lost := v.lost && !v.apart
	for i := range v.alts {
		if a := &v.alts[i]; a.kind == ormOver && !a.apart && sameTable(a.model, s.method.model) {
			unread, lost = true, lost || a.lost
		}
	}
	switch {
	case unread && instanceWrites[st.name] && bareArgs(args), (lost || v.queries) && writing(st.name):
		return true
	case lost:
		row := ormAlt{kind: ormRow, model: s.method.model}
		if def := s.r.instanceMethod(&row, st.name); def != nil {
			f.maybeCall(methodKey{def: def, model: row.model})
		}
	}
	return false
}

// shared reports steps that name an object of a module, an import or a
// module-level variable (`cache`, `settings.store`): not what a method found.
func (s *fileScopes) shared(steps []chainStep, sym int) bool {
	if calls(steps) > 0 {
		return false
	}
	at, ok := s.lookup(sym, steps[0].name)
	k := scopeName{at, steps[0].name}
	return ok && !s.elsewhere[k] && (at < 0 || !s.plain[k])
}

// otherClass reports a chain that starts at the name of a class that is not
// the model of the method: one the member shows, or an import it cannot see
// that has not the model's name. An import from the member's own packages may
// be a variable that holds any model.
func (s *fileScopes) otherClass(steps []chainStep, sym int) bool {
	at, ok := s.lookup(sym, steps[0].name)
	k := scopeName{at, steps[0].name}
	if !ok || s.elsewhere[k] || s.plain[k] || len(s.bound[k]) == 0 {
		return false
	}
	model := s.method.model
	v, n := s.root(steps, sym)
	if len(v.alts) > 0 {
		return !v.unknown && !v.unseen && !v.many && !slices.ContainsFunc(v.alts, func(a ormAlt) bool { return sameTable(a.model, model) })
	}
	name := lastSegment(model.qual)
	for _, st := range steps[:max(n, slices.IndexFunc(steps, func(st chainStep) bool { return managerNames[st.name] }))] {
		if st.called || st.name == name {
			return false
		}
	}
	return !slices.ContainsFunc(s.bound[k], func(b nameBinding) bool {
		return b.imported == nil || b.imported.Member == name || s.r.ix.holds(b.imported.Imported)
	})
}

// explicit is a call of a method through its class, `Base.archive(self)`:
// what it does is not followed, unless Django says it only reads.
func (s *fileScopes) explicit(f *methodFacts, c *syntax.Call, steps []chainStep, root *syntax.Expr) bool {
	last := len(steps) - 1
	if root != nil || last < 1 || calls(steps[:last]) > 0 || len(c.Expr.Args) == 0 || c.Expr.Args[0].Kind != syntax.ExprName {
		return false
	}
	arg := s.eval(&c.Expr.Args[0], c.FromSymbol)
	if !slices.ContainsFunc(arg.alts, func(a ormAlt) bool { return a.kind == ormQuery && sameTable(a.model, s.method.model) }) {
		return false
	}
	v, n := s.root(steps[:last], c.FromSymbol)
	if n != last || v.class == nil {
		return false
	}
	switch _, st, known := s.r.queryStep(v.class, nil, steps[last].name); {
	case !known || st.dir != "" && st.dir != DirRead:
		f.effect |= mayWrite
	case st.dir == DirRead:
		f.effect |= reads
	}
	return true
}

// handedOver looks at `self.name` where it is not called: whoever gets the
// method may call it.
func (s *fileScopes) handedOver(f *methodFacts, name string) {
	k := s.method
	if !k.def.self || k.mgr == nil {
		return
	}
	switch c := s.r.stepOf(&ormAlt{kind: ormQuery, model: k.model, mgr: k.mgr}, name, s.ask); {
	case c.def != nil:
		f.maybeCall(methodKey{def: c.def, mgr: c.mgr, model: k.model})
	case writing(name):
		f.effect |= mayWrite
	}
}

// effectOf is what method k does to its model, the project methods it calls
// included, maxMethodDepth deep. The methods are added up again and again,
// from no effect at all, until nothing changes, so a cycle adds nothing. A
// step can also take effects away (a write that follows a read), so this may
// never settle: after maxSettling rounds the answer is mayWrite, a reference.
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
			for _, m := range f.maybe {
				r.work++
				if got := of(m); got&writes != 0 || m.mgr != nil && got&mayWrite != 0 {
					e |= mayWrite
				}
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
