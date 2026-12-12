package httpeval

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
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

// part is one piece of a URL expression: a string literal or an opaque
// expression (a variable, call or lookup) whose text is kept for config lookup.
type part struct {
	lit    string
	expr   string
	isExpr bool
	wrap   bool // from a wrapper's own URL expression, read in Caller.wscope
}

var sprintfVerb = regexp.MustCompile(`%[-+# 0-9.*]*[a-zA-Z%]`)

// ResolvePath turns a caller's URL expression into a normalised path
// (variable parts become {}). For a wrapper caller the bound argument
// (Caller.URLExpr) is substituted for the wrapper's parameter in the raw
// call's expression (Wrapper.URLExpr). It reports false when the expression
// cannot be resolved: a leading variable that matches no config value, an
// absolute URL whose host is no host of cfg, a host or variable host part, a
// wrapper whose parameter is not found, or no literal path segment at all. It
// never matches on a literal suffix alone. A prepared caller (Res set)
// resolves from Res.Full and ignores cfg.
func ResolvePath(c Caller, cfg []ConfigValue) (string, bool) {
	return resolvePath(c, cfg, configHosts(cfg))
}

// resolvePath is ResolvePath with an explicit host set; a nil set disables the
// external-host check. A prepared caller (Res set) resolves from Res.Full and
// cfg is not read.
func resolvePath(c Caller, cfg []ConfigValue, hosts map[string]bool) (string, bool) {
	if c.Res != nil {
		return finishPath(c.Res.Full, hosts)
	}
	full, ok := joinCaller(c, cfg)
	if !ok {
		return "", false
	}
	return finishPath(full, hosts)
}

// joinCaller joins the caller's URL expression into one URL before
// normalisation: the config base for a leading variable, constants
// substituted, {} for every other opaque part. It reports false when the
// expression is empty, a wrapper's parameter is not found, or a leading
// variable names no config value.
func joinCaller(c Caller, cfg []ConfigValue) (string, bool) {
	parts, ok := callerParts(c)
	if !ok || len(parts) == 0 {
		return "", false
	}
	var sb strings.Builder
	// slashed: the config base ended in "/" and no literal has followed it
	// yet; a relative literal then keeps that "/" instead of gluing on.
	slashed := false
	for i, p := range parts {
		switch {
		case !p.isExpr:
			if slashed && p.lit != "" && !strings.ContainsAny(p.lit[:1], "/?#") {
				sb.WriteByte('/')
			}
			slashed = slashed && p.lit == ""
			sb.WriteString(p.lit)
		case i == 0:
			v, ok := configBase(p.expr, cfg)
			if !ok {
				return "", false
			}
			sb.WriteString(strings.TrimRight(v, "/"))
			slashed = strings.HasSuffix(v, "/")
		default:
			slashed = false
			sb.WriteString("{}")
		}
	}
	return sb.String(), true
}

// finishPath checks a joined URL's host against hosts (nil turns the check
// off), normalises it and requires a literal path segment.
func finishPath(full string, hosts map[string]bool) (string, bool) {
	if full == "" {
		return "", false
	}
	if strings.Contains(full, "://") {
		host := hostOf(full)
		if host == "" || strings.ContainsAny(host, "{}") || hosts != nil && !hosts[host] {
			return "", false
		}
	}
	path := Normalize(full)
	for _, s := range strings.Split(path, "/") {
		if s != "" && !strings.Contains(s, "{}") {
			return path, true
		}
	}
	return "", false
}

// callerParts parses the caller's URL expression, substituting the bound
// argument into the wrapper's expression for a wrapper caller, and replaces
// every name that resolves to a path constant (read in its own scope) by the
// constant's value.
func callerParts(c Caller) ([]part, bool) {
	parts, ok := rawCallerParts(c)
	for i, p := range parts {
		if p.isExpr {
			if v, found := c.consts.lookupIn(p.expr, c.partScope(p)); found {
				parts[i] = part{lit: v, wrap: p.wrap}
			}
		}
	}
	return parts, ok
}

// partScope is the scope a part's names are read in.
func (c Caller) partScope(p part) nameScope {
	if p.wrap {
		return c.wscope
	}
	return c.scope
}

func rawCallerParts(c Caller) ([]part, bool) {
	if c.valParts != nil {
		return slices.Clone(c.valParts), true
	}
	if c.Wrapper == nil {
		return parseExpr(strings.TrimSpace(c.URLExpr)), true
	}
	bound := parseExpr(strings.TrimSpace(c.URLExpr))
	var out []part
	found := false
	for _, p := range parseExpr(strings.TrimSpace(c.Wrapper.URLExpr)) {
		if p.isExpr && c.Wrapper.Param != "" && strings.TrimSpace(p.expr) == c.Wrapper.Param {
			out = append(out, bound...)
			found = true
			continue
		}
		p.wrap = true
		out = append(out, p)
	}
	return out, found
}

