package httpeval

import (
	"math"
	"sort"
	"sync/atomic"
)

// bytesPerToken is the fixed bytes-per-token ratio the size estimate uses for
// every model (spec 007 research R1).
const bytesPerToken = 2.5

// Printable reasons of the fitting failures.
const (
	reasonTooLarge  = "question too large for the model"
	reasonPromptCut = "prompt may have been cut"
)

// estimateTokens is the token estimate of n bytes: ceil(n / bytesPerToken).
func estimateTokens(n int) int {
	return int(math.Ceil(float64(n) / bytesPerToken))
}

// commonSegments are name segments too common to show that a config key
// relates to a call (research R4).
var commonSegments = map[string]bool{
	"url": true, "uri": true, "base": true, "host": true, "endpoint": true, "self": true,
	"http": true, "https": true, "api": true, "get": true, "post": true, "put": true,
	"patch": true, "delete": true, "path": true, "request": true, "client": true,
	"async": true, "await": true, "return": true, "var": true, "new": true, "the": true,
	"and": true, "for": true, "string": true, "str": true, "json": true, "response": true,
}

// callerWords is the set of name segments in the caller's URL expression,
// symbol and excerpt and in its wrapper's symbol, parameter, URL expression
// and excerpt.
func callerWords(c Caller) map[string]bool {
	seen := map[string]bool{}
	texts := []string{c.URLExpr, c.Symbol, c.Snippet}
	if w := c.Wrapper; w != nil {
		texts = append(texts, w.Symbol, w.Param, w.URLExpr, w.Snippet)
	}
	for _, t := range texts {
		for _, s := range nameSegments(t) {
			seen[s] = true
		}
	}
	return seen
}

// relatedness counts the distinct segments (length >= 3, not common) of key
// that also appear in the caller's segment set (see callerWords).
func relatedness(seen map[string]bool, key string) int {
	counted := map[string]bool{}
	n := 0
	for _, s := range nameSegments(key) {
		if len(s) >= 3 && !commonSegments[s] && seen[s] && !counted[s] {
			counted[s] = true
			n++
		}
	}
	return n
}

// dropOrder lists the indexes of q.Config in the order values are dropped:
// relatedness ascending, then index descending.
func dropOrder(q Question) []int {
	seen := callerWords(q.Caller)
	rel := make([]int, len(q.Config))
	order := make([]int, len(q.Config))
	for i, c := range q.Config {
		rel[i] = relatedness(seen, c.Key)
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		i, j := order[a], order[b]
		if rel[i] != rel[j] {
			return rel[i] < rel[j]
		}
		return i > j
	})
	return order
}

// fitResult is the outcome of fitting one question.
type fitResult int

const (
	fitNone     fitResult = iota // sent unchanged
	fitTrimmed                   // config values dropped
	fitTooLarge                  // does not fit even with no config
)

// fitConfig returns q with the fewest config values dropped (in dropOrder)
// for fits to accept it. Kept values keep their order; the caller, wrapper
// and candidates never change, and q's backing array is not modified. fits
// is assumed monotone: dropping more never makes a question not fit.
func fitConfig(q Question, fits func(Question) bool) (Question, fitResult) {
	if fits(q) {
		return q, fitNone
	}
	order := dropOrder(q)
	trim := func(k int) Question {
		drop := make(map[int]bool, k)
		for _, i := range order[:k] {
			drop[i] = true
		}
		out := q
		out.Config = make([]ConfigValue, 0, len(q.Config)-k)
		for i, c := range q.Config {
			if !drop[i] {
				out.Config = append(out.Config, c)
			}
		}
		return out
	}
	n := len(q.Config)
	if !fits(trim(n)) {
		return trim(n), fitTooLarge
	}
	lo, hi := 1, n // smallest k in [lo, hi] that fits; hi fits
	for lo < hi {
		mid := (lo + hi) / 2
		if fits(trim(mid)) {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return trim(lo), fitTrimmed
}

// FitStats counts the fitting outcomes of one decider; safe for concurrent
// Decide calls.
type FitStats struct {
	asked, fitted, refitted, tooLarge atomic.Int64
}

// fit counts q as asked and fits it with fitConfig, counting a trimmed
// question as fitted and one that cannot fit as too large.
func (s *FitStats) fit(q Question, fits func(Question) bool) (Question, fitResult) {
	s.asked.Add(1)
	out, res := fitConfig(q, fits)
	switch res {
	case fitTrimmed:
		s.fitted.Add(1)
	case fitTooLarge:
		s.tooLarge.Add(1)
	}
	return out, res
}

// FitSnapshot is a point-in-time copy of FitStats: questions asked, trimmed
// before the first send, resent smaller after a size rejection, and failed as
// too large.
type FitSnapshot struct {
	Asked, Fitted, Refitted, TooLarge int
}

// Snapshot returns the current counts.
func (s *FitStats) Snapshot() FitSnapshot {
	return FitSnapshot{
		Asked: int(s.asked.Load()), Fitted: int(s.fitted.Load()),
		Refitted: int(s.refitted.Load()), TooLarge: int(s.tooLarge.Load()),
	}
}
