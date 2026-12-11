package httpeval

import "strings"

// Path pattern and template tokens. Both sides reduce to a sequence of
// segment tokens; MayReach runs a small dynamic program over the two.
type tokKind int

const (
	tokLit tokKind = iota // a literal segment
	tokMix                // a pattern segment mixing literal text and "*": one segment
	tokOne                // a template parameter: exactly one non-empty segment
	tokAny                // zero or more segments (a leading unanchored "*", a catch-all's tail)
)

type tok struct {
	kind tokKind
	text string
}

// patternTokens tokenises a caller's path pattern ("*" for an opaque part,
// which may hold slashes). A pattern that starts with "/" is anchored at the
// start; one that starts with "*" lets that first "*" absorb any prefix.
func patternTokens(pattern string) []tok {
	if pattern == "" {
		return []tok{{kind: tokAny}}
	}
	if i := strings.IndexAny(pattern, "?#"); i >= 0 {
		pattern = pattern[:i]
	}
	var out []tok
	first := strings.SplitN(pattern, "/", 2)[0]
	if !strings.HasPrefix(pattern, "/") && strings.Contains(first, "*") {
		out = append(out, tok{kind: tokAny})
	}
	for i, s := range strings.Split(pattern, "/") {
		switch {
		case s == "":
		case strings.Trim(s, "*") == "":
			// A "*" that is a whole segment sits between slashes, so it holds
			// at least one non-empty segment; only a leading unanchored one
			// may hold none (it may be a base that is just the host).
			if i == 0 {
				out = append(out, tok{kind: tokAny})
			} else {
				out = append(out, tok{kind: tokOne}, tok{kind: tokAny})
			}
		case strings.Contains(s, "*"):
			out = append(out, tok{kind: tokMix, text: s})
		default:
			out = append(out, tok{kind: tokLit, text: s})
		}
	}
	return out
}

// templateTokens tokenises a route template (raw or normalised). A parameter
// is one segment; a catch-all parameter is one segment followed by any run.
func templateTokens(tmpl string) []tok {
	if i := strings.IndexAny(tmpl, "?#"); i >= 0 {
		tmpl = tmpl[:i]
	}
	var out []tok
	for _, s := range strings.Split(tmpl, "/") {
		switch {
		case s == "":
		case s == "*":
			out = append(out, tok{kind: tokAny})
		case isCatchAll(s):
			if catchAllMayBeEmpty(s) {
				out = append(out, tok{kind: tokAny})
			} else {
				out = append(out, tok{kind: tokOne}, tok{kind: tokAny})
			}
		case strings.HasPrefix(s, ":") || strings.ContainsAny(s, "{<"):
			out = append(out, tok{kind: tokOne})
		default:
			out = append(out, tok{kind: tokLit, text: s})
		}
	}
	return out
}

// isCatchAll reports whether a template segment is a catch-all parameter:
// {x:path}, {*x}, {**x}, {x...}, <path:x>.
func isCatchAll(s string) bool {
	if len(s) < 3 {
		return false
	}
	switch {
	case s[0] == '{' && s[len(s)-1] == '}':
		in := s[1 : len(s)-1]
		return strings.HasPrefix(in, "*") || strings.HasSuffix(in, "...") || strings.HasSuffix(in, ":path")
	case s[0] == '<' && s[len(s)-1] == '>':
		return strings.HasPrefix(s[1:len(s)-1], "path:")
	}
	return false
}

// catchAllMayBeEmpty reports whether a catch-all segment matches an empty
// remainder: ASP.NET {*x} and {**x} and Go {x...} do, {x:path} and <path:x>
// need at least one segment.
func catchAllMayBeEmpty(s string) bool {
	if s[0] != '{' {
		return false
	}
	in := s[1 : len(s)-1]
	return strings.HasPrefix(in, "*") || strings.HasSuffix(in, "...")
}

// MayReach reports whether some concrete path fits both a caller's path
// pattern ("*" matches any text, slashes included; see Resolution.Pattern)
// and an endpoint's route template. template is the raw template
// (FactEndpoint.Template or Endpoint.Template), never Norm: Normalize
// collapses catch-all parameters to "{}". A parameter is one segment; a
// catch-all parameter is any run of segments ({*x}, {**x} and {x...} may be
// empty). A pattern segment mixing literal text and "*" matches one segment
// by glob, or a run of segments whose first starts with its literal prefix and
// whose last ends with its literal suffix. fold compares literals
// case-insensitively (C#). It is exact for this token model and never rules a
// call out on a guess; an empty pattern is "*" and contradicts nothing. The
// route may also sit under a mount prefix the extractor did not compose
// (tailReach).
func MayReach(pattern, template string, fold bool) bool {
	return anchoredReach(pattern, template, fold) || tailReach(pattern, template, fold)
}