// hostOf returns the lower-cased host name (no port, no userinfo) of an
// absolute URL, or of a bare host[:port][/path].
func hostOf(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	if i := strings.LastIndex(u, "@"); i >= 0 {
		u = u[i+1:]
	}
	if i := strings.LastIndex(u, ":"); i >= 0 {
		u = u[:i]
	}
	return strings.ToLower(u)
}

// ConfigHosts is the set of hosts named by the workspace config values.
func ConfigHosts(cfg []ConfigValue) map[string]bool { return configHosts(cfg) }

// configHosts is the set of hosts named by the workspace config values.
func configHosts(cfg []ConfigValue) map[string]bool {
	hosts := map[string]bool{}
	for _, v := range cfg {
		if h := hostOf(v.Value); h != "" {
			hosts[h] = true
		}
	}
	return hosts
}

// tokens splits s on non-alphanumerics and camelCase boundaries, lower-cased.
func tokens(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(s)
	for i, r := range rs {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if unicode.IsUpper(r) && i > 0 && (unicode.IsLower(rs[i-1]) ||
				unicode.IsUpper(rs[i-1]) && i+1 < len(rs) && unicode.IsLower(rs[i+1])) {
				flush()
			}
			cur = append(cur, r)
		default:
			flush()
		}
	}
	flush()
	return out
}

var (
	dottedName = regexp.MustCompile(`^[A-Za-z_]\w*(\.[A-Za-z_]\w*)*$`)
	indexExpr  = regexp.MustCompile(`^[A-Za-z_]\w*(\.[A-Za-z_]\w*)*(\[\s*("[^"]*"|'[^']*')\s*\])+$`)
	getterExpr = regexp.MustCompile(`^[A-Za-z_]\w*(\.[A-Za-z_]\w*)*(<[^<>()]*>)?\(\s*("[^"]*"|'[^']*')\s*\)$`)
)

// baseShape reports whether expr is an accepted config reference: a bare or
// dotted name, an index expression, or a getter whose only argument is a
// literal key.
func baseShape(expr string) bool {
	e := strings.TrimSpace(expr)
	return dottedName.MatchString(e) || indexExpr.MatchString(e) || getterExpr.MatchString(e)
}

// configBase maps a variable or lookup expression to the one config value
// whose key's last two segments appear, as whole tokens in order and
// contiguous, in the expression's tokens (BILLING_BASE_URL ~
// services.billing.base_url). Keys need at least two segments and values a
// scheme; several matches must agree.
func configBase(expr string, cfg []ConfigValue) (string, bool) {
	v, _, ok := configBaseKey(expr, cfg)
	return v, ok
}

// configBaseKey is configBase that also reports the matched key (the
// smallest one when several keys agree on the value).
func configBaseKey(expr string, cfg []ConfigValue) (value, key string, found bool) {
	if !baseShape(expr) {
		return "", "", false
	}
	name := tokens(expr)
	for _, v := range cfg {
		if !strings.Contains(v.Value, "://") || !keyMatches(name, v.Key) {
			continue
		}
		if found && v.Value != value {
			return "", "", false
		}
		if !found || v.Key < key {
			key = v.Key
		}
		value, found = v.Value, true
	}
	return value, key, found
}

