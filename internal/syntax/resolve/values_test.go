package resolve_test

// Spec 011 value sets (research R6): fields, locals and string building
// blocks, over sources read by the real extractors. Each query is the first
// argument of the call on the line marked `# q:<name>` (Python) or
// `// q:<name>` (C#).

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

const valuesPy = `import requests
from app import settings

BASE = "/api"


class Base:
    def __init__(self):
        self.root = "/base"


class Client(Base):
    PREFIX = "/v1"

    def __init__(self, base):
        self.url = "/users"
        self.from_param = base
        self.ext = "/e"
        self.counter = "/c"
        self.counter += "/d"
        self.decl: str
        self.total = "/t"

    def reset(self):
        self.url = "/accounts"

    def field_two(self):
        requests.get(self.url)  # q:field-two

    def field_base(self):
        requests.get(self.root)  # q:field-base

    def field_param(self):
        requests.get(self.from_param)  # q:field-param

    def field_outside(self):
        requests.get(self.ext)  # q:field-outside

    def field_aug(self):
        requests.get(self.counter)  # q:field-aug

    def field_decl(self):
        requests.get(self.decl)  # q:field-decl

    def field_outside_aug(self):
        requests.get(self.total)  # q:field-outside-aug

    def class_const(self):
        requests.get(self.PREFIX + "/items")  # q:class-const


class Sub(Client):
    def m(self):
        self.root = "/sub"


def elsewhere(c):
    c.ext = "/x"
    c.total += "/z"


def local_branches(c):
    if c:
        url = "/a"
    else:
        url = "/b"
    requests.get(url)  # q:local-branches


def local_after():
    url = "/a"
    requests.get(url)  # q:local-after
    url = "/b"


def local_loop(items):
    for url in items:
        requests.get(url)  # q:local-loop


def local_with():
    with open("f") as url:
        requests.get(url)  # q:local-with


def local_tuple(p):
    url, other = p
    requests.get(url)  # q:local-tuple


def local_aug():
    url = "/a"
    url += "/b"
    requests.get(url)  # q:local-aug


def local_param(url):
    requests.get(url)  # q:local-param


def local_cond(c):
    requests.get("/a" if c else "/b")  # q:cond


def local_empty():
    url = ""
    requests.get(url)  # q:empty


def local_number():
    url = 5
    requests.get(url)  # q:number


def local_fstring(x):
    requests.get(f"{settings.BASE}/users/{str(x)}")  # q:fstring


def local_product(a, b):
    if a:
        host = "/x"
    else:
        host = "/y"
    if b:
        tail = "/1"
    else:
        tail = "/2"
    requests.get(host + "/mid" + tail)  # q:product


def local_number_part():
    n = 5
    requests.get(f"/items/{n}")  # q:number-part


def module_const():
    requests.get(BASE + "/users")  # q:module-const


def local_call():
    requests.get(make_url())  # q:call


def local_cycle():
    a = b
    b = a
    requests.get(a)  # q:cycle


def local_format(item_id):
    requests.get("{}/users/{id}".format(BASE, id="7"))  # q:format


def local_format_missing():
    requests.get("{}/{}/{{x}}".format(BASE))  # q:format-missing
`

const valuesCs = `using System.Collections.Generic;
using System.Net.Http;

namespace Acme.App
{
    public class BaseApi
    {
        protected string root;

        public BaseApi() { root = "/base"; }
    }

    public class Client : BaseApi
    {
        private const string Prefix = "/v1";
        private string url;
        private string fromParam;
        private string ext = "/e";
        private string counter = "/c";
        private string decl;
        private readonly HttpClient http;

        public Client(string b)
        {
            url = "/users";
            fromParam = b;
            counter += "/d";
        }

        public void Reset() { this.url = "/accounts"; }

        public void FieldTwo()
        {
            http.GetAsync(url); // q:field-two
        }

        public void FieldThis()
        {
            http.GetAsync(this.url); // q:field-this
        }

        public void FieldBase()
        {
            http.GetAsync(root); // q:field-base
        }

        public void FieldParam()
        {
            http.GetAsync(fromParam); // q:field-param
        }

        public void FieldOutside()
        {
            http.GetAsync(ext); // q:field-outside
        }

        public void FieldAug()
        {
            http.GetAsync(counter); // q:field-aug
        }

        public void FieldDecl()
        {
            http.GetAsync(decl); // q:field-decl
        }

        public void ClassConst()
        {
            http.GetAsync(Prefix + "/items"); // q:class-const
        }

        public void LocalBranches(bool c)
        {
            string u;
            if (c) { u = "/a"; } else { u = "/b"; }
            http.GetAsync(u); // q:local-branches
        }

        public void LocalAfter()
        {
            var u = "/a";
            http.GetAsync(u); // q:local-after
            u = "/b";
        }

        public void LocalLoop(string[] items)
        {
            foreach (var u in items)
            {
                http.GetAsync(u); // q:local-loop
            }
        }

        public void LocalOut(Dictionary<string, string> d)
        {
            d.TryGetValue("k", out var u);
            http.GetAsync(u); // q:local-out
        }

        public void LocalTuple((string, string) p)
        {
            var (u, v) = p;
            http.GetAsync(u); // q:local-tuple
        }

        public void LocalAug()
        {
            var u = "/a";
            u += "/b";
            http.GetAsync(u); // q:local-aug
        }

        public void LocalParam(string u)
        {
            http.GetAsync(u); // q:local-param
        }

        public void Cond(bool c)
        {
            http.GetAsync(c ? "/a" : "/b"); // q:cond
        }

        public void Empty()
        {
            var u = "";
            http.GetAsync(u); // q:empty
        }

        public void Interp(int[] ids)
        {
            http.GetAsync($"{Settings.Base}/users/{ids[0]}"); // q:interp
        }

        public void Product(bool a, bool b)
        {
            var host = a ? "/x" : "/y";
            var tail = b ? "/1" : "/2";
            http.GetAsync(host + "/mid" + tail); // q:product
        }

        public void Format()
        {
            http.GetAsync(string.Format("{0}/users/{1}", Prefix, "7")); // q:format
        }

        public void FormatMissing()
        {
            http.GetAsync(string.Format("{0}/{1}", Prefix)); // q:format-missing
        }
    }

    public class Sub : Client
    {
        public Sub() : base("x") { }

        public void M() { root = "/sub"; }
    }

    public class Other
    {
        public void Set(Client c) { c.ext = "/x"; }
    }
}
`

var markRe = regexp.MustCompile(`(?:#|//) q:(\S+)`)

// valueQueries returns, per marker of file rel's source, the query for the
// first argument of the call on the marked line.
func valueQueries(t *testing.T, fs []syntax.FileResult, rel, src string) map[string]resolve.ValueQuery {
	t.Helper()
	var fr *syntax.FileResult
	for i := range fs {
		if fs[i].Path == rel {
			fr = &fs[i]
		}
	}
	if fr == nil {
		t.Fatalf("no file %s", rel)
	}
	out := map[string]resolve.ValueQuery{}
	for i, l := range strings.Split(src, "\n") {
		m := markRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		found := false
		for _, c := range fr.Calls {
			if c.Line == i+1 && (c.Expr.Text == "get" || c.Expr.Text == "GetAsync") && len(c.ArgPos) > 0 {
				if found {
					t.Fatalf("%s: two HTTP calls on line %d", rel, i+1)
				}
				found = true
				out[m[1]] = resolve.ValueQuery{File: rel, Arg: c.ArgPos[0]}
			}
		}
		if !found {
			t.Fatalf("%s: no HTTP call on marked line %d", rel, i+1)
		}
	}
	return out
}

// showSet renders a value set compactly: "closed local:url own '/a' '/b'",
// "open unknown_binding field:x". A literal part is its text, a leaf
// <text> (<text>! for a call), an opaque part *.
func showSet(vs resolve.ValueSet) string {
	var b strings.Builder
	if vs.Closed {
		b.WriteString("closed")
	} else {
		b.WriteString("open " + vs.Reason)
	}
	if vs.Form != "" {
		fmt.Fprintf(&b, " %s:%s", vs.Form, vs.FormName)
	}
	if vs.OwnLocal {
		b.WriteString(" own")
	}
	for _, v := range vs.Values {
		b.WriteString(" '")
		for _, p := range v.Parts {
			switch p.Kind {
			case resolve.PartLit:
				b.WriteString(p.Text)
			case resolve.PartLeaf:
				b.WriteString("<" + p.Text + ">")
				if p.Call {
					b.WriteString("!")
				}
			case resolve.PartOpaque:
				b.WriteString("*")
			}
		}
		b.WriteString("'")
	}
	return b.String()
}

func runValues(t *testing.T, fs []syntax.FileResult, rel, src string, want map[string]string) {
	t.Helper()
	qs := valueQueries(t, fs, rel, src)
	var names []string
	var batch []resolve.ValueQuery
	for name := range want {
		q, ok := qs[name]
		if !ok {
			t.Fatalf("%s: no marker q:%s", rel, name)
		}
		names = append(names, name)
		batch = append(batch, q)
	}
	res := resolve.ResolveAll(fs, resolve.DefaultCap, false)
	got := res.Values.ValueSets(batch)
	if len(got) != len(batch) {
		t.Fatalf("%s: %d results for %d queries", rel, len(got), len(batch))
	}
	for i, name := range names {
		if s := showSet(got[i]); s != want[name] {
			t.Errorf("%s q:%s\n got  %s\n want %s", rel, name, s, want[name])
		}
	}
}

func TestValueSetsPython(t *testing.T) {
	fs := extractAll(t, []srcFile{{rel: "app/client.py", module: "app.client", project: "app", src: valuesPy}})
	runValues(t, fs, "app/client.py", valuesPy, map[string]string{
		"field-two":         "closed field:url '/accounts' '/users'",
		"field-base":        "closed field:root '/base' '/sub'",
		"field-param":       "open no_call_site field:from_param",
		"field-outside":     "open unknown_binding field:ext",
		"field-aug":         "open unknown_binding field:counter",
		"field-decl":        "open unknown_binding field:decl",
		"field-outside-aug": "open unknown_binding field:total",
		"class-const":       "closed own '/v1/items'",
		"local-branches":    "closed local:url own '/a' '/b'",
		"local-after":       "closed local:url own '/a' '/b'",
		"local-loop":        "open unknown_binding local:url",
		"local-with":        "open unknown_binding local:url",
		"local-tuple":       "open unknown_binding local:url",
		"local-aug":         "open unknown_binding local:url",
		"local-param":       "open no_call_site parameter:url",
		"cond":              "closed own '/a' '/b'",
		"empty":             "closed local:url own ''",
		"number":            "open unknown_binding local:url",
		"fstring":           "closed own '<settings.BASE>/users/*'",
		"product":           "closed local:host own '/x/mid/1' '/x/mid/2' '/y/mid/1' '/y/mid/2'",
		// A number in a string is its decimal text (ruling B).
		"number-part":    "closed local:n own '/items/5'",
		"module-const":   "closed own '/api/users'",
		"call":           "closed own '<make_url()>!'",
		"cycle":          "open unknown_binding local:a",
		"format":         "closed own '/api/users/7'",
		"format-missing": "closed own '/api/*/{x}'",
	})
}

func TestValueSetsCSharp(t *testing.T) {
	fs := extractAll(t, []srcFile{{rel: "src/App/Client.cs", project: "src/App", src: valuesCs}})
	runValues(t, fs, "src/App/Client.cs", valuesCs, map[string]string{
		"field-two":      "closed field:url '/accounts' '/users'",
		"field-this":     "closed field:url '/accounts' '/users'",
		"field-base":     "closed field:root '/base' '/sub'",
		"field-param":    "open unknown_binding field:fromParam",
		"field-outside":  "open unknown_binding field:ext",
		"field-aug":      "open unknown_binding field:counter",
		"field-decl":     "open unknown_binding field:decl",
		"class-const":    "closed own '/v1/items'",
		"local-branches": "closed local:u own '/a' '/b'",
		"local-after":    "closed local:u own '/a' '/b'",
		"local-loop":     "open unknown_binding local:u",
		"local-out":      "open unknown_binding local:u",
		"local-tuple":    "open unknown_binding local:u",
		"local-aug":      "open unknown_binding local:u",
		"local-param":    "open no_call_site parameter:u",
		"cond":           "closed own '/a' '/b'",
		"empty":          "closed local:u own ''",
		"interp":         "closed own '<Settings.Base>/users/*'",
		"product":        "closed local:host own '/x/mid/1' '/x/mid/2' '/y/mid/1' '/y/mid/2'",
		"format":         "closed own '/v1/users/7'",
		"format-missing": "closed own '/v1/*'",
	})
}

// manyValues is a Python function assigning n distinct literals to url.
func manyValues(n int) string {
	var b strings.Builder
	b.WriteString("import requests\n\n\ndef many(c):\n")
	for i := range n {
		fmt.Fprintf(&b, "    if c == %d:\n        url = \"/p%02d\"\n", i, i)
	}
	b.WriteString("    requests.get(url)  # q:many\n")
	return b.String()
}

func TestValueSetsCap(t *testing.T) {
	for _, tc := range []struct {
		n    int
		want string
	}{
		{resolve.MaxValues, "closed local:url own"},
		{resolve.MaxValues + 1, "open too_many_values local:url"},
	} {
		src := manyValues(tc.n)
		fs := extractAll(t, []srcFile{{rel: "many.py", module: "many", project: "app", src: src}})
		qs := valueQueries(t, fs, "many.py", src)
		got := resolve.ResolveAll(fs, resolve.DefaultCap, false).Values.ValueSets([]resolve.ValueQuery{qs["many"]})[0]
		if s := showSet(got); !strings.HasPrefix(s, tc.want) {
			t.Errorf("%d values: got %s, want prefix %s", tc.n, s, tc.want)
		}
		if got.Closed && len(got.Values) != tc.n {
			t.Errorf("%d values: got %d", tc.n, len(got.Values))
		}
	}
}

func TestValueSetsAmbiguousCall(t *testing.T) {
	src := "import requests\n\n\ndef f():\n    requests.get(\"/a\")  # q:one\n"
	fs := extractAll(t, []srcFile{{rel: "a.py", module: "a", project: "app", src: src}})
	q := valueQueries(t, fs, "a.py", src)["one"]

	idx := resolve.ResolveAll(fs, resolve.DefaultCap, false).Values
	missing := resolve.ValueQuery{File: "a.py", Arg: syntax.Pos{Line: q.Arg.Line, Col: q.Arg.Col + 1}}
	otherFile := resolve.ValueQuery{File: "b.py", Arg: q.Arg}
	got := idx.ValueSets([]resolve.ValueQuery{q, missing, otherFile})
	want := []string{"closed own '/a'", "open ambiguous_call", "open ambiguous_call"}
	for i := range want {
		if s := showSet(got[i]); s != want[i] {
			t.Errorf("query %d: got %s, want %s", i, s, want[i])
		}
	}

	// Two calls whose argument starts at the same position.
	fs[0].Calls = append(fs[0].Calls, fs[0].Calls...)
	got = resolve.ResolveAll(fs, resolve.DefaultCap, false).Values.ValueSets([]resolve.ValueQuery{q})
	if s := showSet(got[0]); s != "open ambiguous_call" {
		t.Errorf("duplicate position: got %s", s)
	}
}

// The value sets do not depend on the order of the files.
func TestValueSetsFileOrder(t *testing.T) {
	fs := extractAll(t, []srcFile{
		{rel: "app/client.py", module: "app.client", project: "app", src: valuesPy},
		{rel: "src/App/Client.cs", project: "src/App", src: valuesCs},
	})
	var qs []resolve.ValueQuery
	for _, f := range []struct{ rel, src string }{{"app/client.py", valuesPy}, {"src/App/Client.cs", valuesCs}} {
		for _, q := range valueQueries(t, fs, f.rel, f.src) {
			qs = append(qs, q)
		}
	}
	a := resolve.ResolveAll(fs, resolve.DefaultCap, false).Values.ValueSets(qs)
	rev := []syntax.FileResult{fs[1], fs[0]}
	b := resolve.ResolveAll(rev, resolve.DefaultCap, true).Values.ValueSets(qs)
	for i := range qs {
		if showSet(a[i]) != showSet(b[i]) {
			t.Errorf("query %v: %s vs %s", qs[i], showSet(a[i]), showSet(b[i]))
		}
	}
}

// ResolveAll's edges are Resolve's (withLinks false) and ResolveLinks' (true).
func TestResolveAllMatchesResolve(t *testing.T) {
	fs := extractAll(t, []srcFile{
		{rel: "app/client.py", module: "app.client", project: "app", src: valuesPy},
		{rel: "src/App/Client.cs", project: "src/App", src: valuesCs},
	})
	edges, stats := resolve.Resolve(fs, resolve.DefaultCap)
	all := resolve.ResolveAll(fs, resolve.DefaultCap, false)
	if !reflect.DeepEqual(edges, all.Edges) || !reflect.DeepEqual(stats, all.Stats) || all.Outbound != nil {
		t.Errorf("ResolveAll(false) differs from Resolve")
	}
	le, lo, lr, ls := resolve.ResolveLinks(fs, resolve.DefaultCap)
	all = resolve.ResolveAll(fs, resolve.DefaultCap, true)
	if !reflect.DeepEqual(le, all.Edges) || !reflect.DeepEqual(lo, all.Outbound) || !reflect.DeepEqual(lr, all.Reexports) || !reflect.DeepEqual(ls, all.Stats) {
		t.Errorf("ResolveAll(true) differs from ResolveLinks")
	}
	if len(edges) == 0 {
		t.Errorf("fixture resolves no edge")
	}
}

