// Package efcore finds the SQL tables that Entity Framework Core contexts map
// and the C# code that reads and writes them (specs/014-efcore-model-tables).
//
// In the order to read it: types.go says which type a C# name denotes;
// contexts.go finds the contexts and their sets; snapshot.go and mapping.go
// give each entity its table; files.go picks the files that can reach a
// context; values.go, eval.go and calls.go walk a function and record what it
// does to the sets; closings.go walks the functions of generic base classes for
// each class that closes them (specs/015-efcore-generic-bases); uses.go walks a
// function of a generic repository for the code that calls it, in the class that
// implement.go finds (specs/016-efcore-open-repositories).
package efcore

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// Input is one member's C# code.
type Input struct {
	// Files is the member's parse, test and generated files left out; files of
	// other languages are ignored.
	Files []syntax.FileResult
	// Snapshots are the paths of the generated model snapshots.
	Snapshots []string
	// Source returns the text of a file by its FileResult or snapshot path, and
	// Parse the tree of a text.
	Source func(path string) ([]byte, error)
	Parse  func(src []byte) (*syntax.Node, error)
	// AmbiguityCap bounds the candidate tables of an ambiguous access.
	AmbiguityCap int
}

// Recognise finds one member's EF Core tables and the code that accesses them.
func Recognise(in Input) dataaccess.ORMResult {
	r := &reader{c: newCode(in), byTyp: map[*typ]*dbContext{}, ents: map[*typ]*entity{}, outside: map[string]*entity{},
		values: map[*typ]*value{}, mutators: map[*member]bool{}, held: map[typeParam]int{}, repos: map[*typ]bool{}, impls: map[string][][]instance{}, walks: map[string]*followed{}, over: map[*member]bool{},
		regs: map[*typ][]registration{}, used: map[*typ]bool{}, res: dataaccess.ORMResult{Unattached: map[string]int{}}}
	snapshots := r.c.readSnapshots()
	types := r.c.findContexts()
	if len(snapshots) == 0 && len(types) == 0 {
		return r.res
	}
	if len(types) > 0 {
		r.indexNames()
	}
	for _, t := range types {
		x := r.c.newContext(t)
		r.contexts = append(r.contexts, x)
		r.byTyp[t] = x
	}
	rows := map[dataaccess.MappedModel]bool{}
	for _, x := range r.contexts {
		if extras := r.readMapping(x); !r.standsIn(x) {
			r.addExtras(rows, extras)
		}
	}
	r.useSnapshots(snapshots, rows)
	r.shareSnapshots()
	for _, x := range r.contexts {
		if r.standsIn(x) {
			continue
		}
		for _, e := range x.order {
			r.addModel(rows, x.maps[e])
		}
	}
	for m := range rows {
		r.res.Models = append(r.res.Models, m)
	}
	files := r.reachable()
	for _, p := range r.c.paths {
		if f := r.c.files[p]; files[f] {
			r.walkFile(f)
		}
	}
	r.closeBases()
	slices.SortFunc(r.res.Models, dataaccess.CompareModels)
	slices.SortStableFunc(r.res.Accesses, func(a, b dataaccess.TableAccess) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line))
	})
	return r.res
}

// standsIn reports an abstract context that others make concrete: the tables
// are theirs.
func (r *reader) standsIn(x *dbContext) bool {
	return x.typ.abstract() && slices.ContainsFunc(r.contexts, func(y *dbContext) bool { return y != x && r.c.derives(y.typ, x.typ) })
}

// shareSnapshots gives a context without a snapshot the tables that those of
// the contexts derived from it state: one derived context for each database
// provider, used through their common base.
func (r *reader) shareSnapshots() {
	for _, x := range r.contexts {
		if x.snapshot {
			continue
		}
		for _, e := range x.order {
			var tables []string
			for _, y := range r.contexts {
				if y.snapshot && y != x && y.maps[e] != nil && r.c.derives(y.typ, x.typ) {
					tables = union(tables, y.maps[e].tables)
				}
			}
			if len(tables) > 0 {
				x.maps[e] = &mapping{ent: e, tables: tables, source: dataaccess.NameExplicit}
			}
		}
	}
}

