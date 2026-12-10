package httplink

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// CacheKey is the sha256 hex of every field, each length-prefixed so field
// boundaries cannot collide. Candidates are endpoint identities in rank order
// (the order matters), so an endpoint moving lines does not change the key.
func CacheKey(version, model, digest, callerMaterial string, candidates []string) string {
	h := sha256.New()
	put := func(s string) {
		h.Write([]byte(strconv.Itoa(len(s)) + ":"))
		h.Write([]byte(s))
	}
	put(version)
	put(model)
	put(digest)
	put(callerMaterial)
	h.Write([]byte(strconv.Itoa(len(candidates)) + "#"))
	for _, c := range candidates {
		put(c)
	}
	return hex.EncodeToString(h.Sum(nil))
}
