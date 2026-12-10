package httpeval

import (
	"path"
	"strings"
	"unicode"
)

var testDoubleTokens = map[string]bool{
	"fake": true, "fakes": true, "mock": true, "mocks": true, "stub": true, "stubs": true,
	"test": true, "tests": true, "testing": true, "fixture": true, "fixtures": true, "testdata": true,
}

// IsTestDouble reports whether a member-relative, "/"-separated file path
// looks like test-double code (a fake, mock or stub server that survived the
// test-file classifier). It is true when any path segment, the file's base
// name without its extension included, has a token in {fake, fakes, mock,
// mocks, stub, stubs, test, tests, testing, fixture, fixtures, testdata}.
// Segments split into tokens on '.', '_', '-' and CamelCase boundaries
// (FakeBackendServer: fake, backend, server; HTTPMockServer: http, mock,
// server), compared lowercased. Whole tokens only: latest, contest,
// Mockingbird and stubborn are false. Known gap: a single run-together token
// such as the directory "mockserver" is not recognised; substring matching
// was rejected because it would flag real code.
func IsTestDouble(file string) bool {
	segs := strings.Split(file, "/")
	if n := len(segs); n > 0 {
		base := segs[n-1]
		segs[n-1] = strings.TrimSuffix(base, path.Ext(base))
	}
	for _, s := range segs {
		for _, tok := range splitTokens(s) {
			if testDoubleTokens[tok] {
				return true
			}
		}
	}
	return false
}

// splitTokens splits on '.', '_', '-' and CamelCase boundaries and lowercases.
func splitTokens(s string) []string {
	rs := []rune(s)
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = nil
		}
	}
	for i, r := range rs {
		switch {
		case r == '.' || r == '_' || r == '-':
			flush()
			continue
		case unicode.IsUpper(r) && len(cur) > 0:
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || unicode.IsUpper(prev) && nextLower {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return out
}
