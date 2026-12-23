package mcpserver

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/datalink"
	"github.com/hman-pro/projectlens/internal/dispatch"
	"github.com/hman-pro/projectlens/internal/retrieval"
	"github.com/hman-pro/projectlens/internal/storage"
)

// Dispatch of interface and abstract calls (spec 012). Members store their
// types' base references and their calls on interface, abstract and outside
// types; what such a call can run is worked out here, per request, over
// every member that can be asked, by internal/dispatch.

// dispatchCache keeps the merged type hierarchy between requests. A
// member's facts are read again once its token changes (every code run
// writes a new one).
type dispatchCache struct {
	mu    sync.Mutex
	facts map[string]tokenFacts
	key   string
	h     *dispatch.Hierarchy
}

type tokenFacts struct {
	token  int64
	member dispatch.Member
}

// memberFacts reads a member's types, base references and re-exports.
func memberFacts(ctx context.Context, m *member) (dispatch.Member, error) {
	out := dispatch.Member{Repo: m.slug}
	types, err := m.db.TypeDefinitions(ctx)
	if err != nil {
		return out, err
	}
	for _, t := range types {
		receiver := ""
		if t.Receiver != nil {
			receiver = *t.Receiver
		}
		out.Types = append(out.Types, dispatch.Type{ID: t.ID, Language: t.Language, Scip: *t.ScipSymbol,
			Package: t.PackageName, Chain: displayName(receiver, t.Name), Kind: t.Kind})
	}
	bases, err := m.db.TypeBases(ctx)
	if err != nil {
		return out, err
	}
	for _, b := range bases {
		out.Bases = append(out.Bases, dispatch.Base(b))
	}
	rx, err := m.db.PythonReexports(ctx)
	if err != nil {
		return out, err
	}
	for _, r := range rx {
		out.Reexports = append(out.Reexports, dispatch.Reexport{Module: r.Module, Name: r.Name, TargetModule: r.TargetModule, TargetName: r.TargetName})
	}
	return out, nil
}

func displayName(receiver, name string) string {
	if receiver == "" {
		return name
	}
	return receiver + "." + name
}

type methodsKey struct {
	lang, name string
	data       bool // a data answer: excluded implementations do not exist
}

// dispatcher is one request's dispatch state over the joiner's members.
// Lookups are batched and kept, so a walk asks for each name once.
type dispatcher struct {
	cache *dispatchCache
	cap   int
	j     *joiner

	h       *dispatch.Hierarchy
	reindex []string // members whose facts are missing or old, sorted (FR-019)

	named   map[[2]string]bool // language, name: definitions fetched
	rows    map[[2]string][]methodDef
	at      map[dispatch.Ref]storage.MethodRow
	methods map[methodsKey]dispatch.Methods
	into    map[[2]string]map[dispatch.Ref][]datalink.DispatchStep // data: per called name, by target
	agree   map[string]bool                                        // overload groups that reach the same containers
}

type methodDef struct {
	repo string
	row  storage.MethodRow
}

func (w *Workspace) newDispatcher(j *joiner) *dispatcher {
	return &dispatcher{
		cache: &w.dispatch, cap: w.ambiguityCap, j: j,
		named: map[[2]string]bool{}, rows: map[[2]string][]methodDef{}, at: map[dispatch.Ref]storage.MethodRow{},
		methods: map[methodsKey]dispatch.Methods{}, into: map[[2]string]map[dispatch.Ref][]datalink.DispatchStep{}, agree: map[string]bool{},
	}
}

