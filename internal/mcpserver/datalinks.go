package mcpserver

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/hman-pro/projectlens/internal/datalink"
	"github.com/hman-pro/projectlens/internal/storage"
)

// get_data_context's join across projects (spec 004, research R5): the
// answer's helper lines, every member's re-exports, definitions and defined
// packages, the consumers' outbound calls and callers, joined by
// internal/datalink. Each step is one bounded fan-out; a member that cannot
// be asked contributes nothing (its calls are never guessed) and is
// reported as skipped.

// linkMembers returns the workspace's members the join may ask, in slug
// order, and the skipped ones. The call's single target (repo or home)
// is asked even without a completed code run, as fanOutFor does; every
// other member needs one.
func (w *Workspace) linkMembers(ctx context.Context, res resolution) ([]*member, []SkippedMember) {
	everyone := make([]*member, 0, len(w.order))
	for _, slug := range w.order {
		everyone = append(everyone, w.members[slug])
	}
	outs := fanOutEligible(ctx, everyone,
		func(ctx context.Context, m *member) string {
			return m.eligibility(ctx, !(res.single && m == res.targets[0]))
		},
		func(context.Context, *member) (struct{}, error) { return struct{}{}, nil })
	var ready []*member
	var skipped []SkippedMember
	for _, o := range outs {
		if o.reason != "" {
			skipped = append(skipped, SkippedMember{Repo: o.repo, Reason: o.reason})
			continue
		}
		ready = append(ready, o.m)
	}
	return ready, skipped
}

// linkScopeLines returns each member's access lines into the given groups:
// the lines whose helpers may pass across.
func linkScopeLines(members []memberDataAccess, groups []DataCandidate) map[string][]storage.DataAccessLine {
	want := map[DataCandidate]bool{}
	for _, g := range groups {
		want[g] = true
	}
	out := map[string][]storage.DataAccessLine{}
	for _, m := range members {
		nodeGroup := map[int64]DataCandidate{}
		for _, n := range m.nodes {
			nodeGroup[n.row.ID] = groupOf(m.repo, n)
		}
		for _, l := range m.lines {
			if g, ok := nodeGroup[l.NodeID]; ok && want[g] {
				out[m.repo] = append(out[m.repo], l)
			}
		}
	}
	return out
}

// skipList collects skipped members once each.
type skipList struct {
	seen map[string]bool
	list []SkippedMember
}

func (s *skipList) add(repo, reason string) {
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	if !s.seen[repo] {
		s.seen[repo] = true
		s.list = append(s.list, SkippedMember{Repo: repo, Reason: reason})
	}
}

// joiner is one join's fan-out state: the ready members, their slug index
// and the members that failed a step (skipped once each). Its steps are the
// shared fan-outs of get_data_context (joinDataLinks) and get_symbol_context
// (symbolJoin), so neither writes its own.
type joiner struct {
	ctx    context.Context
	ready  []*member
	bySlug map[string]*member
	index  map[string]int
	skip   skipList
}

func newJoiner(ctx context.Context, ready []*member) *joiner {
	j := &joiner{ctx: ctx, ready: ready, bySlug: map[string]*member{}, index: map[string]int{}}
	for i, m := range ready {
		j.bySlug[m.slug] = m
		j.index[m.slug] = i
	}
	return j
}

// asked fans fn out over the ready members named (all when names is nil),
// recording failures as skipped.
func (j *joiner) asked(names []string, fn func(context.Context, *member) error) {
	ms := j.ready
	if names != nil {
		ms = nil
		for _, n := range names {
			if m := j.bySlug[n]; m != nil {
				ms = append(ms, m)
			}
		}
	}
	for _, o := range fanOutAll(j.ctx, ms, func(ctx context.Context, m *member) (struct{}, error) { return struct{}{}, fn(ctx, m) }) {
		if o.reason != "" {
			j.skip.add(o.repo, o.reason)
		}
	}
}

// ok reports whether the member has not been skipped.
func (j *joiner) ok(m *member) bool { return !j.skip.seen[m.slug] }

