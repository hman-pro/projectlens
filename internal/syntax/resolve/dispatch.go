package resolve

import (
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// Interface and abstract-base dispatch facts (spec 012). The resolver sees
// one member's projects one at a time, so it does not name implementations:
// it records what each type derives from and which calls go to a declared
// abstract method. The MCP server joins the facts of every member.

// StepDeclared is the narrowing step of a call to the abstract method of
// the receiver's declared type.
const StepDeclared = "declared"

// BaseFact is one base reference of a type (type_bases, research R4, R7).
type BaseFact struct {
	Language   string
	SourceScip string
	Name       string // the base's simple name, as written
	// Bases are the SCIP ids of the project's candidates, those above the
	// ambiguity cap included.
	Bases []string
	// Targets are "<module or namespace>:<type chain>" where the base may be
	// outside the project; none when the project decides it.
	Targets []string
	// Guessed: Bases came from a project-wide name match or has several.
	Guessed bool
}

// AbstractCall is one call whose receiver's declared type is an interface or
// abstract class of the project, or a type outside it (dispatch_calls,
// research R3).
type AbstractCall struct {
	Language   string
	SourceScip string // "" for module-level code: File is the source
	File       string
	Name       string
	Line       int
	Types      []string // SCIP ids of the declared types in the project: abstract ones, and those that may inherit the method from outside it
	Targets    []string // declared types outside the project, as BaseFact.Targets
	TypeCount  int      // distinct effective types of the receiver
	Candidates []string // the name-matched candidates, none above the cap (research R5)
}

// dispatched is the dispatch side of one call reference.
type dispatched struct {
	types   []*entry // declared types whose method is abstract, an interface's, or inherited from outside the project
	methods []*entry // the methods to link: the abstract ones, plus a union's concrete ones
	targets []string
	count   int
	// noEdge: an outside type a project type derives from. Its name match is
	// a guess about another project's type, so it is a candidate, not an edge.
	noEdge bool
}

// dispatcher computes the facts beside the edge resolution.
type dispatcher struct {
	b     *binder
	l     *linker
	calls []AbstractCall
}

// call is the dispatch side of ref, given today's final candidates (cands,
// step). ok is false when the call is no dispatch: today's answer stands.
func (d *dispatcher) call(c refCtx, ref syntax.Reference, cands []*entry, step string) (dispatched, bool) {
	if ref.Kind != syntax.RefCall || ref.IsConstructor {
		return dispatched{}, false
	}
	f := filter{kinds: callableKinds, memberOnly: true}
	switch q := ref.Qualifier; {
	case q == "super()" || q == "base":
		return dispatched{}, false // the base's own body, never an override
	case q == "self" || q == "cls" || q == "this" || (q == "" && c.lang == "csharp"):
		// A template method: the enclosing hierarchy's member decides.
		k, ok := enclosing(c)
		if !ok || step != StepClass {
			return dispatched{}, false
		}
		t := d.b.r.typeEntry(k)
		if t == nil {
			return dispatched{}, false
		}
		methods, ok := d.b.r.declaredMethods(t, ref.Name, f)
		if !ok {
			return dispatched{}, false
		}
		return dispatched{types: []*entry{t}, methods: methods, count: 1}, true
	}
	s, ok := d.b.receiver(c, ref)
	if !ok {
		return dispatched{}, false
	}
	eff := d.b.unfactor(c, s)
	ts := eff.effective()
	if !eff.effTyped() || len(ts) == 0 {
		return dispatched{}, false
	}
	var out dispatched
	inherited := false // a base outside the project may declare the method
	keys := map[string]bool{}
	for _, t := range ts {
		types := d.b.declaredTypes(c, t)
		if len(types) == 0 {
			targets := d.targets(d.b.ctxIn(c, t.file), t.name)
			key := "name:" + t.name
			if len(targets) > 0 {
				key = "targets:" + strings.Join(targets, ",")
			}
			keys[key] = true
			out.targets = append(out.targets, targets...)
			out.noEdge = out.noEdge || d.b.outsideBase(c, t)
			continue
		}
		keys[typeKeyOf(types, t)] = true
		for _, e := range types {
			ms, abstract := d.b.r.declaredMethods(e, ref.Name, f)
			switch {
			case abstract:
				out.types = append(out.types, e)
				out.methods = append(out.methods, ms...)
			case len(ms) == 0 && d.b.r.openAbove(typeKey(e.lang, e.sym)):
				out.types = append(out.types, e)
				inherited = true
			case len(ms) == 0 && e.sym.Kind == "interface":
				return dispatched{}, false // an extension method
			default:
				out.methods = append(out.methods, ms...)
			}
		}
	}
	out.count = len(keys)
	out.types, out.methods, out.targets = dedupe(out.types), dedupe(out.methods), sortedUnique(out.targets)
	if allExtension(cands) { // C# binds the call to the extension method
		if inherited {
			return dispatched{}, false
		}
		out.noEdge = false
	}
	if len(out.types) == 0 && len(out.targets) == 0 && !out.noEdge {
		return dispatched{}, false
	}
	return out, true
}

// record keeps the fact of a dispatched call.
func (d *dispatcher) record(c refCtx, ref syntax.Reference, x dispatched, cands []*entry) {
	if len(cands) > d.b.r.cap {
		cands = nil
	}
	d.calls = append(d.calls, AbstractCall{
		Language: c.lang, SourceScip: c.src.Scip, File: d.b.r.files[c.file].Path, Name: ref.Name, Line: ref.Line,
		Types: scipIDs(x.types), Targets: x.targets, TypeCount: x.count, Candidates: scipIDs(dedupe(cands)),
	})
}

func scipIDs(es []*entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.sym.Scip)
	}
	return out
}

