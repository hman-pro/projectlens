package resolve

import (
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// DefaultCap is the default ambiguity cap (resolution.ambiguity_cap, FR-016).
const DefaultCap = 5

// inferredConfidence is the confidence of a single-candidate edge; an
// ambiguous edge with n candidates gets inferredConfidence/n (research R13).
const inferredConfidence = 0.8

// Narrowing steps, recorded as properties.narrowed_by (data-model.md
// § Relationship).
const (
	StepClass   = "class"
	StepFile    = "file"
	StepModule  = "module"
	StepImport  = "import"
	StepProject = "project"
)

// Edge types and confidence classes produced by Resolve.
const (
	EdgeCalls      = "calls"
	EdgeInherits   = "inherits"
	EdgeImplements = "implements"

	ClassInferred  = "inferred"
	ClassAmbiguous = "ambiguous"
)

// Edge is one resolved relationship between two symbols of the same language
// and project, identified by SCIP id. The indexer maps the ids to symbol rows
// and stores the edge with provenance 'syntax'.
type Edge struct {
	Language        string
	SourceScip      string
	TargetScip      string
	EdgeType        string  // EdgeCalls, EdgeInherits or EdgeImplements
	ConfidenceClass string  // ClassInferred or ClassAmbiguous
	Confidence      float32 // 0.8 inferred; 0.8/n ambiguous
	Candidates      int     // n, properties.candidates
	NarrowedBy      string  // Step*, properties.narrowed_by
	// Line is the first call site of this caller→callee pair (properties.line;
	// spec 004 places consumer lines with it). 0 for inherits/implements.
	Line int
}

func set(xs ...string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

var (
	// typeKinds are the kinds whose members carry the type in Receiver.
	typeKinds = set("class", "struct", "record", "interface", "enum", "delegate")
	// callableKinds are call targets (data-model.md § Resolution algorithm).
	callableKinds = set("method", "func", "constructor", "delegate")
	// constructibleKinds are targets of a constructor call before they are
	// mapped to their constructors.
	constructibleKinds = set("class", "struct", "record")
	// pyConstructorKinds: a Python capitalised call may also be a factory
	// function, since the constructor hint is only a naming heuristic.
	pyConstructorKinds = set("class", "func")
	baseKinds          = set("class", "struct", "record", "interface")
	// qualifierTypeKinds are the kinds a qualifier such as `Foo.` may name.
	qualifierTypeKinds = set("class", "struct", "record", "interface", "enum")
)

// entry is a candidate symbol: a roles=1 symbol with a SCIP id.
type entry struct {
	sym     *parser.Symbol
	file    int
	lang    string
	project string
}

// path is the dotted container of the symbol: package plus enclosing types.
func (e *entry) path() string { return join(e.sym.Package, e.sym.Receiver) }

// classKey identifies a type across its partial parts: members of every part
// share (language, project, package, receiver chain).
type classKey struct{ lang, project, pkg, chain string }

type nameKey struct{ lang, project, name string }

func typeKey(lang string, s *parser.Symbol) classKey {
	return classKey{lang, s.Project, s.Package, join(s.Receiver, s.Name)}
}

// filter is the candidate predicate for one reference.
type filter struct {
	kinds      map[string]bool
	memberOnly bool              // target must be declared inside a type
	noMethods  bool              // Python bare call: methods are not in scope
	exclude    string            // SCIP id never accepted (a type's own id for its bases)
	where      func(*entry) bool // extra constraint (qualifier path)
}

func (f filter) ok(e *entry) bool {
	k := e.sym.Kind
	switch {
	case !f.kinds[k]:
		return false
	case f.memberOnly && e.sym.Receiver == "":
		return false
	case f.noMethods && k == "method":
		return false
	case f.exclude != "" && e.sym.Scip == f.exclude:
		return false
	case f.where != nil && !f.where(e):
		return false
	}
	return true
}

// refCtx is where a reference sits.
type refCtx struct {
	file    int
	lang    string
	project string
	src     *parser.Symbol
}

type resolver struct {
	files   []syntax.FileResult
	cap     int
	byName  map[nameKey][]*entry
	members map[classKey][]*entry
	classes map[classKey]bool       // every declared type, any roles
	bases   map[classKey][]classKey // nil while base refs themselves resolve
	imports [][]syntax.Reference
	stats   map[projKey]*Stats
	// outsideBases holds, per language and project, the simple names of
	// the base references phase 1 resolved to no project type: types
	// outside the project that a project type derives from (research R5).
	outsideBases map[projKey]map[string]bool
	// openTypes are the types with a base that may lie outside the project.
	openTypes map[classKey]bool
	// levelCache caches levels per type once the bases are set (phase 2).
	levelCache map[classKey][][][]*entry
}

// projKey names a project of a language.
type projKey struct{ lang, project string }

// Resolve turns the call and base references of files into edges
// (data-model.md § Resolution algorithm, FR-015..FR-017). Each reference's
// candidate set comes from the first narrowing step that yields at least one
// candidate: class (and its bases), file, module/namespace, import, project.
// One candidate yields an inferred edge, 2..cap yield one ambiguous edge per
// candidate, and 0 or more than cap yield nothing. Candidates never cross
// language or project. cap < 1 means DefaultCap. Output is deduplicated on
// (source, target, type) and sorted by language, source, type, target;
// it does not depend on the order of files.
// The statistics count every call reference with a source symbol once
// (Stats); they are diagnostic only (FR-010, FR-013).
func Resolve(files []syntax.FileResult, cap int) ([]Edge, []Stats) {
	res := ResolveAll(files, cap, false)
	return res.Edges, res.Stats
}

// ResolveLinks returns Resolve's edges, plus the project's outbound calls
// (calls whose target may be in another project, research R2) and its Python
// re-exports (R3), in one pass. The edges are identical to Resolve's.
func ResolveLinks(files []syntax.FileResult, cap int) ([]Edge, []Outbound, []Reexport, []Stats) {
	res := ResolveAll(files, cap, true)
	return res.Edges, res.Outbound, res.Reexports, res.Stats
}

// Resolution is the result of one resolution pass: Resolve's edges and
// statistics, the Python re-exports, ResolveLinks' outbound calls when asked
// for, and the value index of the same pass (spec 011 research R1).
type Resolution struct {
	Edges     []Edge
	Outbound  []Outbound
	Reexports []Reexport
	Stats     []Stats
	Values    *ValueIndex
	// Bases and AbstractCalls are the dispatch facts (spec 012).
	Bases         []BaseFact
	AbstractCalls []AbstractCall
}

// ResolveAll is Resolve (withLinks false) or ResolveLinks (true) plus the
// value index of the same pass. Edges, outbound calls, re-exports and
// statistics are identical to theirs.
func ResolveAll(files []syntax.FileResult, cap int, withLinks bool) Resolution {
	return run(files, cap, withLinks)
}

// newResolver indexes files, in path order (the order every later pass
// walks them in). cap < 1 means DefaultCap.
func newResolver(files []syntax.FileResult, cap int) (*resolver, []int) {
	if cap < 1 {
		cap = DefaultCap
	}
	r := &resolver{
		files:   files,
		cap:     cap,
		byName:  map[nameKey][]*entry{},
		members: map[classKey][]*entry{},
		classes: map[classKey]bool{},
		imports: make([][]syntax.Reference, len(files)),
		stats:   map[projKey]*Stats{},

		outsideBases: map[projKey]map[string]bool{},
		openTypes:    map[classKey]bool{},
	}
	order := make([]int, len(files))
	for i := range files {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return files[order[a]].Path < files[order[b]].Path })
	for _, fi := range order {
		r.index(fi)
	}
	return r, order
}

// resolveBases is phase 1: base references. They never use the class step,
// so they resolve without the hierarchy and then define it (r.bases) for
// phase 2. Their edges are emitted into out. A base reference with no
// candidate names a type outside the project: its simple name goes into
// r.outsideBases (research R5), a set, so file order does not matter.
func (r *resolver) resolveBases(order []int, out *[]Edge, seen map[[4]string]int) {
	bases := map[classKey][]classKey{}
	for _, fi := range order {
		f := &r.files[fi]
		for _, ref := range f.Refs {
			c, ok := r.ctx(fi, ref)
			if !ok || ref.Kind != syntax.RefBase {
				continue
			}
			cands, step := r.candidates(c, ref)
			if len(cands) == 0 {
				k := projKey{c.lang, c.project}
				if r.outsideBases[k] == nil {
					r.outsideBases[k] = map[string]bool{}
				}
				r.outsideBases[k][ref.Name] = true
			}
			if (len(cands) == 0 || len(cands) > r.cap || step == StepProject) && !inertBases[c.lang][ref.Name] {
				r.openTypes[typeKey(c.lang, c.src)] = true
			}
			if !r.emit(out, seen, c, ref, cands, step) {
				continue
			}
			k := typeKey(c.lang, c.src)
			for _, e := range cands {
				bases[k] = appendKey(bases[k], typeKey(e.lang, e.sym))
			}
		}
	}
	r.bases = bases
}

func run(files []syntax.FileResult, cap int, withLinks bool) Resolution {
	r, order := newResolver(files, cap)
	var out []Edge
	seen := map[[4]string]int{} // edge key -> index in out
	r.resolveBases(order, &out, seen)

	b := newBinder(r, order)
	lk := newLinker(r, b, order) // targets for every run; outbound rows only withLinks
	dp := &dispatcher{b: b, l: lk}

	// Phase 2: calls. Every call reference's final candidates are kept for
	// the value index (research R7), those of code with no edge included.
	vi := &ValueIndex{r: r, b: b, calls: map[refKey][]callRef{}}
	for _, fi := range order {
		f := &files[fi]
		for ri, ref := range f.Refs {
			if ref.Kind != syntax.RefCall {
				continue
			}
			c, ok := r.ctx(fi, ref)
			linked := ok
			if !ok {
				c, ok = lk.moduleCtx(fi, ref) // module-level code: outbound only, no edge
				linked = ok
			}
			if !ok {
				c, ok = valueCtx(b, fi, ref) // value sets only
			}
			if !ok {
				continue
			}
			cands, step := r.candidates(c, ref)
			typed, ok, outcome := b.typedCandidates(c, ref, filter{kinds: callableKinds, memberOnly: true})
			if ok {
				cands, step = typed, StepClass // a typed receiver: its types decide (spec 005 R3, T027)
				if len(typed) == 0 {
					step = ""
				}
			}
			if linked && withLinks {
				lk.call(c, ref, cands, step)
			}
			if ref.IsConstructor {
				cands = r.toConstructors(cands)
			}
			// The value index and the outbound calls keep the name-matched
			// candidates (spec 012 research R5); only the edges narrow.
			vi.record(c, ri, ref, cands, step, outcome)
			x, dispatches := dp.call(c, ref, cands, step)
			if dispatches {
				vi.recordThrough(ref, c.lang, x, cands)
				if linked {
					dp.record(c, ref, x, cands)
				}
			}
			if c.src.Scip == "" {
				continue
			}
			var edge bool
			switch {
			case dispatches && len(x.types) > 0:
				edge = r.emitDeclared(&out, seen, c, ref, x)
				if len(x.methods) > 0 {
					outcome = outDispatch
				}
			case dispatches && x.noEdge:
				// Kept as candidates of the dispatch row, never as an edge.
			default:
				edge = r.emit(&out, seen, c, ref, cands, step)
			}
			r.count(c, outcome, edge)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Language != b.Language {
			return a.Language < b.Language
		}
		if a.SourceScip != b.SourceScip {
			return a.SourceScip < b.SourceScip
		}
		if a.EdgeType != b.EdgeType {
			return a.EdgeType < b.EdgeType
		}
		return a.TargetScip < b.TargetScip
	})
	res := Resolution{Edges: out, Stats: r.statsList(), Values: vi, Bases: dp.bases(order), AbstractCalls: dp.abstractCalls(), Reexports: lk.reexports()}
	if withLinks {
		res.Outbound = lk.outbound()
	}
	return res
}

func appendKey(ks []classKey, k classKey) []classKey {
	for _, x := range ks {
		if x == k {
			return ks
		}
	}
	return append(ks, k)
}

func (r *resolver) index(fi int) {
	f := &r.files[fi]
	for si := range f.Symbols {
		s := &f.Symbols[si]
		if typeKinds[s.Kind] {
			r.classes[typeKey(f.Language, s)] = true
		}
		if s.Roles == 0 || s.Scip == "" {
			continue // non-canonical partial part: never a candidate
		}
		r.statsFor(f.Language, s.Project)
		e := &entry{sym: s, file: fi, lang: f.Language, project: s.Project}
		nk := nameKey{f.Language, s.Project, s.Name}
		r.byName[nk] = append(r.byName[nk], e)
		if s.Receiver != "" {
			ck := classKey{f.Language, s.Project, s.Package, s.Receiver}
			r.members[ck] = append(r.members[ck], e)
		}
	}
	for _, ref := range f.Refs {
		if ref.Kind == syntax.RefImport {
			r.imports[fi] = append(r.imports[fi], ref)
		}
	}
}

// ctx returns the context of a call or base reference, or false when the
// reference has no source symbol to hang an edge on (file-level code).
func (r *resolver) ctx(fi int, ref syntax.Reference) (refCtx, bool) {
	f := &r.files[fi]
	if ref.Kind == syntax.RefImport || ref.FromSymbol < 0 || ref.FromSymbol >= len(f.Symbols) || ref.Name == "" {
		return refCtx{}, false
	}
	src := &f.Symbols[ref.FromSymbol]
	if src.Scip == "" {
		return refCtx{}, false
	}
	return refCtx{file: fi, lang: f.Language, project: src.Project, src: src}, true
}

// candidates computes the candidate set of a call or base reference and the
// step that decided it.
func (r *resolver) candidates(c refCtx, ref syntax.Reference) ([]*entry, string) {
	isBase := ref.Kind == syntax.RefBase
	py := c.lang == "python"
	var f filter
	switch {
	case isBase:
		f.kinds, f.exclude = baseKinds, c.src.Scip // a type is never its own base
	case ref.IsConstructor && py:
		f.kinds = pyConstructorKinds
	case ref.IsConstructor:
		f.kinds = constructibleKinds
	default:
		f.kinds = callableKinds
	}
	call := !isBase && !ref.IsConstructor
	q := ref.Qualifier

	// Python resolves a bare name in module scope, never in the class.
	classish := q == "this" || q == "base" || q == "self" || q == "cls" || q == "super()" || (q == "" && !py)
	if classish && !isBase {
		if k, ok := enclosing(c); ok {
			start := []classKey{k}
			if q == "base" || q == "super()" {
				start = r.bases[k]
			}
			if found := r.walk(start, ref.Name, f); len(found) > 0 {
				return found, StepClass
			}
		}
	}
	if q == "" || classish {
		g := f
		g.memberOnly = q != "" && call // self.x(), this.x(): a member of some type
		g.noMethods = q == "" && py && call
		return r.steps(c, ref.Name, g, q != "")
	}

	// A qualifier bound by an import (module alias, `import a.b`, C# using
	// alias) pins the module; with no match there the target is external,
	// so there is no bare-name fallback.
	if paths, bound := r.boundPaths(c, q); bound {
		return r.atPaths(c, ref.Name, paths, f), StepImport
	}

	// Constructor and base qualifiers are the dotted path before the type
	// name (`new Ns.Gen<int>()`, `: Acme.Core.Base`): a namespace, module or
	// outer type. Match it as a path suffix; an explicit path that matches
	// nothing in the project is external, so there is no bare-name fallback.
	if !call {
		g := f
		g.where = pathSuffix(q)
		return r.steps(c, ref.Name, g, false)
	}

	// `string.Join`, `int.Parse`: a C# builtin type is never in the project.
	if !py && csharpBuiltinTypes[q] {
		return nil, ""
	}

	// A qualifier naming a type narrows to that type's members (and its
	// bases, nearest first). A known type without the member yields nothing.
	tname, prefix := splitLast(q)
	types, step := r.steps(c, tname, filter{kinds: qualifierTypeKinds, where: pathSuffix(prefix)}, false)
	if len(types) > 0 {
		var found []*entry
		for _, t := range types {
			found = append(found, r.walk([]classKey{typeKey(t.lang, t.sym)}, ref.Name, f)...)
		}
		return dedupe(found), step
	}

	// A qualifier naming a namespace or module (`Acme.Util.Run()`).
	g := f
	g.where = pathSuffix(q)
	if found, step := r.steps(c, ref.Name, g, false); len(found) > 0 {
		return found, step
	}

	// A variable, field or unknown identifier: no type information, resolve
	// the bare name; a call through a receiver targets a member.
	g = f
	g.memberOnly = true
	return r.steps(c, ref.Name, g, true)
}

// csharpBuiltinTypes are C# keyword type names the extractor may report as a
// call qualifier (`string.Join`).
var csharpBuiltinTypes = set("bool", "byte", "sbyte", "char", "decimal", "double", "float",
	"int", "uint", "nint", "nuint", "long", "ulong", "short", "ushort", "object", "string", "dynamic")

// enclosing is the type whose members a class-step lookup searches.
func enclosing(c refCtx) (classKey, bool) {
	if typeKinds[c.src.Kind] {
		return typeKey(c.lang, c.src), true
	}
	if c.src.Receiver == "" {
		return classKey{}, false
	}
	return classKey{c.lang, c.project, c.src.Package, c.src.Receiver}, true
}

// walk searches the members named name of the start types, then of their
// bases level by level; the nearest level with a match wins (a derived
// definition hides or overrides the base one). Cycles are guarded.
func (r *resolver) walk(start []classKey, name string, f filter) []*entry {
	// The cached levels hold only once phase 1 has set r.bases: base
	// references resolve while it is still nil, and a walk then must not
	// cache a hierarchy without bases.
	if len(start) == 1 && r.bases != nil {
		for _, level := range r.levels(start[0]) {
			var found []*entry
			for _, ms := range level {
				for _, e := range ms {
					if e.sym.Name == name && f.ok(e) {
						found = append(found, e)
					}
				}
			}
			if len(found) > 0 {
				return dedupe(found)
			}
		}
		return nil
	}
	return r.walkFrom(start, name, f)
}

// levels returns the order walk visits the hierarchy of type k in: per
// level, the member lists of the types first visited there (a type with no
// members adds none; levels after the last member are dropped). It depends
// only on r.members and r.bases, both fixed once phase 1 has set the
// bases, so it is computed once per type and kept for the Resolve run.
func (r *resolver) levels(k classKey) [][][]*entry {
	if ls, ok := r.levelCache[k]; ok {
		return ls
	}
	visited := map[classKey]bool{}
	var ls [][][]*entry
	last := 0 // levels up to the last one with members
	for level := []classKey{k}; len(level) > 0; {
		var cur [][]*entry
		var next []classKey
		for _, k := range level {
			if visited[k] {
				continue
			}
			visited[k] = true
			if ms := r.members[k]; len(ms) > 0 {
				cur = append(cur, ms)
			}
			next = append(next, r.bases[k]...)
		}
		ls = append(ls, cur)
		if len(cur) > 0 {
			last = len(ls)
		}
		level = next
	}
	ls = ls[:last]
	if r.levelCache == nil {
		r.levelCache = map[classKey][][][]*entry{}
	}
	r.levelCache[k] = ls
	return ls
}

// walkFrom is walk from several start types at once.
func (r *resolver) walkFrom(start []classKey, name string, f filter) []*entry {
	visited := map[classKey]bool{}
	level := start
	for len(level) > 0 {
		var found []*entry
		var next []classKey
		for _, k := range level {
			if visited[k] {
				continue
			}
			visited[k] = true
			for _, e := range r.members[k] {
				if e.sym.Name == name && f.ok(e) {
					found = append(found, e)
				}
			}
			next = append(next, r.bases[k]...)
		}
		if len(found) > 0 {
			return dedupe(found)
		}
		level = next
	}
	return nil
}

// steps runs narrowing steps 2..5 (file, module, import, project) for name.
// memberMode widens the import step to members of every imported module, for
// references whose qualifier says "member of something".
func (r *resolver) steps(c refCtx, name string, f filter, memberMode bool) ([]*entry, string) {
	var all []*entry
	for _, e := range r.byName[nameKey{c.lang, c.project, name}] {
		if f.ok(e) {
			all = append(all, e)
		}
	}
	// No early return on an empty `all`: the import step may look up a
	// different name (`from m import x as y` binds y to m.x).
	if got := keep(all, func(e *entry) bool { return e.file == c.file }); len(got) > 0 {
		return got, StepFile
	}
	if got := keep(all, func(e *entry) bool { return e.sym.Package == c.src.Package }); len(got) > 0 {
		return got, StepModule
	}
	if got := r.imported(c, name, f, memberMode); len(got) > 0 {
		return got, StepImport
	}
	if len(all) == 0 {
		return nil, ""
	}
	return dedupe(all), StepProject
}

// imported is the import step for a bare name.
func (r *resolver) imported(c refCtx, name string, f filter, memberMode bool) []*entry {
	var out []*entry
	lookup := func(n string, ok func(*entry) bool) {
		for _, e := range r.byName[nameKey{c.lang, c.project, n}] {
			if f.ok(e) && ok(e) {
				out = append(out, e)
			}
		}
	}
	for _, imp := range r.imports[c.file] {
		if c.lang != "python" {
			// C#: `using A.B;` brings namespace A.B's declarations in scope.
			if imp.Name == "" {
				lookup(name, func(e *entry) bool { return e.sym.Package == imp.Imported })
			}
			continue
		}
		mod := imp.Imported
		topLevel := func(e *entry) bool { return e.sym.Package == mod && (memberMode || e.sym.Receiver == "") }
		switch {
		case imp.Name == "*":
			lookup(name, topLevel)
		case imp.Member != "" && imp.Name == name:
			member := imp.Member
			lookup(member, func(e *entry) bool { return e.sym.Package == mod && e.sym.Receiver == "" })
		}
		if memberMode && imp.Name != "*" {
			sub := join(mod, imp.Member)
			lookup(name, func(e *entry) bool {
				return e.sym.Receiver != "" && (e.sym.Package == mod || e.sym.Package == sub)
			})
		}
	}
	return dedupe(out)
}

// boundPaths maps a qualifier whose first segment is bound by an import of
// the file to the module/namespace/type paths it denotes.
func (r *resolver) boundPaths(c refCtx, q string) ([]string, bool) {
	return boundPathsIn(c, q, r.imports[c.file])
}

// boundPathsIn is boundPaths over the imports imps.
func boundPathsIn(c refCtx, q string, imps []syntax.Reference) ([]string, bool) {
	first, rest, _ := strings.Cut(q, ".")
	var paths []string
	bound := false
	for _, imp := range imps {
		if imp.Name == "" || imp.Name == "*" || imp.Name != first {
			continue
		}
		bound = true
		var denoted string
		switch {
		case imp.Member != "": // from m import x [as y]: submodule m.x or symbol x of m
			denoted = join(imp.Imported, imp.Member)
		case c.lang == "python" && firstSegment(imp.Imported) == imp.Name: // import a.b binds a
			denoted = imp.Name
		default: // import a.b as c; using X = A.B;
			denoted = imp.Imported
		}
		paths = append(paths, join(denoted, rest))
	}
	return paths, bound
}

// atPaths finds symbols named name declared directly at one of paths (module
// top level, or members of the type at that path, including inherited ones).
func (r *resolver) atPaths(c refCtx, name string, paths []string, f filter) []*entry {
	var out []*entry
	for _, p := range paths {
		var direct []*entry
		for _, e := range r.byName[nameKey{c.lang, c.project, name}] {
			if f.ok(e) && e.path() == p {
				direct = append(direct, e)
			}
		}
		if len(direct) == 0 {
			segs := strings.Split(p, ".")
			for i := range segs {
				k := classKey{c.lang, c.project, strings.Join(segs[:i], "."), strings.Join(segs[i:], ".")}
				if r.classes[k] {
					direct = append(direct, r.walk(r.bases[k], name, f)...)
				}
			}
		}
		out = append(out, direct...)
	}
	return dedupe(out)
}

// toConstructors maps constructible type candidates to their constructors
// (C# constructor symbols, Python __init__), or keeps the type when it
// declares none.
func (r *resolver) toConstructors(cands []*entry) []*entry {
	var out []*entry
	for _, e := range cands {
		if !constructibleKinds[e.sym.Kind] {
			out = append(out, e)
			continue
		}
		var ctors []*entry
		for _, m := range r.members[typeKey(e.lang, e.sym)] {
			if m.sym.Kind == "constructor" || (e.lang == "python" && m.sym.Kind == "method" && m.sym.Name == "__init__") {
				ctors = append(ctors, m)
			}
		}
		if len(ctors) == 0 {
			ctors = []*entry{e}
		}
		out = append(out, ctors...)
	}
	return dedupe(out)
}

// emit appends the edges of one reference's outcome and reports whether the
// candidate set was within the cap.
func (r *resolver) emit(out *[]Edge, seen map[[4]string]int, c refCtx, ref syntax.Reference, cands []*entry, step string) bool {
	return r.emitAs(out, seen, c, ref, cands, step, len(cands))
}

// emitDeclared appends the edges of a dispatched call to the methods of the
// receiver's declared types. The overloads of one declared type are one
// target, so each edge is inferred; several types are ambiguous.
func (r *resolver) emitDeclared(out *[]Edge, seen map[[4]string]int, c refCtx, ref syntax.Reference, x dispatched) bool {
	n := 1
	if x.count > 1 || len(x.types) > 1 {
		n = max(len(x.methods), 2)
	}
	return r.emitAs(out, seen, c, ref, x.methods, StepDeclared, n)
}

// emitAs is emit with n, the number of alternatives cands stand for.
func (r *resolver) emitAs(out *[]Edge, seen map[[4]string]int, c refCtx, ref syntax.Reference, cands []*entry, step string, n int) bool {
	if len(cands) == 0 || n > r.cap {
		return false
	}
	class, conf := ClassInferred, float32(inferredConfidence)
	if n > 1 {
		class, conf = ClassAmbiguous, float32(inferredConfidence/float64(n))
	}
	for _, e := range cands {
		et := EdgeCalls
		if ref.Kind == syntax.RefBase {
			et = EdgeInherits
			if c.lang != "python" && e.sym.Kind == "interface" {
				et = EdgeImplements
			}
		}
		line := 0
		if et == EdgeCalls {
			line = ref.Line
		}
		key := [4]string{c.lang, c.src.Scip, e.sym.Scip, et}
		if i, ok := seen[key]; ok {
			if prev := &(*out)[i]; line > 0 && (prev.Line == 0 || line < prev.Line) {
				prev.Line = line // the first call site of the pair
			}
			if prev := &(*out)[i]; (step == StepDeclared) != (prev.NarrowedBy == StepDeclared) &&
				(class == ClassInferred && prev.ConfidenceClass != ClassInferred || class == prev.ConfidenceClass && step == StepDeclared) {
				// A name match and a declared type reached the same method: the
				// surer one is kept, the declared one when they are equal.
				prev.ConfidenceClass, prev.Confidence, prev.Candidates, prev.NarrowedBy = class, conf, n, step
			}
			continue
		}
		seen[key] = len(*out)
		*out = append(*out, Edge{
			Language:        c.lang,
			SourceScip:      c.src.Scip,
			TargetScip:      e.sym.Scip,
			EdgeType:        et,
			ConfidenceClass: class,
			Confidence:      conf,
			Candidates:      n,
			NarrowedBy:      step,
			Line:            line,
		})
	}
	return true
}

// pathSuffix accepts symbols whose container path is p or ends with "."+p.
func pathSuffix(p string) func(*entry) bool {
	if p == "" {
		return nil
	}
	return func(e *entry) bool {
		path := e.path()
		return path == p || strings.HasSuffix(path, "."+p)
	}
}

func keep(es []*entry, ok func(*entry) bool) []*entry {
	var out []*entry
	for _, e := range es {
		if ok(e) {
			out = append(out, e)
		}
	}
	return dedupe(out)
}

// dedupe removes repeated SCIP ids and orders candidates by SCIP id.
func dedupe(es []*entry) []*entry {
	if len(es) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(es))
	out := es[:0:0]
	for _, e := range es {
		if !seen[e.sym.Scip] {
			seen[e.sym.Scip] = true
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].sym.Scip < out[j].sym.Scip })
	return out
}

func join(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "." + b
}

func splitLast(q string) (last, prefix string) {
	if i := strings.LastIndex(q, "."); i >= 0 {
		return q[i+1:], q[:i]
	}
	return q, ""
}

func firstSegment(p string) string {
	first, _, _ := strings.Cut(p, ".")
	return first
}