// reexports reads every ready member's Python re-exports.
func (j *joiner) reexports() []storage.PythonReexport {
	rx := make([][]storage.PythonReexport, len(j.ready))
	j.asked(nil, func(ctx context.Context, m *member) error {
		r, err := m.db.PythonReexports(ctx)
		rx[j.index[m.slug]] = r
		return err
	})
	var out []storage.PythonReexport
	for i, m := range j.ready {
		if j.ok(m) {
			out = append(out, rx[i]...)
		}
	}
	return out
}

// facts reads each ready member's side of the join for the names into
// in.Members (outbound calls for consumers only).
func (j *joiner) facts(in *datalink.Input, names map[string][]string, consumers map[string]bool) {
	facts := make([]datalink.Member, len(j.ready))
	j.asked(nil, func(ctx context.Context, m *member) error {
		f, err := m.linkFacts(ctx, names, consumers[m.slug])
		facts[j.index[m.slug]] = f
		return err
	})
	if in.Members == nil {
		in.Members = map[string]datalink.Member{}
	}
	for i, m := range j.ready {
		if j.ok(m) {
			in.Members[m.slug] = facts[i]
		}
	}
}

// pinFacts adds to in.Members the definitions of the types that the
// consumers' qualified calls with a member-mode fallback name
// (datalink.PinNames), so Link can tell a module or type a member defines
// from an object it binds. One more fan-out, only when such a call exists.
func (j *joiner) pinFacts(in *datalink.Input, tool string) {
	var calls []storage.OutboundCallRow
	for _, m := range j.ready {
		calls = append(calls, in.Members[m.slug].Outbound...)
	}
	names := datalink.PinNames(calls, in.Reexports)
	if len(names) == 0 {
		return
	}
	defs := make([]map[string][]storage.DefinitionRow, len(j.ready))
	j.asked(nil, func(ctx context.Context, m *member) error {
		got := map[string][]storage.DefinitionRow{}
		for _, lang := range slices.Sorted(maps.Keys(names)) {
			d, err := m.db.DefinitionsByNames(ctx, lang, names[lang])
			if err != nil {
				return fmt.Errorf("%s: type definitions: %w", tool, err)
			}
			got[lang] = d
		}
		defs[j.index[m.slug]] = got
		return nil
	})
	for i, m := range j.ready {
		f, ok := in.Members[m.slug]
		if !ok || !j.ok(m) {
			delete(in.Members, m.slug) // skipped now: it contributes nothing
			continue
		}
		if f.Definitions == nil {
			f.Definitions = map[string][]storage.DefinitionRow{}
		}
		for lang, d := range defs[i] {
			f.Definitions[lang] = append(f.Definitions[lang], d...)
		}
		in.Members[m.slug] = f
	}
}

// accessOf reads the data-access lines of the given symbols (repo -> ids)
// as helpers.
func (j *joiner) accessOf(ids map[string][]int64, what string) []datalink.Helper {
	got := make([][]datalink.Helper, len(j.ready))
	j.asked(slices.Sorted(maps.Keys(ids)), func(ctx context.Context, m *member) error {
		for _, id := range ids[m.slug] {
			ls, err := m.db.DataAccessBySource(ctx, id)
			if err != nil {
				return fmt.Errorf("%s: access of a matched definition: %w", what, err)
			}
			got[j.index[m.slug]] = append(got[j.index[m.slug]], datalink.Helpers(m.slug, ls)...)
		}
		return nil
	})
	var out []datalink.Helper
	for i, m := range j.ready {
		if j.ok(m) {
			out = append(out, got[i]...)
		}
	}
	return out
}

// joinDataLinks runs the join (research R5 steps 2–6) for the helper lines
// (repo -> lines into the answer's container). ready are the members it may
// ask (linkMembers); consumers names those whose outbound calls are linked
// (the call's scope). Definitions, packages and re-exports come from every
// ready member, so a name another member also defines is never linked on a
// guess.
func (w *Workspace) joinDataLinks(ctx context.Context, ready []*member, consumers map[string]bool, lines map[string][]storage.DataAccessLine) (dataLinks, []SkippedMember, error) {
	helpers := helpersOf(lines)
	if len(helpers) == 0 {
		return dataLinks{}, nil, nil
	}
	j := newJoiner(ctx, ready)
	links, err := w.link(j, helpers, j.reexports(), consumers, "get_data_context")
	return links, j.skip.list, err
}

