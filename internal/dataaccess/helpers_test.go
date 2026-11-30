package dataaccess

import (
	"fmt"
	"strings"
	"testing"
	"unicode"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// px parses a compact expression such as `self.containers[C.users].query_items(q, key="k")`
// into a syntax.Expr: names, `.attr`, calls, subscripts, "string" literals, `k=v`
// keyword arguments and `?` for ExprOther.
func px(t testing.TB, s string) syntax.Expr {
	t.Helper()
	p := &exprParser{src: s}
	e := p.expr()
	p.skip()
	if p.err != nil || p.pos != len(p.src) {
		t.Fatalf("px(%q): err %v at %d", s, p.err, p.pos)
	}
	return e
}

type exprParser struct {
	src string
	pos int
	err error
}

func (p *exprParser) skip() {
	for p.pos < len(p.src) && p.src[p.pos] == ' ' {
		p.pos++
	}
}

func (p *exprParser) peek() byte {
	p.skip()
	if p.pos < len(p.src) {
		return p.src[p.pos]
	}
	return 0
}

func (p *exprParser) ident() string {
	p.skip()
	start := p.pos
	for p.pos < len(p.src) {
		r := rune(p.src[p.pos])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			break
		}
		p.pos++
	}
	if start == p.pos && p.err == nil {
		p.err = fmt.Errorf("identifier expected")
	}
	return p.src[start:p.pos]
}

func (p *exprParser) expr() syntax.Expr {
	var e syntax.Expr
	switch c := p.peek(); {
	case c == '"':
		end := strings.IndexByte(p.src[p.pos+1:], '"')
		if end < 0 {
			p.err = fmt.Errorf("unterminated string")
			return e
		}
		e = syntax.Expr{Kind: syntax.ExprString, Text: p.src[p.pos+1 : p.pos+1+end]}
		p.pos += end + 2
	case c == '?':
		p.pos++
		e = syntax.Expr{Kind: syntax.ExprOther}
	default:
		e = syntax.Expr{Kind: syntax.ExprName, Text: p.ident()}
	}
	for p.err == nil {
		switch p.peek() {
		case '.':
			p.pos++
			recv := e
			e = syntax.Expr{Kind: syntax.ExprAttr, Text: p.ident(), Recv: &recv}
		case '(':
			p.pos++
			call := syntax.Expr{Kind: syntax.ExprCall}
			switch e.Kind {
			case syntax.ExprName:
				call.Text = e.Text
			case syntax.ExprAttr:
				call.Text, call.Recv = e.Text, e.Recv
			default:
				recv := e
				call.Recv = &recv
			}
			call.Args = p.args(')')
			e = call
		case '[':
			p.pos++
			recv := e
			e = syntax.Expr{Kind: syntax.ExprSubscript, Recv: &recv, Args: p.args(']')}
		default:
			return e
		}
	}
	return e
}

func (p *exprParser) args(end byte) []syntax.Expr {
	var out []syntax.Expr
	if p.peek() == end {
		p.pos++
		return out
	}
	for p.err == nil {
		save := p.pos
		key := ""
		if c := p.peek(); c != '"' && c != '?' {
			id := p.ident()
			if p.peek() == '=' {
				p.pos++
				key = id
			} else {
				p.pos = save
			}
		}
		a := p.expr()
		a.Key = key
		out = append(out, a)
		switch p.peek() {
		case ',':
			p.pos++
		case end:
			p.pos++
			return out
		default:
			p.err = fmt.Errorf("',' or %q expected", end)
		}
	}
	return out
}

func TestPx(t *testing.T) {
	cases := []string{
		`self.containers[C.users].query_items(q, key="k")`,
		`containers(Names.Users).UpsertItemAsync(x)`,
		`f()`,
		`?`,
	}
	for _, c := range cases {
		if got := px(t, c).String(); got != c {
			t.Errorf("px(%q).String() = %q", c, got)
		}
	}
}

