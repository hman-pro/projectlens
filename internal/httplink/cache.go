package httplink

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"

	"github.com/hman-pro/projectlens/internal/httpeval"
)

// KeyCandidate is one candidate as the cache key sees it: its endpoint
// identity and the methods it serves (empty: any method). File and line are
// not part of it, so an endpoint moving lines does not change the key; a
// method change does, since the prompt shows the method.
type KeyCandidate struct {
	Identity string
	Methods  []string
}

// KeyInput is everything a cached decision depends on: the cache version
// (extractor plus redactor), the decider prompt version, the model and its
// digest, the caller's material and the candidates in rank order.
type KeyInput struct {
	Version, PromptVersion, Model, Digest, CallerMaterial string
	Candidates                                            []KeyCandidate
}

// CacheKey is the sha256 hex of every field, each length-prefixed so field
// boundaries cannot collide. Candidates are in rank order (the order
// matters); each one's methods are sorted first.
func CacheKey(k KeyInput) string {
	h := sha256.New()
	put := func(s string) {
		h.Write([]byte(strconv.Itoa(len(s)) + ":"))
		h.Write([]byte(s))
	}
	count := func(n int) { h.Write([]byte(strconv.Itoa(n) + "#")) }
	put(k.Version)
	put(k.PromptVersion)
	put(k.Model)
	put(k.Digest)
	put(k.CallerMaterial)
	count(len(k.Candidates))
	for _, c := range k.Candidates {
		put(c.Identity)
		methods := slices.Clone(c.Methods)
		slices.Sort(methods)
		count(len(methods))
		for _, m := range methods {
			put(m)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// addMethods records each of a member's endpoints' methods under its
// workspace identity.
func addMethods(into map[string][]string, member string, eps []httpeval.FactEndpoint) {
	for _, e := range eps {
		into[httpeval.EndpointIdentity(member, e.Key)] = e.Methods
	}
}

// keyCandidates pairs each identity with its methods, in the given order.
func keyCandidates(ids []string, methods map[string][]string) []KeyCandidate {
	out := make([]KeyCandidate, len(ids))
	for i, id := range ids {
		out[i] = KeyCandidate{Identity: id, Methods: methods[id]}
	}
	return out
}