// reader holds what is known about one member while it is read.
type reader struct {
	c        *code
	contexts []*dbContext
	byTyp    map[*typ]*dbContext
	ents     map[*typ]*entity
	outside  map[string]*entity // entities without a class in the member
	values   map[*typ]*value    // contextValue
	mutators map[*member]bool
	names    map[string][]*file // files by the type names they hold
	bases    []function         // base functions (closings.go)
	held     map[typeParam]int  // their accesses, by the parameter that is the entity
	over     map[*member]bool   // see overrides
	closing  *typ               // the class whose base functions are walked (closings.go)
	repos    map[*typ]bool      // generic types that may stand for a repository (files.go)
	impls    map[string][][]instance
	walks    map[string]*followed
	regs     map[*typ][]registration
	used     map[*typ]bool // generic classes a listed use went through (uses.go)
	res      dataaccess.ORMResult
}

func (r *reader) entityOf(t *typ) *entity {
	if r.ents[t] == nil {
		r.ents[t] = &entity{name: t.full, typ: t}
	}
	return r.ents[t]
}

// named is an entity the member has no class for.
func (r *reader) named(name string) *entity {
	for _, s := range identitySets {
		if s.entity == name {
			name = identityNamespace + name
		}
	}
	if r.outside[name] == nil {
		r.outside[name] = &entity{name: name}
	}
	return r.outside[name]
}

// lookup finds an entity by its full name, a class of the project first.
func (r *reader) lookup(name, project string) *entity {
	ts := r.c.hit(name, 0, &file{project: project})
	if len(ts) == 0 {
		ts = r.c.hit(name, -1, &file{project: project})
	}
	if len(ts) == 0 {
		return r.named(name)
	}
	return r.entityOf(ts[0])
}

func (r *reader) instanceOf(t tref) instance {
	in, _ := r.c.bound(t)
	return in
}

func (r *reader) object(in instance) *value {
	return &value{kind: kObject, in: in, ent: r.entityOf(in.typ)}
}

// contextValue is a value of a context class, or of an interface a context
// implements to offer its sets; nil for any other type. An abstract context
// stands for those derived from it.
func (r *reader) contextValue(t *typ) *value {
	if v, ok := r.values[t]; ok {
		return v
	}
	r.values[t] = nil
	own := r.byTyp[t]
	if own == nil && (t.kind != "interface" || !r.offersSets(t)) {
		return nil
	}
	v := &value{kind: kContext, in: r.c.instance(t), sure: true}
	if own != nil && !t.abstract() {
		v.ctxs = []*dbContext{own}
	} else {
		for _, x := range r.contexts {
			if x != own && r.c.derives(x.typ, t) && !x.typ.abstract() {
				v.ctxs = append(v.ctxs, x)
			}
		}
		if len(v.ctxs) == 0 {
			if own == nil {
				return nil
			}
			v.ctxs = []*dbContext{own}
		}
	}
	r.values[t] = v
	return v
}

func (r *reader) offersSets(t *typ) bool {
	if !slices.ContainsFunc(r.contexts, func(x *dbContext) bool { return r.c.derives(x.typ, t) }) {
		return false
	}
	x := &dbContext{}
	r.c.ancestry(r.c.instance(t), func(in instance, _ tref) bool {
		if in.typ != nil {
			x.addSets(r.c, in)
			for _, ms := range in.typ.members {
				for _, m := range ms {
					if m.kind == mMethod && dotted(m.typeNode) == "DbSet" { // DbSet<T> Set<T>()
						x.sets = append(x.sets, &set{})
					}
				}
			}
		}
		return len(x.sets) == 0
	})
	return len(x.sets) > 0
}

// listTypes are the collection types whose one type argument is the item.
var listTypes = map[string]bool{"IEnumerable": true, "ICollection": true, "IList": true, "List": true, "IReadOnlyList": true, "IReadOnlyCollection": true,
	"HashSet": true, "ISet": true, "IReadOnlySet": true, "SortedSet": true, "Collection": true, "ObservableCollection": true, "ConcurrentBag": true, "Queue": true,
	"Stack": true, "ImmutableList": true, "ImmutableArray": true, "ReadOnlyCollection": true, "LinkedList": true, "[]": true, "Span": true, "ReadOnlySpan": true,
	"IGrouping": true}

// maxTypeArgs bounds the nested type arguments a value is made from: generic
// base classes can double them at each step.
const maxTypeArgs = 500

