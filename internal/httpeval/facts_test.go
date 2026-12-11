package httpeval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// scipOf is the synthetic SCIP id the fact tests give a symbol.
func scipOf(member, name string) string { return "scip " + member + " " + name }

// scipFixtureCorpus is fixtureCorpus with the server files' symbols typed in
// and every symbol (call-site callers included) given a synthetic SCIP id.
func scipFixtureCorpus(t *testing.T) *Corpus {
	t.Helper()
	c := fixtureCorpus(t)
	syms := map[string][]SymbolSpan{
		"main.go": {{ID: 21, Name: "main", Signature: "func main()", Start: 8, End: 15}},
		"admin.go": {
			{ID: 22, Name: "adminMux", Signature: "func adminMux() *http.ServeMux", Start: 6, End: 10},
			{ID: 23, Name: "itemStats", Signature: "func itemStats(w http.ResponseWriter, r *http.Request)", Start: 12, End: 14},
		},
		"items.go": {
			{ID: 24, Name: "getItem", Signature: "func getItem(w http.ResponseWriter, r *http.Request)", Start: 8, End: 10},
			{ID: 25, Name: "listReviews", Signature: "func listReviews(w http.ResponseWriter, r *http.Request)", Start: 12, End: 14},
		},
		"Controllers/InvoicesController.cs": {
			{ID: 31, Name: "InvoicesController", Signature: "public class InvoicesController : ControllerBase", Start: 7, End: 20},
			{ID: 32, Name: "Get", Signature: "public IActionResult Get(int id)", Start: 10, End: 13},
			{ID: 33, Name: "Create", Signature: "public IActionResult Create([FromBody] object invoice)", Start: 16, End: 19},
		},
	}
	for i := range c.Files {
		f := &c.Files[i]
		if s, ok := syms[f.Path]; ok {
			f.Symbols = s
		}
		for j := range f.Symbols {
			f.Symbols[j].Scip = scipOf(f.Member, f.Symbols[j].Name)
		}
	}
	for k, sites := range c.sites {
		for j := range sites {
			sites[j].Caller.Scip = scipOf(sites[j].Member, sites[j].Caller.Name)
		}
		c.sites[k] = sites
	}
	return c
}

// memberCorpus is the part of c belonging to one member, loaded under slug
// as the indexer loads a single member.
func memberCorpus(c *Corpus, member, slug string) *Corpus {
	out := &Corpus{Redactor: NewRedactor(), sites: map[symKey][]CallSite{}}
	for _, f := range c.Files {
		if f.Member == member {
			f.Member = slug
			out.Files = append(out.Files, f)
		}
	}
	for _, v := range c.Config {
		if v.Member == member {
			v.Member = slug
			out.Config = append(out.Config, v)
		}
	}
	for k, sites := range c.sites {
		if k.Member != member {
			continue
		}
		var cp []CallSite
		for _, s := range sites {
			s.Member = slug
			cp = append(cp, s)
		}
		out.sites[symKey{slug, k.ID}] = cp
	}
	return out
}

func factEndpointByLine(t *testing.T, fs MemberFacts, file string, line int) FactEndpoint {
	t.Helper()
	for _, e := range fs.Endpoints {
		if e.File == file && e.Line == line {
			return e
		}
	}
	t.Fatalf("no endpoint at %s:%d in %+v", file, line, fs.Endpoints)
	return FactEndpoint{}
}

