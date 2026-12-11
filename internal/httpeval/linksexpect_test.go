package httpeval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type linksExpect struct {
	Model []struct {
		Match  string  `yaml:"match"`
		Choose string  `yaml:"choose"`
		Prob   float64 `yaml:"prob"`
	} `yaml:"model"`
	Calls []struct {
		Caller   string `yaml:"caller"`
		Outcome  string `yaml:"outcome"`
		Endpoint string `yaml:"endpoint"`
		Host     string `yaml:"host"`
	} `yaml:"calls"`
}

// TestLinksExpectMatchesExtraction keeps testdata/http-workspace/links-expect.yaml
// honest: it lists exactly the calls the extractor finds in the fixture (the
// commented-out call is not one; the self call in catalog-api is), each rule
// outcome (matched, external) is what the external-host rule and Rules give,
// and a call listed possible or unresolved is one the rules cannot settle.
// The model-assisted outcomes are only checked here for consistency with the
// model: script; the smoke test checks them end to end.
func TestLinksExpectMatchesExtraction(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "http-workspace", "links-expect.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var exp linksExpect
	if err := yaml.Unmarshal(raw, &exp); err != nil {
		t.Fatal(err)
	}

	c := fixtureCorpus(t)
	c.Files = append(c.Files, readFixture(t, "go", "catalog-api", "selfcheck.go"),
		readFixture(t, "python", "storefront", "shop/dynamic_client.py"))
	eps, _, _, callers := extractAll(c, nil)
	hosts := ConfigHosts(c.Config)
	rules := NewRules(c.Config)

	type got struct{ rule, ext string }
	found := map[string]got{}
	for _, cl := range callers {
		var cfg []ConfigValue
		for _, v := range c.Config {
			if v.Member == cl.Member {
				cfg = append(cfg, v)
			}
		}
		g := got{}
		// The link step's external rule (httplink.ExternalHost), restated here
		// because httplink imports this package.
		if cl.Res != nil && cl.Res.Full != "" && cl.Res.Host != "" && !hosts[cl.Res.Host] {
			g.ext = cl.Res.Host
		} else {
			q := BuildQuestion(cl, cfg, Shortlist(cl, cfg, eps), hosts, c.Redactor)
			if a := rules.Decide(context.Background(), q); a.Choice != NoneChoice {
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
		// value_sets.py and StockClient.cs hold wrapper call sites, which come
		// from the indexer's call graph; this corpus has none. The smoke test
		// covers them.
		if strings.HasPrefix(e.Caller, "storefront:shop/value_sets.py:") || strings.HasPrefix(e.Caller, "billing-api:Clients/StockClient.cs:") {
			continue
		}
		g, ok := found[e.Caller]
		if !ok {
			t.Errorf("%s: listed but the extractor finds no such call", e.Caller)
			continue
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