// load makes the merged hierarchy ready. A member whose facts are missing
// or old still gives its types, and every dispatch is then uncertain.
func (d *dispatcher) load() {
	if d.h != nil {
		return
	}
	type state struct {
		token        int64
		facts, needs bool
	}
	states := make([]state, len(d.j.ready))
	d.j.asked(nil, func(ctx context.Context, m *member) error {
		meta, ok, err := m.db.DispatchMeta(ctx)
		if err != nil {
			return err
		}
		if ok && meta.Version == storage.DispatchFactsVersion {
			states[d.j.index[m.slug]] = state{token: meta.Token, facts: true}
			return nil
		}
		needs, err := m.db.HasDispatchLanguages(ctx)
		states[d.j.index[m.slug]] = state{needs: needs}
		return err
	})

	d.cache.mu.Lock()
	known := maps.Clone(d.cache.facts)
	d.cache.mu.Unlock()
	var stale []string
	for i, m := range d.j.ready {
		s := states[i]
		if s.needs {
			d.reindex = append(d.reindex, m.slug)
		}
		if f, ok := known[m.slug]; s.needs || s.facts && (!ok || f.token != s.token) {
			stale = append(stale, m.slug)
		}
	}
	slices.Sort(d.reindex)
	fresh := make([]*dispatch.Member, len(d.j.ready))
	if len(stale) > 0 {
		d.j.asked(stale, func(ctx context.Context, m *member) error {
			f, err := memberFacts(ctx, m)
			if err == nil {
				fresh[d.j.index[m.slug]] = &f
			}
			return err
		})
	}

	var key strings.Builder
	var members []dispatch.Member
	d.cache.mu.Lock()
	defer d.cache.mu.Unlock()
	if d.cache.facts == nil {
		d.cache.facts = map[string]tokenFacts{}
	}
	for i, m := range d.j.ready {
		s := states[i]
		switch {
		case !d.j.ok(m) || !s.facts && !s.needs:
			continue
		case fresh[i] != nil:
			members = append(members, *fresh[i])
			if s.facts {
				d.cache.facts[m.slug] = tokenFacts{s.token, *fresh[i]}
			}
		default:
			members = append(members, known[m.slug].member)
		}
		fmt.Fprintf(&key, "%s=%d ", m.slug, s.token)
	}
	// Types without facts have no token: never reuse that hierarchy.
	if len(d.reindex) == 0 && d.cache.h != nil && d.cache.key == key.String() {
		d.h = d.cache.h
		return
	}
	d.h = dispatch.Build(members)
	if len(d.reindex) == 0 {
		d.cache.key, d.cache.h = key.String(), d.h
	}
}

// fetch reads the method definitions of the names in every member.
func (d *dispatcher) fetch(names map[string][]string) {
	need := map[string][]string{}
	for lang, ns := range names {
		for _, n := range ns {
			if k := [2]string{lang, n}; !d.named[k] {
				d.named[k] = true
				need[lang] = append(need[lang], n)
			}
		}
	}
	if len(need) == 0 {
		return
	}
	got := make([][]storage.MethodRow, len(d.j.ready))
	d.j.asked(nil, func(ctx context.Context, m *member) error {
		for _, lang := range slices.Sorted(maps.Keys(need)) {
			rows, err := m.db.MethodsByNames(ctx, lang, need[lang])
			if err != nil {
				return err
			}
			got[d.j.index[m.slug]] = append(got[d.j.index[m.slug]], rows...)
		}
		return nil
	})
	for i, m := range d.j.ready {
		if !d.j.ok(m) {
			continue
		}
		for _, r := range got[i] {
			k := [2]string{r.Language, r.Name}
			d.rows[k] = append(d.rows[k], methodDef{m.slug, r})
			d.at[dispatch.Ref{Repo: m.slug, ID: r.ID}] = r
		}
	}
}

func (d *dispatcher) methodsOf(lang, name string, data bool) dispatch.Methods {
	k := methodsKey{lang, name, data}
	ms, ok := d.methods[k]
	if !ok {
		var defs []dispatch.Method
		for _, r := range d.rows[[2]string{lang, name}] {
			if data && r.row.Excluded && !r.row.Abstract {
				continue // excluded code passes nothing on, so it is no implementation either
			}
			defs = append(defs, dispatch.Method{Ref: dispatch.Ref{Repo: r.repo, ID: r.row.ID}, Scip: r.row.Scip, Abstract: r.row.Abstract, Explicit: r.row.Explicit})
		}
		ms = d.h.Methods(defs)
		d.methods[k] = ms
	}
	return ms
}

