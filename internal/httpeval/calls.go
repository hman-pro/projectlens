package httpeval

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/hman-pro/projectlens/internal/classifier"
)

// snippetRadius is the number of lines kept on each side of a call.
const snippetRadius = 20

// Snippet returns the lines within snippetRadius of line, clipped to the
// enclosing symbol (or to the file for top-level code).
func Snippet(f FileText, line int) string {
	lo, hi := snippetBounds(f, line)
	if lo > hi {
		return ""
	}
	return strings.Join(f.Lines[lo-1:hi], "\n")
}

// snippetBounds is the line range (1-based, inclusive) Snippet returns; lo is
// the first line's number. lo > hi means an empty snippet.
func snippetBounds(f FileText, line int) (lo, hi int) {
	lo, hi = line-snippetRadius, line+snippetRadius
	if s, ok := f.Enclosing(line); ok {
		lo, hi = max(lo, s.Start), min(hi, s.End)
	}
	return max(lo, 1), min(hi, len(f.Lines))
}

// ExtractCalls finds HTTP client calls in one file by pattern. Line is the
// line where the call starts; Method is empty when it cannot be read. In C#
// and Python a call whose URL is a plain string literal without "/" is not
// kept (notURL), except in C# on an HTTP-like receiver, through a *JsonAsync
// extension or in a new HttpRequestMessage; in C# a bare synchronous verb
// counts only on an HTTP-like receiver (httpReceiver).
func ExtractCalls(f FileText) []RawCall {
	s := codeText(f)
	var out []RawCall
	switch f.Language {
	case classifier.LangGo:
		out = goCalls(s)
	case classifier.LangCSharp:
		out = csharpCalls(s)
	case classifier.LangPython:
		out = pythonCalls(s)
	}
	for i := range out {
		c := &out[i]
		c.Member, c.File, c.Language = f.Member, f.Path, f.Language
		if sym, ok := f.Enclosing(c.Line); ok {
			c.Symbol = sym
		} else {
			c.TopLevel = true
		}
	}
	return out
}

// callAt builds a call from the argument at index urlIdx of the call whose "("
// is at open. It returns false when the argument is missing. The call's urlPos
// is where the URL value starts, past any url=/uri= keyword.
func callAt(s srcText, start, open, urlIdx int, method string, csharp bool) (RawCall, bool) {
	args, _ := parseArgs(s.text, open, urlIdx+1)
	if len(args) <= urlIdx || args[urlIdx].text == "" {
		return RawCall{}, false
	}
	u := args[urlIdx].text
	skip := 0
	if k := strings.TrimSpace(strings.SplitN(u, "=", 2)[0]); (k == "url" || k == "uri") && strings.Contains(u, "=") && !strings.HasPrefix(u, "=") {
		rest := strings.SplitN(u, "=", 2)[1]
		skip = strings.Index(u, "=") + 1 + len(rest) - len(strings.TrimLeft(rest, " \t\r\n"))
		u = strings.TrimSpace(rest)
	} else if m := csNamedArgRe.FindString(u); csharp && m != "" && !strings.HasPrefix(u[strings.Index(u, ":")+1:], ":") {
		skip = len(m) // a C# "name:" argument, not "global::X"
	}
	return RawCall{Ref: Ref{Line: s.line(start)}, Method: method, URLExpr: collapse(u),
		urlPos: s.pos(args[urlIdx].start + skip)}, true
}

// csNamedArgRe matches the "name:" prefix of a C# named argument and the
// spaces after it.
var csNamedArgRe = regexp.MustCompile(`^[A-Za-z_]\w*\s*:\s*`)

var (
	pyCallRe    = regexp.MustCompile(`\b(requests|httpx|(?i:\w*(?:session|client)\w*))\.(get|post|put|patch|delete|head|options|request)\(`)
	csCallRe    = regexp.MustCompile(`\b(\w+)\.(GetFromJsonAsync|PostAsJsonAsync|PutAsJsonAsync|PatchAsJsonAsync|GetStringAsync|GetStreamAsync|GetByteArrayAsync|Get|Post|Put|Patch|Delete)(Async)?\s*(?:<[^()]*>)?\s*\(`)
	csRequestRe = regexp.MustCompile(`new\s+HttpRequestMessage\(\s*HttpMethod\.(\w+)\s*,`)
	goCallRe    = regexp.MustCompile(`\bhttp\.(Get|Post|PostForm|Head)\(`)
	goRequestRe = regexp.MustCompile(`\bhttp\.NewRequest(WithContext)?\(`)
)

// httpReceiver reports whether a C# receiver name looks like an HTTP client:
// its last name segment (split on "_", digits and camel case) is http,
// client, api or rest, or any segment is http (httpClient, _apiClient,
// billingApi, _httpService). A bare synchronous Get/Post/Put/Patch/Delete
// counts only on such a receiver: the verbs alone are common cache,
// repository and config methods (_cache.Get<T>("k"), _repo.Delete(id)), and a
// word merely containing one of them (rapidCache, _apiRepository) is not one.
func httpReceiver(name string) bool {
	segs := nameSegments(name)
	if len(segs) == 0 {
		return false
	}
	switch segs[len(segs)-1] {
	case "http", "client", "api", "rest":
		return true
	}
	return slices.Contains(segs, "http")
}

