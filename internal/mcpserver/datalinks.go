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
// (symbolLinks), so neither writes its own.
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
func joinDataLinks(ctx context.Context, ready []*member, consumers map[string]bool, lines map[string][]storage.DataAccessLine) (dataLinks, []SkippedMember, error) {
	var helpers []datalink.Helper
	for _, repo := range slices.Sorted(maps.Keys(lines)) {
		helpers = append(helpers, datalink.Helpers(repo, lines[repo])...)
	}
	if len(helpers) == 0 {
		return dataLinks{}, nil, nil
	}
	j := newJoiner(ctx, ready)

	// Re-exports first: their renames add names to fetch.
	in := datalink.Input{Helpers: helpers, Reexports: j.reexports()}
	j.facts(&in, datalink.Names(helpers, in.Reexports), consumers)

	// FR-005: overloads compare every container they reach, not only this one.
	if over := datalink.Match(in).Overloaded; len(over) > 0 {
		in.Reach = j.accessOf(over, "get_data_context")
	}

	res := datalink.Link(in)
	linked, err := datalink.Callers(res.Lines, func(ids map[string][]int64) (map[string][]storage.CallEdgeRow, error) {
		rows := make([][]storage.CallEdgeRow, len(ready))
		j.asked(slices.Sorted(maps.Keys(ids)), func(ctx context.Context, m *member) error {
			r, err := m.db.CallersOf(ctx, ids[m.slug])
			rows[j.index[m.slug]] = r
			return err
		})
		out := map[string][]storage.CallEdgeRow{}
		for i, m := range ready {
			if len(ids[m.slug]) > 0 && j.ok(m) {
				out[m.slug] = rows[i]
			}
		}
		return out, nil
	})
	if err != nil {
		return dataLinks{}, j.skip.list, fmt.Errorf("get_data_context: %w", err)
	}
	return dataLinks{lines: linked, unresolved: res.Unresolved}, j.skip.list, nil
}

// symbolLinks is get_symbol_context's forward join (research R8): the
// symbol's callees (inferred calls inside its member, up to 2 levels), their
// outbound calls, linked to the helpers in every ready member, lifted to the
// symbol with the hops added. Only a Python or C# consumer with other
// members to link to is walked; anything that cannot be asked is skipped
// and reported, never guessed.
func (w *Workspace) symbolLinks(ctx context.Context, m *member, symbolID int64, startLine int) ([]datalink.Linked, []SkippedMember, error) {
	if len(w.members) < 2 {
		return nil, nil, nil
	}
	ready, skipped := w.linkMembers(ctx, resolution{targets: []*member{m}, single: true})
	if !slices.Contains(ready, m) {
		return nil, nil, nil
	}
	reached, err := datalink.Forward(m.slug, symbolID, startLine, func(ids map[string][]int64) (map[string][]storage.CallEdgeRow, error) {
		rows, err := m.db.CalleesOf(ctx, ids[m.slug])
		return map[string][]storage.CallEdgeRow{m.slug: rows}, err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("get_symbol_context: %w", err)
	}
	ids := make([]int64, 0, len(reached))
	for _, r := range reached {
		ids = append(ids, r.ID)
	}
	outbound, err := m.db.OutboundCallsBySources(ctx, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("get_symbol_context: %w", err)
	}
	if len(outbound) == 0 {
		return nil, nil, nil // nothing to link: no members to report either
	}
	byLang := map[string][]string{}
	for _, o := range outbound {
		byLang[o.Language] = append(byLang[o.Language], o.Name)
	}

	j := newJoiner(ctx, ready)
	in := datalink.Input{Reexports: j.reexports()}
	j.facts(&in, datalink.ExpandNames(byLang, in.Reexports), nil)
	if !j.ok(m) {
		return nil, append(skipped, j.skip.list...), nil
	}
	mine := in.Members[m.slug]
	mine.Outbound = outbound
	in.Members[m.slug] = mine

	// Every container is in scope: the helpers are all the lines of the
	// definitions the calls land on, and overloads compare those same lines.
	match := datalink.Match(in)
	in.Helpers = j.accessOf(match.All, "get_symbol_context")
	for _, h := range in.Helpers {
		if slices.Contains(match.Overloaded[h.Repo], h.SymbolID) {
			in.Reach = append(in.Reach, h)
		}
	}
	res := datalink.Link(in)
	return datalink.Attribute(m.slug, symbolID, reached, res.Lines), append(skipped, j.skip.list...), nil
}

// linkFacts reads this member's side of the join for the names (language
// -> names): its definitions and defined packages, and, for a consumer,
// its outbound calls by those names.
func (m *member) linkFacts(ctx context.Context, names map[string][]string, consumer bool) (datalink.Member, error) {
	f := datalink.Member{Definitions: map[string][]storage.DefinitionRow{}, Packages: map[string][]string{}}
	for _, lang := range slices.Sorted(maps.Keys(names)) {
		defs, err := m.db.DefinitionsByNames(ctx, lang, names[lang])
		if err != nil {
			return f, fmt.Errorf("get_data_context: %w", err)
		}
		f.Definitions[lang] = defs
		if f.Packages[lang], err = m.db.DefinedPackages(ctx, lang); err != nil {
			return f, fmt.Errorf("get_data_context: %w", err)
		}
		if consumer {
			calls, err := m.db.OutboundCallsByNames(ctx, lang, names[lang])
			if err != nil {
				return f, fmt.Errorf("get_data_context: %w", err)
			}
			f.Outbound = append(f.Outbound, calls...)
		}
	}
	return f, nil
}
