package httpeval

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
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
	schemeSep   = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://`)
	privateKey  = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----(?:.*?-----END [A-Z ]*PRIVATE KEY-----|.*)`)
	bearer      = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	jwtShaped   = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
	quotedToken = regexp.MustCompile("\"[A-Za-z0-9+/=_-]{32,}\"|'[A-Za-z0-9+/=_-]{32,}'|`[A-Za-z0-9+/=_-]{32,}`")
)

// URL strips userinfo and queries from s (see stripCredentials) and counts one
// strip when s changed.
func (r *Redactor) URL(s string) string {
	out := stripQueries(stripUserinfo(s))
	if out != s {
		r.counts.URLsStripped++
	}
	return out
}

// Excerpt strips userinfo and queries from every whitespace-delimited token
// (counting each changed token once), then replaces private-key blocks, Bearer
// tokens, JWT-shaped tokens and quoted strings of 32 or more base64/hex
// characters with [REDACTED].
func (r *Redactor) Excerpt(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		ws := strings.IndexFunc(s, unicode.IsSpace)
		if ws == 0 {
			_, n := utf8.DecodeRuneInString(s)
			b.WriteString(s[:n])
			s = s[n:]
			continue
		}
		tok := s
		if ws > 0 {
			tok = s[:ws]
		}
		out := stripQueries(stripUserinfo(tok))
		if out != tok {
			r.counts.URLsStripped++
		}
		b.WriteString(out)
		s = s[len(tok):]
	}
	s = b.String()
	s = r.mask(privateKey, s)
	s = r.mask(bearer, s)
	s = r.mask(jwtShaped, s)
	return quotedToken.ReplaceAllStringFunc(s, func(m string) string {
		r.counts.ExcerptRedactions++
		return m[:1] + redacted + m[len(m)-1:]
	})
}

// stripUserinfo applies one rule to every "@", token by token (a token is a
// whitespace-delimited run). With a "scheme://" before the "@" in its token,
// everything from the nearest such "://" to the "@" goes, whatever the
// userinfo holds. Without one, the text back from the "@" to the nearest of
// whitespace ' " ` ( [ , ; = (base64 "=" padding right before the "@" is
// skipped) or the start goes when it holds a ":" ("user:pw@host"); an email
// address has no ":" and stays. It over-strips on purpose ("http://x/p@q"
// becomes "http://q"): failing closed beats leaking.
func stripUserinfo(s string) string {
	for start := 0; start < len(s); {
		// Token bounds around the current position.
		tokStart := strings.LastIndexFunc(s[:start], unicode.IsSpace) + 1
		a := strings.IndexByte(s[start:], '@')
		if a < 0 {
			break
		}
		a += start
		if i := strings.LastIndexFunc(s[:a], unicode.IsSpace) + 1; i > tokStart {
			tokStart = i
		}
		tok := s[tokStart:a]
		if locs := schemeSep.FindAllStringIndex(tok, -1); len(locs) > 0 {
			end := tokStart + locs[len(locs)-1][1]
			s = s[:end] + s[a+1:]
			start = end
			continue
		}
		b := len(tok)
		for b > 0 && tok[b-1] == '=' {
			b--
		}
		from := strings.LastIndexAny(tok[:b], " \t\n\"'`([,;=") + 1
		if strings.Contains(tok[from:], ":") {
			s = s[:tokStart+from] + s[a+1:]
			start = tokStart + from
			continue
		}
		start = a + 1
	}
	return s
}

// stripQueries deletes, for every "scheme://", the text from the first "?"
// after it up to (not including) the next whitespace, quote, "#", ")", "]",
// "," or ";".
func stripQueries(s string) string {
	pos := 0
	for {
		loc := schemeSep.FindStringIndex(s[pos:])
		if loc == nil {
			return s
		}
		from := pos + loc[1]
		q := strings.IndexByte(s[from:], '?')
		if q < 0 {
			return s
		}
		q += from
		e := strings.IndexFunc(s[q:], func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("\"'`#)],;", r) })
		if e < 0 {
			e = len(s) - q
		}
		s = s[:q] + s[q+e:]
		pos = from
	}
}

func (r *Redactor) mask(re *regexp.Regexp, s string) string {
	return re.ReplaceAllStringFunc(s, func(string) string {
		r.counts.ExcerptRedactions++
		return redacted
	})
}
