package httpeval

import (
	"slices"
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
	folded := make(map[string]bool, len(segs))
	for s := range segs {
		folded[strings.ToLower(s)] = true
	}
	type scored struct {
		e     Endpoint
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
		for seg := range literalSegments(norm) {
			if segs[seg] || fold && folded[strings.ToLower(seg)] {
				s.score++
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
	out := make([]Endpoint, 0, ShortlistSize)
	for _, l := range [][]scored{ok, filler} {
		for _, s := range l {
			if len(out) == ShortlistSize {
				return out
			}
			out = append(out, s.e)
		}
	}
	return out
}

// PrepareCallers sets each caller's Res from the live resolution against its
// own member's config values (cfg holds every member's; a caller reads only
// those of its Member), so the caller can be stored and decided on without
// the member's source. It runs after the callers' constants, scopes and
// locals are set; a caller already prepared is prepared again.
func PrepareCallers(callers []Caller, cfg []ConfigValue) {
	cfgOf := map[string][]ConfigValue{}
	for _, v := range cfg {
		cfgOf[v.Member] = append(cfgOf[v.Member], v)
	}
	for i := range callers {
		callers[i].Res = prepare(callers[i], cfgOf[callers[i].Member])
	}
}

// prepare computes a caller's Resolution from its live state and its member's
// config values.
func prepare(c Caller, cfg []ConfigValue) *Resolution {
	c.Res = nil
	r := &Resolution{}
	if full, ok := joinCaller(c, cfg); ok {
		r.Full = full
		if strings.Contains(full, "://") {
			r.Host = hostOf(full)
		}
	}
	resolved, ok := resolvePath(c, cfg, nil)
	for s := range callerSegments(c, cfg, resolved, ok) {
		r.Segments = append(r.Segments, s)
	}
	slices.Sort(r.Segments)
	r.Tail, _ = pathTail(c)
	return r
}
