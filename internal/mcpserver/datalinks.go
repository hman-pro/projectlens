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
	var skip skipList
	bySlug := map[string]*member{}
	for _, m := range ready {
		bySlug[m.slug] = m
	}
	// asked fans fn out over the ready members named (all when names is
	// nil), recording failures as skipped; outcomes are in slug order.
	asked := func(names []string, fn func(context.Context, *member) error) {
		ms := ready
		if names != nil {
			ms = nil
			for _, n := range names {
				if m := bySlug[n]; m != nil {
					ms = append(ms, m)
				}
			}
		}
		for _, o := range fanOutAll(ctx, ms, func(ctx context.Context, m *member) (struct{}, error) { return struct{}{}, fn(ctx, m) }) {
			if o.reason != "" {
				skip.add(o.repo, o.reason)
			}
		}
	}

	// Re-exports first: their renames add names to fetch.
	rx := make([][]storage.PythonReexport, len(ready))
	index := map[string]int{}
	for i, m := range ready {
		index[m.slug] = i
	}
	asked(nil, func(ctx context.Context, m *member) error {
		r, err := m.db.PythonReexports(ctx)
		rx[index[m.slug]] = r
		return err
	})
	in := datalink.Input{Helpers: helpers, Members: map[string]datalink.Member{}}
	for i, m := range ready {
		if !skip.seen[m.slug] {
			in.Reexports = append(in.Reexports, rx[i]...)
		}
	}
	names := datalink.Names(helpers, in.Reexports)

	facts := make([]datalink.Member, len(ready))
	asked(nil, func(ctx context.Context, m *member) error {
		f, err := m.linkFacts(ctx, names, consumers[m.slug])
		facts[index[m.slug]] = f
		return err
	})
	for i, m := range ready {
		if !skip.seen[m.slug] {
			in.Members[m.slug] = facts[i]
		}
	}

	// FR-005: overloads compare every container they reach, not only this one.
	if over := datalink.Match(in).Overloaded; len(over) > 0 {
		reach := make([][]datalink.Helper, len(ready))
		asked(slices.Sorted(maps.Keys(over)), func(ctx context.Context, m *member) error {
			for _, id := range over[m.slug] {
				ls, err := m.db.DataAccessBySource(ctx, id)
				if err != nil {
					return fmt.Errorf("get_data_context: overload access: %w", err)
				}
				reach[index[m.slug]] = append(reach[index[m.slug]], datalink.Helpers(m.slug, ls)...)
			}
			return nil
		})
		for i, m := range ready {
			if !skip.seen[m.slug] {
				in.Reach = append(in.Reach, reach[i]...)
			}
		}
	}

	res := datalink.Link(in)
	linked, err := datalink.Callers(res.Lines, func(ids map[string][]int64) (map[string][]storage.CallEdgeRow, error) {
		rows := make([][]storage.CallEdgeRow, len(ready))
		asked(slices.Sorted(maps.Keys(ids)), func(ctx context.Context, m *member) error {
			r, err := m.db.CallersOf(ctx, ids[m.slug])
			rows[index[m.slug]] = r
			return err
		})
		out := map[string][]storage.CallEdgeRow{}
		for i, m := range ready {
			if len(ids[m.slug]) > 0 && !skip.seen[m.slug] {
				out[m.slug] = rows[i]
			}
		}
		return out, nil
	})
	if err != nil {
		return dataLinks{}, skip.list, fmt.Errorf("get_data_context: %w", err)
	}
	return dataLinks{lines: linked, unresolved: res.Unresolved}, skip.list, nil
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