// helpersOf returns the lines that may pass across (datalink.Helpers), in
// repo order.
func helpersOf(lines map[string][]storage.DataAccessLine) []datalink.Helper {
	var helpers []datalink.Helper
	for _, repo := range slices.Sorted(maps.Keys(lines)) {
		helpers = append(helpers, datalink.Helpers(repo, lines[repo])...)
	}
	return helpers
}

// link joins outbound calls to the helpers (rx are every ready member's
// re-exports) and walks the callers, through interfaces too (spec 012). The
// walk may pass through members outside the call's scope, so every ready
// member takes part and only the consumers' lines and calls are kept.
func (w *Workspace) link(j *joiner, helpers []datalink.Helper, rx []storage.PythonReexport, consumers map[string]bool, tool string) (dataLinks, error) {
	all := map[string]bool{}
	for _, m := range j.ready {
		all[m.slug] = true
	}
	// Re-exports first: their renames add names to fetch.
	in := datalink.Input{Helpers: helpers, Reexports: rx}
	j.facts(&in, datalink.Names(helpers, in.Reexports), all)
	j.pinFacts(&in, tool)
	d := w.newDispatcher(j)
	d.load()
	in.Dispatches = d.answers(in)

	// FR-005: overloads compare every container they reach, not only those
	// in scope.
	if over := datalink.Match(in).Overloaded; len(over) > 0 {
		in.Reach = j.accessOf(over, tool)
	}

	res := datalink.Link(in)
	linked, open, err := datalink.Callers(res.Lines, helpers, j.edges((*storage.DB).CallersOf), d.stepsInto)
	if err != nil {
		return dataLinks{}, fmt.Errorf("%s: %w", tool, err)
	}
	out := dataLinks{reindex: d.reindex}
	for _, l := range linked {
		if consumers[l.Repo] {
			out.lines = append(out.lines, l)
		}
	}
	for _, u := range datalink.JoinUnresolved(res.Unresolved, open) {
		if consumers[u.Repo] {
			out.unresolved = append(out.unresolved, u)
		}
	}
	return out, nil
}

// edges fans one of storage's call-edge reads out over the members asked.
func (j *joiner) edges(read func(*storage.DB, context.Context, []int64) ([]storage.CallEdgeRow, error)) datalink.FetchFunc {
	return func(ids map[string][]int64) (map[string][]storage.CallEdgeRow, error) {
		rows := make([][]storage.CallEdgeRow, len(j.ready))
		j.asked(slices.Sorted(maps.Keys(ids)), func(ctx context.Context, m *member) error {
			r, err := read(m.db, ctx, ids[m.slug])
			rows[j.index[m.slug]] = r
			return err
		})
		out := map[string][]storage.CallEdgeRow{}
		for i, m := range j.ready {
			if len(ids[m.slug]) > 0 && j.ok(m) {
				out[m.slug] = rows[i]
			}
		}
		return out, nil
	}
}

// unmatched counts the consumers' qualified calls that match no definition
// although some member defines the module or type they name (research R7):
// every qualified call, whatever its name, linked against the definitions
// of its name and its targets' type names in every ready member. The
// member-mode rows at declared sites are passed too, so a declared row with a
// fallback is not counted; member-mode rows themselves are never counted
// (datalink.Link).
func (j *joiner) unmatched(rx []storage.PythonReexport, consumers map[string]bool) int {
	if len(consumers) == 0 {
		return 0
	}
	calls := make([][]storage.OutboundCallRow, len(j.ready))
	j.asked(slices.Sorted(maps.Keys(consumers)), func(ctx context.Context, m *member) error {
		for _, lang := range []string{"csharp", "python"} { // the languages datalink links
			rows, err := m.db.QualifiedOutboundCalls(ctx, lang)
			if err != nil {
				return fmt.Errorf("list_data_containers: %w", err)
			}
			calls[j.index[m.slug]] = append(calls[j.index[m.slug]], rows...)
		}
		return nil
	})
	var all []storage.OutboundCallRow
	for i, m := range j.ready {
		if consumers[m.slug] && j.ok(m) {
			all = append(all, calls[i]...)
		}
	}
	if len(all) == 0 {
		return 0
	}
	in := datalink.Input{Reexports: rx}
	j.facts(&in, datalink.CallNames(all, rx), nil)
	for i, m := range j.ready {
		if consumers[m.slug] && j.ok(m) {
			f := in.Members[m.slug]
			f.Outbound = calls[i]
			in.Members[m.slug] = f
		}
	}
	return datalink.Link(in).Unmatched
}

