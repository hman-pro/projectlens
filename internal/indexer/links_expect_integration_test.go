//go:build integration

package indexer

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/httplink"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// fileValues answers each query from the value index of the member that
// holds its file (the fixture members' paths do not collide).
type fileValues map[string]*resolve.ValueIndex

func (m fileValues) ValueSets(qs []httpeval.ValueQuery) []httpeval.ValueSet {
	out := make([]httpeval.ValueSet, len(qs))
	for i, q := range qs {
		out[i] = valueSource{values: m[q.File]}.ValueSets([]httpeval.ValueQuery{q})[0]
	}
	return out
}

// TestLinksExpectMatchesExtraction keeps testdata/http-workspace/links-expect.yaml
// honest: it lists exactly the calls the indexed fixture members hold (the
// commented-out call is not one; the self call in catalog-api is), each with
// the value sets the indexer gives it; each rule outcome (matched, external)
// is what the link step's external-host rule and Rules give, and a call
// listed possible or unresolved is one the rules cannot settle. The
// model-assisted outcomes are only checked here for consistency with the
// model: script; the smoke test checks them end to end. It lives here, not in
// internal/httpeval, because value sets need the syntax parse (cgo) and
// wrapper callers need the stored call graph.
func TestLinksExpectMatchesExtraction(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "http-workspace", "links-expect.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var exp struct {
		Model []struct {
			Match  string `yaml:"match"`
			Choose string `yaml:"choose"`
		} `yaml:"model"`
		Calls []struct {
			Caller   string `yaml:"caller"`
			Outcome  string `yaml:"outcome"`
			Endpoint string `yaml:"endpoint"`
			Host     string `yaml:"host"`
			// Patterns, when listed, are the call's closed value set
			// (state several), sorted.
			Patterns []string `yaml:"patterns"`
		} `yaml:"calls"`
	}
	if err := yaml.Unmarshal(raw, &exp); err != nil {
		t.Fatal(err)
	}

	var members []httpeval.MemberSource
	values := fileValues{}
	for _, slug := range []string{"catalog-api", "billing-api", "storefront"} {
		db := testdb.Scratch(t, "ix_linksexpect")
		repo := fixtureMember(t, db, slug)
		members = append(members, httpeval.MemberSource{Slug: slug, Root: repo, DB: db})
		files := parseMember(t, repo)
		vi := resolve.ResolveAll(files, config.DefaultAmbiguityCap, false).Values
		for _, f := range files {
			values[f.Path] = vi
		}
	}
	c, err := httpeval.LoadCorpus(context.Background(), members, httpeval.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	callers, short := httpeval.Shortlists(c, httpeval.ShortlistSize, values)
	hosts := httpeval.ConfigHosts(c.Config)
	rules := httpeval.NewRules(c.Config)

	type got struct{ rule, ext string }
	found := map[string]got{}
	several := map[string][]string{} // the closed value set's patterns of each several call
	for _, cl := range callers {
		if cl.Res != nil && cl.Res.State == httpeval.StateSeveral {
			several[cl.ID()] = cl.Res.Patterns
		}
		if cl.Res == nil || !cl.Res.ValueSets {
			t.Errorf("%s: extracted without value sets", cl.ID())
		}
		var cfg []httpeval.ConfigValue
		for _, v := range c.Config {
			if v.Member == cl.Member {
				cfg = append(cfg, v)
			}
		}
		g := got{ext: httplink.ExternalHost(cl, hosts)}
		if g.ext == "" {
			cands, _ := httpeval.DedupeByIdentity(short[cl.ID()])
			q := httpeval.BuildQuestion(cl, cfg, cands, hosts, c.Redactor)
			if a := rules.Decide(context.Background(), q); a.Choice != httpeval.NoneChoice {
				g.rule = a.Choice
			}
		}
		found[cl.ID()] = g
	}

	listed := map[string]bool{}
	scripted := map[string]string{}
	for _, m := range exp.Model {
		scripted[m.Match] = m.Choose
	}
	for _, e := range exp.Calls {
		if listed[e.Caller] {
			t.Errorf("%s listed twice", e.Caller)
		}
		listed[e.Caller] = true
		g, ok := found[e.Caller]
		if !ok {
			t.Errorf("%s: listed but the extractor finds no such call", e.Caller)
			continue
		}
		if e.Patterns != nil || several[e.Caller] != nil {
			if !slices.Equal(several[e.Caller], e.Patterns) {
				t.Errorf("%s: value set %q, links-expect.yaml lists %q", e.Caller, several[e.Caller], e.Patterns)
			}
		}
		switch e.Outcome {
		case "matched":
			if g.rule != e.Endpoint || e.Endpoint == "" {
				t.Errorf("%s: matched %q, rules settle to %q", e.Caller, e.Endpoint, g.rule)
			}
		case "external":
			if g.ext != e.Host || e.Host == "" {
				t.Errorf("%s: external host %q, rules find %q", e.Caller, e.Host, g.ext)
			}
		case "possible":
			if g != (got{}) {
				t.Errorf("%s: possible, but the rules settle it (%+v)", e.Caller, g)
			}
			if scripted[e.Caller] != e.Endpoint || e.Endpoint == "" {
				t.Errorf("%s: possible %q, model script chooses %q", e.Caller, e.Endpoint, scripted[e.Caller])
			}
		case "unresolved":
			if g != (got{}) {
				t.Errorf("%s: unresolved, but the rules settle it (%+v)", e.Caller, g)
			}
			if _, ok := scripted[e.Caller]; ok {
				t.Errorf("%s: unresolved, but the model script chooses for it", e.Caller)
			}
		default:
			t.Errorf("%s: unknown outcome %q", e.Caller, e.Outcome)
		}
	}
	for id := range found {
		if !listed[id] {
			t.Errorf("%s: the extractor finds this call but links-expect.yaml does not list it", id)
		}
	}
	for m := range scripted {
		if !listed[m] {
			t.Errorf("model script names %s, which is not a listed call", m)
		}
	}
}