// tailReach reports whether the route template fits the pattern's trailing
// segments, segment for segment: a stored route may lack a mount prefix the
// extractor did not compose (an app-level `include_router` prefix, a router
// mounted from another file), which the pattern's leading segments may then
// be. A pattern segment that is all `*` fits any one route segment here; a
// mixed one fits by glob. A catch-all route segment takes the rest of the
// pattern (at least one segment unless it may be empty).
func tailReach(pattern, template string, fold bool) bool {
	if i := strings.IndexAny(pattern, "?#"); i >= 0 {
		pattern = pattern[:i]
	}
	if i := strings.IndexAny(template, "?#"); i >= 0 {
		template = template[:i]
	}
	var ps, ts []tok
	for _, s := range strings.Split(pattern, "/") {
		switch {
		case s == "":
		case strings.Trim(s, "*") == "":
			ps = append(ps, tok{kind: tokOne})
		case strings.Contains(s, "*"):
			ps = append(ps, tok{kind: tokMix, text: s})
		default:
			ps = append(ps, tok{kind: tokLit, text: s})
		}
	}
	catchAll, rest := false, 1
	for _, s := range strings.Split(template, "/") {
		switch {
		case s == "":
		case isCatchAll(s):
			catchAll = true
			if catchAllMayBeEmpty(s) {
				rest = 0
			}
		case strings.HasPrefix(s, ":") || strings.ContainsAny(s, "{<"):
			ts = append(ts, tok{kind: tokOne})
		default:
			ts = append(ts, tok{kind: tokLit, text: s})
		}
		if catchAll {
			break
		}
	}
	fits := func(j int) bool {
		for i, t := range ts {
			if !segFits(ps[j+i], t, fold) {
				return false
			}
		}
		return true
	}
	if !catchAll {
		return len(ps) >= len(ts) && fits(len(ps)-len(ts))
	}
	for j := 0; j+len(ts)+rest <= len(ps); j++ {
		if fits(j) {
			return true
		}
	}
	return false
}

// anchoredReach is MayReach with the route taken as the whole path.
func anchoredReach(pattern, template string, fold bool) bool {
	p, t := patternTokens(pattern), templateTokens(template)
	// reach[i][j]: the first i pattern tokens and first j template tokens can
	// be matched against each other.
	reach := make([][]bool, len(p)+1)
	for i := range reach {
		reach[i] = make([]bool, len(t)+1)
	}
	reach[0][0] = true
	for i := 0; i <= len(p); i++ {
		for j := 0; j <= len(t); j++ {
			if !reach[i][j] {
				continue
			}
			if i < len(p) && p[i].kind == tokAny {
				reach[i+1][j] = true // the star takes no more template
				if j < len(t) {
					reach[i][j+1] = true // the star takes template token j
				}
				continue
			}
			if j < len(t) && t[j].kind == tokAny {
				reach[i][j+1] = true // the run takes no more pattern
				if i < len(p) {
					reach[i+1][j] = true // the run takes pattern token i
				}
				continue
			}
			if i < len(p) && j < len(t) && segFits(p[i], t[j], fold) {
				reach[i+1][j+1] = true
			}
			if i < len(p) && j < len(t) && p[i].kind == tokMix {
				// The "*" may hold slashes: a run of segments j..k, the first
				// starting with the prefix and the last ending with the suffix.
				pre, suf := mixAffixes(p[i].text)
				if edgeFits(t[j], pre, fold, true) {
					for k := j + 1; k < len(t); k++ {
						if edgeFits(t[k], suf, fold, false) {
							reach[i+1][k+1] = true
						}
					}
				}
			}
		}
	}
	return reach[len(p)][len(t)]
}

// segFits reports whether one pattern segment (literal or mixed) fits one
// template segment (literal or parameter).
func segFits(p, t tok, fold bool) bool {
	if t.kind == tokOne || p.kind == tokOne {
		return true
	}
	if p.kind == tokMix {
		return globMatch(p.text, t.text, fold)
	}
	return segEqual(p.text, t.text, fold)
}

// mixAffixes is the literal text before the first and after the last "*".
func mixAffixes(seg string) (pre, suf string) {
	return seg[:strings.Index(seg, "*")], seg[strings.LastIndex(seg, "*")+1:]
}

// edgeFits reports whether template token t can start (start) or end a run
// with the literal affix.
func edgeFits(t tok, affix string, fold, start bool) bool {
	if t.kind != tokLit {
		return true
	}
	s := t.text
	if fold {
		s, affix = strings.ToLower(s), strings.ToLower(affix)
	}
	if start {
		return strings.HasPrefix(s, affix)
	}
	return strings.HasSuffix(s, affix)
}

func segEqual(a, b string, fold bool) bool {
	if fold {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// globMatch matches s against a pattern whose "*" stands for any text.
func globMatch(pat, s string, fold bool) bool {
	if fold {
		pat, s = strings.ToLower(pat), strings.ToLower(s)
	}
	parts := strings.Split(pat, "*")
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, m := range parts[1 : len(parts)-1] {
		i := strings.Index(s, m)
		if i < 0 {
			return false
		}
		s = s[i+len(m):]
	}
	return len(parts) == 1 && s == "" || len(parts) > 1 && strings.HasSuffix(s, last)
}

// SharedLiterals counts the literal segments of a path pattern that also
// appear, once each, as literal segments of an endpoint template. It orders
// candidates that MayReach lets through; it never rules one out.
func SharedLiterals(pattern, template string, fold bool) int {
	var avail []string
	for _, t := range templateTokens(template) {
		if t.kind == tokLit {
			avail = append(avail, t.text)
		}
	}
	n := 0
	for _, p := range patternTokens(pattern) {
		if p.kind != tokLit {
			continue
		}
		for i, a := range avail {
			if segEqual(p.text, a, fold) {
				avail = append(avail[:i], avail[i+1:]...)
				n++
				break
			}
		}
	}
	return n
}