// valueOf is a value of a type, by the type alone.
func (r *reader) valueOf(t tref) *value {
	left := maxTypeArgs
	return r.valueIn(t, &left)
}

// boundBy is v, the entity of a set, with how its type t was bound. A type
// parameter closed over a list or a dictionary is an entity too, an unknown one.
func boundBy(v *value, t tref) *value {
	if v == nil || v.bind == t.bind {
		return v
	}
	v = v.copy()
	v.bind = t.bind
	return v
}

func (r *reader) valueIn(t tref, left *int) *value {
	if *left--; *left < 0 {
		return nil
	}
	arg := func(i int) *value {
		if i < len(t.args) {
			return r.valueIn(t.args[i], left)
		}
		return nil
	}
	if t.param != "" {
		for _, b := range t.bounds {
			if v := r.valueIn(b, left); v.is(kContext) {
				w := *v
				w.sure = false
				return &w
			}
		}
		return &value{kind: kObject, generic: true, param: typeParam{t.paramOf, t.param}}
	}
	if len(t.typs) > 0 {
		if v := r.contextValue(t.typs[0]); v != nil {
			return v
		}
		in, _ := r.c.bound(t)
		v := r.object(in)
		v.bind = t.bind
		return v
	}
	last := len(t.args) - 1
	switch {
	case t.name == "":
		return nil
	case t.isAnyContext():
		return &value{kind: kContext, ctxs: r.contexts}
	case t.isSet():
		elem := boundBy(arg(0), t.args[0])
		if t.args[0].outside {
			elem = &value{kind: kObject, generic: true}
		}
		return &value{kind: kQuery, isSet: true, typed: true, elem: elem}
	case len(t.args) == 1 && (t.name == "Task" || t.name == "ValueTask" || t.name == "Nullable" || t.name == "Lazy" || t.name == "ActionResult"):
		return arg(0)
	case strings.HasSuffix(t.name, "Queryable") && len(t.args) == 1, t.name == "IIncludableQueryable" && len(t.args) == 2,
		t.name == "IAsyncEnumerable" && len(t.args) == 1, listTypes[t.name] && last >= 0:
		if t.name == "IGrouping" {
			return list(arg(last))
		}
		return list(arg(0))
	case strings.HasSuffix(t.name, "Dictionary") && len(t.args) == 2:
		return &value{kind: kQuery, dict: true, elem: arg(1)}
	case t.name == "ILookup" && len(t.args) == 2:
		return &value{kind: kQuery, dict: true, elem: list(arg(1))}
	case t.name == "KeyValuePair" && len(t.args) == 2:
		return &value{kind: kParts, parts: map[string]*value{"Key": arg(0), "Value": arg(1)}, order: []string{"Key", "Value"}}
	case t.name == "EntityEntry" && len(t.args) == 1:
		return &value{kind: kEntry, row: arg(0), ctxs: r.contexts}
	case strings.HasSuffix(t.name, "DbContextFactory") && len(t.args) == 1:
		return &value{kind: kFactory, result: arg(0)}
	case t.name == "Func" && last >= 0:
		return &value{kind: kFunc, result: arg(last)}
	case t.name == "()":
		v := &value{kind: kParts, parts: map[string]*value{}}
		for i := range t.args {
			name := fmt.Sprintf("Item%d", i+1)
			v.parts[name] = arg(i)
			v.order = append(v.order, name)
			if t.names[i] != "" {
				v.parts[t.names[i]] = v.parts[name]
			}
		}
		return v
	case t.full == t.name && t.name == strings.ToLower(t.name): // int, string, object
		return nil
	}
	return &value{kind: kObject, ent: r.named(t.full), bind: t.bind}
}