const probesPy = `import requests

NAME = "/n"
GNAME = "/g"


def null_part(c):
    sfx = None if c else "/v2"
    requests.get("/api" + sfx)  # q:null-part


def null_whole(c):
    u = None if c else "/v2"
    requests.get(u)  # q:null-whole


def splat(parts):
    requests.get("{}/{}/{}".format("/a", *parts, "/z"))  # q:splat


def splat_index(parts):
    requests.get("{0}/{2}".format("/a", *parts))  # q:splat-index


def dict_splat(kw):
    requests.get("{}/{x}".format("/a", **kw, x="/b"))  # q:dict-splat


def module_outside():
    requests.get(NAME)  # q:module-outside


def set_global():
    global GNAME
    GNAME = "/other"


def read_global():
    requests.get(GNAME)  # q:global


def counter():
    n = "/a"

    def bump():
        nonlocal n
        n = "/b"

    bump()
    requests.get(n)  # q:nonlocal


def outer():
    url = "/o"

    def inner():
        requests.get(url)  # q:closure

    return inner
`

// probesOtherPy binds NAME of probes.py from another module of another
// project of the member.
const probesOtherPy = `import app.probes as p

p.NAME = "/x"
`

const probesCs = `using System.Collections.Generic;
using System.Net.Http;

namespace Acme.App
{
    public class Probe
    {
        private readonly HttpClient http;
        private string of = "/o";
        private string tf = "/t";
        private string thf = "/th";
        private string af = "/af";

        public string Url { set { http.GetAsync(value); } } // q:value

        public void NullPart(bool c)
        {
            string sfx = c ? null : "/v2";
            http.GetAsync("/api" + sfx); // q:null-part
        }

        public void NullInterp(bool c)
        {
            string sfx = c ? null : "/v2";
            http.GetAsync($"/api{sfx}"); // q:null-interp
        }

        public void OutLocal(Dictionary<string, string> d)
        {
            string u = "/a";
            d.TryGetValue("k", out u);
            http.GetAsync(u); // q:out-local
        }

        public void RefLocal()
        {
            string u = "/a";
            Fill(ref u);
            http.GetAsync(u); // q:ref-local
        }

        public void OutField(Dictionary<string, string> d)
        {
            d.TryGetValue("k", out of);
            http.GetAsync(of); // q:out-field
        }

        public void OutThisField(Dictionary<string, string> d)
        {
            d.TryGetValue("k", out this.thf);
            http.GetAsync(thf); // q:out-this-field
        }

        public void TupleLocal((string, string) p)
        {
            string u = "/a";
            (u, _) = p;
            http.GetAsync(u); // q:tuple-local
        }

        public void TupleField((string, string) p) { (tf, _) = p; }

        public void ReadTf()
        {
            http.GetAsync(tf); // q:tuple-field
        }

        public void OtherAug(Probe other) { other.af += "/z"; }

        public void ReadAf()
        {
            http.GetAsync(af); // q:other-aug
        }
    }
}
`

func TestValueSetsProbesPython(t *testing.T) {
	fs := extractAll(t, []srcFile{
		{rel: "app/probes.py", module: "app.probes", project: "app", src: probesPy},
		{rel: "tools/other.py", module: "other", project: "tools", src: probesOtherPy},
	})
	runValues(t, fs, "app/probes.py", probesPy, map[string]string{
		"null-part":      "closed local:sfx own '/api*' '/api/v2'",
		"null-whole":     "closed local:u own '/v2'",
		"splat":          "closed own '/a/*/*'",
		"splat-index":    "closed own '/a/*'",
		"dict-splat":     "closed own '/a//b'",
		"module-outside": "open unknown_binding",
		"global":         "open unknown_binding",
		"nonlocal":       "open unknown_binding local:n",
		"closure":        "open unknown_binding",
	})
	// Control: without the other project's write NAME is the module's.
	runValues(t, fs[:1], "app/probes.py", probesPy, map[string]string{
		"module-outside": "closed own '/n'",
	})
}

func TestValueSetsProbesCSharp(t *testing.T) {
	fs := extractAll(t, []srcFile{{rel: "src/App/Probe.cs", project: "src/App", src: probesCs}})
	runValues(t, fs, "src/App/Probe.cs", probesCs, map[string]string{
		"value":          "open unknown_binding parameter:value",
		"null-part":      "closed local:sfx own '/api' '/api/v2'",
		"null-interp":    "closed local:sfx own '/api' '/api/v2'",
		"out-local":      "open unknown_binding local:u",
		"ref-local":      "open unknown_binding local:u",
		"out-field":      "open unknown_binding field:of",
		"out-this-field": "open unknown_binding field:thf",
		"tuple-local":    "open unknown_binding local:u",
		"tuple-field":    "open unknown_binding field:tf",
		"other-aug":      "open unknown_binding field:af",
	})
}

const libApiCs = `using System.Net.Http;

namespace Lib
{
    public class Api
    {
        private readonly HttpClient http;
        public string Url = "/a";
        public string Path = "/p";

        public void Get()
        {
            http.GetAsync(Url); // q:owner-other
        }

        public void GetPath()
        {
            http.GetAsync(Path); // q:outside-other
        }
    }
}
`

const appUseCs = `namespace App
{
    public class Use
    {
        public void Make(string u) { var a = new Lib.Api { Url = u }; }

        public void Set(Lib.Api a) { a.Path = "/x"; }
    }
}
`

// FR-003's scope is the member: a field bound from another project of the
// member, by an object initializer or through another object, opens the set.
func TestValueSetsMultiProject(t *testing.T) {
	fs := extractAll(t, []srcFile{
		{rel: "src/Lib/Api.cs", project: "src/Lib", src: libApiCs},
		{rel: "src/App/Use.cs", project: "src/App", src: appUseCs},
	})
	runValues(t, fs, "src/Lib/Api.cs", libApiCs, map[string]string{
		"owner-other":   "open unknown_binding field:Url",
		"outside-other": "open unknown_binding field:Path",
	})
	runValues(t, fs[:1], "src/Lib/Api.cs", libApiCs, map[string]string{
		"owner-other":   "closed field:Url '/a'",
		"outside-other": "closed field:Path '/p'",
	})
}

const libBaseCs = `using System.Net.Http;

namespace Lib
{
    public class Api
    {
        private readonly HttpClient http;
        public string Url = "/a";

        public void Get()
        {
            http.GetAsync(Url); // q:sub-other
        }
    }
}
`

const appSubCs = `namespace App
{
    public class D : Lib.Api
    {
        public D() { Url = "/b"; }
    }
}
`

const libBasePy = `import requests


class Api:
    def __init__(self):
        self.url = "/a"

    def get(self):
        requests.get(self.url)  # q:sub-other
`

const appSubPy = `from lib.api import Api


class D(Api):
    def __init__(self):
        self.url = "/b"
`

// A subtype in another project of the member that binds the field opens
// the set: the resolver's hierarchy stays within a project.
func TestValueSetsCrossProjectSubtype(t *testing.T) {
	cs := extractAll(t, []srcFile{
		{rel: "src/Lib/Api.cs", project: "src/Lib", src: libBaseCs},
		{rel: "src/App/D.cs", project: "src/App", src: appSubCs},
	})
	runValues(t, cs, "src/Lib/Api.cs", libBaseCs, map[string]string{"sub-other": "open unknown_binding field:Url"})
	runValues(t, cs[:1], "src/Lib/Api.cs", libBaseCs, map[string]string{"sub-other": "closed field:Url '/a'"})

	py := extractAll(t, []srcFile{
		{rel: "lib/api.py", module: "lib.api", project: "lib", src: libBasePy},
		{rel: "app/d.py", module: "app.d", project: "app", src: appSubPy},
	})
	runValues(t, py, "lib/api.py", libBasePy, map[string]string{"sub-other": "open unknown_binding field:url"})
	runValues(t, py[:1], "lib/api.py", libBasePy, map[string]string{"sub-other": "closed field:url '/a'"})
}

const nullFieldsCs = `using System.Net.Http;

namespace Acme.App
{
    public class Holder
    {
        private readonly HttpClient http;
        private string sfx;
        private string init = "/i";
        public string P { get; set; }
        public string Q => "/q";
        private string _r;
        public string R { get { return _r + "/x"; } set { _r = value; } }

        public void Set()
        {
            sfx = "/v2";
            init = "/j";
            P = "/p";
            R = "/r";
        }

        public void Part()
        {
            http.GetAsync("/api" + sfx); // q:field-part
        }

        public void Whole()
        {
            http.GetAsync(sfx); // q:field-whole
        }

        public void InitPart()
        {
            http.GetAsync("/api" + init); // q:init-part
        }

        public void AutoProp()
        {
            http.GetAsync("/api" + P); // q:auto-prop
        }

        public void Computed()
        {
            http.GetAsync("/api" + Q); // q:computed
        }

        public void GetterBody()
        {
            http.GetAsync("/api" + R); // q:getter-body
        }

        public void RefAlias()
        {
            string u = "/a";
            ref string r = ref u;
            r = "/b";
            http.GetAsync(u); // q:ref-alias
        }
    }
}
`

// A C# field or auto-property declared without an initializer holds null
// until assigned; a property with a getter body is computed.
func TestValueSetsUninitializedField(t *testing.T) {
	fs := extractAll(t, []srcFile{{rel: "src/App/Holder.cs", project: "src/App", src: nullFieldsCs}})
	runValues(t, fs, "src/App/Holder.cs", nullFieldsCs, map[string]string{
		"field-part":  "closed field:sfx '/api' '/api/v2'",
		"field-whole": "closed field:sfx '/v2'",
		"init-part":   "closed field:init '/api/i' '/api/j'",
		"auto-prop":   "closed field:P '/api' '/api/p'",
		"computed":    "open unknown_binding field:Q",
		"getter-body": "open unknown_binding field:R",
		"ref-alias":   "open unknown_binding local:u",
	})
}

const classGlobalPy = `import requests

X = "/x"


class C:
    global X
    X = "/b"


def f():
    requests.get(X)  # q:class-global
`

func TestValueSetsClassBodyGlobal(t *testing.T) {
	fs := extractAll(t, []srcFile{{rel: "app/g.py", module: "app.g", project: "app", src: classGlobalPy}})
	runValues(t, fs, "app/g.py", classGlobalPy, map[string]string{"class-global": "open unknown_binding"})
}

const chainLibCs = `using System.Net.Http;

namespace Lib
{
    public class Api
    {
        private readonly HttpClient http;
        public string Url = "/a";

        public void Get()
        {
            http.GetAsync(Url); // q:transitive
        }
    }
}
`

const chainAppCs = `namespace App
{
    public class D : Lib.Api { }
}
`

const chainWebCs = `namespace Web
{
    public class E : App.D
    {
        public E() { Url = "/e"; }
    }
}
`

const baseLibCs = `namespace Lib
{
    public class Api
    {
        public string Url;

        public Api() { Url = "/a"; }
    }
}
`

const baseAppCs = `using System.Net.Http;

namespace App
{
    public class D : Lib.Api
    {
        private readonly HttpClient http;

        public void Set() { Url = "/b"; }

        public void Get()
        {
            http.GetAsync(Url); // q:base-other
        }
    }
}
`

const baseLibPy = `class Api:
    def __init__(self):
        self.url = "/a"
`

const baseAppPy = `import requests
from lib.api import Api


class D(Api):
    def set(self):
        self.url = "/b"

    def get(self):
        requests.get(self.url)  # q:base-other
`

// Cross-project links are followed transitively, and on the base side: a
// base in another project of the member that binds the member opens the set.
func TestValueSetsCrossProjectChain(t *testing.T) {
	chain := extractAll(t, []srcFile{
		{rel: "src/Lib/Api.cs", project: "src/Lib", src: chainLibCs},
		{rel: "src/App/D.cs", project: "src/App", src: chainAppCs},
		{rel: "src/Web/E.cs", project: "src/Web", src: chainWebCs},
	})
	runValues(t, chain, "src/Lib/Api.cs", chainLibCs, map[string]string{"transitive": "open unknown_binding field:Url"})
	runValues(t, chain[:2], "src/Lib/Api.cs", chainLibCs, map[string]string{"transitive": "closed field:Url '/a'"})

	cs := extractAll(t, []srcFile{
		{rel: "src/Lib/Api.cs", project: "src/Lib", src: baseLibCs},
		{rel: "src/App/D.cs", project: "src/App", src: baseAppCs},
	})
	runValues(t, cs, "src/App/D.cs", baseAppCs, map[string]string{"base-other": "open unknown_binding field:Url"})
	// A base outside the member (a library) shows no value of the member's.
	runValues(t, cs[1:], "src/App/D.cs", baseAppCs, map[string]string{"base-other": "closed field:Url '/b'"})

	// A bare name D only inherits from the other project is that field, not a leaf.
	inherited := strings.Replace(baseAppCs, `public void Set() { Url = "/b"; }`, "", 1)
	cs = extractAll(t, []srcFile{
		{rel: "src/Lib/Api.cs", project: "src/Lib", src: baseLibCs},
		{rel: "src/App/D.cs", project: "src/App", src: inherited},
	})
	runValues(t, cs, "src/App/D.cs", inherited, map[string]string{"base-other": "open unknown_binding field:Url"})

	py := extractAll(t, []srcFile{
		{rel: "lib/api.py", module: "lib.api", project: "lib", src: baseLibPy},
		{rel: "app/d.py", module: "app.d", project: "app", src: baseAppPy},
	})
	runValues(t, py, "app/d.py", baseAppPy, map[string]string{"base-other": "open unknown_binding field:url"})
	runValues(t, py[1:], "app/d.py", baseAppPy, map[string]string{"base-other": "closed field:url '/b'"})
}

const siblingsCs = `using System.Net.Http;

namespace Acme.App
{
    public abstract class Base
    {
        protected readonly HttpClient http;
        protected string Url;
    }

    public class D : Base
    {
        public D() { Url = "/d"; }

        public void Get()
        {
            http.GetAsync(Url); // q:sibling
        }
    }

    public class S : Base
    {
        public S() { Url = "/s"; }
    }
}
`

const siblingsPy = `import requests


class Base:
    pass


class D(Base):
    def __init__(self):
        self.url = "/d"

    def get(self):
        requests.get(self.url)  # q:sibling


class S(Base):
    def __init__(self):
        self.url = "/s"
`

// A sibling's binding never reaches an instance of the type: each typed
// client sets its own base URL.
func TestValueSetsSiblingsStayApart(t *testing.T) {
	cs := extractAll(t, []srcFile{{rel: "src/App/Clients.cs", project: "src/App", src: siblingsCs}})
	runValues(t, cs, "src/App/Clients.cs", siblingsCs, map[string]string{"sibling": "closed field:Url '/d'"})
	py := extractAll(t, []srcFile{{rel: "app/clients.py", module: "app.clients", project: "app", src: siblingsPy}})
	runValues(t, py, "app/clients.py", siblingsPy, map[string]string{"sibling": "closed field:url '/d'"})
}

const mixinApiPy = `import requests


class Api:
    def get(self):
        requests.get(self.url)  # q:mixin

    def init(self):
        self.url = "/a"
`

const mixinPy = `class Mixin:
    def setup(self):
        self.url = "/m"
`

const mixinUserPy = `from lib.api import Api
from mixins.mixin import Mixin


class E(Api, Mixin):
    pass
`

// A subtype in another project brings its other bases: an E is an Api, and
// E's Mixin (a third project) writes the field.
func TestValueSetsCrossProjectMixin(t *testing.T) {
	fs := extractAll(t, []srcFile{
		{rel: "lib/api.py", module: "lib.api", project: "lib", src: mixinApiPy},
		{rel: "mixins/mixin.py", module: "mixins.mixin", project: "mixins", src: mixinPy},
		{rel: "app/e.py", module: "app.e", project: "app", src: mixinUserPy},
	})
	runValues(t, fs, "lib/api.py", mixinApiPy, map[string]string{"mixin": "open unknown_binding field:url"})
	runValues(t, []syntax.FileResult{fs[0], fs[2]}, "lib/api.py", mixinApiPy, map[string]string{"mixin": "closed field:url '/a'"})
}

const callHelpersPy = `def build(path):
    return "/h" + path


def first(*parts):
    return parts
`

