package dataaccess

import (
	"sort"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// Directions and trust classes of an Access.
const (
	DirRead      = "read"
	DirWrite     = "write"
	DirReadWrite = "readwrite"
	DirReference = "reference"
	dirNone      = "none"

	ClassExtracted = "extracted"
	ClassInferred  = "inferred"
	ClassAmbiguous = "ambiguous"
)

// MaxHops is how far a helper's access propagates to its callers (FR-008).
const MaxHops = 3

// NodeKey identifies a data container: a literal Name, or a catalog member
// (Catalog = qualified catalog class, Member = identifier) whose stored value
// is mapped at query time (research R6). Database "" is unknown.
type NodeKey struct {
	Kind, Database, Name, Catalog, Member string
}

// Access is one read, write, read-write or reference of a container.
type Access struct {
	FromSymbol int    // index into the file's Symbols, -1 = the file (module-level code)
	File       string // repo-relative path of the file holding FromSymbol
	Line       int
	Node       NodeKey
	Direction  string // DirRead, DirWrite, DirReadWrite or DirReference
	Class      string // ClassExtracted, ClassInferred or ClassAmbiguous
	Via        string // inferred: display name of the helper that touches the container ("Class.method")
	ViaScip    string // inferred: that helper's SCIP id
	Hops       int    // inferred: 1..MaxHops
	// CandidateDatabases lists, for an ambiguous access, every candidate
	// database (sorted); empty when the database is unknown ("").
	CandidateDatabases []string
}

// CatalogValue is the stored value of one member of a declared catalog.
type CatalogValue struct {
	Catalog, Member, Value, File string
	Line                         int
}

// Result is what Recognise found in one member.
type Result struct {
	Accesses      []Access
	CatalogValues []CatalogValue
	// MatchedDecls are the declaration ids that matched something, sorted:
	// "catalogs[i] <class>", "access_classes[i] <class>",
	// "access_classes[i].methods[j] <name>", "exclude.classes[i] <class>".
	MatchedDecls []string
}

type recogniser struct {
	decl     *Compiled
	rx       *pyReexports
	matched  map[string]bool
	accesses []Access
}

// Recognise applies the declaration to one member's facts. calls are this
// run's C#/Python call edges; only `calls` edges of class inferred are used,
// for helper hops (the caller filters SCIPs declared by more than one file).
func Recognise(files []syntax.FileResult, calls []resolve.Edge, decl *Compiled) Result {
	r := &recogniser{decl: decl, rx: newPyReexports(files), matched: map[string]bool{}}
	var values []CatalogValue
	ctxs := make([]*fileCtx, len(files))
	for i := range files {
		f := &files[i]
		if r.pathExcluded(f.Path) {
			continue
		}
		fc := newFileCtx(f)
		fc.catalogFile = r.definesCatalog(fc)
		ctxs[i] = fc
		values = append(values, r.catalogValues(fc)...)
		r.matchExcludedClasses(fc)
		for _, c := range f.Calls {
			if !r.skip(fc, c.FromSymbol) {
				r.call(fc, c)
			}
		}
		for _, a := range f.Assigns {
			if a.Aug || r.skip(fc, a.FromSymbol) {
				continue
			}
			if ct, member := r.catalogMember(fc, a.FromSymbol, &a.Value); ct != nil {
				r.reference(fc, a.FromSymbol, a.Line, ct, member)
			}
		}
	}
	r.propagate(ctxs, calls)

	res := Result{Accesses: finalise(r.accesses), CatalogValues: dedupeValues(values)}
	for id := range r.matched {
		res.MatchedDecls = append(res.MatchedDecls, id)
	}
	sort.Strings(res.MatchedDecls)
	return res
}

func (r *recogniser) pathExcluded(path string) bool {
	for _, p := range r.decl.exclPaths {
		if ok, _ := doublestar.Match(p, path); ok {
			return true
		}
	}
	return false
}

func (r *recogniser) moduleExcluded(name string) bool {
	for _, m := range r.decl.exclModules {
		if hasDottedPrefix(name, m) {
			return true
		}
	}
	return false
}

// skip applies rule 1 to code in sym: a declared catalog's file, an
// excluded module or an excluded class.
func (r *recogniser) skip(fc *fileCtx, sym int) bool {
	if fc.catalogFile || r.moduleExcluded(fc.namespace(sym)) {
		return true
	}
	enc := fc.enclosingClass(sym)
	if enc == "" {
		return false
	}
	for _, x := range r.decl.exclClasses {
		if hasDottedPrefix(enc, x.qual) {
			return true
		}
	}
	return false
}

// definesCatalog reports whether the file declares a type that is a
// declared catalog (or nested in one).
func (r *recogniser) definesCatalog(fc *fileCtx) bool {
	for i, s := range fc.f.Symbols {
		if !typeKinds[s.Kind] {
			continue
		}
		for p := fc.enclosingClass(i); p != ""; p = parentOf(p) {
			if r.decl.catalogs[langKey(fc.f.Language, p)] != nil {
				return true
			}
		}
	}
	return false
}

func (r *recogniser) catalogValues(fc *fileCtx) []CatalogValue {
	var out []CatalogValue
	for _, c := range fc.f.Constants {
		ct := r.decl.catalogs[langKey(fc.f.Language, c.Class)]
		if ct == nil || r.moduleExcluded(c.Class) {
			continue
		}
		r.matched[ct.id] = true
		out = append(out, CatalogValue{Catalog: c.Class, Member: c.Name, Value: c.Value, File: fc.f.Path, Line: c.Line})
	}
	return out
}

func (r *recogniser) matchExcludedClasses(fc *fileCtx) {
	for i, s := range fc.f.Symbols {
		if !typeKinds[s.Kind] {
			continue
		}
		q := fc.enclosingClass(i)
		for _, x := range r.decl.exclClasses {
			if q == x.qual {
				r.matched[x.id] = true
			}
		}
	}
}

// container is the container named by an expression: a catalog member or a
// string literal.
type container struct {
	catalog *catalog
	member  string
	literal string
}

func (r *recogniser) containerOf(fc *fileCtx, sym int, e *syntax.Expr) (container, bool) {
	if e == nil {
		return container{}, false
	}
	if e.Kind == syntax.ExprString {
		return container{literal: e.Text}, e.Text != ""
	}
	if ct, member := r.catalogMember(fc, sym, e); ct != nil {
		return container{catalog: ct, member: member}, true
	}
	return container{}, false
}

func (c container) node(kind, database string) NodeKey {
	if c.catalog != nil {
		return NodeKey{Kind: kind, Database: database, Catalog: c.catalog.qual, Member: c.member}
	}
	return NodeKey{Kind: kind, Database: database, Name: c.literal}
}

// target is a database binding: one class's database, or a set of
// candidates when the receiver is unresolved.
type target struct {
	kind       string
	database   string   // when !ambiguous
	candidates []string // when ambiguous
	ambiguous  bool
	class      *accessClass // bound class, for MatchedDecls (nil if ambiguous or kind-level)
}

// emit records accesses of c for t: one extracted access, or one ambiguous
// access per candidate database (one unknown-database access when there are
// none or more than the cap).
func (r *recogniser) emit(fc *fileCtx, sym, line int, c container, t target, dir string) {
	if c.catalog != nil {
		r.matched[c.catalog.id] = true
	}
	a := Access{FromSymbol: sym, File: fc.f.Path, Line: line, Direction: dir, Class: ClassExtracted}
	if !t.ambiguous {
		a.Node = c.node(t.kind, t.database)
		r.accesses = append(r.accesses, a)
		return
	}
	a.Class = ClassAmbiguous
	if len(t.candidates) == 0 || len(t.candidates) > r.decl.cap {
		a.Node = c.node(t.kind, "")
		r.accesses = append(r.accesses, a)
		return
	}
	for _, db := range t.candidates {
		a.Node = c.node(t.kind, db)
		a.CandidateDatabases = append([]string(nil), t.candidates...)
		r.accesses = append(r.accesses, a)
	}
}

// kindTarget is the ambiguous binding over a kind's databases.
func (r *recogniser) kindTarget(kind string) target {
	var dbs []string
	if ki := r.decl.kinds[kind]; ki != nil {
		dbs = ki.databases
	}
	return target{kind: kind, candidates: dbs, ambiguous: true}
}

// classesTarget binds to classes found by name (research R7 step 4): one
// class is extracted; several are ambiguous over their distinct databases.
// multiKind marks classes of one kind among several matching kinds: the
// store is then unknown, so even one class is only a candidate.
func classesTarget(classes []*accessClass, multiKind bool) target {
	if len(classes) == 1 && !multiKind {
		return target{kind: classes[0].kind, database: classes[0].database, class: classes[0]}
	}
	var dbs []string
	for _, c := range classes {
		dbs = append(dbs, c.database)
	}
	return target{kind: classes[0].kind, candidates: uniqueSorted(dbs), ambiguous: true}
}

// byKind groups classes by store kind, in kind order.
func byKind(classes []*accessClass) [][]*accessClass {
	groups := map[string][]*accessClass{}
	var kinds []string
	for _, c := range classes {
		if groups[c.kind] == nil {
			kinds = append(kinds, c.kind)
		}
		groups[c.kind] = append(groups[c.kind], c)
	}
	sort.Strings(kinds)
	out := make([][]*accessClass, len(kinds))
	for i, k := range kinds {
		out[i] = groups[k]
	}
	return out
}

// ofKind keeps the classes of kind.
func ofKind(classes []*accessClass, kind string) []*accessClass {
	var out []*accessClass
	for _, c := range classes {
		if c.kind == kind {
			out = append(out, c)
		}
	}
	return out
}

// argument picks the declared container argument of a call.
func argument(args []syntax.Expr, pos int, key string) (int, *syntax.Expr) {
	if key != "" {
		for i := range args {
			if args[i].Key == key {
				return i, &args[i]
			}
		}
		return -1, nil
	}
	if pos >= 0 && pos < len(args) && args[pos].Key == "" {
		return pos, &args[pos]
	}
	return -1, nil
}

// call applies rules 2–5 to one call fact.
func (r *recogniser) call(fc *fileCtx, c syntax.Call) {
	e := &c.Expr
	consumed := -1 // argument index that is part of an access method call
	if e.Text != "" {
		if idx, ok := r.accessMethodCall(fc, c); ok {
			consumed = idx
		} else {
			r.sdkCall(fc, c)
		}
	}
	// Rule 5: other catalog members among the arguments are references; a
	// getter call's own container argument binds like the getter.
	getterTargets, getterArg := r.getterCall(fc, c.FromSymbol, c.Line, e)
	for i := range e.Args {
		if i == consumed {
			continue
		}
		ct, member := r.catalogMember(fc, c.FromSymbol, &e.Args[i])
		if ct == nil {
			continue
		}
		if i == getterArg && len(getterTargets) > 0 {
			for _, t := range getterTargets {
				r.emit(fc, c.FromSymbol, c.Line, container{catalog: ct, member: member}, t, DirReference)
			}
			continue
		}
		r.reference(fc, c.FromSymbol, c.Line, ct, member)
	}
}

// reference records a catalog member use that is no access: its database
// comes from the enclosing access class, else it is ambiguous over the
// catalog kind's databases.
func (r *recogniser) reference(fc *fileCtx, sym, line int, ct *catalog, member string) {
	t := r.kindTarget(ct.kind)
	if ac := r.decl.classes[langKey(fc.f.Language, fc.enclosingClass(sym))]; ac != nil && ac.kind == ct.kind {
		t = target{kind: ac.kind, database: ac.database}
	}
	r.emit(fc, sym, line, container{catalog: ct, member: member}, t, DirReference)
}

// accessMethodCall applies rule 2. It returns the index of the container
// argument when the call is a declared access method given a container
// (including `none` methods, which record nothing).
func (r *recogniser) accessMethodCall(fc *fileCtx, c syntax.Call) (int, bool) {
	e := &c.Expr
	b := r.bindReceiver(fc, c.FromSymbol, c.Line, e.Recv, 0)
	var classes []*accessClass
	switch {
	case b.class != nil:
		if b.class.methods[e.Text] != nil {
			classes = []*accessClass{b.class}
		}
	case !b.known:
		classes = r.decl.byMethod[langKey(fc.f.Language, e.Text)]
	}
	if len(classes) == 0 {
		return -1, false
	}
	// Classes whose declared argument names a container. Bound by name, only
	// a catalog member of the class's store counts: a literal given to a
	// same-named method of an unbound object is no access (it may be any
	// object's method).
	var cands []*accessClass
	var cont container
	idx := -1
	for _, ac := range classes {
		m := ac.methods[e.Text]
		i, arg := argument(e.Args, m.arg.Pos, m.arg.Key)
		ct, ok := r.containerOf(fc, c.FromSymbol, arg)
		if !ok || (b.class == nil && (ct.catalog == nil || ac.kind != ct.catalog.kind)) {
			continue
		}
		if idx < 0 {
			cont, idx = ct, i
		}
		r.matched[m.id] = true
		cands = append(cands, ac)
	}
	if idx < 0 {
		return -1, false
	}
	if len(cands) == 1 {
		r.matched[cands[0].id] = true
	}
	groups := byKind(cands)
	for _, g := range groups {
		for _, dir := range []string{DirRead, DirWrite, DirReadWrite} {
			var cs []*accessClass
			for _, ac := range g {
				if ac.methods[e.Text].direction == dir {
					cs = append(cs, ac)
				}
			}
			if len(cs) > 0 {
				r.emit(fc, c.FromSymbol, c.Line, cont, classesTarget(cs, len(groups) > 1), dir)
			}
		}
	}
	return idx, true
}

// sdkCall applies rules 3 and 4: an SDK method called on a container object.
func (r *recogniser) sdkCall(fc *fileCtx, c syntax.Call) {
	objs := r.containerObject(fc, c.FromSymbol, c.Line, c.Expr.Recv, 0)
	for _, o := range objs {
		dir := r.decl.kinds[o.target.kind].sdk[c.Expr.Text]
		if dir == "" {
			continue
		}
		if o.target.class != nil {
			r.matched[o.target.class.id] = true
		}
		r.emit(fc, c.FromSymbol, c.Line, o.cont, o.target, dir)
	}
}

// object is a container object: which container, bound to which database.
type object struct {
	cont   container
	target target
}

// containerObject resolves a receiver to container objects: a getter call or
// subscript naming a container, or a local name assigned one.
func (r *recogniser) containerObject(fc *fileCtx, sym, line int, recv *syntax.Expr, depth int) []object {
	if recv == nil || depth > maxAliasDepth {
		return nil
	}
	switch recv.Kind {
	case syntax.ExprName:
		if selfNames[recv.Text] {
			return nil
		}
		a, ok := fc.assignment(sym, line, recv.Text)
		if !ok || (a.FromSymbol != sym && sym >= 0) {
			return nil // container objects alias only within one function
		}
		return r.containerObject(fc, a.FromSymbol, a.Line, &a.Value, depth+1)
	case syntax.ExprCall, syntax.ExprSubscript:
		targets, argIdx := r.getterCall(fc, sym, line, recv)
		if len(targets) == 0 || argIdx < 0 || argIdx >= len(recv.Args) {
			return nil
		}
		cont, ok := r.containerOf(fc, sym, &recv.Args[argIdx])
		if !ok {
			return nil
		}
		out := make([]object, 0, len(targets))
		for _, t := range targets {
			out = append(out, object{cont: cont, target: t})
		}
		return out
	}
	return nil
}

// getterCall binds a getter call `[recv.]name(arg)` or subscript
// `[obj.]name[arg]` (research R7 applied to the getter's receiver) and
// returns the database targets and the container argument index.
func (r *recogniser) getterCall(fc *fileCtx, sym, line int, e *syntax.Expr) ([]target, int) {
	var name string
	var recv *syntax.Expr
	var subscript bool
	switch e.Kind {
	case syntax.ExprCall:
		name, recv = e.Text, e.Recv
	case syntax.ExprSubscript:
		if e.Recv == nil {
			return nil, -1
		}
		switch e.Recv.Kind {
		case syntax.ExprName:
			name = e.Recv.Text
		case syntax.ExprAttr:
			name, recv = e.Recv.Text, e.Recv.Recv
		default:
			return nil, -1
		}
		subscript = true
	default:
		return nil, -1
	}
	if name == "" {
		return nil, -1
	}
	match := func(gs []getter) (getter, bool) {
		for _, g := range gs {
			if (subscript && g.subscript == name) || (!subscript && g.call == name) {
				return g, true
			}
		}
		return getter{}, false
	}
	argIdx := func(g getter) int {
		if subscript {
			return 0
		}
		if g.arg == argGetContainer {
			if len(e.Args) == 2 {
				return 1
			}
			return 0
		}
		return g.arg
	}

	argCatalog := func(i int) *catalog {
		if i < 0 || i >= len(e.Args) {
			return nil
		}
		ct, _ := r.catalogMember(fc, sym, &e.Args[i])
		return ct
	}

	b := r.bindReceiver(fc, sym, line, recv, 0)
	if b.class != nil {
		if g, ok := match(b.class.getters); ok {
			return []target{{kind: b.class.kind, database: b.class.database, class: b.class}}, argIdx(g)
		}
	}
	if !b.known {
		idx := r.decl.byCallGetter
		if subscript {
			idx = r.decl.bySubscript
		}
		if classes := idx[langKey(fc.f.Language, name)]; len(classes) > 0 {
			g, _ := match(classes[0].getters)
			ai := argIdx(g)
			ct := argCatalog(ai)
			if ct != nil {
				classes = ofKind(classes, ct.kind)
			}
			if len(classes) > 0 {
				groups := byKind(classes)
				out := make([]target, 0, len(groups))
				for _, cs := range groups {
					if ct == nil {
						// A literal: the receiver may be an undeclared
						// database of the kind, so never extracted.
						out = append(out, r.kindTarget(cs[0].kind))
						continue
					}
					out = append(out, classesTarget(cs, len(groups) > 1))
				}
				return out, ai
			}
		}
	}
	var out []target
	arg := -1
	for _, k := range r.decl.kindList {
		g, ok := match(r.decl.kinds[k].getters)
		if !ok {
			continue
		}
		if ct := argCatalog(argIdx(g)); ct != nil && ct.kind != k {
			continue // a getter of another store than the catalog's
		}
		arg = argIdx(g)
		if b.class != nil && b.class.kind == k {
			out = append(out, target{kind: k, database: b.class.database, class: b.class})
		} else {
			out = append(out, r.kindTarget(k))
		}
	}
	return out, arg
}

func dedupeValues(vs []CatalogValue) []CatalogValue {
	sort.SliceStable(vs, func(i, j int) bool {
		a, b := vs[i], vs[j]
		if a.Catalog != b.Catalog {
			return a.Catalog < b.Catalog
		}
		if a.Member != b.Member {
			return a.Member < b.Member
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	var out []CatalogValue
	for _, v := range vs {
		if n := len(out); n > 0 && out[n-1].Catalog == v.Catalog && out[n-1].Member == v.Member {
			continue
		}
		out = append(out, v)
	}
	return out
}