// links is get_symbol_context's forward join (research R8): the symbol's
// callees (inferred calls inside a member and certain dispatches, spec 012,
// up to 3 levels), their outbound calls, linked to the helpers in every
// ready member (the symbol's own included: two projects of one repository
// link as two members do, FR-013), and the own lines of the implementations
// reached, all lifted to the symbol with the hops added. The other members
// are checked only once the symbol has outbound or dispatched calls;
// anything that cannot be asked is skipped and reported, never guessed.
func (s *symbolJoin) links(symbolID int64, startLine int) ([]datalink.Linked, error) {
	const tool = "get_symbol_context"
	m, ctx := s.m, s.ctx
	if m.eligibility(ctx, false) != "" {
		return nil, nil
	}
	// Inside the member first; other members only through a dispatch.
	fetch := func(ids map[string][]int64) (map[string][]storage.CallEdgeRow, error) {
		if s.j != nil {
			return s.j.edges((*storage.DB).CalleesOf)(ids)
		}
		rows, err := m.db.CalleesOf(ctx, ids[m.slug])
		return map[string][]storage.CallEdgeRow{m.slug: rows}, err
	}
	reached, err := datalink.Forward(m.slug, symbolID, startLine, fetch, func(nodes []datalink.Node) ([]datalink.DispatchStep, error) {
		if s.w.noData {
			return nil, nil
		}
		if s.j == nil { // every node is still this member's
			ids := make([]int64, 0, len(nodes))
			for _, n := range nodes {
				ids = append(ids, n.ID)
			}
			calls, err := m.db.DispatchCallsBySources(ctx, ids)
			if err != nil || len(calls) == 0 || !s.open() {
				return nil, err
			}
		}
		return s.d.stepsFrom(nodes)
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", tool, err)
	}
	ids, own := map[string][]int64{}, map[string][]int64{}
	for _, r := range reached {
		ids[r.Repo] = append(ids[r.Repo], r.ID)
		if r.Dispatched {
			own[r.Repo] = append(own[r.Repo], r.ID)
		}
	}
	outbound := map[string][]storage.OutboundCallRow{}
	if s.j == nil {
		rows, err := m.db.OutboundCallsBySources(ctx, ids[m.slug])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", tool, err)
		}
		if len(rows) == 0 || !s.open() {
			return nil, nil // nothing to link: no members to report either
		}
		outbound[m.slug] = rows
	} else {
		got := make([][]storage.OutboundCallRow, len(s.j.ready))
		s.j.asked(slices.Sorted(maps.Keys(ids)), func(ctx context.Context, m *member) error {
			rows, err := m.db.OutboundCallsBySources(ctx, ids[m.slug])
			got[s.j.index[m.slug]] = rows
			return err
		})
		for i, m := range s.j.ready {
			if len(got[i]) > 0 && s.j.ok(m) {
				outbound[m.slug] = got[i]
			}
		}
	}
	j := s.j
	var lines []datalink.Linked
	if len(own) > 0 {
		lines = datalink.OwnLines(j.accessOf(own, tool))
	}
	if len(outbound) > 0 {
		byLang := map[string][]string{}
		for _, repo := range slices.Sorted(maps.Keys(outbound)) {
			for _, o := range outbound[repo] {
				byLang[o.Language] = append(byLang[o.Language], o.Name)
			}
		}
		in := datalink.Input{Reexports: j.reexports()}
		j.facts(&in, datalink.ExpandNames(byLang, in.Reexports), nil)
		if !j.ok(m) {
			return nil, nil
		}
		for repo, rows := range outbound {
			if f, ok := in.Members[repo]; ok {
				f.Outbound = rows
				in.Members[repo] = f
			}
		}
		j.pinFacts(&in, tool)
		in.Dispatches = s.d.answers(in)

		// Every container is in scope: the helpers are all the lines of the
		// definitions the calls land on, and overloads compare those same
		// lines.
		match := datalink.Match(in)
		in.Helpers = j.accessOf(match.All, tool)
		for _, h := range in.Helpers {
			if slices.Contains(match.Overloaded[h.Repo], h.SymbolID) {
				in.Reach = append(in.Reach, h)
			}
		}
		lines = append(lines, datalink.Link(in).Lines...)
	}
	return datalink.Attribute(m.slug, symbolID, reached, lines), nil
}