const callsPy = `import os

import requests

from app.helpers import build, first


class Client:
    def __init__(self, base):
        self.base = base

    def users_url(self, uid):
        return f"/users/{uid}"

    def items(self, kind="all"):
        return "/items/" + kind

    def report(self):
        return "/r/base"

    def label(self):
        return "/l/base"

    @staticmethod
    def static_url(name):
        return "/s/" + name

    def positional(self):
        requests.get(self.users_url("7"))  # q:positional

    def keyword(self):
        requests.get(self.users_url(uid="8"))  # q:keyword

    def default(self):
        requests.get(self.items())  # q:default

    def override(self):
        requests.get(self.report())  # q:override

    def one_open(self):
        requests.get(self.label())  # q:one-open

    def static(self):
        requests.get(Client.static_url("x"))  # q:static


class Special(Client):
    def report(self):
        return "/r/special"

    def label(self):
        return self.base


if os.environ.get("X"):
    def pick():
        return "/p1"
else:
    def pick():
        return "/p2"


def maybe(flag):
    if flag:
        return "/m"
    return None


def gen():
    yield "/y"


def rec(n):
    if n:
        return "/x"
    return rec(n) + "/y"


def deco(f):
    return f


@deco
def wrapped():
    return "/w"


def no_return():
    pass


def ambiguous():
    requests.get(pick())  # q:ambiguous


def none_branch():
    requests.get(maybe(True))  # q:none-branch


def library():
    requests.get(os.getenv("U"))  # q:library


def imported():
    requests.get(build("/b"))  # q:imported


def from_local():
    p = "/q"
    requests.get(build(p))  # q:from-local


def variadic():
    requests.get(first("a"))  # q:variadic


def generator():
    requests.get(gen())  # q:yield


def recursion():
    requests.get(rec(1))  # q:recursion


def decorated():
    requests.get(wrapped())  # q:decorated


def missing_return():
    requests.get(no_return())  # q:no-return


def local_callable(fn):
    requests.get(fn())  # q:local-callable


def untyped(c):
    requests.get(c.users_url("1"))  # q:untyped


def typed():
    c = Client("/b")
    requests.get(c.users_url("1"))  # q:typed


def splat(args):
    requests.get(build(*args))  # q:splat


def part():
    requests.get(f"/api{build('/p')}")  # q:part
`

const callsCs = `using System;
using System.Collections.Generic;
using System.Net.Http;

namespace Acme.App
{
    public class Client
    {
        private readonly HttpClient http;
        private string baseUrl;

        public Client(string b) { baseUrl = b; }

        public string UsersUrl(string id) { return $"/users/{id}"; }
        public string Items(string kind = "all") => "/items/" + kind;
        public virtual string Report() => "/r/base";
        public virtual string Label() => "/l/base";
        public string Over(int n) => "/o/int";
        public string Over(string s) => "/o/" + s;
        public IEnumerable<string> Gen() { yield return "/y"; }
        public string Maybe(bool f) { if (f) { return "/m"; } return null; }
        public string Rec(int n) => Rec(n);
        public string Many(params string[] parts) { return "/m" + parts; }
        public static string Static(string name) => "/s/" + name;
        public string Local() { string Inner() => "/inner"; return "/outer"; }
        public string Shadow() { string Report() => "/shadow"; return Report(); }
        public ref string RefRet() { return ref baseUrl; }

        public void Positional() { http.GetAsync(UsersUrl("7")); } // q:positional
        public void Named() { http.GetAsync(this.UsersUrl(id: "8")); } // q:named
        public void Default() { http.GetAsync(Items()); } // q:default
        public void Override() { http.GetAsync(Report()); } // q:override
        public void OneOpen() { http.GetAsync(Label()); } // q:one-open
        public void Ambiguous() { http.GetAsync(Over("x")); } // q:ambiguous
        public void NoneBranch() { http.GetAsync(Maybe(true)); } // q:none-branch
        public void Yield() { http.GetAsync(Gen()); } // q:yield
        public void Recursion() { http.GetAsync(Rec(1)); } // q:recursion
        public void Variadic() { http.GetAsync(Many("a")); } // q:variadic
        public void StaticCall() { http.GetAsync(Client.Static("x")); } // q:static
        public void Library() { http.GetAsync(Environment.GetEnvironmentVariable("U")); } // q:library
        public void LocalFn() { http.GetAsync(Local()); } // q:local-fn
        public void Shadowed() { http.GetAsync(Shadow()); } // q:shadow
        public void RefReturn() { http.GetAsync(RefRet()); } // q:ref-return
        public void Typed() { var c = new Client("/b"); http.GetAsync(c.UsersUrl("1")); } // q:typed
        public void Untyped(dynamic c) { http.GetAsync(c.UsersUrl("1")); } // q:untyped
        public void Part() { http.GetAsync($"/api{UsersUrl("p")}"); } // q:part
    }

    public class Special : Client
    {
        private string lbl;

        public Special(string l) : base("/s") { lbl = l; }
        public override string Report() => "/r/special";
        public override string Label() => lbl;
    }
}
`

// Call results (spec 011 FR-005, research R6): the union of every return of
// every candidate, parameters bound to the call's arguments.
func TestValueSetsCallResultPython(t *testing.T) {
	fs := extractAll(t, []srcFile{
		{rel: "app/helpers.py", module: "app.helpers", project: "app", src: callHelpersPy},
		{rel: "app/calls.py", module: "app.calls", project: "app", src: callsPy},
	})
	runValues(t, fs, "app/calls.py", callsPy, map[string]string{
		"positional": "closed call_result:users_url '/users/7'",
		"keyword":    "closed call_result:users_url '/users/8'",
		"default":    "closed call_result:items '/items/all'",
		"override":   "closed call_result:report '/r/base' '/r/special'",
		// Special.label returns self.base, which Client.__init__'s parameter
		// sets: its one call site gives '/b' (U8).
		"one-open":       "closed call_result:label '/b' '/l/base'",
		"static":         "closed call_result:static_url '/s/x'",
		"ambiguous":      "closed call_result:pick '/p1' '/p2'",
		"none-branch":    "closed call_result:maybe '/m'",
		"library":        `closed own '<os.getenv("U")>!'`,
		"imported":       "closed call_result:build '/h/b'",
		"from-local":     "closed call_result:build '/h/q'",
		"variadic":       "open unknown_binding call_result:first",
		"yield":          "open unknown_binding call_result:gen",
		"recursion":      "open unknown_binding call_result:rec",
		"decorated":      "open unknown_binding call_result:wrapped",
		"no-return":      "open unknown_binding call_result:no_return",
		"local-callable": "closed own '<fn()>!'",
		"untyped":        `closed own '<c.users_url("1")>!'`,
		"typed":          "closed call_result:users_url '/users/1'",
		"splat":          "open unknown_binding call_result:build",
		"part":           "closed call_result:build '/api/h/p'",
	})
}

func TestValueSetsCallResultCSharp(t *testing.T) {
	fs := extractAll(t, []srcFile{{rel: "src/App/Client.cs", project: "src/App", src: callsCs}})
	runValues(t, fs, "src/App/Client.cs", callsCs, map[string]string{
		"positional": "closed call_result:UsersUrl '/users/7'",
		"named":      "closed call_result:UsersUrl '/users/8'",
		"default":    "closed call_result:Items '/items/all'",
		"override":   "closed call_result:Report '/r/base' '/r/special'",
		// Special.Label returns lbl, set from a constructor parameter that no
		// call site binds.
		"one-open":    "open no_call_site call_result:Label",
		"ambiguous":   "closed call_result:Over '/o/int' '/o/x'",
		"none-branch": "closed call_result:Maybe '/m'",
		"yield":       "open unknown_binding call_result:Gen",
		"recursion":   "open unknown_binding call_result:Rec",
		"variadic":    "open unknown_binding call_result:Many",
		"static":      "closed call_result:Static '/s/x'",
		"library":     `closed own '<Environment.GetEnvironmentVariable("U")>!'`,
		"local-fn":    "closed call_result:Local '/outer'",
		"shadow":      "closed call_result:Shadow '<Report()>!'",
		"ref-return":  "open unknown_binding call_result:RefRet",
		"typed":       "closed call_result:UsersUrl '/users/1'",
		"untyped":     `closed own '<c.UsersUrl("1")>!'`,
		"part":        "closed call_result:UsersUrl '/api/users/p'",
	})
}

const callProbesPy = `import requests

from lib.base import LibMixin

from app.other import remote

KIND = "k"


def build(path):
    return "/h" + path


def wrap(f):
    return f


def rebound():
    return "/r"


rebound = wrap(rebound)


def outer(x):
    return build(x)


def ping():
    return pong()


def pong():
    return ping()


def maybe_none(flag):
    if flag:
        return "/a"


class Api:
    def __init__(self):
        self.url = self.make("/f")

    def make(self, p):
        return "/api" + p

    def report(self):
        return "/r/api"

    def kind(self, k=KIND):
        return "/kind/" + k

    def attr(self):
        return "/attr"

    def field(self):
        requests.get(self.url)  # q:field-call

    def defaults(self):
        requests.get(self.kind())  # q:default-module

    def shadowed(self):
        self.attr = lambda: "/x"
        requests.get(self.attr())  # q:attr-shadow


class Plain:
    def report(self):
        return "/r/plain"

    def go(self):
        requests.get(self.report())  # q:mixin-sub


class Mixed(LibMixin, Plain):
    pass


class Child(Api):
    def report(self):
        return super().report() + "/child"

    def via_super(self):
        requests.get(super().report())  # q:super


def nested():
    requests.get(outer("/z"))  # q:nested


def twice():
    requests.get(f"{build('/a')}{build('/b')}")  # q:twice


def rebinding():
    requests.get(rebound())  # q:rebound


def project_name():
    requests.get(helper_elsewhere())  # q:project-step


def mutual():
    requests.get(ping())  # q:mutual


def fall_through():
    requests.get(maybe_none(True))  # q:fall-through


def imported_rebound():
    requests.get(remote())  # q:imported-rebound


def Factory(p):
    return "/f" + p


def factory():
    requests.get(Factory("/x"))  # q:factory


def construct():
    requests.get(Plain())  # q:construct
`

const callProbesOtherPy = `def helper_elsewhere():
    return "/e"


def deco(f):
    return f


def remote():
    return "/remote"


remote = deco(remote)
`

// Python call-result shapes where a closed set could miss a value.
func TestValueSetsCallResultProbesPython(t *testing.T) {
	fs := extractAll(t, []srcFile{
		{rel: "app/probes.py", module: "app.probes", project: "app", src: callProbesPy},
		{rel: "app/other.py", module: "app.other", project: "app", src: callProbesOtherPy},
	})
	runValues(t, fs, "app/probes.py", callProbesPy, map[string]string{
		// Mixed's MRO puts a library mixin before Api: it may define report.
		"mixin-sub":      "open unknown_binding call_result:report",
		"field-call":     "closed field:url '/api/f'",
		"default-module": "closed call_result:kind '/kind/k'",
		"attr-shadow":    "open unknown_binding call_result:attr",
		"super":          "closed call_result:report '/r/api'",
		"nested":         "closed call_result:outer '/h/z'",
		"twice":          "closed call_result:build '/h/a/h/b'",
		"rebound":        "open unknown_binding call_result:rebound",
		"project-step":   "closed own '<helper_elsewhere()>!'",
		"mutual":         "open unknown_binding call_result:ping",
		"fall-through":   "closed call_result:maybe_none '/a'",
		// remote's own module rebinds it.
		"imported-rebound": "open unknown_binding call_result:remote",
		// A capitalised call of a function is a factory; of a class, an object.
		"factory":   "closed call_result:Factory '/f/x'",
		"construct": "closed own '<Plain()>!'",
	})
}

const callProbesLibCs = `namespace Acme.Lib
{
    public class Client
    {
        public virtual string Report() => "/r/lib";
    }
}
`

const callProbesCs = `using System.Net.Http;

namespace Acme.App
{
    public interface IUrls
    {
        string Url(string id);
    }

    public class UrlsA : IUrls
    {
        public string Url(string id) => "/a/" + id;
    }

    public class UrlsB : IUrls
    {
        public string Url(string id) => "/b/" + id;
    }

    public abstract class Shape
    {
        private readonly HttpClient http;
        protected abstract string Path();
        public void Go() { http.GetAsync(Path()); } // q:abstract
    }

    public class Square : Shape
    {
        protected override string Path() => "/square";
    }

    public interface INamed
    {
        string Name() => "/default";
    }

    public class N1 : INamed
    {
    }

    public class N2 : INamed
    {
        public string Name() => "/n2";
    }

    public class Caller
    {
        private readonly HttpClient http;
        private readonly IUrls urls;
        private readonly INamed named;

        public Caller(IUrls u, INamed n) { urls = u; named = n; }

        public void Iface() { http.GetAsync(urls.Url("1")); } // q:interface
        public void DefaultIface() { http.GetAsync(named.Name()); } // q:default-iface
        public void Construct() { http.GetAsync(new UrlsA()); } // q:construct
    }
}
`

const callProbesLibBaseCs = `using System.Net.Http;
using Microsoft.AspNetCore.Mvc;

namespace Acme.Ctl
{
    public class Ctl : ControllerBase
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(Link()); } // q:library-base
    }

    public class SubCtl : Ctl
    {
        public override string Link() => "/sub";
    }

    public class Plain
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(Link()); } // q:no-definition
    }

    public class SubPlain : Plain
    {
        public string Link() => "/sub";
    }
}
`

const callProbesWebCs = `using System.Net.Http;

namespace Acme.Web
{
    public class Base
    {
        private readonly HttpClient http;
        public virtual string Report() => "/r/base";
        public void Go() { http.GetAsync(Report()); } // q:cross-override
    }
}
`

const callProbesWebSubCs = `namespace Acme.Other
{
    public class Sub : Acme.Web.Base
    {
        public override string Report() => "/r/other";
    }
}
`

// C# call-result shapes: interface and abstract dispatch, and an override
// in another project of the member.
func TestValueSetsCallResultProbesCSharp(t *testing.T) {
	fs := extractAll(t, []srcFile{
		{rel: "src/Lib/Client.cs", project: "src/Lib", src: callProbesLibCs},
		{rel: "src/App/Probes.cs", project: "src/App", src: callProbesCs},
	})
	runValues(t, fs, "src/App/Probes.cs", callProbesCs, map[string]string{
		"abstract":  "closed call_result:Path '/square'",
		"interface": "closed call_result:Url '/a/1' '/b/1'",
		// A default interface method runs for N1.
		"default-iface": "closed call_result:Name '/default' '/n2'",
		"construct":     "closed own '<UrlsA()>!'",
	})
	// Link may be a virtual method of the library base SubCtl overrides; in
	// Plain it is no method of the hierarchy (a using static brings it).
	lb := extractAll(t, []srcFile{{rel: "src/Ctl/Ctl.cs", project: "src/Ctl", src: callProbesLibBaseCs}})
	runValues(t, lb, "src/Ctl/Ctl.cs", callProbesLibBaseCs, map[string]string{
		"library-base":  "open unknown_binding call_result:Link",
		"no-definition": "closed own '<Link()>!'",
	})
	web := extractAll(t, []srcFile{
		{rel: "src/Web/Base.cs", project: "src/Web", src: callProbesWebCs},
		{rel: "src/Other/Sub.cs", project: "src/Other", src: callProbesWebSubCs},
	})
	runValues(t, web, "src/Web/Base.cs", callProbesWebCs, map[string]string{"cross-override": "open unknown_binding call_result:Report"})
	runValues(t, web[:1], "src/Web/Base.cs", callProbesWebCs, map[string]string{"cross-override": "closed call_result:Report '/r/base'"})
}

// Call results do not depend on the order of the files or on withLinks.
func TestValueSetsCallResultFileOrder(t *testing.T) {
	srcs := []srcFile{
		{rel: "app/helpers.py", module: "app.helpers", project: "app", src: callHelpersPy},
		{rel: "app/calls.py", module: "app.calls", project: "app", src: callsPy},
		{rel: "src/App/Client.cs", project: "src/App", src: callsCs},
	}
	fs := extractAll(t, srcs)
	var qs []resolve.ValueQuery
	for _, f := range []struct{ rel, src string }{{"app/calls.py", callsPy}, {"src/App/Client.cs", callsCs}} {
		for _, q := range valueQueries(t, fs, f.rel, f.src) {
			qs = append(qs, q)
		}
	}
	a := resolve.ResolveAll(fs, resolve.DefaultCap, false).Values.ValueSets(qs)
	rev := []syntax.FileResult{fs[2], fs[1], fs[0]}
	b := resolve.ResolveAll(rev, resolve.DefaultCap, true).Values.ValueSets(qs)
	for i := range qs {
		if showSet(a[i]) != showSet(b[i]) {
			t.Errorf("query %v: %s vs %s", qs[i], showSet(a[i]), showSet(b[i]))
		}
	}
}

// ---- review round 1: definitions on every upward path, extension offset,
// class-body defaults, same-line calls, local functions and outbound rows.

const fix1MroPy = `import requests


class Root:
    def url(self):
        return "/root"


class Base(Root):
    pass


class Mixin:
    def url(self):
        return "/mixin"


class Client(Base, Mixin):
    def go(self):
        requests.get(self.url())  # q:mro


def typed():
    c = Client()
    requests.get(c.url())  # q:mro-typed


def url():
    return "/free"


class Single:
    def url(self):
        return "/m"

    def go(self):
        requests.get(f"{self.url()}{url()}")  # q:same-line
`

const fix1DefaultPy = `import requests

KIND = "m"
LATE = "/late-m"


class Api:
    KIND = "c"

    def kind(self, k=KIND):
        return "/kind/" + k

    def late(self, k=LATE):
        return k

    LATE = "/late-c"

    def go(self):
        requests.get(self.kind())  # q:class-default

    def go_late(self):
        requests.get(self.late())  # q:class-default-late
`

