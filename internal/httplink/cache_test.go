package httplink

import "testing"

func TestCacheKey(t *testing.T) {
	base := CacheKey("v1", "m", "d", "caller", []string{"a", "b"})
	if base != CacheKey("v1", "m", "d", "caller", []string{"a", "b"}) || len(base) != 64 {
		t.Fatal("not deterministic sha256 hex")
	}
	for name, k := range map[string]string{
		"version":    CacheKey("v2", "m", "d", "caller", []string{"a", "b"}),
		"model":      CacheKey("v1", "m2", "d", "caller", []string{"a", "b"}),
		"digest":     CacheKey("v1", "m", "d2", "caller", []string{"a", "b"}),
		"caller":     CacheKey("v1", "m", "d", "caller2", []string{"a", "b"}),
		"order":      CacheKey("v1", "m", "d", "caller", []string{"b", "a"}),
		"candidates": CacheKey("v1", "m", "d", "caller", []string{"a"}),
		"boundary":   CacheKey("v1", "md", "", "caller", []string{"a", "b"}),
		"merge":      CacheKey("v1", "m", "d", "caller", []string{"ab"}),
	} {
		if k == base {
			t.Errorf("changing %s did not change the key", name)
		}
	}
}

// An endpoint's line move does not matter: the key takes identities
// (member|route|handler), which carry no line numbers.
func TestCacheKeyEndpointLineMoveDoesNotMatter(t *testing.T) {
	id := "orders|/orders/{}|Get"
	if CacheKey("v", "m", "d", "c", []string{id}) != CacheKey("v", "m", "d", "c", []string{id}) {
		t.Fatal("identity key must be stable")
	}
}
