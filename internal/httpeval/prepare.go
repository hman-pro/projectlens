package httpeval

import (
	"slices"
	"strings"
)

// PrepareCallers sets each caller's Res from the live resolution against its
// own member's config values (cfg holds every member's; a caller reads only
// those of its Member), so the caller can be stored and decided on without
// the member's source. It runs after the callers' constants, scopes and
// locals are set; a caller already prepared is prepared again. red masks the
// literal text of value-set patterns (nil masks nothing).
func PrepareCallers(callers []Caller, cfg []ConfigValue, red *Redactor) {
	cfgOf := map[string][]ConfigValue{}
	for _, v := range cfg {
		cfgOf[v.Member] = append(cfgOf[v.Member], v)
	}
	for i := range callers {
		callers[i].Res = prepare(callers[i], cfgOf[callers[i].Member], red)
	}
}

// prepare computes a caller's Resolution from its live state and its member's
// config values: the text rules first, then the caller's value set when it has
// one (applyValueSet).
func prepare(c Caller, cfg []ConfigValue, red *Redactor) *Resolution {
	r := textResolution(c, cfg)
	if c.vals != nil {
		applyValueSet(r, c, cfg, red)
	}
	return r
}

// textResolution computes the text-rule fields of a resolution.
func textResolution(c Caller, cfg []ConfigValue) *Resolution {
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

// maxValues bounds a stored closed set; the value source caps at the same
// number, so exceeding it here is an invariant breach that opens the set.
const maxValues = 16

// applyValueSet adds the caller's value set to r (research R9). Each value is
// resolved by the text rules, fed as the caller's parts, so path constants
// and config base URLs resolve as they do for URL text and anything else
// becomes "*". A value with no literal path segment and no config base makes
// the set open. Full, Segments and Tail stay raw for matching; only the
// patterns are masked (FR-019).
func applyValueSet(r *Resolution, c Caller, cfg []ConfigValue, red *Redactor) {
	vs := c.vals
	r.ValueSets = true
	reason := vs.Reason
	if vs.Closed {
		reason = ""
		switch {
		case len(vs.Values) == 0:
			reason = ReasonUnknownBinding
		case len(vs.Values) > maxValues:
			reason = ReasonTooManyValues
		}
	}
	var vals []ValueRes
	var bases []valueBase
	if vs.Closed && reason == "" {
		for _, v := range vs.Values {
			vr, base, known := resolveValue(c, v, cfg)
			if !known {
				reason = opaqueReason(v)
				break
			}
			vals, bases = append(vals, vr), append(bases, base)
		}
	}
	if reason != "" || !vs.Closed {
		if reason == "" {
			reason = ReasonUnknownBinding
		}
		r.OpenReason = reason
		return
	}
	literal := len(vals) == 1 && !strings.Contains(vals[0].Pattern, "*") // before masking adds stars
	patterns := map[string]bool{}
	for i := range vals {
		vals[i].Pattern = maskPattern(vals[i].Pattern, red)
		patterns[vals[i].Pattern] = true
	}
	r.Values, r.Closed, r.OwnLocal = vals, true, vs.OwnLocal
	r.Patterns = make([]string, 0, len(patterns))
	for p := range patterns {
		r.Patterns = append(r.Patterns, p)
	}
	slices.Sort(r.Patterns)
	if one := vals[0]; literal && vs.OwnLocal && one.Full != "" {
		r.State, r.Full, r.Host = StateResolved, one.Full, one.Host
		r.Segments, r.Tail = one.Segments, one.Tail
		r.Pattern, r.Source, r.SourceName = "", "", ""
		r.BaseKey, r.BaseHost = bases[0].key, bases[0].host
		return
	}
	r.State = StateSeveral
	if vs.Form != "" {
		r.Source, r.SourceName = vs.Form, vs.FormName
	}
}

type valueBase struct{ key, host string }

// resolveValue resolves one value by the text rules. known is false when the
// result has no literal path segment, no root path and no config base: the
// whole value is unknown (FR-007).
func resolveValue(c Caller, v Value, cfg []ConfigValue) (ValueRes, valueBase, bool) {
	vc := valueCaller(c, v)
	vr := textResolution(vc, cfg)
	pattern, key, host := joinPattern(vc, cfg)
	if vr.Full != "" && relativeFull(vr.Full) {
		pattern = relativePattern(vr.Full)
	}
	out := ValueRes{Full: vr.Full, Host: vr.Host, Segments: vr.Segments, Tail: vr.Tail, Pattern: pattern}
	known := key != "" || !strings.Contains(pattern, "*")
	for _, sg := range strings.Split(pattern, "/") {
		if strings.Trim(sg, "*") != "" {
			known = true
		}
	}
	return out, valueBase{key, host}, known
}

// maskPattern masks token-like text in a pattern: Excerpt, then every
// "/"-separated segment that is token-shaped (ignoring "*" and "{}" around
// it) becomes "*", so the pattern stays sound for matching. One redaction is
// counted per masked segment.
func maskPattern(p string, red *Redactor) string {
	if red == nil {
		return p
	}
	segs := strings.Split(red.Excerpt(p), "/")
	for i, sg := range segs {
		core := strings.ReplaceAll(strings.Trim(sg, "*"), "{}", "")
		if tokenShaped(core) {
			segs[i] = "*"
			red.counts.ExcerptRedactions++
		}
	}
	return strings.Join(segs, "/")
}

// opaqueReason is library_call when the value's only leaf is a call, else
// unknown_binding.
func opaqueReason(v Value) string {
	leaves, call := 0, false
	for _, p := range v.Parts {
		if p.Kind == PartLeaf {
			leaves++
			call = p.Call
		}
	}
	if leaves == 1 && call {
		return ReasonLibraryCall
	}
	return ReasonUnknownBinding
}

// valueCaller is a copy of c whose URL parts are v's: a literal is a literal
// part, a leaf a name the text rules look up (constants, config base), an
// opaque piece a name that resolves to nothing.
func valueCaller(c Caller, v Value) Caller {
	c.Res, c.Wrapper = nil, nil
	c.valParts = []part{}
	for _, p := range v.Parts {
		switch p.Kind {
		case PartLit:
			c.valParts = append(c.valParts, part{lit: p.Text})
		case PartLeaf:
			c.valParts = append(c.valParts, part{expr: p.Text, isExpr: true})
		default:
			c.valParts = append(c.valParts, part{expr: opaqueName, isExpr: true})
		}
	}
	return c
}

// opaqueName stands for an opaque piece: not an identifier, so no constant or
// config key matches it.
const opaqueName = "<opaque>"
