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
			out = append(out, tok{kind: tokOne}, tok{kind: tokAny})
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

// MayReach reports whether some concrete path fits both a caller's path
// pattern ("*" matches any text, slashes included; see Resolution.Pattern)
// and an endpoint's template (raw or normalised: a parameter is one segment,
// a catch-all parameter any run of segments). fold compares literal segments
// case-insensitively (C#). It is exact for this token model and never rules a
// call out on a guess; an empty pattern is "*" and contradicts nothing.
func MayReach(pattern, norm string, fold bool) bool {
	p, t := patternTokens(pattern), templateTokens(norm)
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
func SharedLiterals(pattern, norm string, fold bool) int {
	var avail []string
	for _, t := range templateTokens(norm) {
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
