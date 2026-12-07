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
// one strip when that changed it. An ambiguous value (ambiguousAt) becomes
// "[REDACTED]" whole. Otherwise userinfo goes by dropUserinfo, then
// everything from the first "?" or "#" to the end of the value (query and
// fragment; a "?" before the first "://" is a query too, as in
// `/login?next=https://...`).
//
// The result is capped at 8192 bytes plus "[TRUNCATED]", after stripping, so a
// credential straddling the cap is never cut free of its "@".
func (r *Redactor) URL(s string) string {
	out := stripValue(s)
	if out != s {
		r.counts.URLsStripped++
	}
	return capBytes(out, maxURLBytes)
}

// Excerpt redacts code or prose. Each whitespace-delimited token is treated
// once. An ambiguous token (ambiguousAt) becomes "[REDACTED]" plus the
// give-back described below, counted as one excerpt redaction. Otherwise (one
// URL strip counted per changed token) userinfo goes by
// dropUserinfo (`x="admin:pw@db"` becomes `db"`); then everything from the
// first query or fragment to the token end goes, except that its trailing run
// of ' " ` ) ] } , ; . is given back (`get("http://h/x?a=1")` keeps its `")`),
// less closing brackets matched inside the deleted part (`?k={k}` gives back no
// "}"). The query or fragment starts at the first "?" or "#" after the
// token's first "://", or at the first "?" or "#" followed by a query-shaped
// name and "=" (`/orders?id=`, `#access_token=`, `?a[0]=`), whichever comes
// first. Code such as `x?.Foo()`, `cond?a:b`, `#include` or `"#fff"` stays.
// Everything after the start goes, so a later URL in the same token goes too.
//
// Private-key blocks (also truncated), Bearer tokens, JWT-shaped tokens and
// quoted strings of 32 or more base64/hex characters are then replaced by
// [REDACTED]. The result is capped at 65536 bytes plus "[TRUNCATED]", after
// redaction.
func (r *Redactor) Excerpt(s string) string {
	out, n, amb := stripTokens(s)
	r.counts.URLsStripped += n
	r.counts.ExcerptRedactions += amb
	return capBytes(r.maskAll(out), maxExcerptBytes)
}

// configValue redacts one kept config value: the URL rule, then Excerpt's
// token rule and masks, then the 8192-byte URL cap, so a token-like literal
// straddling the cap is masked whole. One URL strip is counted when either
// rule changed the value. ReadConfig drops ambiguous values before this, so
// neither rule meets one here.
func (r *Redactor) configValue(s string) string {
	u := stripValue(s)
	out, n, amb := stripTokens(u)
	if u != s || n > 0 {
		r.counts.URLsStripped++
	}
	r.counts.ExcerptRedactions += amb
	return capBytes(r.maskAll(out), maxURLBytes)
}

// ambiguousAt reports whether s holds an '@' whose role cannot be told, so the
// value or token fails closed (FR-009). Two cases:
//   - an '@' after the first '/', '?' or '#' that follows the first "://": it
//     may sit in the path, query, fragment or a password, or belong to a later
//     URL (`http://h/x?e=a@b` would otherwise keep "b" as its host);
//   - the userinfo rule (dropUserinfo) would cut at an '@' that a '?' or '#'
//     precedes: the cut would remove the '?' and leave the query behind
//     (`h:1/cb?e=a@b&token=S` would keep "b&token=S").
//
// Whenever dropUserinfo cuts, its last cut ends at the last '@' of s, so the
// second case checks only the text before that '@'. Linear in len(s).
func ambiguousAt(s string) bool {
	if i := strings.Index(s, "://"); i >= 0 {
		p := i + 3
		if k := strings.IndexAny(s[p:], "/?#"); k >= 0 && strings.IndexByte(s[p+k:], '@') >= 0 {
			return true
		}
	}
	at := strings.LastIndexByte(s, '@')
	if at < 0 || strings.IndexAny(s[:at], "?#") < 0 {
		return false
	}
	out, _ := dropUserinfo(s)
	return out != s // a cut always removes the '@', so a changed s means a cut
}

// stripValue applies URL's userinfo, query and fragment rule to one value.
func stripValue(s string) string {
	if ambiguousAt(s) {
		return redacted
	}
	out, _ := dropUserinfo(s)
	if q := strings.IndexAny(out, "?#"); q >= 0 {
		out = out[:q]
	}
	return out
}

// stripTokens applies Excerpt's per-token rule in one linear walk and returns
// the result, the number of tokens it stripped and the number of ambiguous
// tokens it replaced by "[REDACTED]".
func stripTokens(s string) (string, int, int) {
	var b strings.Builder
	b.Grow(len(s))
	n, amb := 0, 0
	for i := 0; i < len(s); {
		c, w := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(c) {
			b.WriteString(s[i : i+w])
			i += w
			continue
		}
		j := strings.IndexFunc(s[i:], unicode.IsSpace)
		if j < 0 {
			j = len(s)
		} else {
			j += i
		}
		tok := s[i:j]
		var out string
		switch {
		case ambiguousAt(tok):
			out = redacted + giveBack(tok)
			amb++
		default:
			if out = stripToken(tok); out != tok {
				n++
			}
		}
		b.WriteString(out)
		i = j
	}
	return b.String(), n, amb
}

// maskAll replaces private keys, Bearer tokens, JWT-shaped tokens and quoted
// 32+ character base64/hex strings, counting each.
func (r *Redactor) maskAll(s string) string {
	s = r.mask(privateKey, s)
	s = r.mask(bearer, s)
	s = r.mask(jwtShaped, s)
	return quotedToken.ReplaceAllStringFunc(s, func(m string) string {
		r.counts.ExcerptRedactions++
		return m[:1] + redacted + m[len(m)-1:]
	})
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

// stripToken applies Excerpt's userinfo, query and fragment rule to one token.
func stripToken(tok string) string {
	tok, p := dropUserinfo(tok)
	cut := queryShaped(tok)
	if p > 0 {
		if q := strings.IndexAny(tok[p:], "?#"); q >= 0 && (cut < 0 || p+q < cut) {
			cut = p + q
		}
	}
	if cut < 0 {
		return tok
	}
	return tok[:cut] + giveBack(tok[cut:])
}

// queryShaped returns the index of the first "?" or "#" in tok followed by a
// query-shaped name and "=" (`^[A-Za-z0-9_.\-\[\]%/]*[A-Za-z0-9_\-\]%]=`), or
// -1. Neither "?" nor "#" is a name character, so each name run is scanned
// once: linear in len(tok).
func queryShaped(tok string) int {
	for i := 0; i < len(tok); i++ {
		if tok[i] != '?' && tok[i] != '#' {
			continue
		}
		j := i + 1
		for j < len(tok) && isNameByte(tok[j]) {
			j++
		}
		if j > i+1 && j < len(tok) && tok[j] == '=' && isNameEnd(tok[j-1]) {
			return i
		}
		i = j - 1
	}
	return -1
}

// isNameByte reports whether c may appear in a query-shaped name.
func isNameByte(c byte) bool {
	return isNameEnd(c) || c == '.' || c == '[' || c == '/'
}

// isNameEnd reports whether c may end a query-shaped name (just before "=").
func isNameEnd(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		c == '_' || c == '-' || c == ']' || c == '%'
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
