package httpeval

import (
	"regexp"
	"strings"
)

const redacted = "[REDACTED]"

// RedactionCounts reports how much a Redactor removed, per kind.
type RedactionCounts struct {
	URLsStripped      int // URLs that lost userinfo or a query string
	ExcerptRedactions int // token-like strings replaced by [REDACTED]
}

// Redactor strips credentials from URLs and masks token-like strings in
// source excerpts before anything reaches a prompt or an output. The zero
// value is ready to use; it is not safe for concurrent use.
type Redactor struct {
	counts RedactionCounts
}

// NewRedactor returns an empty Redactor.
func NewRedactor() *Redactor { return &Redactor{} }

// Counts returns the redactions made so far.
func (r *Redactor) Counts() RedactionCounts { return r.counts }

var (
	embeddedURL = regexp.MustCompile("[A-Za-z][A-Za-z0-9+.-]*://[^\\s\"'`<>)\\]]+")
	privateKey  = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----(?:.*?-----END [A-Z ]*PRIVATE KEY-----|.*)`)
	bearer      = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	jwtShaped   = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
	quotedToken = regexp.MustCompile("\"[A-Za-z0-9+/=_-]{32,}\"|'[A-Za-z0-9+/=_-]{32,}'|`[A-Za-z0-9+/=_-]{32,}`")
)

// URL drops userinfo and the query string from s by string surgery, never by
// parsing, so a value that does not parse (placeholders, bad escapes) is still
// stripped and nothing is re-encoded. The query runs from the first "?" to a
// following "#" or the end; userinfo is the text up to the last "@" in the
// authority, or in a scheme-less "user:pw@host". A string with neither is
// returned unchanged.
func (r *Redactor) URL(s string) string {
	out := s
	if q := strings.IndexAny(out, "?#"); q >= 0 && out[q] == '?' {
		rest := ""
		if h := strings.IndexByte(out[q:], '#'); h >= 0 {
			rest = out[q+h:]
		}
		out = out[:q] + rest
	}
	start := 0
	scheme := false
	if i := strings.Index(out, "://"); i >= 0 {
		start, scheme = i+3, true
	}
	end := len(out)
	if i := strings.IndexAny(out[start:], "/#"); i >= 0 {
		end = start + i
	}
	if at := strings.LastIndexByte(out[start:end], '@'); at >= 0 {
		if scheme || strings.Contains(out[start:start+at], ":") {
			out = out[:start] + out[start+at+1:]
		}
	}
	if out != s {
		r.counts.URLsStripped++
	}
	return out
}

// Excerpt strips userinfo and queries from URLs inside s and replaces
// private-key blocks, Bearer tokens, JWT-shaped tokens and quoted strings of
// 32 or more base64/hex characters with [REDACTED].
func (r *Redactor) Excerpt(s string) string {
	s = embeddedURL.ReplaceAllStringFunc(s, r.URL)
	s = r.mask(privateKey, s)
	s = r.mask(bearer, s)
	s = r.mask(jwtShaped, s)
	return quotedToken.ReplaceAllStringFunc(s, func(m string) string {
		r.counts.ExcerptRedactions++
		return m[:1] + redacted + m[len(m)-1:]
	})
}

func (r *Redactor) mask(re *regexp.Regexp, s string) string {
	return re.ReplaceAllStringFunc(s, func(string) string {
		r.counts.ExcerptRedactions++
		return redacted
	})
}
