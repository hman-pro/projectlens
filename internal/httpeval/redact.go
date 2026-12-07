package httpeval

import (
	"net/url"
	"regexp"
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
	embeddedURL = regexp.MustCompile("https?://[^\\s\"'`<>)\\]]+")
	privateKey  = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)
	bearer      = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	jwtShaped   = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
	quotedToken = regexp.MustCompile("\"[A-Za-z0-9+/=_-]{32,}\"|'[A-Za-z0-9+/=_-]{32,}'|`[A-Za-z0-9+/=_-]{32,}`")
)

// URL drops userinfo and the query string from s. A string with neither, or
// one that does not parse as a URL, is returned unchanged.
func (r *Redactor) URL(s string) string {
	u, err := url.Parse(s)
	if err != nil || (u.User == nil && u.RawQuery == "" && !u.ForceQuery) {
		return s
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	r.counts.URLsStripped++
	return u.String()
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