const fix1Cs = `using System.Net.Http;

namespace Acme.App
{
    public class A0
    {
        public virtual string N() => "/a0";
    }

    public class A : A0 { }

    public interface I
    {
        string N() => "/default";
    }

    public class C : A, I
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(N()); } // q:diamond-default
    }

    public interface J
    {
        string M();
    }

    public class B0
    {
        public virtual string M() => "/b0";
    }

    public class B : B0 { }

    public class D : B, J
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(M()); } // q:diamond-abstract
    }

    public class E : D
    {
        public override string M() => "/e";
    }

    public static class Ext
    {
        private static readonly HttpClient http;
        public static string P(this string b, string p) => "/x" + p;
        public static void Go() { http.GetAsync(P("/a", "/b")); } // q:ext-bare
        public static void Typed() { http.GetAsync(Ext.P("/a", "/c")); } // q:ext-type
    }
}
`

func TestValueSetsCallResultReview1(t *testing.T) {
	py := extractAll(t, []srcFile{{rel: "app/m.py", module: "app.m", project: "app", src: fix1MroPy}})
	runValues(t, py, "app/m.py", fix1MroPy, map[string]string{
		// Client's MRO runs Root.url, which sits deeper than Mixin.url.
		"mro":       "closed call_result:url '/mixin' '/root'",
		"mro-typed": "closed call_result:url '/mixin' '/root'",
		// self.url() and url() on one line stay apart.
		"same-line": "closed call_result:url '/m/free'",
	})
	def := extractAll(t, []srcFile{{rel: "app/d.py", module: "app.d", project: "app", src: fix1DefaultPy}})
	runValues(t, def, "app/d.py", fix1DefaultPy, map[string]string{
		// A default reads the class body's binding before the def, and the
		// module's (the binding may be conditional).
		"class-default":      "closed call_result:kind '/kind/c' '/kind/m'",
		"class-default-late": "closed call_result:late '/late-m'",
	})
	cs := extractAll(t, []srcFile{{rel: "src/App/P.cs", project: "src/App", src: fix1Cs}})
	runValues(t, cs, "src/App/P.cs", fix1Cs, map[string]string{
		"diamond-default":  "closed call_result:N '/a0' '/default'",
		"diamond-abstract": "closed call_result:M '/b0' '/e'",
		"ext-bare":         "closed call_result:P '/x/b'",
		"ext-type":         "closed call_result:P '/x/c'",
	})
}

const localFnOutboundCs = `using static Records.Users.UserStore;

namespace Billing
{
    public class Svc
    {
        public object Lookup()
        {
            object FindByEmail(string e) => null;
            return FindByEmail("a");
        }

        public object Plain()
        {
            return FindByEmail("b");
        }
    }
}
`

// A bare call of a C# local function is the function's own: no outbound
// row, while the same name elsewhere is the `using static` import's.
func TestLocalFunctionCallIsNoOutboundRow(t *testing.T) {
	fs := extractAll(t, []srcFile{{rel: "Svc.cs", project: "billing", src: localFnOutboundCs}})
	_, out, _, _ := resolve.ResolveLinks(fs, resolve.DefaultCap)
	var got []string
	for _, o := range out {
		got = append(got, fmt.Sprintf("%s %d", o.Name, o.Line))
	}
	if want := []string{"FindByEmail 15"}; !reflect.DeepEqual(got, want) {
		t.Errorf("outbound rows: got %v, want %v", got, want)
	}
}

// ---- review round 2: conditional and non-Field class-body bindings of a
// default's name, and a C# class path ending in a library base.

const fix2DefaultPy = `import requests

KIND = "m"


class Api:
    if FLAG:
        KIND = "c"

    def kind(self, k=KIND):
        return "/kind/" + k

    def go(self):
        requests.get(self.kind())  # q:cond-default


class Api3:
    try:
        from cfg import KIND
    except ImportError:
        pass

    def kind(self, k=KIND):
        return "/kind/" + k

    def go(self):
        requests.get(self.kind())  # q:import-default


class Api4:
    for KIND in ("x",):
        pass

    def kind(self, k=KIND):
        return "/kind/" + k

    def go(self):
        requests.get(self.kind())  # q:loop-default


class Api5:
    def KIND(self):
        pass

    def kind(self, k=KIND):
        return "/kind/" + k

    def go(self):
        requests.get(self.kind())  # q:def-default
`

const fix2Cs = `using System.Net.Http;
using Lib;

namespace Acme.App
{
    public class A : LibBase { }

    public interface I
    {
        string N() => "/default";
    }

    public class C : A, I
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(N()); } // q:lib-vs-default
    }

    public class Base { public string M() => "/m"; }

    public class D : Base, System.IDisposable
    {
        private readonly HttpClient http;
        public void Dispose() { }
        public void Go() { http.GetAsync(M()); } // q:library-interface
    }

    public class S : LibBase, I { }

    public class T : I
    {
        public string N() => "/t";
    }

    public class Caller
    {
        private readonly HttpClient http;
        private readonly I i;
        public Caller(I x) { i = x; }
        public void Go() { http.GetAsync(i.N()); } // q:implementer-lib-base
    }
}
`

func TestValueSetsCallResultReview2(t *testing.T) {
	py := extractAll(t, []srcFile{{rel: "app/d.py", module: "app.d", project: "app", src: fix2DefaultPy}})
	runValues(t, py, "app/d.py", fix2DefaultPy, map[string]string{
		// The class-body binding may not run: the module's value too.
		"cond-default": "closed call_result:kind '/kind/c' '/kind/m'",
		// A class-body import, loop target or def binds the name.
		"import-default": "open unknown_binding call_result:kind",
		"loop-default":   "open unknown_binding call_result:kind",
		"def-default":    "open unknown_binding call_result:kind",
	})
	cs := extractAll(t, []srcFile{{rel: "src/App/P.cs", project: "src/App", src: fix2Cs}})
	runValues(t, cs, "src/App/P.cs", fix2Cs, map[string]string{
		// A's class base is a library class, which may define N.
		"lib-vs-default": "open unknown_binding call_result:N",
		// D's class base is Base: its library base is an interface.
		"library-interface": "closed call_result:M '/m'",
		// S takes N from its library class base.
		"implementer-lib-base": "open unknown_binding call_result:N",
	})
}

// ---- U7 carry-ins: a default's name the module does not bind, and a base
// found only by a project-wide name match.

const carryDefaultPy = `import requests
from app.consts import IMPORTED


class Only:
    ONLY = "c"

    def kind(self, k=ONLY):
        return "/kind/" + k

    def go(self):
        requests.get(self.kind())  # q:class-only


class Imported:
    IMPORTED = "c"

    def kind(self, k=IMPORTED):
        return "/kind/" + k

    def go(self):
        requests.get(self.kind())  # q:class-imported


class Builtin:
    type = "c"

    def kind(self, k=type):
        return f"/kind/{k}"

    def go(self):
        requests.get(self.kind())  # q:class-builtin


def DEFINED():
    pass


class Defined:
    DEFINED = "c"

    def kind(self, k=DEFINED):
        return "/kind/" + k

    def go(self):
        requests.get(self.kind())  # q:class-def
`

const carryStarPy = `import requests
from app.star import *


class Starred:
    STARRED = "c"

    def kind(self, k=STARRED):
        return "/kind/" + k

    def go(self):
        requests.get(self.kind())  # q:class-star
`

const carryGuessCs = `using System.Net.Http;
using Lib;

namespace Acme.App
{
    public interface IThing { }

    public class D : Controller, IThing
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(Url()); } // q:guessed-base
    }

    public class F : Controller
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(Path); } // q:guessed-field
    }
}
`

const carryImportedCs = `using System.Net.Http;
using Acme.Other;

namespace Acme.App
{
    public class E : Controller
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(Url()); } // q:imported-base
    }
}
`

const carryOtherCs = `namespace Acme.Other
{
    public class Controller
    {
        public string Path = "/other";
        public string Url() => "/other";
    }
}
`

const carryLibCs = `namespace Lib
{
    public class Controller
    {
        public string Path = "/lib";
        public string Url() => "/lib";
    }
}
`

const carryGuessPy = `import requests
from lib.web import *
from app.other import Controller as Imported


class D(Controller):
    def go(self):
        requests.get(self.url())  # q:guessed-base


class E(Imported):
    def go(self):
        requests.get(self.url())  # q:imported-base
`

const carryOtherPy = `class Controller:
    def url(self):
        return "/other"
`

const carryLibPy = `class Controller:
    def url(self):
        return "/lib"
`

func TestValueSetsCallResultCarryIns(t *testing.T) {
	py := extractAll(t, []srcFile{
		{rel: "app/d.py", module: "app.d", project: "app", src: carryDefaultPy},
		{rel: "app/s.py", module: "app.s", project: "app", src: carryStarPy},
	})
	runValues(t, py, "app/d.py", carryDefaultPy, map[string]string{
		// No module binding: the class body's value only.
		"class-only": "closed call_result:kind '/kind/c'",
		// The module binds the name (an import, a def, a builtin): its value
		// too.
		"class-imported": "closed call_result:kind '/kind/<IMPORTED>' '/kind/c'",
		"class-builtin":  "closed call_result:kind '/kind/<type>' '/kind/c'",
		"class-def":      "closed call_result:kind '/kind/<DEFINED>' '/kind/c'",
	})
	runValues(t, py, "app/s.py", carryStarPy, map[string]string{
		"class-star": "closed call_result:kind '/kind/<STARRED>' '/kind/c'",
	})
	cs := extractAll(t, []srcFile{
		{rel: "src/App/D.cs", project: "src/App", src: carryGuessCs},
		{rel: "src/App/E.cs", project: "src/App", src: carryImportedCs},
		{rel: "src/App/Other.cs", project: "src/App", src: carryOtherCs},
		{rel: "src/Lib/Controller.cs", project: "src/Lib", src: carryLibCs},
	})
	// Controller is found only by a project-wide name match: Lib.Controller
	// (another project, or a library) may be the base.
	runValues(t, cs, "src/App/D.cs", carryGuessCs, map[string]string{
		"guessed-base":  "open unknown_binding call_result:Url",
		"guessed-field": "open unknown_binding field:Path",
	})
	runValues(t, cs, "src/App/E.cs", carryImportedCs, map[string]string{
		"imported-base": "closed call_result:Url '/other'",
	})
	pyg := extractAll(t, []srcFile{
		{rel: "app/d.py", module: "app.d", project: "app", src: carryGuessPy},
		{rel: "app/other.py", module: "app.other", project: "app", src: carryOtherPy},
		{rel: "lib/web.py", module: "lib.web", project: "lib", src: carryLibPy},
	})
	runValues(t, pyg, "app/d.py", carryGuessPy, map[string]string{
		"guessed-base":  "open unknown_binding call_result:url",
		"imported-base": "closed call_result:url '/other'",
	})
}

// ---- U8: parameters take the arguments at their call sites (FR-004).

const paramsPy = `import requests
from lib.views import LibView
from app.globals import pinger


def fetch(url):
    requests.get(url)  # q:two-sites


def use_fetch():
    fetch("/a")
    fetch(url="/b")


def with_default(url="/d"):
    requests.get(url)  # q:default


def use_default():
    with_default()
    with_default("/e")


def leaf_call(path):
    requests.get(path)  # q:two-hops


def mid(p):
    leaf_call(p)


def top():
    mid("/x")
    mid("/y")


def k1(p):
    requests.get(p)  # q:third-hop


def k2(p):
    k1(p)


def k3(p):
    k2(p)


def k4():
    k3("/three")


def h1(p):
    requests.get(p)  # q:fourth-hop


def h2(p):
    h1(p)


def h3(p):
    h2(p)


def h4(p):
    h3(p)


def h5():
    h4("/far")


def no_site(url):
    requests.get(url)  # q:no-site


def star(*urls):
    requests.get(urls)  # q:star


def use_star():
    star("/s")


def star_alone(*urls):
    requests.get(urls)  # q:star-no-site


def kw(**opts):
    requests.get(opts)  # q:kwargs


def use_kw():
    kw(u="/k")


def rec(url, n):
    requests.get(url)  # q:recursion
    rec(url + "/x", n)


def use_rec():
    rec("/r", 1)


class Client:
    def __init__(self, base):
        self.base = base

    def go(self):
        requests.get(self.base)  # q:ctor-field


def make():
    Client("/c1")
    Client(base="/c2")


class Svc:
    def call(self, path):
        requests.get(path)  # q:method-self

    def run(self):
        self.call("/m1")
        Svc.call(self, "/m2")


def wrapper(u):
    requests.get(u)  # q:bind


def bind_caller(v):
    wrapper(v)  # a:bind-site


def bind_top():
    bind_caller("/bound")
    wrapper("/other")


def cb(url):
    requests.get(url)  # q:callback


def use_cb(items):
    cb("/direct")
    return list(map(cb, items))


@app.route("/x")
def handler(url):
    requests.get(url)  # q:decorated


def use_handler():
    handler("/h")


class Base:
    def url(self, p):
        return p


class Sub(Base):
    def url(self, p):
        requests.get(p)  # q:override-site


def use_base(b: Base):
    b.url("/via-base")


def use_sub():
    s = Sub()
    s.url("/via-sub")


class Conn:
    def __init__(self, host):
        self.host = host

    def go(self):
        requests.get(self.host)  # q:inherited-init


class SubConn(Conn):
    pass


def mk_conn():
    Conn("/h1")
    SubConn("/h2")


class Made:
    def __init__(self, u):
        self.u = u

    @classmethod
    def build(cls, x):
        return cls(x)

    def go(self):
        requests.get(self.u)  # q:cls-new


def mk_made():
    Made("/m")
    Made.build("/n")


class View(LibView):
    def show(self, p):
        requests.get(p)  # q:lib-base


def use_view():
    View().show("/v")


def remote(url):
    requests.get(url)  # q:cross-project


def use_remote():
    remote("/a")


def rebound(url):
    requests.get(url)  # q:rebound


def use_rebound():
    rebound("/rb")


if FLAG:
    rebound = None


class Hooks:
    def on_url(self, url):
        requests.get(url)  # q:attr-escape

    def register(self):
        self.on_url("/direct")
        return [self.on_url]


class Plugin:
    def __init__(self, url):
        self.url = url

    def go(self):
        requests.get(self.url)  # q:class-escape


def load(factory):
    return factory("/f")


def use_plugin():
    Plugin("/p")
    load(Plugin)


class lower_client:
    def __init__(self, url):
        self.url = url

    def go(self):
        requests.get(self.url)  # q:lower-class


class LowerSub(lower_client):
    def __init__(self):
        super().__init__("/s")


def use_lower():
    lower_client("/l")


def deco(fn):
    requests.get(fn)  # q:decorator-param
    return fn


def use_deco():
    deco("/dc")


@deco
def decorated_target():
    pass


class Dispatch:
    def handle_a(self, u):
        requests.get(u)  # q:getattr-self

    def run(self, kind, u):
        self.handle_a("/ha")
        getattr(self, "handle_" + kind)(u)


class Pinger:
    def ping(self, path="/dflt"):
        requests.get(path)  # q:imported-instance


def use_pinger():
    pinger.ping("/pi")


class Sender:
    def send(self, p):
        requests.get(p)  # q:computed-recv


def make_sender():
    return Sender()


def use_sender():
    Sender().send("/s1")
    make_sender().send("/s2")


class Callable:
    def __call__(self, u):
        requests.get(u)  # q:dunder


def use_callable():
    c = Callable()
    c.__call__("/cc")
    c("/implicit")
`

const paramsOtherPy = `from app.p import remote


def go():
    remote("/o")
`

