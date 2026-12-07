package httpeval

import (
	"regexp"
	"sort"
	"strings"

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
// line where the call starts; Method is empty when it cannot be read.
func ExtractCalls(f FileText) []RawCall {
	s := newSrcText(f)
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
// is at open. It returns false when the argument is missing.
func callAt(s srcText, start, open, urlIdx int, method string) (RawCall, bool) {
	args, _ := parseArgs(s.text, open, urlIdx+1)
	if len(args) <= urlIdx || args[urlIdx].text == "" {
		return RawCall{}, false
	}
	u := args[urlIdx].text
	if k := strings.TrimSpace(strings.SplitN(u, "=", 2)[0]); (k == "url" || k == "uri") && strings.Contains(u, "=") && !strings.HasPrefix(u, "=") {
		u = strings.TrimSpace(strings.SplitN(u, "=", 2)[1])
	}
	return RawCall{Ref: Ref{Line: s.line(start)}, Method: method, URLExpr: collapse(u)}, true
}

var (
	pyCallRe    = regexp.MustCompile(`\b(requests|httpx|(?i:\w*(?:session|client)\w*))\.(get|post|put|patch|delete|head|options|request)\(`)
	csCallRe    = regexp.MustCompile(`\b\w+\.(GetFromJsonAsync|PostAsJsonAsync|PutAsJsonAsync|PatchAsJsonAsync|GetStringAsync|GetStreamAsync|GetByteArrayAsync|Get|Post|Put|Patch|Delete)(Async)?\s*(?:<[^()]*>)?\s*\(`)
	csRequestRe = regexp.MustCompile(`new\s+HttpRequestMessage\(\s*HttpMethod\.(\w+)\s*,`)
	goCallRe    = regexp.MustCompile(`\bhttp\.(Get|Post|PostForm|Head)\(`)
	goRequestRe = regexp.MustCompile(`\bhttp\.NewRequest(WithContext)?\(`)
)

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
			if c, ok := callAt(s, m[0], m[1]-1, 1, method); ok {
				out = append(out, c)
			}
			continue
		}
		if c, ok := callAt(s, m[0], m[1]-1, 0, strings.ToUpper(verb)); ok {
			out = append(out, c)
		}
	}
	return out
}

func csharpCalls(s srcText) []RawCall {
	var out []RawCall
	for _, m := range csCallRe.FindAllStringSubmatchIndex(s.text, -1) {
		verb := s.text[m[2]:m[3]]
		method := "GET"
		for _, v := range []string{"Post", "Put", "Patch", "Delete"} {
			if strings.HasPrefix(verb, v) {
				method = strings.ToUpper(v)
			}
		}
		if c, ok := callAt(s, m[0], m[1]-1, 0, method); ok {
			out = append(out, c)
		}
	}
	for _, m := range csRequestRe.FindAllStringSubmatchIndex(s.text, -1) {
		open := strings.IndexByte(s.text[m[0]:], '(') + m[0]
		if c, ok := callAt(s, m[0], open, 1, strings.ToUpper(s.text[m[2]:m[3]])); ok {
			out = append(out, c)
		}
	}
	sortCalls(out)
	return out
}

func goCalls(s srcText) []RawCall {
	var out []RawCall
	for _, m := range goCallRe.FindAllStringSubmatchIndex(s.text, -1) {
		method := map[string]string{"Get": "GET", "Post": "POST", "PostForm": "POST", "Head": "HEAD"}[s.text[m[2]:m[3]]]
		if c, ok := callAt(s, m[0], m[1]-1, 0, method); ok {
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
		if c, ok := callAt(s, m[0], m[1]-1, off+1, method); ok {
			out = append(out, c)
		}
	}
	sortCalls(out)
	return out
}

func sortCalls(cs []RawCall) {
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].Line < cs[j].Line })
}