// TestFactsFixtureHandlers: every fixture endpoint whose handler is a symbol
// carries that symbol's SCIP id, in each language.
func TestFactsFixtureHandlers(t *testing.T) {
	c := scipFixtureCorpus(t)
	for _, tc := range []struct {
		member, file string
		line         int
		key, scip    string
		methods      []string
	}{
		{"catalog-api", "main.go", 10, "/items/{}|getItem", scipOf("catalog-api", "getItem"), []string{"GET"}},
		{"catalog-api", "main.go", 11, "/items/{}/reviews|listReviews", scipOf("catalog-api", "listReviews"), []string{"GET"}},
		// http.StripPrefix around a call: anonymous, the enclosing function
		{"catalog-api", "main.go", 12, "/admin|main:*", scipOf("catalog-api", "main"), nil},
		{"catalog-api", "admin.go", 8, "/stats|itemStats", scipOf("catalog-api", "itemStats"), []string{"GET"}},
		{"billing-api", "Controllers/InvoicesController.cs", 9, "/api/invoices/{}|Get", scipOf("billing-api", "Get"), []string{"GET"}},
		{"billing-api", "Controllers/InvoicesController.cs", 15, "/api/invoices|Create", scipOf("billing-api", "Create"), []string{"POST"}},
		// a minimal-API lambda at top level has no handler symbol
		{"billing-api", "Program.cs", 6, "/health|" + TopLevel, "", []string{"GET"}},
	} {
		fs := ExtractFacts(memberCorpus(c, tc.member, tc.member), nil)
		e := factEndpointByLine(t, fs, tc.file, tc.line)
		if e.Key != tc.key || e.HandlerScip != tc.scip || !reflect.DeepEqual(e.Methods, tc.methods) {
			t.Errorf("%s:%s:%d = key %q scip %q methods %v; want %q %q %v",
				tc.member, tc.file, tc.line, e.Key, e.HandlerScip, e.Methods, tc.key, tc.scip, tc.methods)
		}
		if e.ShownTemplate == "" || e.Template == "" || e.Norm == "" || e.Language == "" {
			t.Errorf("%s:%d: display or matching fields missing: %+v", tc.file, tc.line, e)
		}
	}

	// Python decorators (FastAPI) resolve to the decorated function.
	rich := richCorpus()
	for i := range rich.Files {
		f := &rich.Files[i]
		if f.Path == "app.py" {
			for j, name := range []string{"get_order", "lines", "open_orders", "item", "open_post", "api_orders", "api_item"} {
				f.Symbols = append(f.Symbols, SymbolSpan{ID: int64(100 + j), Name: name, Start: 4 + 2*j, End: 4 + 2*j, Scip: scipOf("orders-svc", name)})
			}
		}
	}
	fs := ExtractFacts(memberCorpus(rich, "orders-svc", "orders-svc"), nil)
	for line, want := range map[int]string{3: "get_order", 5: "lines", 13: "api_orders"} {
		if e := factEndpointByLine(t, fs, "app.py", line); e.HandlerScip != scipOf("orders-svc", want) {
			t.Errorf("app.py:%d handler scip %q, want %s", line, e.HandlerScip, want)
		}
	}
	// open_orders (GET) and open_post (POST) share the route but not the
	// handler: two endpoints.
	if a, b := factEndpointByLine(t, fs, "app.py", 7), factEndpointByLine(t, fs, "app.py", 11); a.Key == b.Key {
		t.Errorf("different handlers folded: %q", a.Key)
	}
	// C# routes in the same member: the action's own method.
	if e := factEndpointByLine(t, fs, "Controllers/OrdersController.cs", 7); e.Key != "/api/orders/open|Open" {
		t.Errorf("C# key = %q", e.Key)
	}
}

