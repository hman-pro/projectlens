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
	privateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----(?:.*?-----END [A-Z ]*PRIVATE KEY-----|.*)`)
	bearer     = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	jwtShaped  = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
	// connPassword is a connection-string password (`Password=…;`). The
	// value may not start with '=', so `password == x` is code, not a match.
	connPassword = regexp.MustCompile(`(?i)\b(password|pwd|pw)\s*=\s*[^=;"'\s][^;"'\s]*`)
	quotedToken  = regexp.MustCompile("\"[A-Za-z0-9+/=_-]{32,}\"|'[A-Za-z0-9+/=_-]{32,}'|`[A-Za-z0-9+/=_-]{32,}`")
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
// Before any of that, a connection-string password (`Password=`, `Pwd=` or
// `Pw=` and its value up to ';', a quote or whitespace) becomes
// `Password=[REDACTED]`, so the userinfo rule never cuts inside a password
// holding an '@'. A quoted literal is one token: whitespace inside '…', "…"
// or `…` does not end it (see tokenEnd).
//
// Private-key blocks (also truncated), Bearer tokens, JWT-shaped tokens and
// quoted strings of 32 or more base64/hex characters are then replaced by
// [REDACTED]. The result is capped at 65536 bytes plus "[TRUNCATED]", after
// redaction.
func (r *Redactor) Excerpt(s string) string {
	if mayHoldPassword(s) {
		s = connPassword.ReplaceAllStringFunc(s, func(m string) string {
			r.counts.ExcerptRedactions++
			return connPassword.ReplaceAllString(m, "$1="+redacted)
		})
	}
	out, n, amb := stripTokens(s)
	r.counts.URLsStripped += n
	r.counts.ExcerptRedactions += amb
	return capBytes(r.maskAll(out), maxExcerptBytes)
}

// mayHoldPassword reports whether s has a "pw" or "pa" (any case), which
// every connPassword keyword starts with; a byte scan spares the regexp most
// text.
func mayHoldPassword(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i]|0x20 == 'p' && (s[i+1]|0x20 == 'w' || s[i+1]|0x20 == 'a') {
			return true
		}
	}
	return false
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
// tokens it replaced by "[REDACTED]". Tokens are found by tokenEnd, so a
// quoted literal holding whitespace is one token.
//
// A changed token whose result would not scan back as one token ending in the
// same quote state (a deleted opening quote leaves a closing one that opens a
// literal) becomes "[REDACTED]" instead, counted as ambiguous, so a second
// pass sees the same tokens and changes nothing.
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
		j, open := tokenEnd(s, i)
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
		if out != tok {
			if e, o := tokenEnd(out, 0); e != len(out) || (o && !open) || (!o && open && j < len(s) && !isLineBreak(s[j])) {
				if !ambiguousAt(tok) {
					n--
					amb++
				}
				out = redacted
			}
		}
		b.WriteString(out)
		i = j
	}
	return b.String(), n, amb
}

// tokenEnd returns the end of the Excerpt token that starts at s[i] and
// whether it ends inside an open quoted literal. A token ends at a line break,
// or at whitespace (any Unicode space) outside a literal. A literal opens at a
// ', " or ` that literalOpens accepts and closes at the same quote; inside ' and
// " a backslash escapes the next character (never a line break). An
// unbalanced quote therefore merges at most the rest of its line. One forward
// pass: linear in the token's length.
func tokenEnd(s string, i int) (int, bool) {
	var q byte
	start := i
	for j := i; j < len(s); {
		if isLineBreak(s[j]) {
			return j, q != 0
		}
		c, w := utf8.DecodeRuneInString(s[j:])
		switch {
		case q == 0 && unicode.IsSpace(c):
			return j, false
		case q != 0 && c == '\\' && q != '`':
			if j+1 < len(s) && !isLineBreak(s[j+1]) {
				_, w2 := utf8.DecodeRuneInString(s[j+1:])
				w += w2
			}
		case q != 0 && c == rune(q):
			q = 0
		case q == 0 && (c == '\'' || c == '"' || c == '`') && literalOpens(s, start, j):
			q = byte(c)
		}
		j += w
	}
	return len(s), q != 0
}

func isLineBreak(c byte) bool { return c == '\n' || c == '\r' }

// openerPrev lists the characters after which a quote opens a literal (an
// operator or punctuation, as in `f("`, `= '`, `[\“, `$"`, `@"`).
const openerPrev = "([{=,:;+!&|<>?$@*%"

// literalOpens reports whether the quote at s[j] (in the token starting at
// start) opens a literal: at the token start, after an openerPrev character,
// or after a one- or two-letter string prefix (f, r, b, u: f"…", rb'…') that
// itself stands at the token start or after an openerPrev character. A quote
// after a word character, ')', ']', '}' or '/' opens nothing, so `don't`, a
// stripped `db"` or `[REDACTED]"` never merges the rest of a line.
func literalOpens(s string, start, j int) bool {
	if j == start || strings.IndexByte(openerPrev, s[j-1]) >= 0 {
		return true
	}
	k := j
	for k > start && j-k < 2 && strings.IndexByte("fFrRbBuU", s[k-1]) >= 0 {
		k--
	}
	return k < j && (k == start || strings.IndexByte(openerPrev, s[k-1]) >= 0)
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