// nameSegments splits an identifier into lowercase words on "_", digits and
// camel case; an acronym run ends before its last capital when a lowercase
// letter follows (HTTPClient → http, client).
func nameSegments(name string) []string {
	var segs []string
	rs := []rune(name)
	start := -1
	flush := func(end int) {
		if start >= 0 && end > start {
			segs = append(segs, strings.ToLower(string(rs[start:end])))
		}
		start = -1
	}
	for i, r := range rs {
		if !unicode.IsLetter(r) {
			flush(i)
			continue
		}
		if start >= 0 && unicode.IsUpper(r) {
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsUpper(prev) && nextLower {
				flush(i)
			}
		}
		if start < 0 {
			start = i
		}
	}
	flush(len(rs))
	return segs
}

// notURL reports whether a URL argument is a plain string literal (no
// interpolation or concatenation) holding neither "/" nor "://": a session
// field, cache or config key ("user_id", "k", "Billing:Url"), not a URL.
func notURL(expr string) bool {
	lit, ok := literal(strings.TrimPrefix(expr, "@"))
	return ok && !strings.Contains(lit, "/")
}

// keepCall appends c unless its URL argument is notURL.
func keepCall(out []RawCall, c RawCall) []RawCall {
	if notURL(c.URLExpr) {
		return out
	}
	return append(out, c)
}

func pythonCalls(s srcText) []RawCall {
	var out []RawCall
	for _, m := range pyCallRe.FindAllStringSubmatchIndex(s.text, -1) {
		verb := s.text[m[4]:m[5]]
		if verb == "request" {
			args, _ := parseArgs(s.text, m[1]-1, 2)
			if len(args) < 2 {
				continue
			}
			lit, ok := literal(args[0].text)
			method := ""
			if ok {
				method = strings.ToUpper(lit)
			}
			if c, ok := callAt(s, m[0], m[1]-1, 1, method, false); ok {
				out = keepCall(out, c)
			}
			continue
		}
		if c, ok := callAt(s, m[0], m[1]-1, 0, strings.ToUpper(verb), false); ok {
			out = keepCall(out, c)
		}
	}
	return out
}

func csharpCalls(s srcText) []RawCall {
	var out []RawCall
	for _, m := range csCallRe.FindAllStringSubmatchIndex(s.text, -1) {
		verb := s.text[m[4]:m[5]]
		httpRecv := httpReceiver(s.text[m[2]:m[3]])
		if !strings.HasSuffix(verb, "Async") && m[6] < 0 && !httpRecv {
			continue // a bare sync verb on a receiver that does not look like an HTTP client
		}
		method := "GET"
		for _, v := range []string{"Post", "Put", "Patch", "Delete"} {
			if strings.HasPrefix(verb, v) {
				method = strings.ToUpper(v)
			}
		}
		if c, ok := callAt(s, m[0], m[1]-1, 0, method, true); ok {
			// On an HTTP-like receiver or through an HttpClient-only *JsonAsync
			// extension, a slash-less literal is a relative URL against the
			// client's base address ("health"), not a key.
			if httpRecv || strings.HasSuffix(verb, "JsonAsync") {
				out = append(out, c)
			} else {
				out = keepCall(out, c)
			}
		}
	}
	for _, m := range csRequestRe.FindAllStringSubmatchIndex(s.text, -1) {
		open := strings.IndexByte(s.text[m[0]:], '(') + m[0]
		if c, ok := callAt(s, m[0], open, 1, strings.ToUpper(s.text[m[2]:m[3]]), true); ok {
			out = append(out, c) // an HttpRequestMessage URI is a URL even without "/"
		}
	}
	sortCalls(out)
	return out
}

func goCalls(s srcText) []RawCall {
	var out []RawCall
	for _, m := range goCallRe.FindAllStringSubmatchIndex(s.text, -1) {
		method := map[string]string{"Get": "GET", "Post": "POST", "PostForm": "POST", "Head": "HEAD"}[s.text[m[2]:m[3]]]
		if c, ok := callAt(s, m[0], m[1]-1, 0, method, false); ok {
			out = append(out, c)
		}
	}
	for _, m := range goRequestRe.FindAllStringSubmatchIndex(s.text, -1) {
		off := 0
		if m[2] >= 0 {
			off = 1 // NewRequestWithContext(ctx, method, url, ...)
		}
		args, _ := parseArgs(s.text, m[1]-1, off+2)
		method := ""
		if len(args) > off {
			a := args[off].text
			if lit, ok := literal(a); ok {
				method = strings.ToUpper(lit)
			} else if v, ok := strings.CutPrefix(a, "http.Method"); ok {
				method = strings.ToUpper(v)
			}
		}
		if c, ok := callAt(s, m[0], m[1]-1, off+1, method, false); ok {
			out = append(out, c)
		}
	}
	sortCalls(out)
	return out
}

func sortCalls(cs []RawCall) {
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].Line < cs[j].Line })
}
