package httpeval

import (
	"slices"
	"strings"
)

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
		// Full and Host mean "resolves with the host check off": set only
		// when the joined URL has a literal path segment.
		if _, ok := finishPath(full, nil); ok {
			r.Full = full
			if strings.Contains(full, "://") {
				r.Host = hostOf(full)
			}
		}
	}
	resolved, ok := resolvePath(c, cfg, nil)
	for s := range callerSegments(c, cfg, resolved, ok) {
		r.Segments = append(r.Segments, s)
	}
	slices.Sort(r.Segments)
	r.Tail, _ = pathTail(c)
	r.State = r.pathState()
	pattern, key, host := joinPattern(c, cfg)
	r.BaseKey, r.BaseHost = key, host
	if r.State != StateResolved {
		r.Pattern = pattern
		if r.Full != "" { // a relative joined path (R1)
			r.Pattern = relativePattern(r.Full)
		}
		r.Source, r.SourceName = classifySource(c, cfg)
	}
	return r
}