// TestFactsHandlerSymbolRules pins the handler symbol choice: own file
// first; one candidate wins; several in the own file pick the span holding
// the line, else the nearest starting at or after it; several elsewhere pick
// nothing.
func TestFactsHandlerSymbolRules(t *testing.T) {
	src := strings.Join([]string{
		"from fastapi import FastAPI",             // 1
		"app = FastAPI()",                         // 2
		"def local(): ...",                        // 3
		"app.add_api_route(\"/a\", views.dup)",    // 4: argument name, two in other files: none
		"app.add_api_route(\"/b\", handlers.one)", // 5: argument name, one in another file
		"app.add_api_route(\"/c\", local)",        // 6: argument name, three here: none
		"@app.get(\"/e\")",                        // 7: decorated, dec before and after: nearest after
		"def dec(): ...",                          // 8
		"def local(): ...",                        // 9
		"def local(): ...",                        // 10
		"class V:",                                // 11
		"    def inner(self): ...",                // 12
		"    def inner(self):",                    // 13
		"        urls = [path(\"d/\", views.x)]",  // 14: enclosing method, three here: the one holding the line
		"    def inner(self): ...",                // 15
		"def dec(): ...",                          // 16
	}, "\n")
	sym := func(id int64, name string, start, end int) SymbolSpan {
		return SymbolSpan{ID: id, Name: name, Start: start, End: end, Scip: fmt.Sprintf("scip %s %d", name, id)}
	}
	c := &Corpus{Redactor: NewRedactor(), Files: []FileText{
		memFile("", "app.py", "python", src,
			sym(1, "local", 3, 3), sym(2, "dec", 8, 8), sym(3, "local", 9, 9), sym(4, "local", 10, 10), sym(5, "V", 11, 15),
			sym(6, "inner", 12, 12), sym(7, "inner", 13, 14), sym(8, "inner", 15, 15), sym(9, "dec", 16, 16)),
		memFile("", "views.py", "python", "def dup(): ...", sym(10, "dup", 1, 1)),
		memFile("", "views2.py", "python", "def dup(): ...", sym(11, "dup", 1, 1)),
		memFile("", "handlers.py", "python", "def one(): ...", SymbolSpan{ID: 12, Name: "one", Start: 1, End: 1, Scip: "scip one"}),
	}}
	fs := ExtractFacts(c, nil)
	for line, want := range map[int]string{
		4:  "",
		5:  "scip one",
		6:  "",
		7:  "scip dec 2",
		14: "scip inner 7",
	} {
		if e := factEndpointByLine(t, fs, "app.py", line); e.HandlerScip != want {
			t.Errorf("app.py:%d (%s) handler scip %q, want %q", line, e.Handler, e.HandlerScip, want)
		}
	}

	// Go handler arguments need a unique match, own file first; an anonymous
	// handler resolves to its enclosing function.
	gsrc := strings.Join([]string{
		"package main",          // 1
		"func routes() {",       // 2
		"\tr.Get(\"/u\", show)", // 3: show twice in other files: none
		"\tr.Get(\"/v\", list)", // 4: list here and elsewhere: the own file's
		"\tr.Get(\"/w\", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })", // 5: anonymous
		"}",              // 6
		"func list() {}", // 7
	}, "\n")
	g := &Corpus{Redactor: NewRedactor(), Files: []FileText{
		memFile("", "routes.go", "go", gsrc, sym(1, "routes", 2, 6), sym(2, "list", 7, 7)),
		memFile("", "a.go", "go", "package main\nfunc show() {}\nfunc list() {}", sym(3, "show", 2, 2), sym(4, "list", 3, 3)),
		memFile("", "b.go", "go", "package main\nfunc show() {}", sym(5, "show", 2, 2)),
	}}
	gfs := ExtractFacts(g, nil)
	for line, want := range map[int]string{3: "", 4: "scip list 2", 5: "scip routes 1"} {
		if e := factEndpointByLine(t, gfs, "routes.go", line); e.HandlerScip != want {
			t.Errorf("routes.go:%d (%s) handler scip %q, want %q", line, e.Handler, e.HandlerScip, want)
		}
	}
	if got := handlerName("pkg.views::ItemView.get()"); got != "get" {
		t.Errorf("handlerName = %q", got)
	}
	if got := handlerName("api/v1 handlers.item_detail"); got != "item_detail" {
		t.Errorf("handlerName = %q", got)
	}
}

// TestFactsFoldEndpoints: endpoints with one key fold into one, methods
// unioned (any method wins), the first by file and line kept for display.
func TestFactsFoldEndpoints(t *testing.T) {
	src := strings.Join([]string{
		"from fastapi import FastAPI",
		"app = FastAPI()",
		"app.add_api_route(\"/x/{id}\", h, methods=[\"post\"])", // 3
		"app.add_api_route(\"/x/{key}\", h, methods=[\"GET\"])", // 4
		"app.add_api_route(\"/x/{id}\", h, methods=[\"GET\"])",  // 5
		"app.add_api_route(\"/y\", g, methods=[\"GET\"])",       // 6
		"app.add_api_route(\"/y\", g)",                          // 7: any method
		"def h(id): ...",                                        // 8
		"def g(): ...",                                          // 9
	}, "\n")
	c := &Corpus{Redactor: NewRedactor(), Files: []FileText{memFile("", "app.py", "python", src,
		SymbolSpan{ID: 1, Name: "h", Start: 8, End: 8, Scip: "scip h"},
		SymbolSpan{ID: 2, Name: "g", Start: 9, End: 9, Scip: "scip g"})}}
	fs := ExtractFacts(c, nil)
	if len(fs.Endpoints) != 2 {
		t.Fatalf("endpoints = %+v", fs.Endpoints)
	}
	x, y := fs.Endpoints[0], fs.Endpoints[1]
	if x.Key != "/x/{}|h" || x.Line != 3 || x.Template != "/x/{id}" || !reflect.DeepEqual(x.Methods, []string{"GET", "POST"}) || x.HandlerScip != "scip h" {
		t.Errorf("x = %+v", x)
	}
	if y.Key != "/y|g" || y.Line != 6 || len(y.Methods) != 0 || y.HandlerScip != "scip g" {
		t.Errorf("y = %+v", y)
	}
	m := fs.Metrics
	if m.EndpointsExtracted != 5 || m.Endpoints != 2 || m.EndpointsFolded != 3 {
		t.Errorf("metrics = %+v", m)
	}
}