const paramsCs = `using System;
using System.Net.Http;
using static Acme.App.Statics;

namespace Acme.App
{
    public class Api
    {
        private readonly HttpClient http;

        public void Fetch(string url) { http.GetAsync(url); } // q:two-sites
        public void UseFetch() { Fetch("/a"); Fetch(url: "/b"); }

        public void WithDefault(string url = "/d") { http.GetAsync(url); } // q:default
        public void UseDefault() { WithDefault(); WithDefault("/e"); }

        public void Leaf(string path) { http.GetAsync(path); } // q:two-hops
        public void Mid(string p) { Leaf(p); }
        public void Top() { Mid("/x"); Mid("/y"); }

        public void K1(string p) { http.GetAsync(p); } // q:third-hop
        public void K2(string p) { K1(p); }
        public void K3(string p) { K2(p); }
        public void K4() { K3("/three"); }

        public void H1(string p) { http.GetAsync(p); } // q:fourth-hop
        public void H2(string p) { H1(p); }
        public void H3(string p) { H2(p); }
        public void H4(string p) { H3(p); }
        public void H5() { H4("/far"); }

        public void NoSite(string url) { http.GetAsync(url); } // q:no-site

        public void Many(params string[] urls) { http.GetAsync(urls); } // q:params
        public void UseMany() { Many("/s"); }

        public void Rec(string url, int n) { http.GetAsync(url); Rec(url + "/x", n); } // q:recursion
        public void UseRec() { Rec("/r", 1); }

        public void Wrapper(string u) { http.GetAsync(u); } // q:bind
        public void BindCaller(string v) { Wrapper(v); } // a:bind-site
        public void BindTop() { BindCaller("/bound"); Wrapper("/other"); }

        public void Cb(string url) { http.GetAsync(url); } // q:callback
        public void UseCb() { Cb("/direct"); Action<string> f = Cb; }
    }

    public class Client
    {
        private readonly HttpClient http;
        private readonly string baseUrl;
        public Client(string b) { baseUrl = b; }
        public void Go() { http.GetAsync(baseUrl); } // q:ctor-field
    }

    public class Maker
    {
        public void Make() { new Client("/c1"); new Client(b: "/c2"); }
    }

    public class Root
    {
        private readonly HttpClient http;
        protected string url;
        public Root(string u) { url = u; }
        public void Go() { http.GetAsync(url); } // q:base-ctor
    }

    public class Branch : Root
    {
        public Branch() : base("/branch") { }
    }

    public class RootMaker
    {
        public void Make() { new Root("/root"); }
    }

    public class Chained
    {
        private readonly HttpClient http;
        private readonly string url;
        public Chained(string u) { url = u; }
        public Chained() : this("/chained") { }
        public void Go() { http.GetAsync(url); } // q:this-ctor
        public static void Make() { new Chained("/c"); }
    }

    public class BaseSvc
    {
        public virtual void Url(string p) { }
    }

    public class SubSvc : BaseSvc
    {
        private readonly HttpClient http;
        public override void Url(string p) { http.GetAsync(p); } // q:override-site
    }

    public class UseSvc
    {
        public void Go(BaseSvc b) { b.Url("/via-base"); }
        public void Go2() { var s = new SubSvc(); s.Url("/via-sub"); }
    }

    public class Ctl : ControllerBase
    {
        private readonly HttpClient http;
        public void Show(string id) { http.GetAsync(id); } // q:lib-base
        public void Use() { Show("/v"); }
    }

    public class Sender
    {
        private readonly HttpClient http;
        public void Send(string p) { http.GetAsync(p); } // q:computed-recv
        public static Sender Get() => new Sender();
    }

    public class SenderUser
    {
        public void Send(string p) { }
        public void M() { new Sender().Send("/r1"); Sender.Get().Send("/r2"); }
    }

    public class Injected
    {
        private readonly HttpClient http;
        private readonly string url;
        public Injected(string u = "/default") { url = u; }
        public void Go() { http.GetAsync(url); } // q:di
        public static void Make(IServiceCollection s) { new Injected("/i"); s.AddScoped<Injected>(); }
    }

    public static class Statics
    {
        private static readonly HttpClient http;
        public static void Run(string url) { http.GetAsync(url); } // q:static-group
        public static void Use() { Run("/run"); }
    }

    public class Grp
    {
        public void M() { var gs = new Action<string>[] { Run }; }
    }

    public class Implicit
    {
        private readonly HttpClient http;
        private readonly string url;
        public Implicit(string u = "/default") { url = u; }
        public void Go() { http.GetAsync(url); } // q:implicit-base
        public static void Make() { new Implicit("/i"); }
    }

    public class ImplicitSub : Implicit { }

    public static class Ext
    {
        private static readonly HttpClient http;
        public static void Hit(this string b, string p) { http.GetAsync($"{b}{p}"); } // q:extension
        public static void Use() { var s = "/a"; s.Hit("/b"); Ext.Hit("/c", "/d"); }
    }
}
`

const paramsTargetNewCs = `namespace Acme.App
{
    public class Target
    {
        public void Make() { Client c = new("/t"); }
    }
}
`

const paramsUntypedNewCs = `namespace Acme.App
{
    public class Untyped
    {
        public void Make() { Take(new("/u")); }
        public void Take(object o) { }
    }
}
`

const paramsOtherCs = `namespace Acme.Web
{
    public class Remote
    {
        public void Make() { new Acme.App.Client("/o"); }
    }
}
`

const paramsSubCs = `namespace Acme.Web
{
    public class Remote2 : Acme.App.Client
    {
        public Remote2() : base("/w") { }
    }
}
`

// markedArg returns the position of the first argument of the call named
// callee on the line marked `a:<name>` of file rel's source.
func markedArg(t *testing.T, fs []syntax.FileResult, rel, src, name, callee string) resolve.ArgRef {
	t.Helper()
	for i, l := range strings.Split(src, "\n") {
		if !strings.Contains(l, "a:"+name) {
			continue
		}
		for _, f := range fs {
			if f.Path != rel {
				continue
			}
			for _, c := range f.Calls {
				if c.Line == i+1 && c.Expr.Text == callee && len(c.ArgPos) > 0 {
					return resolve.ArgRef{File: rel, Pos: c.ArgPos[0]}
				}
			}
		}
	}
	t.Fatalf("%s: no call %s on a line marked a:%s", rel, callee, name)
	return resolve.ArgRef{}
}

// runBound runs one query with its Bind.
func runBound(t *testing.T, fs []syntax.FileResult, rel, src, name string, bind map[string]resolve.ArgRef, want string) {
	t.Helper()
	q := valueQueries(t, fs, rel, src)[name]
	q.Bind = bind
	got := resolve.ResolveAll(fs, resolve.DefaultCap, false).Values.ValueSets([]resolve.ValueQuery{q})
	if s := showSet(got[0]); s != want {
		t.Errorf("%s q:%s bound\n got  %s\n want %s", rel, name, s, want)
	}
}

func TestValueSetsParametersPython(t *testing.T) {
	fs := extractAll(t, []srcFile{{rel: "app/p.py", module: "app.p", project: "app", src: paramsPy}})
	runValues(t, fs, "app/p.py", paramsPy, map[string]string{
		"two-sites":  "closed parameter:url '/a' '/b'",
		"default":    "closed parameter:url '/d' '/e'",
		"two-hops":   "closed parameter:path '/x' '/y'",
		"third-hop":  "closed parameter:p '/three'",
		"fourth-hop": "open unknown_binding parameter:p",
		"no-site":    "open no_call_site parameter:url",
		"star":       "open unknown_binding parameter:urls",
		// Variadic comes before looking for call sites.
		"star-no-site": "open unknown_binding parameter:urls",
		"kwargs":       "open unknown_binding parameter:opts",
		"recursion":    "open unknown_binding parameter:url",
		"ctor-field":   "closed field:base '/c1' '/c2'",
		"method-self":  "closed parameter:path '/m1' '/m2'",
		"bind":         "closed parameter:u '/bound' '/other'",
		// The function escapes as a value: whoever calls it is not seen.
		"callback": "open unknown_binding parameter:url",
		// A decorator may register or wrap the function.
		"decorated": "open unknown_binding parameter:url",
		// A call through the base type may run the override.
		"override-site": "closed parameter:p '/via-base' '/via-sub'",
		// A subclass without __init__ runs its base's.
		"inherited-init": "closed field:host '/h1' '/h2'",
		// cls(...) builds the type with arguments not followed.
		"cls-new": "open unknown_binding field:u",
		// A library base may call the method.
		"lib-base":      "open unknown_binding parameter:p",
		"cross-project": "closed parameter:url '/a'",
		// The module rebinds the function's name.
		"rebound": "open unknown_binding parameter:url",
		// A bound method escapes inside a list display.
		"attr-escape": "open unknown_binding parameter:url",
		// The class escapes as a value: built where it is not seen.
		"class-escape": "open unknown_binding field:url",
		// A class called by a lowercase name is no constructor reference.
		"lower-class": "open unknown_binding field:url",
		// A decorator is called with the function it decorates.
		"decorator-param": "open unknown_binding parameter:fn",
		// getattr(self, name) may call any method of the type.
		"getattr-self": "open unknown_binding parameter:u",
		// The imported instance is outside the member: its call is not seen.
		"imported-instance": "open no_call_site parameter:path",
		// A call on a computed receiver may run any method so named.
		"computed-recv": "closed parameter:p '/s1' '/s2'",
		// Python syntax calls a dunder method implicitly.
		"dunder": "open unknown_binding parameter:u",
	})
	site := markedArg(t, fs, "app/p.py", paramsPy, "bind-site", "wrapper")
	runBound(t, fs, "app/p.py", paramsPy, "bind", map[string]resolve.ArgRef{"u": site}, "closed parameter:u '/bound'")
	runBound(t, fs, "app/p.py", paramsPy, "bind", map[string]resolve.ArgRef{"u": {File: "app/p.py", Pos: syntax.Pos{Line: 1, Col: 0}}},
		"open ambiguous_call parameter:u")
	// A call in another project of the member.
	two := extractAll(t, []srcFile{
		{rel: "app/p.py", module: "app.p", project: "app", src: paramsPy},
		{rel: "web/q.py", module: "web.q", project: "web", src: paramsOtherPy},
	})
	runValues(t, two, "app/p.py", paramsPy, map[string]string{
		"cross-project": "open unknown_binding parameter:url",
	})
	// An object a project module binds and this one imports: its type is
	// not followed, so the call may run any method so named.
	for _, g := range []string{
		"from app.p import Pinger\n\npinger = Pinger()\nPinger().ping(\"/x\")\n",
		"from app.p import Pinger\n\n\ndef make():\n    return Pinger()\n\n\npinger = make()\nPinger().ping(\"/x\")\n",
	} {
		withGlobals := extractAll(t, []srcFile{
			{rel: "app/p.py", module: "app.p", project: "app", src: paramsPy},
			{rel: "app/globals.py", module: "app.globals", project: "app", src: g},
		})
		runValues(t, withGlobals, "app/p.py", paramsPy, map[string]string{
			// pinger may hold the class too: ping("/pi") then binds self.
			"imported-instance": "closed parameter:path '/dflt' '/pi' '/x'",
		})
	}
	// getattr(obj, name) of any other object may call any function.
	dyn := extractAll(t, []srcFile{
		{rel: "app/p.py", module: "app.p", project: "app", src: paramsPy},
		{rel: "app/dyn.py", module: "app.dyn", project: "app", src: "def plug(mod, kind, u):\n    return getattr(mod, kind)(u)\n"},
	})
	runValues(t, dyn, "app/p.py", paramsPy, map[string]string{
		"two-sites": "open unknown_binding parameter:url",
	})
}

func TestValueSetsParametersCSharp(t *testing.T) {
	fs := extractAll(t, []srcFile{{rel: "src/App/Api.cs", project: "src/App", src: paramsCs}})
	runValues(t, fs, "src/App/Api.cs", paramsCs, map[string]string{
		"two-sites":  "closed parameter:url '/a' '/b'",
		"default":    "closed parameter:url '/d' '/e'",
		"two-hops":   "closed parameter:path '/x' '/y'",
		"third-hop":  "closed parameter:p '/three'",
		"fourth-hop": "open unknown_binding parameter:p",
		"no-site":    "open no_call_site parameter:url",
		"params":     "open unknown_binding parameter:urls",
		"recursion":  "open unknown_binding parameter:url",
		"bind":       "closed parameter:u '/bound' '/other'",
		"ctor-field": "closed field:baseUrl '/c1' '/c2'",
		// base(...) and this(...) initializers.
		"base-ctor": "open unknown_binding field:url",
		"this-ctor": "open unknown_binding field:url",
		// A method group escapes the method.
		"callback":      "open unknown_binding parameter:url",
		"override-site": "closed parameter:p '/via-base' '/via-sub'",
		"lib-base":      "open unknown_binding parameter:id",
		// Dependency injection builds the type unseen (its default).
		"di": "open unknown_binding field:url",
		// A call on a computed receiver may run any method so named.
		"computed-recv": "closed parameter:p '/r1' '/r2'",
		// A static method group named bare through using static.
		"static-group": "open unknown_binding parameter:url",
		// A subtype runs the constructor through an implicit base().
		"implicit-base": "open unknown_binding field:url",
		// The extension method's receiver binds its this parameter.
		// Each parameter takes every call site's argument.
		"extension": "closed parameter:b '/a/b' '/a/d' '/c/b' '/c/d'",
	})
	site := markedArg(t, fs, "src/App/Api.cs", paramsCs, "bind-site", "Wrapper")
	runBound(t, fs, "src/App/Api.cs", paramsCs, "bind", map[string]resolve.ArgRef{"u": site}, "closed parameter:u '/bound'")
	// A target-typed new(...), a construction in another project and a
	// subtype in another project.
	for _, extra := range []srcFile{
		{rel: "src/App/Target.cs", project: "src/App", src: paramsTargetNewCs},
		{rel: "src/App/Untyped.cs", project: "src/App", src: paramsUntypedNewCs},
		{rel: "src/Web/Remote.cs", project: "src/Web", src: paramsOtherCs},
		{rel: "src/Web/Sub.cs", project: "src/Web", src: paramsSubCs},
	} {
		more := extractAll(t, []srcFile{{rel: "src/App/Api.cs", project: "src/App", src: paramsCs}, extra})
		runValues(t, more, "src/App/Api.cs", paramsCs, map[string]string{
			"ctor-field": "open unknown_binding field:baseUrl",
		})
	}
}

func TestValueSetsParametersFileOrder(t *testing.T) {
	srcs := []srcFile{
		{rel: "app/p.py", module: "app.p", project: "app", src: paramsPy},
		{rel: "src/App/Api.cs", project: "src/App", src: paramsCs},
		{rel: "src/App/Target.cs", project: "src/App", src: paramsTargetNewCs},
	}
	fs := extractAll(t, srcs)
	var qs []resolve.ValueQuery
	for _, f := range []struct{ rel, src string }{{"app/p.py", paramsPy}, {"src/App/Api.cs", paramsCs}} {
		for _, q := range valueQueries(t, fs, f.rel, f.src) {
			qs = append(qs, q)
		}
	}
	a := resolve.ResolveAll(fs, resolve.DefaultCap, false).Values.ValueSets(qs)
	rev := []syntax.FileResult{fs[2], fs[1], fs[0]}
	b := resolve.ResolveAll(rev, resolve.DefaultCap, true).Values.ValueSets(qs)
	for i := range qs {
		if showSet(a[i]) != showSet(b[i]) {
			t.Errorf("query %v: %s vs %s", qs[i], showSet(a[i]), showSet(b[i]))
		}
	}
}

// Review round 1 of the parameter rule: a function or class escaping in a
// container display, a lambda's parameter, a local holding a class, a base
// in an enclosing namespace, generic method calls, a typed `return new()`.
const review1Py = `import requests


def cb(url):
    requests.get(url)  # q:display-in-fn


def reg():
    cb("/direct")
    hs = [cb]
    return hs


def cb2(url):
    requests.get(url)  # q:display-in-class


class Table:
    HANDLERS = {"a": cb2}

    def run(self):
        cb2("/d2")


def cb3(url):
    requests.get(url)  # q:lambda


def lam():
    f = lambda u: cb3(u)
    cb3("/d3")
    return f


class Sender:
    def send(self, p):
        requests.get(p)  # q:untyped-recv


def use_send(x):
    x.send("/q")
    s = Sender()
    s.send("/typed")


class Svc:
    def m(self, p):
        requests.get(p)  # q:local-class


def use_local_class(obj):
    k = Svc
    k.m("/obj", "/lc")
    Svc().m("/inst")


class Mixed:
    def mm(self, p):
        requests.get(p)  # q:local-class-mixed


def use_mixed(obj, flag):
    k = Mixed
    if flag:
        k = Mixed()
    k.mm("/obj", "/lc")


class Svc2:
    def m2(self, p):
        requests.get(p)  # q:module-class


K2 = Svc2


def use_module_class(obj):
    K2.m2(obj, "/mc")


class St:
    @staticmethod
    def s(u):
        requests.get(u)  # q:static-self

    def run(self):
        self.s("/st")
        St.s("/st2")


def cb4(url):
    requests.get(url)  # q:dict-in-fn


def reg4():
    cb4("/d4")
    return {"k": cb4}


def cb5(url):
    requests.get(url)  # q:tuple-in-fn


def reg5():
    cb5("/d5")
    x = (cb5, 1)
    return x


def outer():
    def inner(u):
        requests.get(u)  # q:inner
    inner("/in")
    return inner


def outer2(register):
    def inner2(u):
        requests.get(u)  # q:inner-display
    inner2("/in2")
    register([inner2])


def cb6(url):
    requests.get(url)  # q:ternary-value


def reg6(flag):
    cb6("/d6")
    h = cb6 if flag else None
    return h


def cb7(url):
    requests.get(url)  # q:subscript-store


TABLE = {}


def reg7():
    cb7("/d7")
    TABLE["k"] = cb7


def cb8(url):
    requests.get(url)  # q:for-iter


def reg8():
    cb8("/d8")
    for f in (cb8,):
        f("/loop")


def cb9(url):
    requests.get(url)  # q:path-string


def reg9(load):
    cb9("/d9")
    load("app.r.cb9")


class Client:
    def __init__(self, base):
        self.base = base

    def go(self):
        requests.get(self.base)  # q:annotated-only


def use_client(c: Client) -> Client:
    Client("/c1")
    x: Client = c
    return x


def plain(url):
    requests.get(url)  # q:local-shadow


def use_plain():
    plain("/pl")
    url = "/other"
    return url
`

const review1ModPy = `import requests


def mod_cb(url):
    requests.get(url)  # q:module-display


def use():
    mod_cb("/m")


HANDLERS = [mod_cb]
`

const review1LamPy = `import requests


def cb(url):
    requests.get(url)  # q:mod-lambda


def use():
    cb("/m")


H = lambda u: cb(u)


def cb2(url):
    requests.get(url)  # q:arg-display


def reg(register):
    cb2("/r")
    register(handlers=[cb2])


class Plug:
    def __init__(self, url):
        self.url = url

    def go(self):
        requests.get(self.url)  # q:class-display


def plugs():
    Plug("/p")
    return [Plug]


def cb3(url):
    requests.get(url)  # q:module-loop


for u in ["/l1"]:
    cb3(u)
`