// linkFacts reads this member's side of the join for the names (language
// -> names): its definitions and defined packages, and, for a consumer,
// its outbound calls by those names.
func (m *member) linkFacts(ctx context.Context, names map[string][]string, consumer bool) (datalink.Member, error) {
	f := datalink.Member{Definitions: map[string][]storage.DefinitionRow{}, Packages: map[string][]string{}}
	for _, lang := range slices.Sorted(maps.Keys(names)) {
		defs, err := m.db.DefinitionsByNames(ctx, lang, names[lang])
		if err != nil {
			return f, fmt.Errorf("data links: %w", err)
		}
		f.Definitions[lang] = defs
		if f.Packages[lang], err = m.db.DefinedPackages(ctx, lang); err != nil {
			return f, fmt.Errorf("data links: %w", err)
		}
		if consumer {
			calls, err := m.db.OutboundCallsByNames(ctx, lang, names[lang])
			if err != nil {
				return f, fmt.Errorf("data links: %w", err)
			}
			f.Outbound = append(f.Outbound, calls...)
		}
	}
	return f, nil
}

// listDataLinks is list_data_containers' join (spec 004 US3, research R5
// and R7): the helpers are every member's lines into the containers in
// scope (a member outside the call's scope included, so a repo-limited
// overview still counts the repo's consumers of a library outside it), the
// consumers the members that answered. Lines into a catalog member with no
// value pass nothing on: they are listed nowhere. The unresolved calls are
// those several helpers match, each call once however many containers its
// candidates reach, plus, when no kind or database filter is set, the
// qualified calls that match no definition: such a call reaches no
// container, so a filtered overview, which counts only calls reaching a
// container it lists, never counts it.
func (w *Workspace) listDataLinks(ctx context.Context, res resolution, kind, database string, values catalogValues, answers []memberContainers) (listLinks, []SkippedMember, error) {
	if len(answers) == 0 {
		return listLinks{}, nil, nil
	}
	ready, skipped := w.linkMembers(ctx, res)
	consumers := map[string]bool{}
	for _, a := range answers {
		consumers[a.repo] = true
	}
	var others []*member
	for _, m := range ready {
		if !consumers[m.slug] && !slices.Contains(res.targets, m) {
			others = append(others, m)
		}
	}
	var out listLinks
	for _, o := range fanOutAll(ctx, others, func(ctx context.Context, m *member) (memberContainers, error) {
		return m.listData(ctx, kind, database)
	}) {
		if o.reason != "" {
			skipped = append(skipped, SkippedMember{Repo: o.repo, Reason: o.reason})
			continue
		}
		out.others = append(out.others, o.val)
	}
	lines := map[string][]storage.DataAccessLine{}
	for _, m := range append(append([]memberContainers{}, answers...), out.others...) {
		keys, _ := containerKeysOf(m, values)
		for _, l := range m.lines {
			if len(keys[l.NodeID]) > 0 {
				lines[m.repo] = append(lines[m.repo], l)
			}
		}
	}

	j := newJoiner(ctx, ready)
	rx := j.reexports()
	var links dataLinks
	if helpers := helpersOf(lines); len(helpers) > 0 {
		var err error
		if links, err = w.link(j, helpers, rx, consumers, "list_data_containers"); err != nil {
			return listLinks{}, append(skipped, j.skip.list...), err
		}
	}
	out.lines = links.lines
	out.unresolvedCalls = len(links.unresolved)
	out.reindex = links.reindex
	if kind == "" && database == "" {
		out.unresolvedCalls += j.unmatched(rx, consumers)
	}
	return out, append(skipped, j.skip.list...), nil
}