// TestFactsGoHandlersDoNotFold: anonymous GET and POST handlers on one route
// in one function, and one route wrapped around two handlers, stay apart.
func TestFactsGoHandlersDoNotFold(t *testing.T) {
	src := strings.Join([]string{
		"package main",
		"func routes() {",
		"\tr.Get(\"/a\", func(w http.ResponseWriter, r *http.Request) { w.Write(nil) })",  // 3
		"\tr.Post(\"/a\", func(w http.ResponseWriter, r *http.Request) { w.Write(nil) })", // 4
		"\tr.Get(\"/items\", auth(h.list))",                                               // 5
		"\tr.Post(\"/items\", auth(h.create))",                                            // 6
		"}",
	}, "\n")
	c := &Corpus{Redactor: NewRedactor(), Files: []FileText{memFile("", "routes.go", "go", src,
		SymbolSpan{ID: 1, Name: "routes", Start: 2, End: 7, Scip: "scip routes"})}}
	fs := ExtractFacts(c, nil)
	var keys []string
	for _, e := range fs.Endpoints {
		keys = append(keys, e.Key)
	}
	want := []string{"/a|routes:GET", "/a|routes:POST", "/items|h.list", "/items|h.create"}
	if !reflect.DeepEqual(keys, want) || fs.Metrics.EndpointsFolded != 0 {
		t.Errorf("keys = %v (folded %d), want %v", keys, fs.Metrics.EndpointsFolded, want)
	}
	if fs.Endpoints[0].HandlerScip != "scip routes" || fs.Endpoints[1].HandlerScip != "scip routes" {
		t.Errorf("anonymous handlers resolve to the enclosing function: %+v", fs.Endpoints[:2])
	}
}

// TestFactsCallsAndMetrics: callers are prepared, sorted by id, carry their
// enclosing symbol's SCIP id; config is kept as read; metrics count it all.
func TestFactsCallsAndMetrics(t *testing.T) {
	c := memberCorpus(scipFixtureCorpus(t), "storefront", "storefront")
	c.Stats = CorpusStats{FilesSkippedChanged: 2, FilesSkippedMissing: 1, ConfigDropped: 4}
	c.Files = append(c.Files, memFile("storefront", "shop/boot.py", "python",
		"import requests\nrequests.get(\"http://catalog-api:8080/items/1\")\n"))
	fs := ExtractFacts(c, nil)

	if !sort.SliceIsSorted(fs.Calls, func(i, j int) bool { return fs.Calls[i].ID() < fs.Calls[j].ID() }) {
		t.Error("calls not sorted by id")
	}
	byID := map[string]Caller{}
	for _, cl := range fs.Calls {
		byID[cl.ID()] = cl
		if cl.Res == nil {
			t.Errorf("%s: not prepared", cl.ID())
		}
	}
	wc := byID["storefront:shop/billing_client.py:11"]
	if wc.SymbolScip != scipOf("storefront", "show_invoice") || wc.Wrapper == nil || wc.Wrapper.SymbolScip != scipOf("storefront", "get_json") {
		t.Errorf("wrapper caller scip = %q, wrapper %+v", wc.SymbolScip, wc.Wrapper)
	}
	if rc := byID["storefront:shop/catalog_client.py:13"]; rc.SymbolScip != scipOf("storefront", "show_item") {
		t.Errorf("raw caller scip = %q", rc.SymbolScip)
	}
	if tl, ok := byID["storefront:shop/boot.py:2"]; !ok || tl.Symbol != TopLevel || tl.SymbolScip != "" {
		t.Errorf("top-level caller = %+v (ok %v)", tl, ok)
	}
	if !reflect.DeepEqual(fs.Config, c.Config) {
		t.Errorf("config = %+v, want %+v", fs.Config, c.Config)
	}
	m := fs.Metrics
	if m.FilesRead != len(c.Files) || m.FilesSkippedChanged != 2 || m.FilesSkippedMissing != 1 ||
		m.Calls != len(fs.Calls) || m.ConfigKept != len(c.Config) || m.ConfigDropped != 4 || m.Redaction != c.Redactor.Counts() {
		t.Errorf("metrics = %+v", m)
	}
	if m.Endpoints != 0 || len(fs.Endpoints) != 0 {
		t.Errorf("storefront has no endpoints: %+v", fs.Endpoints)
	}
}