const review1Cs = `using System;
using System.Net.Http;

namespace Acme.App
{
    public class Api
    {
        private readonly HttpClient http;
        public void G<T>(string url) { http.GetAsync(url); } // q:generic
        public void UseG() { G<int>("/g"); G<List<int>>("/g2"); }

        public void N(string url) { http.GetAsync(url); } // q:null-cond
        public static void UseN(Api a) { a?.N("/n"); }

        public void Nm(string url) { http.GetAsync(url); } // q:nameof
        public void UseNm() { Nm("/nm"); var s = nameof(Nm); }
    }

    public class P(string u)
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(u); } // q:primary
        public static void Make() { new P("/p"); }
    }

    public record R(string Url)
    {
        private static readonly HttpClient http;
        public void Go() { http.GetAsync(Url); } // q:record
        public static void Make() { new R("/r"); }
    }

    public class Made
    {
        private readonly HttpClient http;
        private readonly string baseUrl;
        public Made(string baseUrl) { this.baseUrl = baseUrl; }
        public void Go() { http.GetAsync(baseUrl); } // q:return-new
        public static Made Create() { return new("/rn"); }
        public static Made Other() => new("/rn2");
        public static Made Third() => new Made("/rn3");
    }

    public class Fluent
    {
        private readonly HttpClient http;
        public Fluent With(string url) { http.GetAsync(url); return this; } // q:fluent
        public static void Use(Fluent f)
        {
            f
                .With("/f1")
                .With("/f2");
        }
    }
}
`

const review1ObjCs = `namespace Acme.App
{
    public class Other
    {
        public static object Make() { return new("/obj"); }
    }
}
`

const review1NsBase = `using System.Net.Http;

namespace Acme.App.Sub
{
    public class D : Controller
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(Url()); } // q:enclosing-ns
    }
}
`

const review1NsSame = `using System.Net.Http;

namespace Acme.App
{
    public class E : Controller
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(Url()); } // q:same-ns
    }
}
`

const review1NsOther = `using System.Net.Http;

namespace Acme.Web
{
    public class F : Controller
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(Url()); } // q:other-ns
    }
}
`

const review1NsUsing = `using System.Net.Http;

namespace Acme.App.Sub
{
    using Lib;

    public class G : Controller
    {
        private readonly HttpClient http;
        public void Go() { http.GetAsync(Url()); } // q:nested-using
    }
}
`

const review1Ctl = `namespace Acme.App
{
    public class Controller
    {
        public string Url() => "/ctl";
    }
}
`

const review1CapPy = `import requests


class D(Base):
    def go(self):
        requests.get(self.url)  # q:cap-field

    def m(self, p):
        requests.get(p)  # q:cap-param


def use(d: D):
    d.m("/x")
`

const review1RecvCs = `using System;
using System.Net.Http;
using Lib;

namespace Acme.App
{
    public class Sender
    {
        private readonly HttpClient http;
        public void Send(string p) { http.GetAsync(p); } // q:untyped-var
        public void Post(string p) { http.GetAsync(p); } // q:chain
        public void Put(string p) { http.GetAsync(p); } // q:field-untyped
        public void Del(string p) { http.GetAsync(p); } // q:param-untyped
    }

    public class User
    {
        private readonly dynamic svc;
        public void M(Factory f) {
            var x = f.Make();
            x.Send("/u");
            new Sender().Send("/t");
            f.Make().Post("/c");
            new Sender().Post("/t");
            svc.Put("/f");
            new Sender().Put("/t");
        }
        public void N(object o, Sender s) { ((Sender)o).Del("/cast"); s.Del("/t"); }
    }
}
`

const review1RecvPy = `import requests
from lib import factory


class Sender:
    def send(self, p):
        requests.get(p)  # q:py-untyped-var

    def post(self, p):
        requests.get(p)  # q:py-chain


class User:
    def __init__(self):
        self.client = factory()

    def m(self):
        x = factory()
        x.send("/u")
        Sender().send("/t")
        self.client.post("/c")
        Sender().post("/t")
`

func TestValueSetsParametersReview1(t *testing.T) {
	py := extractAll(t, []srcFile{{rel: "app/r.py", module: "app.r", project: "app", src: review1Py}})
	runValues(t, py, "app/r.py", review1Py, map[string]string{
		// A function in a container display escapes: its callers are not seen.
		"display-in-fn":    "open unknown_binding parameter:url",
		"display-in-class": "open unknown_binding parameter:url",
		"dict-in-fn":       "open unknown_binding parameter:url",
		"tuple-in-fn":      "open unknown_binding parameter:url",
		"inner-display":    "open unknown_binding parameter:u",
		"subscript-store":  "open unknown_binding parameter:url",
		"for-iter":         "open unknown_binding parameter:url",
		// A string naming it as a dotted path, or eval of computed code.
		"path-string":   "open unknown_binding parameter:url",
		"lambda":        "open unknown_binding parameter:url",
		"inner":         "open unknown_binding parameter:u",
		"ternary-value": "open unknown_binding parameter:url",
		// The receiver's type is not followed: any method so named.
		"untyped-recv": "closed parameter:p '/q' '/typed'",
		// A local holding the class calls through the type (self is "/obj").
		"local-class": "closed parameter:p '/inst' '/lc'",
		// A local holding the class or an instance: the binding is unknown.
		// k may be the class or an instance; as an instance the call has
		// one argument too many and raises.
		"local-class-mixed": "closed parameter:p '/lc'",
		"module-class":      "closed parameter:p '/mc'",
		"static-self":       "closed parameter:u '/st' '/st2'",
		// An annotation is no use of the class; a local named like a
		// function is not the function.
		"annotated-only": "closed field:base '/c1'",
		"local-shadow":   "closed parameter:url '/pl'",
	})
	// eval or exec of built code may call any function.
	evalPy := "import requests\n\n\ndef cb(url):\n    requests.get(url)  # q:eval\n\n\ndef reg(code):\n    cb(\"/d\")\n    eval(code)\n"
	runValues(t, extractAll(t, []srcFile{{rel: "app/e.py", module: "app.e", project: "app", src: evalPy}}), "app/e.py", evalPy,
		map[string]string{"eval": "open unknown_binding parameter:url"})
	noEval := strings.Replace(evalPy, "eval(code)", "print(code)", 1)
	runValues(t, extractAll(t, []srcFile{{rel: "app/e.py", module: "app.e", project: "app", src: noEval}}), "app/e.py", noEval,
		map[string]string{"eval": "closed parameter:url '/d'"})
	mod := extractAll(t, []srcFile{{rel: "app/m.py", module: "app.m", project: "app", src: review1ModPy}})
	runValues(t, mod, "app/m.py", review1ModPy, map[string]string{"module-display": "open unknown_binding parameter:url"})
	lam := extractAll(t, []srcFile{{rel: "app/l.py", module: "app.l", project: "app", src: review1LamPy}})
	runValues(t, lam, "app/l.py", review1LamPy, map[string]string{
		// A lambda's parameter, or a module-level loop variable, is open.
		"mod-lambda":    "open unknown_binding parameter:url",
		"module-loop":   "open unknown_binding parameter:url",
		"arg-display":   "open unknown_binding parameter:url",
		"class-display": "open unknown_binding field:url",
	})
	recvPy := extractAll(t, []srcFile{{rel: "app/s.py", module: "app.s", project: "app", src: review1RecvPy}})
	runValues(t, recvPy, "app/s.py", review1RecvPy, map[string]string{
		"py-untyped-var": "closed parameter:p '/t' '/u'",
		"py-chain":       "closed parameter:p '/c' '/t'",
	})
	srcs := []srcFile{{rel: "app/d.py", module: "app.d", project: "app", src: review1CapPy}}
	for i := 0; i < 6; i++ {
		srcs = append(srcs, srcFile{rel: fmt.Sprintf("app/b%d.py", i), module: fmt.Sprintf("app.b%d", i), project: "app",
			src: fmt.Sprintf("class Base:\n    def __init__(self):\n        self.url = \"/b%d\"\n", i)})
	}
	capped := extractAll(t, srcs)
	runValues(t, capped, "app/d.py", review1CapPy, map[string]string{
		"cap-field": "open unknown_binding field:url",
		"cap-param": "open unknown_binding parameter:p",
	})

	cs := extractAll(t, []srcFile{{rel: "src/App/Api.cs", project: "src/App", src: review1Cs}})
	runValues(t, cs, "src/App/Api.cs", review1Cs, map[string]string{
		// A generic method's call is a call, not a method group.
		"generic":   "closed parameter:url '/g' '/g2'",
		"null-cond": "closed parameter:url '/n'",
		// nameof names the method as a token: open (sound, not precise).
		"nameof":  "open unknown_binding parameter:url",
		"primary": "closed parameter:u '/p'",
		"record":  "closed parameter:Url '/r'",
		// `return new(...)` and `=> new(...)` build the declared return type
		// (Made, whose constructor opens); P's and R's stay closed.
		"return-new": "open unknown_binding field:baseUrl",
		// A call split over lines keeps its call fact.
		"fluent": "closed parameter:url '/f1' '/f2'",
	})
	// A target-typed new returned as `object` may build any type: every
	// constructor of the project opens.
	withObj := extractAll(t, []srcFile{
		{rel: "src/App/Api.cs", project: "src/App", src: review1Cs},
		{rel: "src/App/Other.cs", project: "src/App", src: review1ObjCs},
	})
	runValues(t, withObj, "src/App/Api.cs", review1Cs, map[string]string{
		"primary": "open unknown_binding parameter:u",
		"record":  "open unknown_binding parameter:Url",
	})
	ns := extractAll(t, []srcFile{
		{rel: "src/App/D.cs", project: "src/App", src: review1NsBase},
		{rel: "src/App/E.cs", project: "src/App", src: review1NsSame},
		{rel: "src/App/F.cs", project: "src/App", src: review1NsOther},
		{rel: "src/App/G.cs", project: "src/App", src: review1NsUsing},
		{rel: "src/App/C.cs", project: "src/App", src: review1Ctl},
	})
	// C# looks a base up in the enclosing namespaces first: no guess.
	runValues(t, ns, "src/App/D.cs", review1NsBase, map[string]string{"enclosing-ns": "closed call_result:Url '/ctl'"})
	runValues(t, ns, "src/App/E.cs", review1NsSame, map[string]string{"same-ns": "closed call_result:Url '/ctl'"})
	// A namespace that does not enclose the type is still a guess.
	runValues(t, ns, "src/App/F.cs", review1NsOther, map[string]string{"other-ns": "open unknown_binding call_result:Url"})
	// A using inside the namespace block is looked at before an outer
	// namespace: Lib.Controller may be the base.
	runValues(t, ns, "src/App/G.cs", review1NsUsing, map[string]string{"nested-using": "open unknown_binding call_result:Url"})
	recvCs := extractAll(t, []srcFile{{rel: "src/App/S.cs", project: "src/App", src: review1RecvCs}})
	runValues(t, recvCs, "src/App/S.cs", review1RecvCs, map[string]string{
		"untyped-var":   "closed parameter:p '/t' '/u'",
		"chain":         "closed parameter:p '/c' '/t'",
		"field-untyped": "closed parameter:p '/f' '/t'",
		"param-untyped": "closed parameter:p '/cast' '/t'",
	})
}

// An uninitialized C# field holds null only where code may read it before
// every constructor assigns it: a top-level assignment of the constructor
// body, after nothing that may read the field, settles it.
const ctorAssignCs = `using System.Net.Http;

namespace Acme.App
{
    public class Assigned
    {
        private readonly HttpClient http;
        private string path;
        public Assigned(HttpClient h)
        {
            http = h;
            path = "/a1"; // set first
        }
        public void Use() { path = "/a2"; }
        public void Go() { http.GetAsync("http://h" + path); } // q:assigned
    }

    public class Chained
    {
        private readonly HttpClient http;
        private string path;
        public Chained() : this(1) { }
        public Chained(int x) { this.path = "/c1"; }
        public void Go() { http.GetAsync("http://h" + path); } // q:chained
    }

    public class Conditional
    {
        private readonly HttpClient http;
        private string path;
        public Conditional(bool f)
        {
            if (f)
                path = "/k1";
        }
        public void Go() { http.GetAsync("http://h" + path); } // q:conditional
    }

    public class CalledFirst
    {
        private readonly HttpClient http;
        private string path;
        public CalledFirst()
        {
            Init();
            path = "/f1";
        }
        private void Init() { }
        public void Go() { http.GetAsync("http://h" + path); } // q:called-first
    }

    public class ReturnFirst
    {
        private readonly HttpClient http;
        private string path;
        public ReturnFirst(bool f)
        {
            if (f) { return; }
            path = "/r1";
        }
        public void Go() { http.GetAsync("http://h" + path); } // q:return-first
    }

    public class NoCtor
    {
        private readonly HttpClient http;
        private string path;
        public void Use() { path = "/n1"; }
        public void Go() { http.GetAsync("http://h" + path); } // q:no-ctor
    }

    public class OneMissing
    {
        private readonly HttpClient http;
        private string path;
        public OneMissing() { path = "/m1"; }
        public OneMissing(int x) { }
        public void Go() { http.GetAsync("http://h" + path); } // q:one-missing
    }

    public class Based : Plain
    {
        private readonly HttpClient http;
        private string path;
        public Based() { path = "/b1"; }
        public void Go() { http.GetAsync("http://h" + path); } // q:based
    }

    public class Plain { }

    public class Shadowed
    {
        private readonly HttpClient http;
        private string path;
        public Shadowed(string path) { path = "/s0"; }
        public void Set() { path = "/s1"; }
        public void Go() { http.GetAsync("http://h" + path); } // q:shadowed
    }

    public class ReadFirst
    {
        private readonly HttpClient http;
        private string path;
        private string copy;
        public ReadFirst()
        {
            copy = path;
            path = "/rf";
        }
        public void Go() { http.GetAsync("http://h" + path); } // q:read-first
    }
}
`

func TestValueSetsConstructorAssignedField(t *testing.T) {
	fs := extractAll(t, []srcFile{{rel: "src/App/C.cs", project: "src/App", src: ctorAssignCs}})
	runValues(t, fs, "src/App/C.cs", ctorAssignCs, map[string]string{
		"assigned": "closed field:path 'http://h/a1' 'http://h/a2'",
		"chained":  "closed field:path 'http://h/c1'",
		// Not settled: null stays a value (C# renders it as "").
		"conditional":  "closed field:path 'http://h' 'http://h/k1'",
		"called-first": "closed field:path 'http://h' 'http://h/f1'",
		"return-first": "closed field:path 'http://h' 'http://h/r1'",
		"no-ctor":      "closed field:path 'http://h' 'http://h/n1'",
		"one-missing":  "closed field:path 'http://h' 'http://h/m1'",
		"based":        "closed field:path 'http://h' 'http://h/b1'",
		"read-first":   "closed field:path 'http://h' 'http://h/rf'",
		// The constructor assigns its parameter of the same name.
		"shadowed": "closed field:path 'http://h' 'http://h/s1'",
	})
}

// argAt is the position of argument i of the call to name on line line of
// file rel.
func argAt(t *testing.T, fs []syntax.FileResult, rel string, line int, name string, i int) syntax.Pos {
	t.Helper()
	for _, f := range fs {
		if f.Path != rel {
			continue
		}
		for _, c := range f.Calls {
			if c.Line == line && c.Expr.Text == name && len(c.ArgPos) > i {
				return c.ArgPos[i]
			}
		}
	}
	t.Fatalf("%s:%d: no call of %s with argument %d", rel, line, name, i)
	return syntax.Pos{}
}

// The wrapper caller is the call site (R8): the argument Bind binds at
// hop 1 is the caller's own expression, so a literal keeps OwnLocal; a
// parameter there is a hop like any other and is foreign.
func TestValueSetsBindOwnArgument(t *testing.T) {
	fs := loadTree(t, "../../../testdata/http-workspace/storefront")
	billing, sets := "shop/billing_client.py", "shop/value_sets.py"
	qs := []resolve.ValueQuery{
		{File: billing, Arg: argAt(t, fs, billing, 7, "get", 0),
			Bind: map[string]resolve.ArgRef{"path": {File: billing, Pos: argAt(t, fs, billing, 11, "get_json", 0)}}},
		{File: sets, Arg: argAt(t, fs, sets, 57, "get", 0),
			Bind: map[string]resolve.ArgRef{"path": {File: sets, Pos: argAt(t, fs, sets, 61, "get_json", 0)}}},
	}
	got := resolve.ResolveAll(fs, resolve.DefaultCap, false).Values.ValueSets(qs)
	want := []string{
		"closed parameter:path own 'http://billing-api:5000/api/invoices/42'",
		"closed parameter:path 'http://billing-api:5000/api/archive/5' 'http://billing-api:5000/api/reports/5'",
	}
	for i := range qs {
		if s := showSet(got[i]); s != want[i] {
			t.Errorf("query %d: got %s, want %s", i, s, want[i])
		}
	}
}

