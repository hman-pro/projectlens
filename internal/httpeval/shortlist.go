package httpeval

import (
	"sort"
	"strings"
)

// literalSegments returns the literal (non-{}) path segments of a normalised
// path or of a text, split on "/".
func literalSegments(text string) map[string]bool {
	segs := map[string]bool{}
	for _, s := range strings.FieldsFunc(text, func(r rune) bool { return r == '/' || r == '?' || r == '#' }) {
		if s != "" && !strings.ContainsAny(s, "{}:<>") && !strings.Contains(s, "://") && !strings.Contains(s, " ") {
			segs[s] = true
		}
	}
	return segs
}

// callerSegments are the literal segments a caller is scored against: those of
// the resolved path, else those of the URL expression's string literals and of
// the config value its leading variable names.
func callerSegments(c Caller, cfg []ConfigValue, resolved string, ok bool) map[string]bool {
	if ok {
		return literalSegments(resolved)
	}
	segs := map[string]bool{}
	parts, ok := callerParts(c)
	if !ok {
		parts = parseExpr(strings.TrimSpace(c.URLExpr))
	}
	for _, p := range parts {
		if !p.isExpr {
			for s := range literalSegments(p.lit) {
				segs[s] = true
			}
		} else {
			vals := c.consts.refsInScope(p.expr, c.partScope(p))
			if !p.wrap {
				vals = append(vals, c.locals[strings.TrimSpace(p.expr)]...)
			}
			for _, v := range vals {
				for s := range literalSegments(v) {
					segs[s] = true
				}
			}
		}
	}
	if len(parts) > 0 && parts[0].isExpr {
		if v, ok := configBase(parts[0].expr, cfg); ok {
			for s := range literalSegments(Normalize(v)) {
				segs[s] = true
			}
		}
	}
	return segs
}

// methodsCompatible reports whether either method is unknown or they agree.
func methodsCompatible(a, b string) bool {
	return a == "" || b == "" || strings.EqualFold(a, b)
}

// Shortlist picks at most ShortlistSize endpoints for a caller: method-
// compatible endpoints first, ranked by literal path segments shared with the
// caller (then by id), then mismatched methods as filler. A C# endpoint's
// segments compare case-insensitively (foldsCase). all is not modified. A
// prepared caller (Res set) is ranked from Res and cfg is not read.
func Shortlist(c Caller, cfg []ConfigValue, all []Endpoint) []Endpoint {
	return ShortlistN(c, cfg, all, ShortlistSize)
}

// ShortlistN is Shortlist with the size given: at most n endpoints, every
// ranked endpoint when n is 0 (the depth curve of the benchmark).
func ShortlistN(c Caller, cfg []ConfigValue, all []Endpoint, n int) []Endpoint {
	// The shortlist only ranks: the external-host rule is Rules' job, and the
	// other members' hosts are not known here, so the host check is off.
	resolved, resolvedOK := resolvePath(c, cfg, nil)
	var segs map[string]bool
	if c.Res != nil {
		segs = make(map[string]bool, len(c.Res.Segments))
		for _, s := range c.Res.Segments {
			segs[s] = true
		}
	} else {
		segs = callerSegments(c, cfg, resolved, resolvedOK)
	}
	// Per-value Segments cover Res.Segments, so the set's own are not scored.
	// A closed value set scores each value on its own segments and keeps the
	// best; the prepared caller's own segments stand in for an empty value.
	segSets := []map[string]bool{segs}
	var patterns []string
	closed := c.Res != nil && c.Res.Closed && len(c.Res.Values) > 0
	if closed {
		segSets = segSets[:0]
		for _, v := range c.Res.Values {
			m := make(map[string]bool, len(v.Segments))
			for _, s := range v.Segments {
				m[s] = true
			}
			segSets = append(segSets, m)
			patterns = append(patterns, v.Pattern)
		}
	}
	foldedSets := make([]map[string]bool, len(segSets))
	for i, set := range segSets {
		foldedSets[i] = make(map[string]bool, len(set))
		for s := range set {
			foldedSets[i][strings.ToLower(s)] = true
		}
	}
	type scored struct {
		e     Endpoint
		reach bool // closed set: some value's pattern may reach the route
		match bool // template segment-matches the resolved path
		score int
		id    string
	}
	var ok, filler []scored
	for _, e := range all {
		norm := e.Norm
		if norm == "" {
			norm = Normalize(e.Template)
		}
		s := scored{e: e, id: e.ID()}
		fold := foldsCase(e)
		for i, set := range segSets {
			n := 0
			for seg := range literalSegments(norm) {
				if set[seg] || fold && foldedSets[i][strings.ToLower(seg)] {
					n++
				}
			}
			s.score = max(s.score, n)
		}
		if closed {
			tmpl := e.Template
			if tmpl == "" {
				tmpl = norm
			}
			for _, p := range patterns {
				if MayReach(p, tmpl, fold) {
					s.reach = true
					break
				}
			}
		}
		s.match = resolvedOK && segmentsMatch(resolved, norm, fold)
		if methodsCompatible(c.Method, e.Method) {
			ok = append(ok, s)
		} else {
			filler = append(filler, s)
		}
	}
	less := func(l []scored) func(i, j int) bool {
		return func(i, j int) bool {
			if l[i].reach != l[j].reach {
				return l[i].reach
			}
			if l[i].match != l[j].match {
				return l[i].match
			}
			if l[i].score != l[j].score {
				return l[i].score > l[j].score
			}
			return l[i].id < l[j].id
		}
	}
	sort.SliceStable(ok, less(ok))
	sort.SliceStable(filler, less(filler))
	out := make([]Endpoint, 0, min(max(n, 0), len(all)))
	for _, l := range [][]scored{ok, filler} {
		for _, s := range l {
			if n > 0 && len(out) == n {
				return out
			}
			out = append(out, s.e)
		}
	}
	return out
}