// TestFactsIgnoreSlug: the indexer loads a member under slug "", and the
// facts are the same as under its workspace slug.
func TestFactsIgnoreSlug(t *testing.T) {
	c := scipFixtureCorpus(t)
	for _, member := range []string{"catalog-api", "billing-api", "storefront"} {
		named, blank := ExtractFacts(memberCorpus(c, member, member), nil), ExtractFacts(memberCorpus(c, member, ""), nil)
		if !reflect.DeepEqual(named.Endpoints, blank.Endpoints) || named.Metrics != blank.Metrics {
			t.Errorf("%s: endpoints or metrics depend on the slug\n named %+v\n blank %+v", member, named, blank)
		}
		if len(named.Calls) != len(blank.Calls) {
			t.Fatalf("%s: calls %d vs %d", member, len(named.Calls), len(blank.Calls))
		}
		for i := range named.Calls {
			a, b := named.Calls[i], blank.Calls[i]
			if a.File != b.File || a.Line != b.Line || a.SymbolScip != b.SymbolScip || !reflect.DeepEqual(a.Res, b.Res) {
				t.Errorf("%s: call %d differs\n named %+v\n blank %+v", member, i, a, b)
			}
		}
	}
}

// TestFactsCallerJSONRoundTrip: every prepared fixture caller, stored as JSON
// and read back, keeps its exported fields and decides exactly as before.
func TestFactsCallerJSONRoundTrip(t *testing.T) {
	c := scipFixtureCorpus(t)
	eps, _, _, _ := extractAll(c, nil)
	rules := NewRules(c.Config)
	hosts := configHosts(c.Config)
	cfgOf := map[string][]ConfigValue{}
	for _, v := range c.Config {
		cfgOf[v.Member] = append(cfgOf[v.Member], v)
	}
	n := 0
	for _, member := range []string{"catalog-api", "billing-api", "storefront"} {
		for _, cl := range ExtractFacts(memberCorpus(c, member, member), nil).Calls {
			n++
			id := cl.ID()
			stored := storedCopy(t, cl)
			want := cl
			want.consts, want.locals, want.scope, want.wscope, want.fn = nil, nil, nameScope{}, nameScope{}, fnInfo{}
			want.vq, want.vals = nil, nil
			if !reflect.DeepEqual(stored, want) {
				t.Errorf("%s: exported fields changed\n got  %+v\n want %+v", id, stored, want)
			}
			cfg := cfgOf[cl.Member]
			os, ss := Shortlist(cl, cfg, eps), Shortlist(stored, nil, eps)
			if a, b := ids(os), ids(ss); !reflect.DeepEqual(a, b) {
				t.Errorf("%s: shortlist %v vs %v", id, a, b)
			}
			oa := rules.Decide(context.Background(), Question{Caller: cl, Config: cfg, Candidates: os})
			sa := rules.Decide(context.Background(), Question{Caller: stored, Candidates: ss})
			if oa.Choice != sa.Choice {
				t.Errorf("%s: rules %s vs %s", id, oa.Choice, sa.Choice)
			}
			for _, h := range []map[string]bool{nil, hosts} {
				op, ook := resolvePath(cl, cfg, h)
				sp, sok := resolvePath(stored, nil, h)
				if op != sp || ook != sok {
					t.Errorf("%s: resolvePath %q,%v vs %q,%v", id, op, ook, sp, sok)
				}
			}
			ot, ook := pathTail(cl)
			st, sok := pathTail(stored)
			if ot != st || ook != sok {
				t.Errorf("%s: pathTail %q,%v vs %q,%v", id, ot, ook, st, sok)
			}
			or, om, _ := questionPath(cl, cfg, hosts)
			sr, sm, _ := questionPath(stored, nil, hosts)
			oq := Question{Caller: cl, Config: cfg, Candidates: os, resolved: or, resolvedMode: om}
			sq := Question{Caller: stored, Config: cfg, Candidates: ss, resolved: sr, resolvedMode: sm}
			if a, b := PromptMaterial(oq), PromptMaterial(sq); a != b {
				t.Errorf("%s: prompt material differs\n%s\n---\n%s", id, a, b)
			}
		}
	}
	if n == 0 {
		t.Fatal("fixture has no callers")
	}
}

