package httpeval

import (
	"context"
	"fmt"
	"sort"

	"github.com/hman-pro/projectlens/internal/storage"
)

// LoadStoredFacts reads every member's stored HTTP facts, the ones the link
// step reads. A member with none, or with a facts version other than
// FactsVersion, fails the run with an error naming it (spec 011 R12).
func LoadStoredFacts(ctx context.Context, members []MemberSource) (map[string]MemberFacts, error) {
	out := make(map[string]MemberFacts, len(members))
	for _, m := range members {
		rows, ok, err := m.DB.LoadHTTPFacts(ctx)
		if err != nil {
			return nil, fmt.Errorf("eval-http: member %s: %w", m.Slug, err)
		}
		f, err := checkedFacts(m.Slug, rows, ok)
		if err != nil {
			return nil, err
		}
		out[m.Slug] = f
	}
	return out, nil
}

// checkedFacts converts a member's stored rows after checking they exist and
// were built with the current facts version.
func checkedFacts(member string, rows storage.HTTPFacts, ok bool) (MemberFacts, error) {
	switch {
	case !ok:
		return MemberFacts{}, fmt.Errorf("eval-http: member %s has no stored HTTP facts: re-index it, or pass --reextract", member)
	case rows.Meta.ExtractorVersion != FactsVersion():
		return MemberFacts{}, fmt.Errorf("eval-http: member %s has HTTP facts version %s, want %s: re-index it, or pass --reextract",
			member, rows.Meta.ExtractorVersion, FactsVersion())
	}
	f, err := FactsFromRows(member, rows)
	if err != nil {
		return MemberFacts{}, fmt.Errorf("eval-http: member %s: %w", member, err)
	}
	return f, nil
}

// extractStored is extractAll over stored facts: each member's expanded
// endpoints (spans from the checkout text), its stored callers and its stored
// config, which replaces the corpus's own on the returned corpus copy.
func extractStored(c *Corpus, facts map[string]MemberFacts) (*Corpus, []Endpoint, map[string]Span, map[string]Endpoint, []Caller) {
	members := make([]string, 0, len(facts))
	for m := range facts {
		members = append(members, m)
	}
	sort.Strings(members)
	cc := *c
	cc.Config = nil
	cc.Stats.ConfigDropped = 0
	var eps []Endpoint
	var callers []Caller
	spans := map[string]Span{}
	first := map[string]Endpoint{}
	for _, m := range members {
		f := facts[m]
		cc.Config = append(cc.Config, f.Config...)
		cc.Stats.ConfigDropped += f.Metrics.ConfigDropped
		callers = append(callers, f.Calls...)
		for _, e := range ExpandEndpoints(m, f.Endpoints) {
			eps = append(eps, e)
			if file, ok := c.file(e.Member, e.File); ok {
				spans[e.ID()] = spanOf(file, e.Line)
			} else { // the checkout file changed or is gone: the indexed line is all we know
				spans[e.ID()] = Span{File: e.File, Start: e.Line, End: e.Line}
			}
			if _, seen := first[e.ID()]; !seen {
				first[e.ID()] = e
			}
		}
	}
	return &cc, eps, spans, first, callers
}

// aliasCases moves each case whose expected endpoint is a later line of a
// stored fold group (several records, one identity) to the group's stored
// representative, the only line stored mode knows. Identities come from the
// text extraction of the corpus files, as the indexer folds them. It returns
// the cases and how many were moved.
func aliasCases(c *Corpus, cf CaseFile, first map[string]Endpoint) (CaseFile, int) {
	repOf := map[string]string{} // identity to the stored representative's id
	for id, e := range first {
		repOf[EndpointIdentity(e.Member, EndpointKey(e))] = id
	}
	var raw []Endpoint
	for _, f := range c.Files {
		raw = append(raw, ExtractEndpoints(f)...)
	}
	alias := map[string]string{}
	for _, e := range composePrefixes(c.Files, raw) {
		id := e.ID()
		if _, stored := first[id]; stored {
			continue
		}
		if rep, ok := repOf[EndpointIdentity(e.Member, EndpointKey(e))]; ok {
			alias[id] = rep
		}
	}
	out := cf
	out.Cases = append([]Case(nil), cf.Cases...)
	n := 0
	for i, cs := range out.Cases {
		if rep, ok := alias[cs.Expect]; ok && cs.Expect != NoneChoice {
			out.Cases[i].Expect = rep
			n++
		}
	}
	return out, n
}

// anyValueSets reports whether any call was extracted with value sets. Over
// every member, so one member with value sets makes the report say true.
func anyValueSets(calls []Caller) bool {
	for _, c := range calls {
		if c.Res != nil && c.Res.ValueSets {
			return true
		}
	}
	return false
}

// storedRedaction sums the redaction counts the members' facts were built with.
func storedRedaction(facts map[string]MemberFacts) RedactionCounts {
	var r RedactionCounts
	for _, f := range facts {
		r.URLsStripped += f.Metrics.Redaction.URLsStripped
		r.ExcerptRedactions += f.Metrics.Redaction.ExcerptRedactions
	}
	return r
}
