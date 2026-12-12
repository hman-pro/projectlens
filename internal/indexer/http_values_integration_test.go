//go:build integration

package indexer

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/hman-pro/projectlens/internal/census"
	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// storedRes returns every stored call's resolution, keyed file:line.
func storedRes(t *testing.T, db *storage.DB) map[string]httpeval.Resolution {
	t.Helper()
	rows, err := db.Pool.Query(context.Background(), `SELECT file_path, line, caller->'res' FROM http_calls`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]httpeval.Resolution{}
	for rows.Next() {
		var file string
		var line int
		var raw []byte
		if err := rows.Scan(&file, &line, &raw); err != nil {
			t.Fatal(err)
		}
		var r httpeval.Resolution
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &r); err != nil {
				t.Fatalf("%s:%d res: %v", file, line, err)
			}
		}
		out[fmt.Sprintf("%s:%d", file, line)] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// valuesOf renders a resolution's values as their Full texts.
func valuesOf(r httpeval.Resolution) []string {
	var out []string
	for _, v := range r.Values {
		out = append(out, v.Full)
	}
	return out
}

// assertAllValueSets fails unless every stored call carries value sets.
func assertAllValueSets(t *testing.T, res map[string]httpeval.Resolution) {
	t.Helper()
	if len(res) == 0 {
		t.Fatal("no stored calls")
	}
	for id, r := range res {
		if !r.ValueSets {
			t.Errorf("%s: stored without value sets", id)
		}
	}
}

// parseMember parses repo's C#/Python files as a run does (census, parse,
// partial canonicalisation).
func parseMember(t *testing.T, repo string) []syntax.FileResult {
	t.Helper()
	res, err := census.Walk(repo, classifier.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	cands := supportedCandidates(res.Files)
	idx := New(nil, nil, nil, repo, classifier.DefaultConfig(), Options{})
	files, _ := idx.parseSyntax(cands, res.Projects, languageResults(cands))
	syntax.CanonicalizePartials(files)
	return files
}

// TestHTTPFacts_ValueSetsStored is spec 011 FR-020 for a full run: the
// stored callers of a Python member carry value sets (a local assigned two
// literals is several), and the syntax edges are Resolve's.
func TestHTTPFacts_ValueSetsStored(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpvals")
	repo := httpMemberRepo(t)
	runIndexer(t, db, repo, true)

	res := storedRes(t, db)
	assertAllValueSets(t, res)
	r := res["shop/value_sets.py:10"]
	if r.State != httpeval.StateSeveral || !r.Closed || !reflect.DeepEqual(valuesOf(r), []string{"http://billing-api:5000/api/archive/1", "http://billing-api:5000/api/reports/1"}) {
		t.Errorf("value_sets.py:10 = %+v, want several with the archive and reports paths", r)
	}

	// The edges are what Resolve gives over the same parse.
	files := parseMember(t, repo)
	edges, _ := resolve.Resolve(files, config.DefaultAmbiguityCap) // runIndexer's cap
	shared := sharedScips(files)
	var want []string
	for _, e := range edges {
		if shared[e.Language][e.SourceScip] || shared[e.Language][e.TargetScip] {
			continue
		}
		cands, _ := json.Marshal(e.Candidates)
		want = append(want, fmt.Sprintf("%s -> %s %s %s %s %s", e.SourceScip, e.TargetScip, e.EdgeType, e.ConfidenceClass, cands, e.NarrowedBy))
	}
	sort.Strings(want)
	got := syntaxEdges(t, db)
	if len(want) == 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("syntax edges differ from Resolve's:\n%s", diffLines(want, got))
	}
}

// TestHTTPFacts_ValueSetsNoOp: on an up-to-date run, stale facts are
// re-extracted with value sets, with and without a data declaration (whose
// in-memory resolution is reused).
func TestHTTPFacts_ValueSetsNoOp(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts Options
	}{
		{"no declaration", Options{}},
		{"declaration", Options{Data: dataDeclaration(t)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testdb.Scratch(t, "ix_httpvals_noop")
			repo := httpMemberRepo(t)
			runIndexerWith(t, db, repo, true, tc.opts)
			if _, err := db.Pool.Exec(context.Background(), `UPDATE http_facts_meta SET extractor_version = 'old'`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Pool.Exec(context.Background(), `UPDATE http_calls SET caller = caller - 'res'`); err != nil {
				t.Fatal(err)
			}
			runIndexerWith(t, db, repo, false, tc.opts)
			if m, _ := httpMeta(t, db); m.ExtractorVersion != httpeval.FactsVersion() {
				t.Fatalf("facts not re-extracted: version %q", m.ExtractorVersion)
			}
			res := storedRes(t, db)
			assertAllValueSets(t, res)
			if r := res["shop/value_sets.py:10"]; r.State != httpeval.StateSeveral || len(r.Values) != 2 {
				t.Errorf("value_sets.py:10 = %+v, want several with two values", r)
			}
		})
	}
}