// Ruling B: a number interpolated into a string is its decimal text, as
// Python f-strings and C# interpolation render it.
func TestValueSetsNumberParts(t *testing.T) {
	sf := loadTree(t, "../../../testdata/http-workspace/storefront")
	sets := "shop/value_sets.py"
	inner := argAt(t, sf, sets, 45, "get", 0)
	pyQs := []resolve.ValueQuery{
		{File: sets, Arg: inner, Bind: map[string]resolve.ArgRef{"kind": {File: sets, Pos: argAt(t, sf, sets, 49, "fetch_section", 0)}}},
		{File: sets, Arg: inner, Bind: map[string]resolve.ArgRef{"kind": {File: sets, Pos: argAt(t, sf, sets, 53, "fetch_section", 0)}}},
	}
	got := resolve.ResolveAll(sf, resolve.DefaultCap, false).Values.ValueSets(pyQs)
	for i, want := range []string{
		"closed call_result:section_path 'http://billing-api:5000/api/reports/4'",
		"closed call_result:section_path 'http://billing-api:5000/api/archive/4'",
	} {
		if s := showSet(got[i]); s != want {
			t.Errorf("value_sets.py bound %d: got %s, want %s", i, s, want)
		}
	}
	ba := loadTree(t, "../../../testdata/http-workspace/billing-api")
	stock := "Clients/StockClient.cs"
	csQs := []resolve.ValueQuery{
		{File: stock, Arg: argAt(t, ba, stock, 33, "GetStringAsync", 0)},
		{File: stock, Arg: argAt(t, ba, stock, 38, "GetStringAsync", 0)},
	}
	got = resolve.ResolveAll(ba, resolve.DefaultCap, false).Values.ValueSets(csQs)
	for i, want := range []string{
		"closed call_result:PathFor 'http://catalog-api:8080/items/2'",
		"closed call_result:PathFor 'http://catalog-api:8080/archive/2'",
	} {
		if s := showSet(got[i]); s != want {
			t.Errorf("StockClient.cs %d: got %s, want %s", i, s, want)
		}
	}
}

// Review round 2 of the parameter rule.
const review2Cs = `using System.Net.Http;

namespace Acme.App
{
    public class StaticF
    {
        private static readonly HttpClient http;
        private static string path;
        public StaticF() { path = "/s1"; }
        public static void Go() { http.GetAsync("http://h" + path); } // q:static-field
    }

    public class Prim()
    {
        private readonly HttpClient http;
        private string path;
        public Prim(string p) : this() { path = p; }
        public static void Make() { new Prim("/p1"); new Prim(); }
        public void Go() { http.GetAsync("http://h" + path); } // q:primary-empty
    }

    public class Loop
    {
        private readonly HttpClient http;
        public void Go()
        {
            for (int i = 0; i < 3; i++)
            {
                http.GetAsync($"/p/{i}"); // q:for-loop
            }
            int page = 1;
            page++;
            http.GetAsync($"/q/{page}"); // q:post-inc
            int n = 5;
            http.GetAsync($"/d/{n:D3}"); // q:fmt-clause
            http.GetAsync($"/a/{n,4}"); // q:align-clause
            http.GetAsync(string.Format("/f/{0:X}", 255)); // q:string-format
            http.GetAsync($"/e/{Kind.B}"); // q:enum
        }
    }

    public enum Kind { A = 1, B = 2 }

    public partial class Part
    {
        private readonly HttpClient http;
        private string path;
        public Part() { path = "/pp"; }
        public void Go() { http.GetAsync("http://h" + path); } // q:partial
    }

    public partial class Part : PBase { }

    public class PBase
    {
        public PBase() { Init(); }
        protected virtual void Init() { }
    }
}
`

const review2Py = `import requests
from enum import Enum

URL = "/mod"
H = lambda URL: requests.get(URL)  # q:mod-lambda-shadow

u = "/x"
for u in ["/l1"]:
    requests.get(u)  # q:mod-loop-shadow


def f():
    g = lambda URL: requests.get(URL)  # q:fn-lambda-shadow
    return g


def h(urls):
    return [requests.get(URL) for URL in urls]  # q:comp-shadow


class Color(Enum):
    RED = 1


def e():
    requests.get(f"/c/{Color.RED}")  # q:py-enum
    n = 5
    requests.get(f"/n/{n:03d}")  # q:py-fmt
    requests.get("/m/{:x}".format(255))  # q:py-format
    requests.get(f"/w/{n=}")  # q:py-debug
    requests.get("/pct/%d" % n)  # q:py-pct


class Svc:
    def m(self, p):
        requests.get(p)  # q:attr-held-class


class Holder:
    def __init__(self):
        self.k = Svc

    def run(self, obj):
        self.k.m(obj, "/lc")


def top():
    Holder().run("/o")


class PlugBase:
    def __init__(self, url):
        self.url = url

    def go(self):
        requests.get(self.url)  # q:sub-escape


class SubPlug(PlugBase):
    pass


def plugs():
    PlugBase("/p")
    return [SubPlug]

`

const review2GlobalsPy = `import requests


def cbg(url):
    requests.get(url)  # q:globals-call


def dyn(name):
    cbg("/g")
    globals()[name]("/dyn")
`

const review2CtorCs = `using System.Net.Http;

namespace Acme.App
{
    public static class Runner { public static void Run(System.Action a) { a(); } public static void Log(string s) { } }

    public class MG
    {
        private readonly HttpClient http;
        private string path;
        public MG() { Runner.Run(Read); path = "/mg"; }
        private void Read() { http.GetAsync("http://h" + path); } // q:method-group
    }

    public class PG
    {
        private readonly HttpClient http;
        private string path;
        private object Fetch => http.GetAsync("http://h" + path); // q:prop-getter
        public PG() { var t = Fetch; path = "/pg"; }
    }

    public class TH
    {
        private readonly HttpClient http;
        private string path;
        public TH() { new System.Threading.Thread(Read).Start(); path = "/th"; }
        private void Read() { http.GetAsync("http://h" + path); } // q:thread
    }
}
`

const review2CappedCs = `using System.Net.Http;

namespace Acme.App
{
    public class D : Base
    {
        private readonly HttpClient http;
        private string path;
        public D() { path = "/d"; }
        protected override void Init() { http.GetAsync("http://h" + path); } // q:capped-base
    }
}
`

const review2NewCs = `using System.Net.Http;
using M = Acme.App.Made;

namespace Acme.App
{
    public class Made
    {
        private readonly HttpClient http;
        private readonly string baseUrl;
        public Made(string baseUrl) { this.baseUrl = baseUrl; }
        public void Go() { http.GetAsync(baseUrl); } // q:alias-new
        public static void A() { var x = new Made("/direct"); }

    }

    public class Made2
    {
        private readonly HttpClient http;
        private readonly string baseUrl;
        public Made2(string baseUrl) { this.baseUrl = baseUrl; }
        public void Go() { http.GetAsync(baseUrl); } // q:nullable-new
        public static void A() { var x = new Made2("/direct"); }
    }
}
`

const review2HeldPy = `import requests


class Svc:
    def m(self, p):
        requests.get(p)  # q:param-class


def run(k, obj):
    k.m(obj, "/k")
    s = Svc()
    s.m("/inst")


def go(o):
    run(Svc, "/o")


class Svc3:
    def m3(self, p):
        requests.get(p)  # q:sub-class


TYPES = {"a": Svc3}


def run3(obj="/o3"):
    t = TYPES["a"]
    t.m3(obj, "/sub")
    s = Svc3()
    s.m3("/inst")


def top():
    run3("/o3")
`

const review2InstPy = `import requests


class Svc:
    def m(self, p):
        requests.get(p)  # q:simple


def run3(obj):
    s = Svc()
    s.m("/inst")
`

const review2InstCallPy = `import requests


class Svc:
    def m(self, p):
        requests.get(p)  # q:simple


def run3(obj):
    Svc().m("/inst")
`

func TestValueSetsParametersReview2(t *testing.T) {
	cs := extractAll(t, []srcFile{{rel: "src/App/Z.cs", project: "src/App", src: review2Cs}})
	runValues(t, cs, "src/App/Z.cs", review2Cs, map[string]string{
		// A static field is no instance's: its null stays.
		"static-field":  "closed field:path 'http://h' 'http://h/s1'",
		"primary-empty": "open unknown_binding field:path",
		// ++ and -- write the local.
		"for-loop": "open unknown_binding local:i",
		"post-inc": "open unknown_binding local:page",
		// A format spec or alignment makes the part opaque.
		"fmt-clause":    "closed own '/d/*'",
		"align-clause":  "closed own '/a/*'",
		"string-format": "closed own '/f/*'",
		"enum":          "closed own '/e/<Kind.B>'",
		// A part with a base keeps the null.
		"partial": "closed field:path 'http://h' 'http://h/pp'",
	})
	py := extractAll(t, []srcFile{{rel: "app/z.py", module: "app.z", project: "app", src: review2Py}})
	runValues(t, py, "app/z.py", review2Py, map[string]string{
		// A module-level lambda parameter or loop variable binds the name.
		"mod-lambda-shadow": "open unknown_binding",
		"mod-loop-shadow":   "open unknown_binding",
		"fn-lambda-shadow":  "open unknown_binding local:URL",
		"comp-shadow":       "open unknown_binding local:URL",
		"py-enum":           "closed own '/c/<Color.RED>'",
		"py-fmt":            "closed own '/n/*'",
		"py-format":         "closed own '/m/*'",
		"py-debug":          "closed own '/w/*'",
		"py-pct":            "open unknown_binding",
		// self.k may hold the class: both bindings, each that the arguments
		// fit (as an instance, m(obj, "/lc") has one too many).
		"attr-held-class": "closed parameter:p '/lc'",
		// A subclass escaping builds the base's __init__ unseen.
		"sub-escape": "open unknown_binding field:url",
	})
	gl := extractAll(t, []srcFile{{rel: "app/g.py", module: "app.g", project: "app", src: review2GlobalsPy}})
	runValues(t, gl, "app/g.py", review2GlobalsPy, map[string]string{"globals-call": "open unknown_binding parameter:url"})
	ctor := extractAll(t, []srcFile{{rel: "src/App/Z.cs", project: "src/App", src: review2CtorCs}})
	runValues(t, ctor, "src/App/Z.cs", review2CtorCs, map[string]string{
		// A method group or property of the type before the assignment may
		// read the field first.
		"method-group": "closed field:path 'http://h' 'http://h/mg'",
		"prop-getter":  "closed field:path 'http://h' 'http://h/pg'",
		"thread":       "closed field:path 'http://h' 'http://h/th'",
	})
	srcs := []srcFile{{rel: "src/App/D.cs", project: "src/App", src: review2CappedCs}}
	for i := 0; i < 8; i++ {
		srcs = append(srcs, srcFile{rel: fmt.Sprintf("src/App/B%d.cs", i), project: "src/App",
			src: fmt.Sprintf("namespace N%d { public class Base { public Base() { Init(); } protected virtual void Init() { } } }\n", i)})
	}
	runValues(t, extractAll(t, srcs), "src/App/D.cs", review2CappedCs, map[string]string{"capped-base": "closed field:path 'http://h' 'http://h/d'"})
	nw := extractAll(t, []srcFile{{rel: "src/App/Z.cs", project: "src/App", src: review2NewCs}})
	runValues(t, nw, "src/App/Z.cs", review2NewCs, map[string]string{
		"alias-new":    "closed field:baseUrl '/direct'",
		"nullable-new": "closed field:baseUrl '/direct'",
	})
	held := extractAll(t, []srcFile{{rel: "app/z.py", module: "app.z", project: "app", src: review2HeldPy}})
	runValues(t, held, "app/z.py", review2HeldPy, map[string]string{
		// A receiver not proven an instance binds both ways, each that the
		// arguments fit: as an instance, m(obj, "/k") raises.
		"param-class": "closed parameter:p '/inst' '/k'",
		"sub-class":   "closed parameter:p '/inst' '/sub'",
	})
	for _, src := range []string{review2InstPy, review2InstCallPy} {
		inst := extractAll(t, []srcFile{{rel: "app/z.py", module: "app.z", project: "app", src: src}})
		runValues(t, inst, "app/z.py", src, map[string]string{"simple": "closed parameter:p '/inst'"})
	}
}

// Review round 2: a receiver binds both ways unless it is proven an
// instance or a type; a rebinding the evaluator does not follow disproves
// both.
const review2BothPy = `import requests


class Svc:
    def m(self, p, q="/q"):
        requests.get(p)  # q:both-fit
        requests.get(q)  # q:both-fit-q


class Loc:
    def ml(self, p, q="/q"):
        requests.get(p)  # q:inst-rebound


class Mod:
    def mt(self, p, q="/q"):
        requests.get(p)  # q:type-rebound


class Inst:
    def mi(self, p, q="/q"):
        requests.get(p)  # q:proven-inst


K = Mod
S = Loc()


def K():
    pass


def S():
    pass


class Both:
    def mb(self, p, q="/q"):
        requests.get(p)  # q:class-and-value


B = Both()


class B:
    pass


def run(k, xs):
    B.mb("/i", "/j")
    k.m("/a", "/b")
    S.ml("/c", "/d")
    K.mt("/e", "/f")
    i = Inst()
    i.mi("/g", "/h")
`

func TestValueSetsBothBindings(t *testing.T) {
	fs := extractAll(t, []srcFile{{rel: "app/b.py", module: "app.b", project: "app", src: review2BothPy}})
	runValues(t, fs, "app/b.py", review2BothPy, map[string]string{
		"both-fit":     "closed parameter:p '/a' '/b'",
		"both-fit-q":   "closed parameter:q '/b' '/q'",
		"inst-rebound": "closed parameter:p '/c' '/d'",
		"type-rebound": "closed parameter:p '/e' '/f'",
		"proven-inst":  "closed parameter:p '/g'",
		// B names a class and is assigned an instance: both bindings.
		"class-and-value": "closed parameter:p '/i' '/j'",
	})
	// globals(), vars() and a module's __dict__ read a namespace by name.
	for _, g := range []string{"    globals().get(name)(\"/dyn\")\n", "    vars(mod)[name](\"/dyn\")\n", "    mod.__dict__[name](\"/dyn\")\n"} {
		src := strings.Replace(review2GlobalsPy, "    globals()[name](\"/dyn\")\n", g, 1)
		fs := extractAll(t, []srcFile{{rel: "app/g.py", module: "app.g", project: "app", src: src}})
		runValues(t, fs, "app/g.py", src, map[string]string{"globals-call": "open unknown_binding parameter:url"})
	}
}

// Review round 3 of the parameter rule.
const review3Py = `import requests


class Svc:
    def m(self, p):
        requests.get(p)  # q:ann-type


def run(k: type[Svc], obj):
    k.m(obj, "/k")


def go():
    run(Svc, "/o")
    Svc().m("/inst")


class Svc2:
    def m2(self, p):
        requests.get(p)  # q:ann-Type


def run2(k: "Type[Svc2]", obj):
    k.m2(obj, "/k")


def go2():
    run2(Svc2, "/o")
    Svc2().m2("/inst")


class Svc3:
    def m3(self, p):
        requests.get(p)  # q:ann-plain


def run3(k: Svc3, obj):
    k.m3(obj, "/k")


def go3():
    run3(Svc3, "/o")
    Svc3().m3("/inst")


class Cls:
    def mc(self, p):
        requests.get(p)  # q:closure


k4 = Cls()


def outer():
    k4 = Cls
    def inner(obj):
        k4.mc(obj, "/cl")
    inner("/o")
    Cls().mc("/inst")


class Dup:
    def md(self, a, p):
        requests.get(a)  # q:dup-kw


def rd(t, obj):
    t.md(obj, "/a", p="/x")


def rr():
    rd(Dup, "/o")
`

const review3LoopPy = `import requests


class B:
    def mb(self, p, q="/q"):
        requests.get(p)  # q:loop-rebind


for B in [B()]:
    pass


def run():
    B.mb("/i", "/j")
`

const review3MatchPy = `import requests

u = "/x"
match cmd:
    case {"u": u}:
        pass

requests.get(u)  # q:mod-match


def f(cmd):
    v = "/y"
    match cmd:
        case [v]:
            pass
    requests.get(v)  # q:fn-match
`

const review3Cs = `using System.Net.Http;

namespace Acme.App
{
    public class Loop
    {
        private readonly HttpClient http;
        private int page = 1;
        public void Go()
        {
            int a = 1;
            (a)++;
            http.GetAsync($"/a/{a}"); // q:paren-inc
            int b = 1;
            (b) += 1;
            http.GetAsync($"/b/{b}"); // q:paren-aug
            page++;
            http.GetAsync($"/f/{page}"); // q:field-inc
            int c = 1;
            c!++;
            http.GetAsync($"/c/{c}"); // q:bang-inc
        }
    }
}
`

const review3GlobPy = `import requests


class B:
    def mb(self, p, q="/q"):
        requests.get(p)  # q:global-rebind


def init():
    global B
    B = B()


def run():
    B.mb("/i", "/j")
`

const review3WithPy = `import requests


class B:
    def mb(self, p, q="/q"):
        requests.get(p)  # q:local-loop


def run():
    for B in [B()]:
        B.mb("/i", "/j")
`

const review3SubPy = `import requests


class PlugBase:
    def __init__(self, url):
        self.url = url

    def go(self):
        requests.get(self.url)  # q:sub-escape


class SubPlug(PlugBase):
    pass


class SubSub(SubPlug):
    pass


def plugs():
    PlugBase("/p")

ESCAPE
`

