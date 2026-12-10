package httpeval

import (
	"regexp"
	"strings"

	"github.com/hman-pro/projectlens/internal/classifier"
)

// fnInfo is what path-source classification reads of the function holding a
// call: its parameters and the bare names its body assigns, split into those
// assigned before the call line and those assigned anywhere. The zero value
// (known false) is code outside every function.
type fnInfo struct {
	known            bool
	params           map[string]bool
	before, anywhere map[string]bool
}

// fnInfoAt reads the function enclosing line in f. A class body, a module
// variable and top-level code are not functions.
func fnInfoAt(f FileText, line int) fnInfo {
	sym, ok := f.Enclosing(line)
	if !ok || typeName(f.Language, sym.Signature) != "" {
		return fnInfo{}
	}
	sig := sym.Signature
	if f.Language == classifier.LangPython {
		loc := pyDefSig.FindStringIndex(sig)
		if loc == nil {
			return fnInfo{}
		}
		sig = sig[loc[0]:]
	}
	fi := fnInfo{known: true, params: map[string]bool{}, before: map[string]bool{}, anywhere: map[string]bool{}}
	for _, n := range paramNames(f.Language, sig) {
		fi.params[n] = true
	}
	for ln := max(sym.Start, 1); ln <= sym.End && ln <= len(f.Lines); ln++ {
		l := f.Lines[ln-1]
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "//") || strings.HasPrefix(t, "#") {
			continue
		}
		if m := assignLine.FindStringSubmatch(l); m != nil {
			fi.anywhere[m[1]] = true
			if ln < line {
				fi.before[m[1]] = true
			}
		}
	}
	return fi
}

// joinPattern joins the caller's URL expression like joinCaller, but with "*"
// for every opaque part (an unresolved leading variable included) and without
// failing. It also reports the config key the leading variable resolved
// through, and the lower-cased host of the joined URL when it is absolute with
// a literal host.
func joinPattern(c Caller, cfg []ConfigValue) (pattern, baseKey, baseHost string) {
	parts, ok := callerParts(c)
	if !ok || len(parts) == 0 {
		return "*", "", ""
	}
	var sb strings.Builder
	slashed := false
	star := func() {
		if s := sb.String(); !strings.HasSuffix(s, "*") {
			sb.WriteByte('*')
		}
	}
	for i, p := range parts {
		switch {
		case !p.isExpr:
			if slashed && p.lit != "" && !strings.ContainsAny(p.lit[:1], "/?#") {
				sb.WriteByte('/')
			}
			slashed = slashed && p.lit == ""
			sb.WriteString(p.lit)
		case i == 0:
			if v, k, ok := configBaseKey(p.expr, cfg); ok {
				sb.WriteString(strings.TrimRight(v, "/"))
				slashed = strings.HasSuffix(v, "/")
				baseKey = k
				continue
			}
			star()
		default:
			slashed = false
			star()
		}
	}
	full := sb.String()
	if strings.Contains(full, "://") {
		if h := hostOf(full); h != "" && !strings.ContainsAny(h, "*{}") {
			baseHost = h
		}
		rest := full[strings.Index(full, "://")+3:]
		if j := strings.Index(rest, "/"); j >= 0 {
			full = rest[j:]
		} else {
			full = ""
		}
	}
	if i := strings.IndexAny(full, "?#"); i >= 0 {
		full = full[:i]
	}
	if full == "" {
		full = "*"
	}
	return full, baseKey, baseHost
}

var (
	callExprRe = regexp.MustCompile(`^([A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*)\s*(?:<[^()]*>)?\(.*\)$`)
	headIdent  = regexp.MustCompile(`^[A-Za-z_]\w*`)
	fieldHead  = regexp.MustCompile(`^(?:self|this|cls)\.([A-Za-z_]\w*)`)
	csFieldRe  = regexp.MustCompile(`^(?:_|m_)\w*$`)
)

// classifySource names where the first opaque part of an unresolved call's
// URL comes from (research R3): the part is a call result, a field, a
// parameter or a local of the function holding the call, or unknown. For a
// wrapper caller the part is the bound argument's (the wrapper's own opaque
// parts are not read). A leading variable that resolved through config is not
// opaque.
func classifySource(c Caller, cfg []ConfigValue) (source, name string) {
	parts, _ := callerParts(c)
	expr := ""
	for i, p := range parts {
		if !p.isExpr || p.wrap {
			continue
		}
		if i == 0 {
			if _, ok := configBase(p.expr, cfg); ok {
				continue
			}
		}
		expr = strings.TrimSpace(p.expr)
		break
	}
	if expr == "" || !c.fn.known {
		return SourceUnknown, ""
	}
	if m := callExprRe.FindStringSubmatch(expr); m != nil {
		callee := m[1]
		return SourceCallResult, callee[strings.LastIndex(callee, ".")+1:]
	}
	if m := fieldHead.FindStringSubmatch(expr); m != nil {
		return SourceField, m[1]
	}
	head := headIdent.FindString(expr)
	switch {
	case head == "":
		return SourceUnknown, ""
	case c.fn.params[head]:
		return SourceParameter, head
	case c.fn.before[head]:
		return SourceLocal, head
	case c.Language == classifier.LangCSharp && csFieldRe.MatchString(head) && !c.fn.anywhere[head]:
		return SourceField, head
	}
	return SourceUnknown, ""
}
