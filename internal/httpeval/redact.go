package httpeval

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	redacted        = "[REDACTED]"
	truncated       = "[TRUNCATED]"
	maxURLBytes     = 8192
	maxExcerptBytes = 65536
)

// RedactionCounts reports how much a Redactor removed, per kind.
type RedactionCounts struct {
	URLsStripped      int // URLs that lost userinfo or a query string
	ExcerptRedactions int // token-like strings replaced by [REDACTED]
}

// Redactor strips credentials from URLs and masks token-like strings in
// source excerpts before anything reaches a prompt or an output. The zero
// value is ready to use; it is not safe for concurrent use.
//
// The rules over-strip on purpose: failing closed beats leaking. Passwords
// that contain whitespace are out of scope. Every method runs in linear time.
type Redactor struct {
	counts RedactionCounts
}

// NewRedactor returns an empty Redactor.
func NewRedactor() *Redactor { return &Redactor{} }

// Counts returns the redactions made so far.
func (r *Redactor) Counts() RedactionCounts { return r.counts }

var (
	privateKey  = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----(?:.*?-----END [A-Z ]*PRIVATE KEY-----|.*)`)
	bearer      = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	jwtShaped   = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
	quotedToken = regexp.MustCompile("\"[A-Za-z0-9+/=_-]{32,}\"|'[A-Za-z0-9+/=_-]{32,}'|`[A-Za-z0-9+/=_-]{32,}`")
)

// URL redacts a single value (a config value or a URL expression) and counts
// one strip when that changed it: userinfo goes by dropUserinfo, then
// everything from the first "?" (after the first "://" when there is one) to
// the end of the value, fragment included.
//
// The result is capped at 8192 bytes plus "[TRUNCATED]", after stripping, so a
// credential straddling the cap is never cut free of its "@".
func (r *Redactor) URL(s string) string {
	out, p := dropUserinfo(s)
	if q := strings.IndexByte(out[p:], '?'); q >= 0 {
		out = out[:p+q]
	}
	if out != s {
		r.counts.URLsStripped++
	}
	return capBytes(out, maxURLBytes)
}

// Excerpt redacts code or prose. Each whitespace-delimited token is treated
// once (one URL strip counted per changed token): userinfo goes by
// dropUserinfo (`x="admin:pw@db"` becomes `db"`); then, when the token has a
// "://", for each "://" everything from the first "?" after it up to the next
// "#" or the token end goes, except that its trailing run of ' " ` ) ] } , ; .
// is given back (`get("http://h/x?a=1")` keeps its `")`), less closing
// brackets matched inside the query (`?k={k}` gives back no "}"). A later URL
// in the same token after a query goes with it.
//
// Private-key blocks (also truncated), Bearer tokens, JWT-shaped tokens and
// quoted strings of 32 or more base64/hex characters are then replaced by
// [REDACTED]. The result is capped at 65536 bytes plus "[TRUNCATED]", after
// redaction.
func (r *Redactor) Excerpt(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c, n := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(c) {
			b.WriteString(s[i : i+n])
			i += n
			continue
		}
		j := strings.IndexFunc(s[i:], unicode.IsSpace)
		if j < 0 {
			j = len(s)
		} else {
			j += i
		}
		tok := s[i:j]
		out := stripToken(tok)
		if out != tok {
			r.counts.URLsStripped++
		}
		b.WriteString(out)
		i = j
	}
	out := b.String()
	out = r.mask(privateKey, out)
	out = r.mask(bearer, out)
	out = r.mask(jwtShaped, out)
	out = quotedToken.ReplaceAllStringFunc(out, func(m string) string {
		r.counts.ExcerptRedactions++
		return m[:1] + redacted + m[len(m)-1:]
	})
	return capBytes(out, maxExcerptBytes)
}

// dropUserinfo applies the userinfo rule shared by URL and Excerpt to one
// value or token, and returns the index just after its first "://" (0 when it
// has none). With a "://", everything from just after it through the last "@"
// goes when an "@" follows it. In the text before the first "://" (or in all
// of s without one), everything through the last "@" goes when a ":" precedes
// that "@": "user:pw@host" loses "user:pw@", an email stays.
func dropUserinfo(s string) (string, int) {
	i := strings.Index(s, "://")
	if i < 0 {
		if at := strings.LastIndexByte(s, '@'); at >= 0 && strings.IndexByte(s[:at], ':') >= 0 {
			s = s[at+1:]
		}
		return s, 0
	}
	p := i + 3
	if strings.IndexByte(s[p:], '@') >= 0 {
		s = s[:p] + s[strings.LastIndexByte(s, '@')+1:]
	}
	if at := strings.LastIndexByte(s[:i], '@'); at >= 0 && strings.IndexByte(s[:at], ':') >= 0 {
		s, p = s[at+1:], p-(at+1)
	}
	return s, p
}

// stripToken applies Excerpt's userinfo and query rule to one token.
func stripToken(tok string) string {
	tok, p := dropUserinfo(tok)
	if p == 0 { // no "://": no query rule
		return tok
	}
	var b strings.Builder
	pos := 0 // tok[:pos] is written
	for {
		k := strings.Index(tok[pos:], "://")
		if k < 0 {
			break
		}
		from := pos + k + 3
		q := strings.IndexByte(tok[from:], '?')
		if q < 0 {
			break
		}
		q += from
		end := len(tok)
		if h := strings.IndexByte(tok[q:], '#'); h >= 0 {
			end = q + h
		}
		b.WriteString(tok[pos:q])
		b.WriteString(giveBack(tok[q:end]))
		pos = end
	}
	if pos == 0 {
		return tok
	}
	b.WriteString(tok[pos:])
	return b.String()
}

// giveBack returns the trailing run of ' " ` ) ] } , ; . of a deleted query,
// minus each closing bracket that an opening one inside the query matches
// (`?k={k}` gives back nothing, `?q=(a))` gives back one ")").
func giveBack(del string) string {
	keep := len(del)
	for keep > 0 && strings.IndexByte("'\"`)]},;.", del[keep-1]) >= 0 {
		keep--
	}
	run := del[keep:]
	if run == "" {
		return ""
	}
	var drop [3]int // matched ), ], } to drop from the run's left
	for k, pair := range [3]string{"()", "[]", "{}"} {
		open, cls := strings.Count(del, pair[:1]), strings.Count(del[:keep], pair[1:])
		drop[k] = max(0, open-cls)
	}
	var b strings.Builder
	for i := 0; i < len(run); i++ {
		if k := strings.IndexByte(")]}", run[i]); k >= 0 && drop[k] > 0 {
			drop[k]--
			continue
		}
		b.WriteByte(run[i])
	}
	return b.String()
}

// capBytes keeps the first n bytes of s and marks the cut.
func capBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + truncated
}

func (r *Redactor) mask(re *regexp.Regexp, s string) string {
	return re.ReplaceAllStringFunc(s, func(string) string {
		r.counts.ExcerptRedactions++
		return redacted
	})
}
