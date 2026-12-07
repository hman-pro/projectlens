package httpeval

import (
	"regexp"
	"strings"
)

var (
	braceParam = regexp.MustCompile(`\{[^}]*\}`)
	angleParam = regexp.MustCompile(`<[^>]*>`)
)

// Normalize reduces a route template or URL path to a comparable form: route
// parameters become {}, scheme, host and query are dropped, a trailing slash is
// removed (except for "/"), and case is kept.
func Normalize(path string) string {
	p := path
	if i := strings.Index(p, "://"); i >= 0 {
		p = p[i+3:]
		if j := strings.Index(p, "/"); j >= 0 {
			p = p[j:]
		} else {
			p = ""
		}
	}
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		switch {
		case strings.HasPrefix(s, ":") && len(s) > 1:
			segs[i] = "{}"
		default:
			s = braceParam.ReplaceAllString(s, "{}")
			segs[i] = angleParam.ReplaceAllString(s, "{}")
		}
	}
	p = strings.Join(segs, "/")
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
		if p == "" {
			p = "/"
		}
	}
	return p
}
