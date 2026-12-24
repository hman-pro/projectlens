package resolve

import "sort"

// Stats counts, for one language and project, the call references that have
// a source symbol, each in exactly one bucket (spec 005 research R8). They
// are diagnostic only: logged by the indexer, never stored or served
// (FR-010, FR-013). They do not depend on file order (FR-011).
type Stats struct {
	Language string
	Project  string

	// Typed: an edge through the receiver's declared or constructor type.
	Typed int
	// TypedOutside: typed, no edge because a type is outside the project.
	TypedOutside int
	// Kept: typed, today's answer kept (FR-008: a project interface, an
	// all-abstract target, an outside type a project type derives from, or
	// a C# call whose candidates are all extension methods).
	Kept int
	// Dispatch: resolved to an abstract method (or an interface's default
	// body) of the receiver's declared type (spec 012).
	Dispatch int
	// ByName: not typed (untyped receiver, bare call, constructor call), with
	// an edge from the name-based steps.
	ByName int
	// NoEdge: any other call left without an edge: untyped with no candidate
	// or over the ambiguity cap, or typed with the method missing in the
	// project type (or over the cap).
	NoEdge int
}

// statsFor returns the counters of a language and project, creating them: a
// project with symbols is reported even with no call.
func (r *resolver) statsFor(lang, project string) *Stats {
	k := projKey{lang, project}
	s := r.stats[k]
	if s == nil {
		s = &Stats{Language: lang, Project: project}
		r.stats[k] = s
	}
	return s
}

// count puts one call reference into its bucket. edge reports whether the
// reference produced an edge (a candidate set within the ambiguity cap).
func (r *resolver) count(c refCtx, outcome callOutcome, edge bool) {
	s := r.statsFor(c.lang, c.project)
	switch outcome {
	case outTyped:
		if edge {
			s.Typed++
		} else {
			s.NoEdge++ // over the cap
		}
	case outOutside:
		s.TypedOutside++
	case outKept:
		s.Kept++
	case outDispatch:
		if edge {
			s.Dispatch++
		} else {
			s.NoEdge++ // over the cap
		}
	case outMissing:
		s.NoEdge++
	default:
		if edge {
			s.ByName++
		} else {
			s.NoEdge++
		}
	}
}

// statsList returns the counters sorted by language and project.
func (r *resolver) statsList() []Stats {
	out := make([]Stats, 0, len(r.stats))
	for _, s := range r.stats {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Language != out[j].Language {
			return out[i].Language < out[j].Language
		}
		return out[i].Project < out[j].Project
	})
	return out
}