// resolvedCall is what one stored call can run.
type resolvedCall struct {
	dispatch.Result
	// defined: some member defines the receiver's declared type and, when
	// that is a type of the caller's project, the method. When none does,
	// today's name match stands (FR-005).
	defined bool
	// one: the receiver has exactly one declared type.
	one bool
}

func (r resolvedCall) through(d *dispatcher) string {
	m := d.at[r.Abstract[0].Ref]
	return displayName(m.Receiver, m.Name)
}

func (r resolvedCall) calls(ref dispatch.Ref) bool {
	return slices.ContainsFunc(r.Abstract, func(m dispatch.Method) bool { return m.Ref == ref })
}

// resolve works out the call of a member. Its name's definitions must have
// been fetched.
func (d *dispatcher) resolve(repo string, c storage.DispatchCallRow, data bool) resolvedCall {
	var declared []dispatch.Ref
	for _, id := range c.TypeIDs {
		declared = append(declared, dispatch.Ref{Repo: repo, ID: id})
	}
	for _, r := range d.h.Named(c.Language, c.Targets) {
		if !slices.Contains(declared, r) {
			declared = append(declared, r)
		}
	}
	out := resolvedCall{defined: len(declared) > 0, one: c.Types == 1 && len(declared) == 1}
	if out.defined {
		out.Result = d.h.Implementations(declared, c.Types == 1, d.methodsOf(c.Language, c.Name, data))
		out.Certain = out.Certain && len(d.reindex) == 0
		if len(out.Abstract) == 0 && len(c.Targets) == 0 {
			// A type of the project inherits the method from a base no member
			// defines (or a concrete one, which has no name match).
			out.defined = false
		}
	}
	return out
}

func callNames(rows []storage.DispatchCallRow) map[string][]string {
	names := map[string][]string{}
	for _, r := range rows {
		names[r.Language] = append(names[r.Language], r.Name)
	}
	return names
}

// --- data answers ----------------------------------------------------------

// callsNamed reads every ready member's dispatch calls of the names.
func (d *dispatcher) callsNamed(names map[string][]string, repos []string) [][]storage.DispatchCallRow {
	calls := make([][]storage.DispatchCallRow, len(d.j.ready))
	d.j.asked(repos, func(ctx context.Context, m *member) error {
		for _, lang := range slices.Sorted(maps.Keys(names)) {
			rows, err := m.db.DispatchCallsByNames(ctx, lang, names[lang])
			if err != nil {
				return err
			}
			calls[d.j.index[m.slug]] = append(calls[d.j.index[m.slug]], rows...)
		}
		return nil
	})
	for i, m := range d.j.ready {
		if !d.j.ok(m) {
			calls[i] = nil
		}
	}
	return calls
}

// stepsInto are the calls of any member that can run one of the nodes
// (datalink.Callers).
func (d *dispatcher) stepsInto(nodes []datalink.Node) ([]datalink.DispatchStep, error) {
	need := map[string][]string{}
	for _, n := range nodes {
		k := [2]string{n.Language, n.Name}
		if (n.Language == "csharp" || n.Language == "python") && d.into[k] == nil {
			d.into[k] = map[dispatch.Ref][]datalink.DispatchStep{}
			need[n.Language] = append(need[n.Language], n.Name)
		}
	}
	if len(need) > 0 {
		calls := d.callsNamed(need, nil)
		if slices.ContainsFunc(calls, func(c []storage.DispatchCallRow) bool { return len(c) > 0 }) {
			d.load()
			d.fetch(need)
			for i, m := range d.j.ready {
				for _, c := range calls[i] {
					into := d.into[[2]string{c.Language, c.Name}]
					for _, s := range d.steps(m.slug, c) {
						ref := dispatch.Ref{Repo: s.Target.Repo, ID: s.Target.ID}
						into[ref] = append(into[ref], s)
					}
				}
			}
		}
	}
	var out []datalink.DispatchStep
	for _, n := range nodes {
		out = append(out, d.into[[2]string{n.Language, n.Name}][dispatch.Ref{Repo: n.Repo, ID: n.ID}]...)
	}
	return out, nil
}

