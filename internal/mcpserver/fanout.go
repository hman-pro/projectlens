package mcpserver

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// fanOutLimit is how many members one request queries at once (research
// R7); it matches the per-member connection budget in R5.
const fanOutLimit = 8

// outcome is one member's result in a fan-out. reason is empty when fn ran
// and succeeded; otherwise it is the skip reason (FR-020): "missing",
// "not_ready", "not_indexed" or "error: <msg>".
type outcome[T any] struct {
	repo   string
	m      *member
	val    T
	err    error
	reason string
}

// fanOut runs fn once per eligible member, at most fanOutLimit at a time,
// and returns one outcome per member in input order once every call has
// returned. Ineligible members are skipped without calling fn.
func fanOut[T any](ctx context.Context, members []*member, fn func(context.Context, *member) (T, error)) []outcome[T] {
	return fanOutEligible(ctx, members, func(ctx context.Context, m *member) string { return m.eligibility(ctx, true) }, fn)
}

// fanOutAll runs fn on every member, eligible or not, with the same bounded
// concurrency, panic recovery and input order. index_status uses it so that
// missing and not-ready members are listed with their state (FR-022).
func fanOutAll[T any](ctx context.Context, members []*member, fn func(context.Context, *member) (T, error)) []outcome[T] {
	return fanOutEligible(ctx, members, func(context.Context, *member) string { return "" }, fn)
}

// fanOutFor fans out over a resolution's targets. A member named directly
// (home or repo slug) is queried even without a completed code run, exactly
// as a single-project server did; only a cross-member query skips
// not_indexed members.
func fanOutFor[T any](ctx context.Context, res resolution, fn func(context.Context, *member) (T, error)) []outcome[T] {
	requireIndexed := !res.single
	return fanOutEligible(ctx, res.targets, func(ctx context.Context, m *member) string { return m.eligibility(ctx, requireIndexed) }, fn)
}

func fanOutEligible[T any](ctx context.Context, members []*member, eligible func(context.Context, *member) string, fn func(context.Context, *member) (T, error)) []outcome[T] {
	outs := make([]outcome[T], len(members))
	sem := make(chan struct{}, fanOutLimit)
	var wg sync.WaitGroup
	for i, m := range members {
		outs[i].repo, outs[i].m = m.slug, m
		wg.Add(1)
		go func(o *outcome[T], m *member) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				o.err = ctx.Err()
				o.reason = "error: " + o.err.Error()
				return
			}
			defer func() { <-sem }()
			// A panicking member must not take the process down: record it
			// as that member's error.
			defer func() {
				if r := recover(); r != nil {
					o.err = fmt.Errorf("panic: %v", r)
					o.reason = "error: " + o.err.Error()
				}
			}()
			if reason := eligible(ctx, m); reason != "" {
				o.reason = reason
				return
			}
			o.val, o.err = fn(ctx, m)
			if o.err != nil {
				o.reason = "error: " + o.err.Error()
			}
		}(&outs[i], m)
	}
	wg.Wait()
	return outs
}

// skippedOf lists the outcomes that did not answer, in input order.
func skippedOf[T any](outs []outcome[T]) []SkippedMember {
	var out []SkippedMember
	for _, o := range outs {
		if o.reason != "" {
			out = append(out, SkippedMember{Repo: o.repo, Reason: o.reason})
		}
	}
	return out
}

// memberList is one member's result list for merging.
type memberList[T any] struct {
	repo  string
	items []T
}

// mergeScored merges member lists by score descending; ties go to home,
// then by slug, then by the member's own order (research R8). A single
// non-empty list keeps its own order, so a one-member answer is exactly the
// member's. counts holds each member's list length before the cap;
// truncated is set when limit cut the merged list. limit <= 0 means no cap.
func mergeScored[T any](lists []memberList[T], home string, score func(T) float64, limit int) ([]T, map[string]int, bool) {
	type entry struct {
		repo  string
		idx   int
		score float64
		item  T
	}
	counts := map[string]int{}
	var all []entry
	for _, l := range lists {
		counts[l.repo] += len(l.items)
		for i, it := range l.items {
			all = append(all, entry{repo: l.repo, idx: i, score: score(it), item: it})
		}
	}
	nonEmpty := 0
	for _, l := range lists {
		if len(l.items) > 0 {
			nonEmpty++
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if nonEmpty <= 1 {
			return false
		}
		a, b := all[i], all[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.repo != b.repo {
			return memberLess(a.repo, b.repo, home)
		}
		return a.idx < b.idx
	})
	truncated := false
	if limit > 0 && len(all) > limit {
		all, truncated = all[:limit], true
	}
	out := make([]T, 0, len(all))
	for _, e := range all {
		out = append(out, e.item)
	}
	return out, counts, truncated
}

// mergeUnscored concatenates member lists home first, then by slug
// (research R8). limit <= 0 means no cap.
func mergeUnscored[T any](lists []memberList[T], home string, limit int) ([]T, map[string]int, bool) {
	sorted := append([]memberList[T](nil), lists...)
	sort.SliceStable(sorted, func(i, j int) bool { return memberLess(sorted[i].repo, sorted[j].repo, home) })
	counts := map[string]int{}
	out := []T{}
	for _, l := range sorted {
		counts[l.repo] += len(l.items)
		out = append(out, l.items...)
	}
	truncated := false
	if limit > 0 && len(out) > limit {
		out, truncated = out[:limit], true
	}
	return out, counts, truncated
}

// memberLess orders member slugs home first, then alphabetically.
func memberLess(a, b, home string) bool {
	if (a == home) != (b == home) {
		return a == home
	}
	return a < b
}

// orderSlugs returns slugs home first, then alphabetically.
func orderSlugs(slugs []string, home string) []string {
	out := append([]string(nil), slugs...)
	sort.SliceStable(out, func(i, j int) bool { return memberLess(out[i], out[j], home) })
	return out
}