// fileBuilder builds a syntax.FileResult by hand.
type fileBuilder struct {
	t  testing.TB
	fr syntax.FileResult
}

func pyFile(t testing.TB, path, module string) *fileBuilder {
	return &fileBuilder{t: t, fr: syntax.FileResult{Path: path, Language: "python", Package: module}}
}

func csFile(t testing.TB, path, namespace string) *fileBuilder {
	return &fileBuilder{t: t, fr: syntax.FileResult{Path: path, Language: "csharp", Package: namespace}}
}

func (b *fileBuilder) sym(name, kind, receiver string) int {
	scip := b.fr.Language + " " + b.fr.Package + " " + receiver + "#" + name
	b.fr.Symbols = append(b.fr.Symbols, parser.Symbol{
		Name: name, Kind: kind, Package: b.fr.Package, Receiver: receiver,
		Language: b.fr.Language, Scip: scip, Roles: 1, FilePath: b.fr.Path,
		LineStart: len(b.fr.Symbols)*100 + 1, LineEnd: len(b.fr.Symbols)*100 + 99,
	})
	return len(b.fr.Symbols) - 1
}

// class adds a class symbol; receiver is the enclosing class chain ("" at top level).
func (b *fileBuilder) class(name, receiver string) int { return b.sym(name, "class", receiver) }

// method adds a method of class chain recv.
func (b *fileBuilder) method(recv, name string) int { return b.sym(name, "method", recv) }

func (b *fileBuilder) fn(name string) int { return b.sym(name, "func", "") }

// call adds a call fact (and the RefCall the extractor would add).
func (b *fileBuilder) call(from, line int, expr string) *fileBuilder {
	e := px(b.t, expr)
	if e.Kind != syntax.ExprCall {
		b.t.Fatalf("call %q is not a call", expr)
	}
	b.fr.Calls = append(b.fr.Calls, syntax.Call{FromSymbol: from, Expr: e, Line: line})
	b.fr.Refs = append(b.fr.Refs, syntax.Reference{Kind: syntax.RefCall, FromSymbol: from, Name: e.Text, Line: line})
	return b
}

func (b *fileBuilder) assign(from, line int, target, expr string) *fileBuilder {
	b.fr.Assigns = append(b.fr.Assigns, syntax.Assign{FromSymbol: from, Target: target, Value: px(b.t, expr), Line: line})
	return b
}

func (b *fileBuilder) imp(name, imported, member string) *fileBuilder {
	b.fr.Refs = append(b.fr.Refs, syntax.Reference{Kind: syntax.RefImport, FromSymbol: -1, Name: name, Imported: imported, Member: member, Line: 1})
	return b
}

func (b *fileBuilder) constant(class, name, value string, line int) *fileBuilder {
	b.fr.Constants = append(b.fr.Constants, syntax.Constant{Class: class, Name: name, Value: value, Line: line})
	return b
}

func (b *fileBuilder) scip(i int) string { return b.fr.Symbols[i].Scip }

// callEdge is an inferred calls edge from -> to.
func callEdge(from, to string) resolve.Edge {
	return resolve.Edge{Language: "python", SourceScip: from, TargetScip: to,
		EdgeType: resolve.EdgeCalls, ConfidenceClass: resolve.ClassInferred, Confidence: 0.8, Candidates: 1}
}