func keyMatches(name []string, key string) bool {
	segs := strings.Split(key, ".")
	if len(segs) < 2 {
		return false
	}
	var run []string
	for _, s := range segs[len(segs)-2:] {
		run = append(run, tokens(s)...)
	}
	if len(run) == 0 {
		return false
	}
	for i := 0; i+len(run) <= len(name); i++ {
		match := true
		for j, t := range run {
			if name[i+j] != t {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// parseExpr splits a URL expression into literal and opaque parts: string
// literals (with f-string and C# interpolation holes), top-level "+"
// concatenation and Go fmt.Sprintf with a literal format.
func parseExpr(e string) []part {
	if e == "" {
		return nil
	}
	if args, ok := sprintfArgs(e); ok {
		return sprintfParts(args)
	}
	ops := splitTop(e, '+', false)
	var out []part
	for _, op := range ops {
		out = append(out, operandParts(strings.TrimSpace(op))...)
	}
	return out
}

func sprintfArgs(e string) ([]string, bool) {
	const pre = "fmt.Sprintf("
	if !strings.HasPrefix(e, pre) || !strings.HasSuffix(e, ")") {
		return nil, false
	}
	args := splitTop(e[len(pre):len(e)-1], ',', false)
	if len(args) == 0 {
		return nil, false
	}
	for i := range args {
		args[i] = strings.TrimSpace(args[i])
	}
	return args, true
}

func sprintfParts(args []string) []part {
	fmtParts := operandParts(args[0])
	if len(fmtParts) != 1 || fmtParts[0].isExpr {
		return []part{{expr: strings.Join(args, ","), isExpr: true}}
	}
	format, rest := fmtParts[0].lit, args[1:]
	var out []part
	last, n := 0, 0
	for _, loc := range sprintfVerb.FindAllStringIndex(format, -1) {
		if lit := format[last:loc[0]]; lit != "" {
			out = append(out, part{lit: lit})
		}
		last = loc[1]
		if format[loc[0]:loc[1]] == "%%" {
			out = append(out, part{lit: "%"})
			continue
		}
		expr := ""
		if n < len(rest) {
			expr = rest[n]
		}
		n++
		out = append(out, part{expr: expr, isExpr: true})
	}
	if lit := format[last:]; lit != "" {
		out = append(out, part{lit: lit})
	}
	return out
}

// operandParts reads one operand: a quoted literal (optionally f/$/r/@
// prefixed) or an opaque expression.
func operandParts(op string) []part {
	i := 0
	for i < len(op) && i < 3 && strings.ContainsRune("fFrRbBuU$@", rune(op[i])) {
		i++
	}
	prefix := strings.ToLower(op[:i])
	if i < len(op) && len(op)-i >= 2 && (op[i] == '"' || op[i] == '\'' || op[i] == '`') && skipString(op, i) == len(op)-1 && op[len(op)-1] == op[i] {
		q := op[i]
		body := op[i+1 : len(op)-1]
		if strings.HasPrefix(op[i:], string(q)+string(q)+string(q)) {
			if len(op)-i < 6 {
				// an opener or a stub such as """, never a complete literal
				return []part{{expr: op, isExpr: true}}
			}
			if !strings.HasSuffix(op, string(q)+string(q)+string(q)) {
				return []part{{expr: op, isExpr: true}}
			}
			body = op[i+3 : len(op)-3]
		}
		if strings.ContainsAny(prefix, "f$") {
			return interpolate(body)
		}
		return []part{{lit: body}}
	}
	return []part{{expr: op, isExpr: true}}
}

// interpolate splits an interpolated string body on {expr} holes; {{ and }}
// are escaped braces.
func interpolate(body string) []part {
	var out []part
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			out = append(out, part{lit: lit.String()})
			lit.Reset()
		}
	}
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case c == '{' && i+1 < len(body) && body[i+1] == '{':
			lit.WriteByte('{')
			i++
		case c == '}' && i+1 < len(body) && body[i+1] == '}':
			lit.WriteByte('}')
			i++
		case c == '{':
			depth, j := 1, i+1
			for ; j < len(body) && depth > 0; j++ {
				switch body[j] {
				case '{':
					depth++
				case '}':
					depth--
				}
			}
			flush()
			end := j - 1
			if depth > 0 {
				end = len(body) // unterminated hole: the rest is the expression
			}
			out = append(out, part{expr: body[i+1 : end], isExpr: true})
			i = j - 1
		default:
			lit.WriteByte(c)
		}
	}
	flush()
	return out
}

// pathTail is the path that follows the last opaque part of the caller's URL
// (a variable with no known value, such as a wrapper's self.url): everything
// after it must be literal text or an interpolation standing in a path
// segment (directly after a "/"). It reports false unless the tail starts
// with "/" and holds a non-placeholder segment. It only informs model
// deciders; the rules decider never uses it. A prepared caller returns
// Res.Tail.
func pathTail(c Caller) (string, bool) {
	if c.Res != nil {
		return c.Res.Tail, c.Res.Tail != ""
	}
	parts, ok := callerParts(c)
	if !ok {
		return "", false
	}
	var sb strings.Builder
	for _, p := range parts {
		switch {
		case !p.isExpr:
			sb.WriteString(p.lit)
		case strings.HasSuffix(sb.String(), "/"):
			sb.WriteString("{}")
		default:
			if strings.ContainsAny(sb.String(), "?#") {
				return "", false
			}
			sb.Reset()
		}
	}
	tail := sb.String()
	if !strings.HasPrefix(tail, "/") || strings.Contains(tail, "://") {
		return "", false
	}
	path := Normalize(tail)
	for _, s := range strings.Split(path, "/") {
		if s != "" && !strings.Contains(s, "{}") {
			return path, true
		}
	}
	return "", false
}