const review3ModPy = `import requests

U = "/x"
with open("f") as U:
    pass
requests.get(U)  # q:mod-with

V = "/v"
xs = [V for V in ["/c"]]
requests.get(V)  # q:mod-comp-noleak

W = "/w"
if (W := "/walrus"):
    pass
requests.get(W)  # q:mod-walrus

n = 5
requests.get(f"/s/{n!s}")  # q:conv
requests.get("/g/{0:>5}".format(n))  # q:fmt-align


def cbl(url):
    requests.get(url)  # q:locals-call


def dl(name):
    cbl("/g")
    locals()[name]("/dyn")
`

const review3CtorCs = `using System;
using System.Net.Http;

namespace Acme.App
{
    public class EV
    {
        private readonly HttpClient http;
        private string path;
        public event Action Changed;
        public EV() { Changed?.Invoke(); path = "/ev"; }
        public void Go() { http.GetAsync("http://h" + path); } // q:event
    }

    public class CN
    {
        private readonly HttpClient http;
        private const string path = "/c";
        public CN() { }
        public void Go() { http.GetAsync("http://h" + path); } // q:const
    }
}
`

const review3LocalFnCs = `using System.Net.Http;

namespace Acme.App
{
    public static class Runner { public static void Run(System.Action a) { a(); } }

    public class LF
    {
        private readonly HttpClient http;
        private string path;
        public LF()
        {
            Runner.Run(L);
            path = "/lf";
            void L() { Read(); }
        }
        private void Read() { http.GetAsync("http://h" + path); } // q:local-fn
    }

    public class SL
    {
        private readonly HttpClient http;
        private string path;
        public SL()
        {
            Runner.Run(Helper.Go);
            path = "/sl";
        }
        private void Read() { http.GetAsync("http://h" + path); } // q:static-other
    }

    public static class Helper { public static void Go() { } }

    public class AM
    {
        private readonly HttpClient http;
        private string path;
        public AM()
        {
            Runner.Run(delegate { Read(); });
            path = "/am";
        }
        private void Read() { http.GetAsync("http://h" + path); } // q:anon-method
    }
}
`

func TestValueSetsParametersReview3(t *testing.T) {
	py := extractAll(t, []srcFile{{rel: "app/z.py", module: "app.z", project: "app", src: review3Py}})
	runValues(t, py, "app/z.py", review3Py, map[string]string{
		"ann-type": "closed parameter:p '/inst' '/k'",
		"ann-Type": "closed parameter:p '/inst' '/k'",
		// A parameter's annotation does not stop a caller passing the class.
		"ann-plain": "closed parameter:p '/inst' '/k'",
		"closure":   "closed parameter:p '/cl' '/inst'",
		// Deferred (M2): fits does not see the duplicate p, so the
		// instance binding's '/o' stays; it only adds a value.
		"dup-kw": "closed parameter:a '/a' '/o'",
	})
	// A class's name rebound by a module-level loop or a `global`
	// assignment may hold an instance.
	for _, src := range []string{review3LoopPy, review3GlobPy} {
		fs := extractAll(t, []srcFile{{rel: "app/l.py", module: "app.l", project: "app", src: src}})
		want := map[string]string{"loop-rebind": "closed parameter:p '/i' '/j'"}
		if src == review3GlobPy {
			want = map[string]string{"global-rebind": "closed parameter:p '/i' '/j'"}
		}
		runValues(t, fs, "app/l.py", src, want)
	}
	w := extractAll(t, []srcFile{{rel: "app/l.py", module: "app.l", project: "app", src: review3WithPy}})
	runValues(t, w, "app/l.py", review3WithPy, map[string]string{"local-loop": "closed parameter:p '/i' '/j'"})
	// match captures bind the name.
	mp := extractAll(t, []srcFile{{rel: "app/m.py", module: "app.m", project: "app", src: review3MatchPy}})
	runValues(t, mp, "app/m.py", review3MatchPy, map[string]string{
		"mod-match": "open unknown_binding",
		"fn-match":  "open unknown_binding local:v",
	})
	// Increments and compound assignments through `(x)` or `x!` write x.
	cs := extractAll(t, []srcFile{{rel: "src/App/Z.cs", project: "src/App", src: review3Cs}})
	runValues(t, cs, "src/App/Z.cs", review3Cs, map[string]string{
		"paren-inc": "open unknown_binding local:a",
		"paren-aug": "open unknown_binding local:b",
		"field-inc": "open unknown_binding field:page",
		"bang-inc":  "open unknown_binding local:c",
	})
	for _, e := range []string{
		"REG = [SubSub]\n",
		"class Reg:\n    kinds = {\"a\": SubPlug}\n",
		"PATH = \"app.z:SubPlug\"\n",
		"def mk(f):\n    return f(SubPlug)\n",
		"def mk2():\n    return lambda: SubPlug\n",
		"import sys\n\n\ndef mk3(n):\n    return getattr(sys.modules[__name__], n)(\"/d\")\n",
	} {
		src := strings.Replace(review3SubPy, "ESCAPE\n", e, 1)
		fs := extractAll(t, []srcFile{{rel: "app/z.py", module: "app.z", project: "app", src: src}})
		runValues(t, fs, "app/z.py", src, map[string]string{"sub-escape": "open unknown_binding field:url"})
	}
	mod := extractAll(t, []srcFile{{rel: "app/z.py", module: "app.z", project: "app", src: review3ModPy}})
	runValues(t, mod, "app/z.py", review3ModPy, map[string]string{
		"mod-with":        "open unknown_binding",
		"mod-comp-noleak": "open unknown_binding",
		"mod-walrus":      "open unknown_binding",
		"conv":            "closed own '/s/*'",
		"fmt-align":       "closed own '/g/*'",
		"locals-call":     "open unknown_binding parameter:url",
	})
	ctor := extractAll(t, []srcFile{{rel: "src/App/Z.cs", project: "src/App", src: review3CtorCs}})
	runValues(t, ctor, "src/App/Z.cs", review3CtorCs, map[string]string{
		"event": "closed field:path 'http://h' 'http://h/ev'",
		"const": "closed own 'http://h/c'",
	})
	// A local function named before the assignment may read the field;
	// another class's static method cannot reach this instance.
	lf := extractAll(t, []srcFile{{rel: "src/App/Z.cs", project: "src/App", src: review3LocalFnCs}})
	runValues(t, lf, "src/App/Z.cs", review3LocalFnCs, map[string]string{
		"local-fn":     "closed field:path 'http://h' 'http://h/lf'",
		"static-other": "closed field:path 'http://h/sl'",
		"anon-method":  "closed field:path 'http://h' 'http://h/am'",
	})
}

// Final review (I1): four shapes that closed a set missing a value the
// member's code shows.

const finalDataclassPy = `import requests
from dataclasses import dataclass
from typing import NamedTuple
from pydantic import BaseModel
import attr


@dataclass
class DC:
    path: str = "/dc-default"

    def go(self):
        requests.get(self.path)  # q:dataclass


def make_dc():
    return DC(path="/dc-other")


@dataclass
class Bare:
    path: str

    def reset(self):
        self.path = "/bare-reset"

    def go(self):
        requests.get(self.path)  # q:dataclass-nodefault


class Sub(DC):
    path = "/sub"

    def go2(self):
        requests.get(self.path)  # q:dataclass-sub


class PM(BaseModel):
    path: str = "/pm"

    def go(self):
        requests.get(self.path)  # q:pydantic


class NT(NamedTuple):
    path: str = "/nt"

    def go(self):
        requests.get(self.path)  # q:namedtuple


@attr.s(auto_attribs=True)
class AT:
    path: str = "/at"

    def go(self):
        requests.get(self.path)  # q:attrs


class Plain:
    path = "/plain"

    def go(self):
        requests.get(self.path)  # q:plain


class Inert(object):
    path = "/inert"

    def go(self):
        requests.get(self.path)  # q:inert-base
`

const finalShadowPy = `import requests


class Base:
    path = "/base"

    def go(self):
        requests.get(self.path)  # q:prop-override


class Sub(Base):
    @property
    def path(self):
        return "/sub-prop"


class Base2:
    path = "/base2"

    def go(self):
        requests.get(self.path)  # q:method-shadow


class Sub2(Base2):
    def path(self):
        return "/x"


class Base3:
    def __init__(self):
        self.path = "/base3"

    def go(self):
        requests.get(self.path)  # q:prop-override-field


class Sub3(Base3):
    @property
    def path(self):
        return "/sub3"

    @path.setter
    def path(self, v):
        pass


class Lone:
    path = "/lone"

    def go(self):
        requests.get(self.path)  # q:no-shadow
`

const finalImportPy = `import requests

try:
    from app.settings import BASE
except ImportError:
    BASE = "/fallback"


def f1():
    requests.get(BASE)  # q:try-import


M = "/m1"


def f2():
    requests.get(M)  # q:later-star


N = "/n1"


def f3():
    requests.get(N)  # q:assigned-only

from app.other import *
`

const finalImportNoStarPy = `import requests

try:
    from app.settings import BASE
except ImportError:
    BASE = "/fallback"


def f1():
    requests.get(BASE)  # q:try-import

N = "/n1"


def f3():
    requests.get(N)  # q:assigned-only
`

const finalRecordCs = `using System.Net.Http;

namespace Acme.App
{
    public record Rec(string Path)
    {
        private static readonly HttpClient http = new HttpClient();
        public void Go() { http.GetAsync(Path); } // q:positional-with
    }

    public class UsesRec
    {
        public void M() { var r = new Rec("/pos"); var r2 = r with { Path = "/pos-with" }; r2.Go(); }
    }

    public record Rec2(string Url)
    {
        private static readonly HttpClient http = new HttpClient();
        public void Go() { http.GetAsync(Url); } // q:positional-init
    }

    public class UsesRec2
    {
        public void M() { var r = new Rec2("/pos2") { Url = "/pos-init" }; r.Go(); }
    }

    public record Rec3(string Addr)
    {
        private static readonly HttpClient http = new HttpClient();
        public string Copy { get; } = Addr;
        public void Go() { http.GetAsync(Addr); } // q:positional-plain
        public void Go2() { http.GetAsync(Copy); } // q:positional-initializer
        public static Rec3 Make() => new Rec3("/pos3");
    }

    public class Prim(string where)
    {
        private static readonly HttpClient http = new HttpClient();
        public void Go() { http.GetAsync(where); } // q:primary-class
        public static Prim Make() => new Prim("/prim");
    }

    public class Writer
    {
        public void W(Rec3 r) { var c = r with { Copy = "/copy" }; }
    }
}
`

func TestValueSetsFinalReview(t *testing.T) {
	dc := extractAll(t, []srcFile{{rel: "app/dc.py", module: "app.dc", project: "app", src: finalDataclassPy}})
	runValues(t, dc, "app/dc.py", finalDataclassPy, map[string]string{
		// A decorator or a library base may synthesise a constructor that
		// binds each class-body name: DC(path="/dc-other").
		"dataclass":           "open unknown_binding field:path",
		"dataclass-nodefault": "open unknown_binding field:path",
		"dataclass-sub":       "open unknown_binding field:path",
		"pydantic":            "open unknown_binding field:path",
		"namedtuple":          "open unknown_binding field:path",
		"attrs":               "open unknown_binding field:path",
		"plain":               "closed own '/plain'",
		"inert-base":          "closed own '/inert'",
	})
	sh := extractAll(t, []srcFile{{rel: "app/sh.py", module: "app.sh", project: "app", src: finalShadowPy}})
	runValues(t, sh, "app/sh.py", finalShadowPy, map[string]string{
		// A subtype's property or method of the name shadows the attribute.
		"prop-override":       "open unknown_binding field:path",
		"method-shadow":       "open unknown_binding field:path",
		"prop-override-field": "open unknown_binding field:path",
		"no-shadow":           "closed own '/lone'",
	})
	// A module-level name bound by an import as well as an assignment holds
	// either: the assignment's values and the imported name as a leaf.
	im := extractAll(t, []srcFile{{rel: "app/im.py", module: "app.im", project: "app", src: finalImportPy}})
	runValues(t, im, "app/im.py", finalImportPy, map[string]string{
		"try-import":    "closed own '/fallback' '<BASE>'",
		"later-star":    "closed own '/m1' '<M>'",
		"assigned-only": "closed own '/n1' '<N>'",
	})
	ns := extractAll(t, []srcFile{{rel: "app/im.py", module: "app.im", project: "app", src: finalImportNoStarPy}})
	runValues(t, ns, "app/im.py", finalImportNoStarPy, map[string]string{
		"try-import":    "closed own '/fallback' '<BASE>'",
		"assigned-only": "closed own '/n1'",
	})
	// A positional record property is written by `with` and by an object
	// initializer; an initializer reads the parameter itself.
	cs := extractAll(t, []srcFile{{rel: "src/App/R.cs", project: "src/App", src: finalRecordCs}})
	runValues(t, cs, "src/App/R.cs", finalRecordCs, map[string]string{
		"positional-with":        "open unknown_binding parameter:Path",
		"positional-init":        "open unknown_binding parameter:Url",
		"positional-plain":       "closed parameter:Addr '/pos3'",
		"positional-initializer": "open unknown_binding field:Copy",
		"primary-class":          "closed parameter:where '/prim'",
	})
}

// Final review, residual: constructors built by a metaclass, a class
// argument or __init_subclass__; a function-local import shadowing a
// module-level name; a C# primary-constructor parameter assigned in
// another member.

const residualPy = `import abc
import requests
import six
from abc import ABCMeta
from typing import Generic, TypeVar
from libmeta import LibMeta

T = TypeVar("T")


class Meta(type):
    def __call__(cls, **kw):
        obj = super().__call__()
        for k, v in kw.items():
            setattr(obj, k, v)
        return obj


class M1(metaclass=Meta):
    path = "/m1"

    def go(self):
        requests.get(self.path)  # q:metaclass


def mk1():
    return M1(path="/m1-other")


class LM(metaclass=LibMeta):
    path = "/lm"

    def go(self):
        requests.get(self.path)  # q:lib-metaclass


class WM(six.with_metaclass(LibMeta, object)):
    path = "/wm"

    def go(self):
        requests.get(self.path)  # q:with-metaclass


class AutoInit:
    def __init_subclass__(cls, **kw):
        def __init__(self, **values):
            self.__dict__.update(values)
        cls.__init__ = __init__


class AI(AutoInit):
    path = "/ai"

    def go(self):
        requests.get(self.path)  # q:init-subclass


def mk3():
    return AI(path="/ai-other")


class AbcM(metaclass=ABCMeta):
    path = "/abcm"

    def go(self):
        requests.get(self.path)  # q:abc-metaclass


class Gen(Generic[T]):
    path = "/gen"

    def go(self):
        requests.get(self.path)  # q:generic


BASE2 = "/fallback2"


def f9():
    from app.settings import BASE2
    requests.get(BASE2)  # q:local-import


def f10():
    try:
        from app.settings import U
    except ImportError:
        U = "/u-fallback"
    requests.get(U)  # q:local-try-import


def f11():
    requests.get(BASE2)  # q:no-local-import
`

const residualCs = `using System.Net.Http;

namespace Acme.App
{
    public class Prim2(string where)
    {
        private static readonly HttpClient http = new HttpClient();
        public void Go() { http.GetAsync(where); } // q:prim-assigned
        public void Set() { where = "/p2-set"; }
        public static Prim2 Make() => new Prim2("/p2");
    }

    public class Prim3(string where)
    {
        private static readonly HttpClient http = new HttpClient();
        public void Go() { http.GetAsync(where); } // q:prim-augmented
        public void Set() { where += "/more"; }
        public static Prim3 Make() => new Prim3("/p3");
    }

    public class Prim4(string where)
    {
        private static readonly HttpClient http = new HttpClient();
        public void Go() { http.GetAsync(where); } // q:prim-shadowed
        public void Set() { var where = "/local"; where = "/local2"; }
        public static Prim4 Make() => new Prim4("/p4");
    }

    public class Prim5(string where)
    {
        private static readonly HttpClient http = new HttpClient();
        public void Go() { where = "/own"; http.GetAsync(where); } // q:prim-own
        public static Prim5 Make() => new Prim5("/p5");
    }
}
`

func TestValueSetsFinalReviewResidual(t *testing.T) {
	py := extractAll(t, []srcFile{{rel: "app/rs.py", module: "app.rs", project: "app", src: residualPy}})
	runValues(t, py, "app/rs.py", residualPy, map[string]string{
		// A keyword or computed class argument, or __init_subclass__ in the
		// hierarchy, may build a constructor that sets class-body names.
		"metaclass":      "open unknown_binding field:path",
		"lib-metaclass":  "open unknown_binding field:path",
		"with-metaclass": "open unknown_binding field:path",
		"init-subclass":  "open unknown_binding field:path",
		"abc-metaclass":  "closed own '/abcm'",
		"generic":        "closed own '/gen'",
		// A function-local import of the name: the imported name too.
		"local-import":     "closed own '/fallback2' '<BASE2>'",
		"local-try-import": "closed local:U own '/u-fallback' '<U>'",
		"no-local-import":  "closed own '/fallback2'",
	})
	cs := extractAll(t, []srcFile{{rel: "src/App/P.cs", project: "src/App", src: residualCs}})
	runValues(t, cs, "src/App/P.cs", residualCs, map[string]string{
		// Another member of the type assigns the captured parameter.
		"prim-assigned":  "open unknown_binding parameter:where",
		"prim-augmented": "open unknown_binding parameter:where",
		"prim-shadowed":  "closed parameter:where '/p4'",
		"prim-own":       "closed parameter:where '/own' '/p5'",
	})
}