// testDecl is a declaration shaped like the fixture's, under the module
// `pkg` (Python) and namespace `Acme.Data` (C#).
func testDecl() *config.DataDeclaration {
	return &config.DataDeclaration{
		Stores: []config.DataStore{
			{Kind: "cosmos", Databases: []string{"main", "archive"}},
			{Kind: "docstore",
				SDKMethods:       config.DataSDKMethods{Read: []string{"find", "find_one"}, Write: []string{"insert_one"}},
				ContainerGetters: []config.DataGetter{{Call: "collection"}}},
		},
		Catalogs: []config.DataCatalog{
			{Language: "python", Class: "pkg.catalog.C", Kind: "cosmos"},
			{Language: "csharp", Class: "Acme.Data.Names", Kind: "cosmos"},
			{Language: "csharp", Class: "Acme.Data.Outer.Names", Kind: "cosmos"},
		},
		AccessClasses: []config.DataAccessClass{
			{Language: "python", Class: "pkg.db.MainDb", Kind: "cosmos", Database: "main",
				Inner: map[string]string{"archive": "pkg.db.ArchiveDb"},
				Methods: []config.DataMethod{
					{Name: "query", ContainerArg: config.DataArg{Pos: 0}, Direction: "read"},
					{Name: "upsert", ContainerArg: config.DataArg{Pos: 1}, Direction: "write"},
					{Name: "merge", ContainerArg: config.DataArg{Pos: 0}, Direction: "readwrite"},
					{Name: "partition_key", ContainerArg: config.DataArg{Pos: 0}, Direction: "none"},
					{Name: "fetch", ContainerArg: config.DataArg{Key: "container"}, Direction: "read"},
				},
				ContainerGetters: []config.DataGetter{{Subscript: "containers"}}},
			{Language: "python", Class: "pkg.db.ArchiveDb", Kind: "cosmos", Database: "archive",
				Methods: []config.DataMethod{
					{Name: "query", ContainerArg: config.DataArg{Pos: 0}, Direction: "read"},
				},
				ContainerGetters: []config.DataGetter{{Subscript: "containers"}}},
			{Language: "csharp", Class: "Acme.Data.Records", Kind: "cosmos", Database: "main",
				Methods: []config.DataMethod{
					{Name: "QueryAsync", ContainerArg: config.DataArg{Pos: 0}, Direction: "read"},
				},
				ContainerGetters: []config.DataGetter{{Call: "containers"}}},
		},
		Exclude: config.DataExclude{
			Classes: []string{"pkg.local.LocalCache"},
			Modules: []string{"pkg.migrations"},
			Paths:   []string{"**/vendored/**"},
		},
	}
}

func compileT(t testing.TB, d *config.DataDeclaration, cap int) *Compiled {
	t.Helper()
	c, err := Compile(d, cap)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return c
}

// row renders an access compactly for comparisons:
// `file:line from=<sym> <direction> <class> <kind>/<database>/<name or catalog#member> [via=.. hops=n] [cands=a,b]`.
func row(fr []syntax.FileResult, a Access) string {
	from := "-"
	for _, f := range fr {
		if f.Path == a.File && a.FromSymbol >= 0 && a.FromSymbol < len(f.Symbols) {
			s := f.Symbols[a.FromSymbol]
			from = s.Name
			if s.Receiver != "" {
				from = s.Receiver + "." + s.Name
			}
		}
	}
	node := a.Node.Name
	if a.Node.Catalog != "" {
		node = a.Node.Catalog + "#" + a.Node.Member
	}
	s := fmt.Sprintf("%s:%d from=%s %s %s %s/%s/%s", a.File, a.Line, from, a.Direction, a.Class, a.Node.Kind, a.Node.Database, node)
	if a.Via != "" || a.Hops != 0 || a.ViaScip != "" {
		s += fmt.Sprintf(" via=%s hops=%d", a.Via, a.Hops)
	}
	if len(a.CandidateDatabases) > 0 {
		s += " cands=" + strings.Join(a.CandidateDatabases, ",")
	}
	return s
}

func rows(fr []syntax.FileResult, res Result) []string {
	out := make([]string, 0, len(res.Accesses))
	for _, a := range res.Accesses {
		out = append(out, row(fr, a))
	}
	return out
}

func files(bs ...*fileBuilder) []syntax.FileResult {
	out := make([]syntax.FileResult, len(bs))
	for i, b := range bs {
		out[i] = b.fr
	}
	return out
}

func wantRows(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("accesses:\n got:\n  %s\n want:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}