// TestHTTPFacts_ValueSetsGo: Go calls stay out of value sets but are still
// extracted with them (open, reason go), in a Go-only member, where no
// syntax resolution runs, and in a mixed one.
func TestHTTPFacts_ValueSetsGo(t *testing.T) {
	goMain := "package main\n\nimport \"net/http\"\n\nfunc main() {\n\tresp, err := http.Get(\"http://catalog-api:8080/items/1\")\n\tif err == nil {\n\t\tresp.Body.Close()\n\t}\n}\n"
	py := "import requests\n\n\ndef fetch(final):\n    path = \"/a/1\"\n    if final:\n        path = \"/b/1\"\n    return requests.get(\"http://billing-api:5000\" + path).json()\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  map[string]string // file:line -> open reason, or "closed"
	}{
		{"go only", map[string]string{"go.mod": "module example.com/svc\n\ngo 1.22\n", "main.go": goMain},
			map[string]string{"main.go:6": httpeval.ReasonGo}},
		{"mixed", map[string]string{"go.mod": "module example.com/svc\n\ngo 1.22\n", "main.go": goMain,
			"py/pyproject.toml": "[project]\nname = \"py\"\n", "py/app/client.py": py},
			map[string]string{"main.go:6": httpeval.ReasonGo, "py/app/client.py:8": "closed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testdb.Scratch(t, "ix_httpvals_go")
			repo := tempRepo(t, tc.files)
			runIndexer(t, db, repo, true)
			res := storedRes(t, db)
			assertAllValueSets(t, res)
			got := map[string]string{}
			for id, r := range res {
				got[id] = r.OpenReason
				if r.Closed {
					got[id] = "closed"
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("stored calls = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestHTTPFacts_ValueSetsIncremental: an incremental run gives the value
// sets a full run gives. A function named as a value in an unchanged file
// (b.py) may be called where the member's code does not show it, so its
// parameter stays open after a run that changes another file.
func TestHTTPFacts_ValueSetsIncremental(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpvals_incr")
	repo := tempRepo(t, map[string]string{
		"pyproject.toml": "[project]\nname = \"app\"\n",
		"app/a.py": "import requests\n\n\ndef get_json(path):\n    return requests.get(\"http://h\" + path).json()\n\n\n" +
			"def load_section(path):\n    return get_json(path)\n\n\ndef load_reports():\n    return load_section(\"/r/1\")\n",
		"app/b.py": "def pick(c):\n    return getattr(c, \"load_section\")\n",
	})
	runIndexer(t, db, repo, true)
	full := storedRes(t, db)["app/a.py:9"]
	if !full.ValueSets || full.Closed || full.OpenReason != httpeval.ReasonUnknownBinding {
		t.Fatalf("full run app/a.py:9 = %+v, want open unknown_binding", full)
	}

	writeFile(t, filepath.Join(repo, "app", "c.py"), "def other():\n    return 1\n")
	commitAll(t, repo, "another file")
	runIndexer(t, db, repo, false)
	if got := storedRes(t, db)["app/a.py:9"]; !reflect.DeepEqual(got, full) {
		t.Errorf("incremental run app/a.py:9 = %+v, full run %+v", got, full)
	}
}

// recordingSource records the queries it is asked and answers each open.
type recordingSource struct{ qs []httpeval.ValueQuery }

func (r *recordingSource) ValueSets(qs []httpeval.ValueQuery) []httpeval.ValueSet {
	r.qs = append(r.qs, qs...)
	return make([]httpeval.ValueSet, len(qs))
}

// fixtureMember copies an http-workspace member into a git repo and indexes it.
func fixtureMember(t *testing.T, db *storage.DB, member string) string {
	t.Helper()
	src, err := filepath.Abs(filepath.Join("..", "..", "testdata", "http-workspace", member))
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	copyTree(t, src, repo)
	runGit(t, repo, "init", "-q", "-b", "main")
	commitAll(t, repo, "fixture")
	runIndexer(t, db, repo, true)
	return repo
}

// TestHTTPFacts_ArgPosMatchesHTTPEval pins the hand-off key (research R2):
// for every HTTP call of a Python and a C# fixture member, the position
// httpeval asks for (the raw call's URL argument, and for a wrapper caller
// the call-site argument bound to the wrapper's parameter) is the real
// extractor's Call.ArgPos for that argument, and the real value index
// matches every query to a call argument.
func TestHTTPFacts_ArgPosMatchesHTTPEval(t *testing.T) {
	httpNames := map[string]bool{"get": true, "GetStringAsync": true}
	for _, tc := range []struct {
		member    string
		lang      string
		wantBinds bool
	}{
		{"storefront", "python", true},
		{"billing-api", "csharp", false},
	} {
		t.Run(tc.member, func(t *testing.T) {
			db := testdb.Scratch(t, "ix_httpvals_argpos")
			repo := fixtureMember(t, db, tc.member)
			corpus, err := httpeval.LoadCorpus(context.Background(), []httpeval.MemberSource{{Root: repo, DB: db}}, httpeval.NewRedactor())
			if err != nil {
				t.Fatal(err)
			}
			rec := &recordingSource{}
			facts := httpeval.ExtractFacts(corpus, rec)

			files := parseMember(t, repo)
			byPath := map[string]*syntax.FileResult{}
			defined := map[string]bool{}
			for i := range files {
				byPath[files[i].Path] = &files[i]
				for _, s := range files[i].Symbols {
					defined[s.Name] = true
				}
			}
			// argAt returns the calls of file with an argument starting at p,
			// and that argument's index.
			argAt := func(file string, p httpeval.Pos) (names []string, idx []int, keys []string) {
				f := byPath[file]
				if f == nil {
					return nil, nil, nil
				}
				for _, c := range f.Calls {
					for i, ap := range c.ArgPos {
						if ap.Line == p.Line && ap.Col == p.Col {
							key := ""
							if i < len(c.Expr.Args) {
								key = c.Expr.Args[i].Key
							}
							names, idx, keys = append(names, c.Expr.Text), append(idx, i), append(keys, key)
						}
					}
				}
				return names, idx, keys
			}
			// paramAt returns the positions of parameter param among the
			// call-site arguments of the member's functions named fn (self or
			// cls not counted).
			paramAt := func(fn, param string) map[int]bool {
				out := map[int]bool{}
				for _, f := range files {
					for si, s := range f.Symbols {
						if s.Name != fn {
							continue
						}
						first, pos := "", -1
						for _, l := range f.Locals {
							if l.FromSymbol != si || l.Param < 0 {
								continue
							}
							if l.Param == 0 {
								first = l.Name
							}
							if l.Name == param {
								pos = l.Param
							}
						}
						if pos < 0 {
							continue
						}
						if s.Kind == "method" && (first == "self" || first == "cls") {
							pos--
						}
						out[pos] = true
					}
				}
				return out
			}

			calls := 0
			for _, c := range facts.Calls {
				if c.Language == tc.lang {
					calls++
				}
			}
			if calls == 0 || len(rec.qs) != calls {
				t.Fatalf("%d queries for %d %s calls, want one per call", len(rec.qs), calls, tc.lang)
			}
			binds := 0
			for _, q := range rec.qs {
				names, idx, _ := argAt(q.File, q.Arg)
				if len(names) != 1 || !httpNames[names[0]] || idx[0] != 0 {
					t.Errorf("query %s %+v: call arguments there %v (indexes %v), want the URL argument of one HTTP call", q.File, q.Arg, names, idx)
				}
				for param, ref := range q.Bind {
					binds++
					names, idx, keys := argAt(ref.File, ref.Pos)
					if len(names) != 1 || !defined[names[0]] || httpNames[names[0]] {
						t.Errorf("query %s %+v binds %s to %+v: call arguments there %v, want one argument of a wrapper call", q.File, q.Arg, param, ref, names)
						continue
					}
					// The bound argument is the parameter's: by keyword, or
					// at the parameter's position.
					if keys[0] != "" {
						if keys[0] != param {
							t.Errorf("query %s %+v binds %s to keyword argument %s", q.File, q.Arg, param, keys[0])
						}
					} else if !paramAt(names[0], param)[idx[0]] {
						t.Errorf("query %s %+v binds %s to argument %d of %s, not the parameter's position %v", q.File, q.Arg, param, idx[0], names[0], paramAt(names[0], param))
					}
				}
			}
			if tc.wantBinds && binds == 0 {
				t.Error("no wrapper call-site argument was asked for")
			}

			for i, vs := range (valueSource{values: resolve.ResolveAll(files, config.DefaultAmbiguityCap, false).Values}).ValueSets(rec.qs) {
				if vs.Reason == httpeval.ReasonAmbiguousCall {
					t.Errorf("query %+v: the value index matches no single call argument", rec.qs[i])
				}
			}
		})
	}
}
