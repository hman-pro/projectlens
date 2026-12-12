package indexer

import (
	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// valueSource answers the HTTP facts step's value queries from the value
// index of this run's resolution pass (spec 011 research R1). httpeval
// cannot import the resolver, so queries and answers are converted field
// for field. A nil index (no C# or Python file) answers every query open;
// httpeval answers Go callers itself, so a Go-only member still gets value
// sets.
type valueSource struct{ values *resolve.ValueIndex }

// ValueSets implements httpeval.ValueSource.
func (s valueSource) ValueSets(qs []httpeval.ValueQuery) []httpeval.ValueSet {
	rq := make([]resolve.ValueQuery, len(qs))
	for i, q := range qs {
		rq[i] = toResolveQuery(q)
	}
	rs := s.values.ValueSets(rq)
	out := make([]httpeval.ValueSet, len(rs))
	for i, r := range rs {
		out[i] = fromResolveSet(r)
	}
	return out
}

func toResolveQuery(q httpeval.ValueQuery) resolve.ValueQuery {
	out := resolve.ValueQuery{File: q.File, Arg: syntax.Pos{Line: q.Arg.Line, Col: q.Arg.Col}}
	if q.Bind != nil {
		out.Bind = make(map[string]resolve.ArgRef, len(q.Bind))
		for name, a := range q.Bind {
			out.Bind[name] = resolve.ArgRef{File: a.File, Pos: syntax.Pos{Line: a.Pos.Line, Col: a.Pos.Col}}
		}
	}
	return out
}

func fromResolveSet(s resolve.ValueSet) httpeval.ValueSet {
	out := httpeval.ValueSet{Closed: s.Closed, Reason: s.Reason, Form: s.Form, FormName: s.FormName, OwnLocal: s.OwnLocal}
	if s.Values != nil {
		out.Values = make([]httpeval.Value, len(s.Values))
		for i, v := range s.Values {
			parts := make([]httpeval.Part, len(v.Parts))
			for j, p := range v.Parts {
				parts[j] = httpeval.Part{Kind: partKind(p.Kind), Text: p.Text, Call: p.Call}
			}
			out.Values[i] = httpeval.Value{Parts: parts}
		}
	}
	return out
}

// partKind maps a resolve part kind to httpeval's. A kind it does not know
// is opaque (any text), which never narrows a match.
func partKind(k resolve.PartKind) httpeval.PartKind {
	switch k {
	case resolve.PartLit:
		return httpeval.PartLit
	case resolve.PartLeaf:
		return httpeval.PartLeaf
	default:
		return httpeval.PartOpaque
	}
}