// mutates reports whether an entity's method sets one of its members in its
// own body (FR-014).
func (r *reader) mutates(in instance, m *member) bool {
	if v, ok := r.mutators[m]; ok {
		return v
	}
	body := m.node.Child("body")
	local := map[string]bool{}
	for _, p := range params(m.node.Child("parameters")) {
		local[p.name] = true
	}
	for _, k := range []string{"variable_declarator", "declaration_pattern", "declaration_expression", "foreach_statement"} {
		for _, d := range find(body, k) {
			name := d.Child("name")
			if name == nil {
				name = d.Child("left")
			}
			local[name.Str()] = true
		}
	}
	sets := func(left *syntax.Node) bool {
		name := ""
		switch {
		case left.Is("identifier") && !local[left.Text]:
			name = left.Text
		case left.Is("member_access_expression") && left.Child("expression").Is("this", "base"):
			name = dotted(left.Child("name"))
		default:
			return false
		}
		x, _ := r.c.member(in, name)
		return x != nil && !x.static() && !x.unmapped()
	}
	got := false
	for _, a := range find(body, "assignment_expression") {
		if l := a.Child("left"); l.Is("tuple_expression") {
			for _, x := range l.Children {
				got = got || sets(x.Last())
			}
		} else {
			got = got || sets(l)
		}
	}
	for _, k := range []string{"postfix_unary_expression", "prefix_unary_expression"} {
		for _, u := range find(body, k) {
			got = got || (u.Text == "++" || u.Text == "--") && sets(u.Last())
		}
	}
	r.mutators[m] = got
	return got
}

// addModel adds the rows of one entity: one per table, or one that says its
// table cannot be read.
func (r *reader) addModel(rows map[dataaccess.MappedModel]bool, p *mapping) {
	if !p.mapped() || p.source == "" {
		return
	}
	row := dataaccess.MappedModel{Framework: "efcore", Model: p.ent.name, NameSource: p.source}
	if t := p.ent.typ; t != nil {
		row.File, row.Line = t.parts[0].f.path, t.parts[0].f.facts.Symbols[t.parts[0].sym].LineStart
	}
	if len(p.tables) == 0 {
		rows[row] = true
	}
	for _, t := range p.tables {
		row.Table = t
		rows[row] = true
	}
}

// addExtras adds the owned types that state a table of their own.
func (r *reader) addExtras(rows map[dataaccess.MappedModel]bool, extras []*mapping) {
	for _, p := range extras {
		if p.stated && !p.none && !p.hidden && p.ent.name != "" {
			q := *p
			q.owned, q.tables, q.source = false, []string{p.full("")}, dataaccess.NameExplicit
			r.addModel(rows, &q)
		}
	}
}

// useSnapshots lets the snapshots name the tables (FR-002 to FR-004). Of
// several for one context, those that hold the most entities the code maps
// count.
func (r *reader) useSnapshots(all []*snapshot, rows map[dataaccess.MappedModel]bool) {
	byContext := map[*dbContext][]*snapshot{}
	var used []*snapshot
	for _, s := range all {
		known := false
		for _, t := range s.context {
			if x := r.byTyp[t]; x != nil {
				byContext[x] = append(byContext[x], s)
				known = true
				break
			}
		}
		if !known {
			r.addSnapshot(nil, []*snapshot{s}, rows)
			used = append(used, s)
		}
	}
	for _, x := range r.contexts {
		best := -1
		var top []*snapshot
		for _, s := range byContext[x] {
			n := 0
			for _, e := range x.order {
				if x.maps[e].mapped() && s.holds(e.name) {
					n++
				}
			}
			switch {
			case n > best:
				best, top = n, []*snapshot{s}
			case n == best:
				top = append(top, s)
			}
		}
		x.snapshot = len(top) > 0
		r.addSnapshot(x, top, rows)
		used = append(used, top...)
	}
	for _, s := range used {
		for _, e := range s.extras {
			table := e.full(s.schema)
			if e.name == "" || e.owner.stated && table == e.owner.full(s.schema) {
				continue
			}
			ent := &mapping{ent: r.lookup(e.model, ""), tables: []string{table}, source: dataaccess.NameExplicit}
			r.addModel(rows, ent)
		}
	}
}

// addSnapshot sets the tables of a context's entities, or adds the rows of a
// snapshot whose context the member lacks.
func (r *reader) addSnapshot(x *dbContext, ss []*snapshot, rows map[dataaccess.MappedModel]bool) {
	got := map[*entity]*mapping{}
	var order []*entity
	for _, s := range ss {
		for _, name := range s.order {
			table, ok := s.table(name)
			if !ok {
				continue
			}
			project := ""
			if x != nil {
				project = x.typ.project
			}
			e := r.lookup(entityName(name), project)
			p := got[e]
			if p == nil {
				p = &mapping{ent: e}
				got[e] = p
				order = append(order, e)
			}
			if table != "" {
				p.source = dataaccess.NameExplicit
				if !slices.Contains(p.tables, table) {
					p.tables = append(p.tables, table)
				}
			}
		}
	}
	for _, e := range order {
		if x == nil {
			r.addModel(rows, got[e])
			continue
		}
		if x.maps[e] == nil {
			x.order = append(x.order, e)
		}
		x.maps[e] = got[e]
	}
}

