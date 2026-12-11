package httpeval

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
)

// FactsToRows converts a member's facts to the rows storage keeps. The meta
// row carries commit and FactsVersion; ExtractedAt is the current time.
func FactsToRows(f MemberFacts, commit string) (storage.HTTPFacts, error) {
	metrics, err := json.Marshal(f.Metrics)
	if err != nil {
		return storage.HTTPFacts{}, fmt.Errorf("httpeval: marshal facts metrics: %w", err)
	}
	out := storage.HTTPFacts{Meta: storage.HTTPFactsMeta{
		CommitSHA: commit, ExtractorVersion: FactsVersion(), ExtractedAt: time.Now().UTC(), Metrics: metrics,
	}}
	for _, e := range f.Endpoints {
		out.Endpoints = append(out.Endpoints, storage.HTTPEndpointRow{
			Identity: e.Key, Methods: e.Methods, Language: e.Language, Template: e.Template, Norm: e.Norm,
			ShownTemplate: e.ShownTemplate, ShownHandler: e.ShownHandler, Handler: e.Handler,
			HandlerScip: e.HandlerScip, FilePath: e.File, Line: e.Line,
		})
	}
	for _, c := range f.Calls {
		raw, err := json.Marshal(c)
		if err != nil {
			return storage.HTTPFacts{}, fmt.Errorf("httpeval: marshal caller %s: %w", c.ID(), err)
		}
		out.Calls = append(out.Calls, storage.HTTPCallRow{
			FilePath: c.File, Line: c.Line, SymbolName: c.Symbol, SymbolScip: c.SymbolScip,
			Language: c.Language, Method: c.Method, URLExpr: c.URLExpr, Caller: raw,
		})
	}
	for _, v := range f.Config {
		out.Config = append(out.Config, storage.HTTPConfigRow{FilePath: v.File, Line: v.Line, Key: v.Key, Value: v.Value})
	}
	return out, nil
}

// FactsFromRows converts stored rows back to a member's facts, setting member
// on every caller and wrapper ref and on every config value (storage keeps no
// member). Endpoint keys are the stored identities.
func FactsFromRows(member string, f storage.HTTPFacts) (MemberFacts, error) {
	var out MemberFacts
	if len(f.Meta.Metrics) > 0 {
		if err := json.Unmarshal(f.Meta.Metrics, &out.Metrics); err != nil {
			return MemberFacts{}, fmt.Errorf("httpeval: decode facts metrics: %w", err)
		}
	}
	for _, e := range f.Endpoints {
		out.Endpoints = append(out.Endpoints, FactEndpoint{
			Key: e.Identity, Methods: e.Methods, Language: e.Language, Template: e.Template, Norm: e.Norm,
			Handler: e.Handler, ShownTemplate: e.ShownTemplate, ShownHandler: e.ShownHandler,
			HandlerScip: e.HandlerScip, File: e.FilePath, Line: e.Line,
		})
	}
	for _, r := range f.Calls {
		var c Caller
		if err := json.Unmarshal(r.Caller, &c); err != nil {
			return MemberFacts{}, fmt.Errorf("httpeval: decode caller %s:%d: %w", r.FilePath, r.Line, err)
		}
		if c.Res == nil {
			c.Res = &Resolution{} // facts of extractor version 1 stored none
		}
		if c.Res.State == "" { // facts of extractor version 1
			c.Res.State = c.Res.pathState()
			if c.Res.State != StateResolved {
				c.Res.Source = SourceUnknown
				if c.Res.Full != "" && c.Res.Pattern == "" {
					c.Res.Pattern = relativePattern(c.Res.Full)
				}
			}
		}
		c.Member = member
		if c.Wrapper != nil {
			c.Wrapper.Member = member
		}
		out.Calls = append(out.Calls, c)
	}
	for _, v := range f.Config {
		out.Config = append(out.Config, ConfigValue{Member: member, File: v.FilePath, Line: v.Line, Key: v.Key, Value: v.Value})
	}
	return out, nil
}

// ExpandEndpoints turns folded endpoints into one Endpoint per method (one
// with Method "" when Methods is empty), at Ref{member, file, line}. The
// identity of each is recoverable as EndpointIdentity(member, EndpointKey(e)).
func ExpandEndpoints(member string, eps []FactEndpoint) []Endpoint {
	var out []Endpoint
	for _, fe := range eps {
		base := Endpoint{
			Ref: Ref{Member: member, File: fe.File, Line: fe.Line}, Language: fe.Language,
			Template: fe.Template, Norm: fe.Norm, Handler: fe.Handler,
			ShownTemplate: fe.ShownTemplate, ShownHandler: fe.ShownHandler,
		}
		if len(fe.Methods) == 0 {
			out = append(out, base)
			continue
		}
		for _, m := range fe.Methods {
			e := base
			e.Method = m
			out = append(out, e)
		}
	}
	return out
}
