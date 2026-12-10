package httplink

import (
	"testing"

	"github.com/hman-pro/projectlens/internal/httpeval"
)

func TestCacheKey(t *testing.T) {
	cands := func(cs ...KeyCandidate) []KeyCandidate { return cs }
	a, b := KeyCandidate{Identity: "a", Methods: []string{"GET"}}, KeyCandidate{Identity: "b"}
	key := func(version, prompt, model, digest, caller string, cs []KeyCandidate) string {
		return CacheKey(KeyInput{Version: version, PromptVersion: prompt, Model: model, Digest: digest, CallerMaterial: caller, Candidates: cs})
	}
	base := key("v1", "p1", "m", "d", "caller", cands(a, b))
	if base != key("v1", "p1", "m", "d", "caller", cands(a, b)) || len(base) != 64 {
		t.Fatal("not deterministic sha256 hex")
	}
	if base != key("v1", "p1", "m", "d", "caller", cands(KeyCandidate{Identity: "a", Methods: []string{"GET"}}, b)) {
		t.Error("equal candidates gave another key")
	}
	if key("v1", "p1", "m", "d", "c", cands(KeyCandidate{Identity: "a", Methods: []string{"POST", "GET"}})) !=
		key("v1", "p1", "m", "d", "c", cands(KeyCandidate{Identity: "a", Methods: []string{"GET", "POST"}})) {
		t.Error("method order changed the key")
	}
	for name, k := range map[string]string{
		"version":    key("v2", "p1", "m", "d", "caller", cands(a, b)),
		"prompt":     key("v1", "p2", "m", "d", "caller", cands(a, b)),
		"model":      key("v1", "p1", "m2", "d", "caller", cands(a, b)),
		"digest":     key("v1", "p1", "m", "d2", "caller", cands(a, b)),
		"caller":     key("v1", "p1", "m", "d", "caller2", cands(a, b)),
		"order":      key("v1", "p1", "m", "d", "caller", cands(b, a)),
		"candidates": key("v1", "p1", "m", "d", "caller", cands(a)),
		"methods":    key("v1", "p1", "m", "d", "caller", cands(KeyCandidate{Identity: "a", Methods: []string{"GET", "POST"}}, b)),
		"any method": key("v1", "p1", "m", "d", "caller", cands(KeyCandidate{Identity: "a"}, b)),
		"boundary":   key("v1", "p1", "md", "", "caller", cands(a, b)),
		"merge":      key("v1", "p1", "m", "d", "caller", cands(KeyCandidate{Identity: "aGET"}, b)),
	} {
		if k == base {
			t.Errorf("changing %s did not change the key", name)
		}
	}
}

// TestKeyCandidates: a candidate is keyed by identity and the endpoint's
// methods, so a method change alters the key and a line move does not.
func TestKeyCandidates(t *testing.T) {
	ep := httpeval.FactEndpoint{Key: "/items/{}|List", Methods: []string{"GET"}, File: "api.py", Line: 10}
	keyOf := func(eps ...httpeval.FactEndpoint) string {
		methods := map[string][]string{}
		addMethods(methods, "catalog", eps)
		ids := []string{httpeval.EndpointIdentity("catalog", ep.Key)}
		return CacheKey(KeyInput{Version: "v", PromptVersion: httpeval.DeciderPromptVersion, Model: "m", Digest: "d",
			CallerMaterial: "c", Candidates: keyCandidates(ids, methods)})
	}
	base := keyOf(ep)
	moved := ep
	moved.Line = 42
	if keyOf(moved) != base {
		t.Error("a line move changed the key")
	}
	more := ep
	more.Methods = []string{"GET", "POST"}
	if keyOf(more) == base {
		t.Error("a method change did not change the key")
	}
}