func TestFactsVersion(t *testing.T) {
	if got := FactsVersion(); got != "4.1" {
		t.Errorf("FactsVersion = %q", got)
	}
}

// TestFactsFromRowsVersion1 reads callers stored by extractor version 1 (no
// state, pattern, source or base fields): the state is derived from Full and
// Segments and the other new fields stay empty (research R9).
func TestFactsFromRowsVersion1(t *testing.T) {
	b, err := os.ReadFile("testdata/callers_v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(b, &raws); err != nil {
		t.Fatal(err)
	}
	var rows storage.HTTPFacts
	for _, r := range raws {
		rows.Calls = append(rows.Calls, storage.HTTPCallRow{Caller: r})
	}
	f, err := FactsFromRows("svc", rows)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{StatePartial, StateResolved, StateUnresolved}
	if len(f.Calls) != len(want) {
		t.Fatalf("calls = %d", len(f.Calls))
	}
	for i, c := range f.Calls {
		r := c.Res
		if r.State != want[i] {
			t.Errorf("call %d: State = %q, want %q", i, r.State, want[i])
		}
		if wantSrc := map[string]string{StateResolved: "", StatePartial: SourceUnknown, StateUnresolved: SourceUnknown}[want[i]]; r.Source != wantSrc {
			t.Errorf("call %d: Source = %q, want %q", i, r.Source, wantSrc)
		}
		if r.Pattern != "" || r.SourceName != "" || r.BaseKey != "" || r.BaseHost != "" {
			t.Errorf("call %d: new fields not empty: %+v", i, r)
		}
	}
}

// TestFactsFromRowsVersion2 reads callers stored by extractor version 2 (no
// value-set fields): they keep their state and pattern and carry no value
// set, so they behave as spec 010 (T021).
func TestFactsFromRowsVersion2(t *testing.T) {
	b, err := os.ReadFile("testdata/callers_v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(b, &raws); err != nil {
		t.Fatal(err)
	}
	var rows storage.HTTPFacts
	for _, r := range raws {
		rows.Calls = append(rows.Calls, storage.HTTPCallRow{Caller: r})
	}
	f, err := FactsFromRows("svc", rows)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ state, pattern string }{{StatePartial, "*/xcoms/*"}, {StateResolved, ""}}
	for i, c := range f.Calls {
		r := c.Res
		if r.ValueSets || r.Closed || r.OpenReason != "" || len(r.Values) != 0 || len(r.Patterns) != 0 || r.OwnLocal {
			t.Errorf("call %d: value-set fields set: %+v", i, r)
		}
		if r.State != want[i].state || r.Pattern != want[i].pattern {
			t.Errorf("call %d: State/Pattern = %q/%q", i, r.State, r.Pattern)
		}
	}
	back, err := json.Marshal(f.Calls[0])
	if err != nil || strings.Contains(string(back), "value_sets") || strings.Contains(string(back), "closed") {
		t.Errorf("round trip adds value-set keys: %s %v", back, err)
	}
}