// typeEntry is the definition of type k, nil when it has none.
func (r *resolver) typeEntry(k classKey) *entry {
	simple, _ := splitLast(k.chain)
	for _, e := range r.byName[nameKey{k.lang, k.project, simple}] {
		if typeKinds[e.sym.Kind] && typeKey(e.lang, e.sym) == k {
			return e
		}
	}
	return nil
}

// declaredMethods returns the methods a call of name on declared type t
// names, and whether the call dispatches. An interface merges the method
// sets of every interface it extends (C#), so all levels count, a default
// body too: an implementation may replace it. A class takes the nearest
// level, and dispatches only when nothing there has a body.
func (r *resolver) declaredMethods(t *entry, name string, f filter) ([]*entry, bool) {
	k := typeKey(t.lang, t.sym)
	if t.sym.Kind != "interface" {
		ms := r.walk([]classKey{k}, name, f)
		return ms, allAbstract(ms)
	}
	var ms []*entry
	for _, level := range r.levels(k) {
		for _, members := range level {
			for _, e := range members {
				if e.sym.Name == name && f.ok(e) {
					ms = append(ms, e)
				}
			}
		}
	}
	ms = dedupe(ms)
	return ms, len(ms) > 0
}

// openAbove reports whether k or a type up from it has a base that may lie
// outside the project, so that a method k lacks here may be inherited.
func (r *resolver) openAbove(k classKey) bool {
	seen := map[classKey]bool{}
	for level := []classKey{k}; len(level) > 0; {
		var next []classKey
		for _, k := range level {
			if r.openTypes[k] {
				return true
			}
			if !seen[k] {
				seen[k] = true
				next = append(next, r.bases[k]...)
			}
		}
		level = next
	}
	return false
}

// targets are where a type name outside the project may be declared
// (research R4): the imports, usings and paths of declTargets, plus, for a
// C# name no alias binds, the enclosing namespace and its parents: C# sees a
// type of the same namespace in another project without a using.
func (d *dispatcher) targets(c refCtx, t string) []string {
	if !dottedName(t) {
		return nil
	}
	ts := d.l.declTargets(c, t)
	if c.lang != "csharp" || csharpBuiltinTypes[t] || t == "System.Array" || t == "System.ValueTuple" {
		return sortedUnique(ts)
	}
	if _, bound := d.l.boundTargets(c, t, true); bound {
		return sortedUnique(ts)
	}
	for ns := c.src.Package; ; ns, _ = splitLastPrefix(ns) {
		if ns == "" {
			ts = append(ts, ":"+t)
			break
		}
		ts = append(ts, d.l.pathTargets(c, ns+"."+t, segments(ns), true)...)
	}
	return sortedUnique(ts)
}

// bases returns the base facts of every type (research R4, R7).
func (d *dispatcher) bases(order []int) []BaseFact {
	r := d.b.r
	var out []BaseFact
	for _, fi := range order {
		nested := false
		for _, imp := range r.imports[fi] {
			nested = nested || imp.Nested
		}
		for _, ref := range r.files[fi].Refs {
			c, ok := r.ctx(fi, ref)
			if !ok || ref.Kind != syntax.RefBase {
				continue
			}
			cands, step := r.candidates(c, ref)
			// A project-wide name match may name a type outside the project.
			outside := len(cands) == 0 || step == StepProject && !innerNamespace(c.lang, nested, c.src.Package, cands)
			b := BaseFact{Language: c.lang, SourceScip: c.src.Scip, Name: ref.Name, Bases: scipIDs(cands),
				Guessed: len(cands) > 1 || len(cands) == 1 && outside}
			if outside {
				b.Targets = d.baseTargets(c, ref)
			}
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := &out[i], &out[j]
		if a.Language != b.Language {
			return a.Language < b.Language
		}
		if a.SourceScip != b.SourceScip {
			return a.SourceScip < b.SourceScip
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return strings.Join(a.Targets, ",") < strings.Join(b.Targets, ",")
	})
	return out
}

// baseTargets are the targets of a base reference. A Python base imported
// from one of the project's own modules that does not define it is a
// re-export: that module stays a target, for the reader to follow.
func (d *dispatcher) baseTargets(c refCtx, ref syntax.Reference) []string {
	name := join(ref.Qualifier, ref.Name)
	ts := d.targets(c, name)
	if c.lang == "python" && len(ts) == 0 {
		paths, _ := boundPathsIn(c, name, d.b.r.imports[c.file])
		for _, p := range paths {
			if at := strings.LastIndex(p, "."); at > 0 {
				ts = append(ts, p[:at]+":"+p[at+1:])
			}
		}
	}
	return sortedUnique(ts)
}

// abstractCalls returns the recorded calls, sorted.
func (d *dispatcher) abstractCalls() []AbstractCall {
	sort.SliceStable(d.calls, func(i, j int) bool {
		a, b := &d.calls[i], &d.calls[j]
		if a.Language != b.Language {
			return a.Language < b.Language
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.SourceScip != b.SourceScip {
			return a.SourceScip < b.SourceScip
		}
		return a.Name < b.Name
	})
	return d.calls
}

// innerNamespace reports whether C# looks a type name used in namespace ns
// up among cands without a guess: a candidate in ns itself, or in the
// innermost enclosing namespace that holds one when no using sits inside a
// namespace declaration of the file (nested; such a using is looked at
// before the outer namespaces).
func innerNamespace(lang string, nested bool, ns string, cands []*entry) bool {
	if lang != "csharp" {
		return false
	}
	for n, own := ns, true; ; own = false {
		for _, e := range cands {
			if e.sym.Package == n {
				return own || !nested
			}
		}
		if n == "" {
			return false
		}
		_, n = splitLast(n)
	}
}