// stepsFrom are the calls the nodes make, each to every method it can run
// (datalink.Forward).
func (d *dispatcher) stepsFrom(nodes []datalink.Node) ([]datalink.DispatchStep, error) {
	ids := map[string][]int64{}
	for _, n := range nodes {
		ids[n.Repo] = append(ids[n.Repo], n.ID)
	}
	calls := d.callsFrom(ids)
	names := map[string][]string{}
	for _, rows := range calls {
		for lang, ns := range callNames(rows) {
			names[lang] = append(names[lang], ns...)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	d.load()
	d.fetch(names)
	var out []datalink.DispatchStep
	for i, m := range d.j.ready {
		for _, c := range calls[i] {
			out = append(out, d.steps(m.slug, c)...)
		}
	}
	return out, nil
}

func (d *dispatcher) callsFrom(ids map[string][]int64) [][]storage.DispatchCallRow {
	calls := make([][]storage.DispatchCallRow, len(d.j.ready))
	d.j.asked(slices.Sorted(maps.Keys(ids)), func(ctx context.Context, m *member) error {
		rows, err := m.db.DispatchCallsBySources(ctx, ids[m.slug])
		calls[d.j.index[m.slug]] = rows
		return err
	})
	return calls
}

// steps are the methods one call can run, as a data answer counts them:
// overloads that touch different containers are candidates of their own
// (spec 004 FR-005), and a type no member defines keeps the single name
// match it always had.
func (d *dispatcher) steps(repo string, c storage.DispatchCallRow) []datalink.DispatchStep {
	step := func(ref dispatch.Ref, through string, certain bool, candidates int) datalink.DispatchStep {
		return datalink.DispatchStep{
			Repo: repo, SourceType: c.SourceType, SourceID: c.SourceID, Language: c.Language, Name: c.Name, Line: c.Line, Caller: c.Caller,
			Target:  datalink.Node{Repo: ref.Repo, ID: ref.ID, Language: c.Language, Name: c.Name},
			Through: through, Certain: certain, Candidates: candidates,
		}
	}
	r := d.resolve(repo, c, true)
	if !r.defined {
		if len(c.NameCandidates) == 1 {
			return []datalink.DispatchStep{step(dispatch.Ref{Repo: repo, ID: c.NameCandidates[0]}, "", true, 1)}
		}
		return nil
	}
	if len(r.Groups) == 0 {
		return nil
	}
	certain, candidates := r.Certain, r.Candidates()
	if ms := r.Groups[0].Methods; certain && len(ms) > 1 && !d.sameReach(ms) {
		certain, candidates = false, len(ms)
	}
	var out []datalink.DispatchStep
	for _, g := range r.Groups {
		for _, m := range g.Methods {
			out = append(out, step(m.Ref, r.through(d), certain, candidates))
		}
	}
	return out
}

// sameReach reports whether every overload touches the same containers in
// the same directions.
func (d *dispatcher) sameReach(ms []dispatch.Method) bool {
	k := fmt.Sprintf("%s %s", ms[0].Repo, ms[0].Scip)
	same, ok := d.agree[k]
	if ok {
		return same
	}
	ids := map[string][]int64{}
	for _, m := range ms {
		ids[m.Repo] = append(ids[m.Repo], m.ID)
	}
	type access struct {
		node storage.DataNode
		dir  string
	}
	reach := map[int64]map[access]bool{}
	for _, m := range ms {
		reach[m.ID] = map[access]bool{}
	}
	for _, h := range d.j.accessOf(ids, "dispatch") {
		reach[h.SymbolID][access{h.Node, h.Direction}] = true
	}
	same = true
	for _, m := range ms[1:] {
		same = same && maps.Equal(reach[m.ID], reach[ms[0].ID])
	}
	d.agree[k] = same
	return same
}

// answers returns datalink.Input.Dispatches for the input's calls on
// declared types: whether dispatch found an implementation at the call's
// site. nil when no call has both a declared type and a name-only fallback.
func (d *dispatcher) answers(in datalink.Input) func(string, storage.OutboundCallRow) bool {
	type site struct {
		repo, typ string
		id        int64
		line      int
		name      string
	}
	at := func(repo string, c storage.OutboundCallRow) site {
		return site{repo, c.SourceType, c.SourceID, c.Line, c.Name}
	}
	fallback, repos, names := map[site]bool{}, map[string]bool{}, map[string][]string{}
	for repo, m := range in.Members {
		for _, c := range m.Outbound {
			if c.Mode == "member" {
				fallback[at(repo, c)] = true
			}
		}
	}
	for repo, m := range in.Members {
		for _, c := range m.Outbound {
			if c.Declared && fallback[at(repo, c)] {
				repos[repo] = true
				names[c.Language] = append(names[c.Language], c.Name)
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	for lang, ns := range names {
		slices.Sort(ns)
		names[lang] = slices.Compact(ns)
	}
	calls := d.callsNamed(names, slices.Sorted(maps.Keys(repos)))
	d.load()
	d.fetch(names)
	found := map[site]bool{}
	for i, m := range d.j.ready {
		for _, c := range calls[i] {
			if len(d.resolve(m.slug, c, true).Groups) > 0 {
				found[site{m.slug, c.SourceType, c.SourceID, c.Line, c.Name}] = true
			}
		}
	}
	return func(repo string, c storage.OutboundCallRow) bool { return found[at(repo, c)] }
}

// --- symbol context --------------------------------------------------------

// symbolJoin is one get_symbol_context's view of the other members, asked
// only once the symbol needs them.
type symbolJoin struct {
	w   *Workspace
	ctx context.Context
	m   *member

	opened  bool
	j       *joiner // nil when m cannot be asked
	d       *dispatcher
	skipped []SkippedMember
	reindex []string
}

func (s *symbolJoin) open() bool {
	if !s.opened {
		s.opened = true
		ready, skipped := s.w.linkMembers(s.ctx, resolution{targets: []*member{s.m}, single: true})
		s.skipped = skipped
		if slices.Contains(ready, s.m) {
			s.j = newJoiner(s.ctx, ready)
			s.d = s.w.newDispatcher(s.j)
		}
	}
	return s.j != nil
}

// skippedMembers are the members the answer lacks, once anything was asked.
func (s *symbolJoin) skippedMembers() []SkippedMember {
	out := slices.Clone(s.skipped)
	if s.j != nil {
		out = append(out, s.j.skip.list...)
	}
	return out
}

// reindexNeeded are the members whose facts are missing or old, among those
// asked.
func (s *symbolJoin) reindexNeeded() []string {
	out := slices.Clone(s.reindex)
	if s.d != nil {
		out = append(out, s.d.reindex...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// checkOwn notes the member itself when its facts are missing or old: its
// calls then cannot show that a dispatch is missing.
func (s *symbolJoin) checkOwn() {
	meta, ok, err := s.m.db.DispatchMeta(s.ctx)
	switch {
	case err != nil:
		slog.Warn("get_symbol_context: dispatch facts lookup failed", "member", s.m.slug, "error", err)
	case !ok || meta.Version != storage.DispatchFactsVersion:
		s.reindex = append(s.reindex, s.m.slug)
	}
}

// callWalk is one direction of get_symbol_context's call graph.
type callWalk struct {
	hits []SymbolHit
	over []DispatchOverCap
}

// walkDepth is how many levels of calls get_symbol_context shows.
const walkDepth = 2

// walk lists the target's callers, or callees, up to walkDepth levels:
// stored edges, calls to an interface or abstract method of another project,
// and dispatch between the two (FR-011). A symbol is listed once, at its
// nearest level, a direct hit before a dispatched one. Another member's
// symbols are callees only, and are not walked further (FR-012).
func (s *symbolJoin) walk(target retrieval.SearchResult, callers bool) (callWalk, error) {
	var out callWalk
	relationship := "callee"
	if callers {
		relationship = "caller"
	}
	seen := map[dispatch.Ref]bool{{Repo: s.m.slug, ID: target.SymbolID}: true}
	over := map[string]bool{}
	type item struct {
		id         int64
		lang, name string
	}
	frontier := []item{{target.SymbolID, target.Language, target.SymbolName}}
	for depth := 1; depth <= walkDepth && len(frontier) > 0; depth++ {
		score := retrieval.ScoreForDepth(depth)
		var next []item
		level := map[dispatch.Ref]int{} // this level's dispatched hits, by index in out.hits
		add := func(repo string, r retrieval.SearchResult, via *DispatchHit) {
			ref := dispatch.Ref{Repo: repo, ID: r.SymbolID}
			hit := toSymbolHit(repo, r)
			hit.Dispatch = via
			if i, ok := level[ref]; ok && via != nil && hit.ConfidenceClass == "inferred" && out.hits[i].ConfidenceClass != "inferred" {
				out.hits[i] = hit // reached by a certain dispatch too
			}
			if seen[ref] {
				return
			}
			seen[ref] = true
			if via != nil {
				level[ref] = len(out.hits)
			}
			out.hits = append(out.hits, hit)
			if repo == s.m.slug {
				next = append(next, item{r.SymbolID, r.Language, r.SymbolName})
			}
		}

		ids := make([]int64, 0, len(frontier))
		names := map[string][]string{}
		for _, f := range frontier {
			ids = append(ids, f.id)
			if f.lang == "csharp" || f.lang == "python" {
				names[f.lang] = append(names[f.lang], f.name)
			}
		}
		near, err := s.m.db.CallNeighbors(s.ctx, ids, callers)
		if err != nil {
			return out, err
		}
		for _, id := range ids {
			for _, e := range near[id] {
				add(s.m.slug, retrieval.EdgeHit(e, score, relationship), nil)
			}
		}
		if len(names) == 0 {
			frontier = next
			continue
		}

		var calls []storage.DispatchCallRow
		if callers {
			for _, lang := range slices.Sorted(maps.Keys(names)) {
				rows, err := s.m.db.DispatchCallsByNames(s.ctx, lang, names[lang])
				if err != nil {
					return out, err
				}
				calls = append(calls, rows...)
			}
			calls = slices.DeleteFunc(calls, func(c storage.DispatchCallRow) bool { return c.SourceType != "symbol" })
		} else if calls, err = s.m.db.DispatchCallsBySources(s.ctx, ids); err != nil {
			return out, err
		}
		if len(calls) == 0 || !s.open() {
			frontier = next
			continue
		}
		s.d.load()
		s.d.fetch(callNames(calls))
		resolved := make([]resolvedCall, len(calls))
		for i, c := range calls {
			resolved[i] = s.d.resolve(s.m.slug, c, false)
		}
		if callers {
			s.callersOf(calls, resolved, ids, score, over, &out, add)
		} else if err := s.calleesOf(calls, resolved, score, over, &out, add); err != nil {
			return out, err
		}
		frontier = next
	}
	return out, nil
}

type addHit func(repo string, r retrieval.SearchResult, via *DispatchHit)

func classOf(certain bool) string {
	if certain {
		return "inferred"
	}
	return "ambiguous"
}

// nameClass is the class of a hit that rests on a name match alone: today's
// when no member defines the receiver's type (FR-005), and never inferred
// when one does (FR-004).
func (r resolvedCall) nameClass(c storage.DispatchCallRow) string {
	return classOf(!r.defined && len(c.NameCandidates) == 1)
}

// callersOf adds the callers among the calls: first those that call an
// asked method itself, then those that reach it through dispatch.
func (s *symbolJoin) callersOf(calls []storage.DispatchCallRow, resolved []resolvedCall, asked []int64, score float64,
	over map[string]bool, out *callWalk, add addHit) {
	caller := func(c storage.DispatchCallRow, class string) retrieval.SearchResult {
		return definitionHit(c.Caller, c.Language, "", c.LineEnd, score, "caller", class)
	}
	for i, c := range calls {
		r := resolved[i]
		for _, id := range asked {
			switch {
			case r.calls(dispatch.Ref{Repo: s.m.slug, ID: id}):
				add(s.m.slug, caller(c, classOf(r.one)), nil)
			case len(r.Abstract) == 0 && slices.Contains(c.NameCandidates, id):
				add(s.m.slug, caller(c, r.nameClass(c)), nil)
			}
		}
	}
	for i, c := range calls {
		r := resolved[i]
		for _, id := range asked {
			if !r.Runs(dispatch.Ref{Repo: s.m.slug, ID: id}) {
				continue
			}
			if via, ok := s.via(r, over, out); ok {
				add(s.m.slug, caller(c, classOf(r.Certain)), via)
			}
		}
	}
}

// calleesOf adds what the calls name, then what they can run.
func (s *symbolJoin) calleesOf(calls []storage.DispatchCallRow, resolved []resolvedCall, score float64,
	over map[string]bool, out *callWalk, add addHit) error {
	var ids []int64
	for i, c := range calls {
		if len(resolved[i].Abstract) == 0 {
			ids = append(ids, c.NameCandidates...)
		}
	}
	rows, err := s.m.db.MethodsByIDs(s.ctx, ids)
	if err != nil {
		return err
	}
	byID := map[int64]storage.MethodRow{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	callee := func(m storage.MethodRow, class string) retrieval.SearchResult {
		return definitionHit(m.DefinitionRow, m.Language, m.Signature, m.LineEnd, score, "callee", class)
	}
	for i, c := range calls {
		r := resolved[i]
		for _, m := range r.Abstract {
			add(m.Repo, callee(s.d.at[m.Ref], classOf(r.one)), nil)
		}
		if len(r.Abstract) > 0 {
			continue
		}
		for _, id := range c.NameCandidates {
			if m, ok := byID[id]; ok {
				add(s.m.slug, callee(m, r.nameClass(c)), nil)
			}
		}
	}
	for i := range calls {
		r := resolved[i]
		if len(r.Groups) == 0 {
			continue
		}
		via, ok := s.via(r, over, out)
		if !ok {
			continue
		}
		for _, g := range r.Groups {
			for _, m := range g.Methods {
				add(m.Repo, callee(s.d.at[m.Ref], classOf(r.Certain)), via)
			}
		}
	}
	return nil
}

// via describes the call's dispatch. ok is false above the ambiguity cap:
// none is listed, and the abstract method is counted in out.over once.
func (s *symbolJoin) via(r resolvedCall, over map[string]bool, out *callWalk) (*DispatchHit, bool) {
	m := r.Abstract[0]
	hit := DispatchHit{Through: r.through(s.d), ThroughScip: m.Scip, ThroughRepo: m.Repo, Implementations: len(r.Groups)}
	if len(r.Groups) <= s.d.cap {
		return &hit, true
	}
	if k := m.Repo + " " + m.Scip; !over[k] {
		over[k] = true
		out.over = append(out.over, DispatchOverCap(hit))
	}
	return nil, false
}

func definitionHit(d storage.DefinitionRow, lang, signature string, lineEnd int, score float64, relationship, class string) retrieval.SearchResult {
	return retrieval.SearchResult{
		SymbolID: d.ID, SymbolName: d.Name, Kind: d.Kind, PackageName: d.Package, Language: lang, Signature: signature,
		FilePath: d.FilePath, LineStart: d.LineStart, LineEnd: lineEnd, Score: score, Source: "graph", Relationship: relationship,
		Provenance: "syntax", ConfidenceClass: class, ScipSymbol: d.Scip,
	}
}

// joinOverCap merges the two directions' lists, one entry per method.
func joinOverCap(a, b []DispatchOverCap) []DispatchOverCap {
	out := slices.Clone(a)
	for _, o := range b {
		if !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	slices.SortStableFunc(out, func(x, y DispatchOverCap) int {
		return cmp.Or(cmp.Compare(x.ThroughRepo, y.ThroughRepo), cmp.Compare(x.ThroughScip, y.ThroughScip))
	})
	return out
}

// reindexNote is the text line for members without current dispatch facts.
func reindexNote(repos []string) string {
	if len(repos) == 0 {
		return ""
	}
	return fmt.Sprintf("\nRe-index needed for certain dispatch: %s\n", strings.Join(repos, ", "))
}

// defaultAmbiguityCap is the cap of a workspace built without a config.
const defaultAmbiguityCap = config.DefaultAmbiguityCap