// Reasons of ORMResult.Unattached that only EF Core has (data-model.md).
const (
	missGeneric = "generic_entity"
	missRaw     = "raw_sql"
	missNoTable = "no_table"
)

// finish turns the accesses of one function of type t (nil at top level) into
// results. It reports whether t's own type parameters are the entity of any:
// those are counted once the classes that close t are known.
func (r *reader) finish(f *file, t *typ, sym int, s *sink) (base bool) {
	missed := map[missKey]bool{} // a use can make several accesses at one place
	for _, a := range s.recs {
		open := t != nil && a.generic && a.param.of == t
		if a.line == 0 || open && a.onlyStored() { // a property that only exposes the set
			continue
		}
		if open {
			r.held[a.param]++
			base = true
			continue
		}
		got, reason := r.attach(f, sym, a)
		if k := (missKey{a.key.node, a.key.line, reason}); reason != "" && !(a.use && missed[k]) {
			missed[k] = true
			r.res.Unattached[reason]++
		}
		r.listed(a, got, t)
		r.res.Accesses = append(r.res.Accesses, got...)
	}
	return base
}

// attach gives an access its tables (FR-020), or returns why there is none.
func (r *reader) attach(f *file, sym int, a *access) ([]dataaccess.TableAccess, string) {
	switch {
	case a.generic:
		return nil, missGeneric
	case a.raw:
		return nil, missRaw
	case a.ent == nil:
		return nil, dataaccess.MissUnknownModel
	}
	var maps []*mapping
	for _, x := range a.ctxs {
		if p := x.maps[a.ent]; p != nil && p.mapped() {
			maps = append(maps, p)
		}
	}
	if len(maps) == 0 {
		return nil, dataaccess.MissUnknownModel
	}
	var tables []string
	explicit, hidden := true, false
	for _, p := range maps {
		tables = union(tables, p.tables)
		explicit = explicit && p.source == dataaccess.NameExplicit
		hidden = hidden || p.source == dataaccess.NameUnreadable
	}
	n := len(tables)
	if hidden {
		n++
	}
	switch {
	case len(tables) == 0 && hidden:
		return nil, dataaccess.MissNoTableName
	case len(tables) == 0:
		return nil, missNoTable
	case n > r.c.in.AmbiguityCap && n > 1:
		return nil, dataaccess.MissTooManyModels
	}
	out := dataaccess.TableAccess{File: f.path, FromSymbol: sym, Line: a.line, Direction: dataaccess.DirReference}
	via := a.via
	switch {
	case a.write.on && a.run.on:
		out.Direction = dataaccess.DirReadWrite
		via = cmp.Or(via, a.write.through(), a.run.through())
	case a.write.on:
		out.Direction = dataaccess.DirWrite
		via = cmp.Or(via, a.write.through())
	case a.run.on:
		out.Direction = dataaccess.DirRead
		via = cmp.Or(via, a.run.through())
	case a.read.on:
		out.Direction = dataaccess.DirRead
		via = cmp.Or(via, a.read.through())
	}
	if via != nil {
		out.Via = via.owner.name + "." + via.name
		if i := via.symbol(); i >= 0 {
			out.ViaScip = via.f.facts.Symbols[i].Scip
		}
	}
	switch {
	case n > 1:
		out.Class, out.Candidates = dataaccess.ClassAmbiguous, n
	case a.sure && explicit && via == nil:
		out.Class = dataaccess.ClassExtracted
	default:
		out.Class = dataaccess.ClassInferred
	}
	var all []dataaccess.TableAccess
	for _, t := range tables {
		out.Table = t
		all = append(all, out)
	}
	return all, ""
}

// symbol is the index of the member's own symbol in its file, or -1.
func (m *member) symbol() int {
	for i, s := range m.f.facts.Symbols {
		if s.Name == m.name && s.LineStart == m.outer.Line {
			return i
		}
	}
	return -1
}
