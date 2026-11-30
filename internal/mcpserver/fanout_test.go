package mcpserver

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stubMember is a member with no database: its eligibility comes from
// indexed (nil means indexed) and notReady.
func stubMember(slug string) *member {
	return &member{slug: slug, indexed: func(context.Context) (bool, error) { return true, nil }}
}

func TestFanOutBoundedConcurrency(t *testing.T) {
	var members []*member
	for i := 0; i < 20; i++ {
		members = append(members, stubMember(string(rune('a'+i))))
	}
	var active, peak atomic.Int32
	outs := fanOut(context.Background(), members, func(_ context.Context, m *member) (string, error) {
		n := active.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		active.Add(-1)
		return m.slug, nil
	})
	if p := peak.Load(); p > fanOutLimit || p < 2 {
		t.Fatalf("peak concurrency = %d, want 2..%d", p, fanOutLimit)
	}
	if fanOutLimit != 8 {
		t.Fatalf("fanOutLimit = %d, want 8 (research R7)", fanOutLimit)
	}
	if len(outs) != 20 {
		t.Fatalf("got %d outcomes, want 20", len(outs))
	}
	for i, o := range outs {
		if o.repo != members[i].slug || o.val != members[i].slug || o.reason != "" || o.err != nil {
			t.Errorf("outcome %d = %+v, want %s in input order", i, o, members[i].slug)
		}
	}
}

func TestFanOutSkipReasons(t *testing.T) {
	ok := stubMember("ok")
	missing := stubMember("gone")
	missing.notReady = "missing"
	unready := stubMember("unready")
	unready.notReady = "not_ready: schema ws_x__unready does not exist"
	nodb := &member{slug: "nodb"} // no DB and no indexed probe
	unindexed := stubMember("fresh")
	unindexed.indexed = func(context.Context) (bool, error) { return false, nil }
	probeFails := stubMember("probe")
	probeFails.indexed = func(context.Context) (bool, error) { return false, errors.New("conn refused") }
	callFails := stubMember("broken")

	var mu sync.Mutex
	called := map[string]bool{}
	outs := fanOut(context.Background(),
		[]*member{ok, missing, unready, nodb, unindexed, probeFails, callFails},
		func(_ context.Context, m *member) (int, error) {
			mu.Lock()
			called[m.slug] = true
			mu.Unlock()
			if m.slug == "broken" {
				return 0, errors.New("find_symbol: search failed: timeout")
			}
			return 1, nil
		})

	want := map[string]string{
		"ok":      "",
		"gone":    "missing",
		"unready": "not_ready",
		"nodb":    "not_ready",
		"fresh":   "not_indexed",
		"probe":   "error: conn refused",
		"broken":  "error: find_symbol: search failed: timeout",
	}
	for _, o := range outs {
		if o.reason != want[o.repo] {
			t.Errorf("%s reason = %q, want %q", o.repo, o.reason, want[o.repo])
		}
	}
	for _, slug := range []string{"gone", "unready", "nodb", "fresh", "probe"} {
		if called[slug] {
			t.Errorf("fn called for ineligible member %s", slug)
		}
	}
	if !called["ok"] || !called["broken"] {
		t.Errorf("fn not called for eligible members: %v", called)
	}

	sk := skippedOf(outs)
	var got []string
	for _, s := range sk {
		got = append(got, s.Repo+"="+s.Reason)
	}
	wantSk := "gone=missing,unready=not_ready,nodb=not_ready,fresh=not_indexed,probe=error: conn refused,broken=error: find_symbol: search failed: timeout"
	if strings.Join(got, ",") != wantSk {
		t.Errorf("skipped = %v\nwant %s", got, wantSk)
	}
}

type scoredItem struct {
	name  string
	score float64
}

func names(items []scoredItem) string {
	var out []string
	for _, it := range items {
		out = append(out, it.name)
	}
	return strings.Join(out, ",")
}

func TestMergeScoredTiesHomeThenSlug(t *testing.T) {
	lists := []memberList[scoredItem]{
		{repo: "gamma", items: []scoredItem{{"g1", 5}}},
		{repo: "alpha", items: []scoredItem{{"a1", 5}, {"a1b", 5}, {"a2", 4}}},
		{repo: "beta", items: []scoredItem{{"b1", 5}, {"b2", 3}}},
	}
	got, counts, truncated := mergeScored(lists, "beta", func(i scoredItem) float64 { return i.score }, 10)
	if want := "b1,a1,a1b,g1,a2,b2"; names(got) != want {
		t.Errorf("merged = %s, want %s", names(got), want)
	}
	if truncated {
		t.Error("truncated = true under the cap")
	}
	if counts["alpha"] != 3 || counts["beta"] != 2 || counts["gamma"] != 1 || len(counts) != 3 {
		t.Errorf("counts = %v", counts)
	}

	// No home: ties go by slug.
	got, _, _ = mergeScored(lists, "", func(i scoredItem) float64 { return i.score }, 10)
	if want := "a1,a1b,b1,g1,a2,b2"; names(got) != want {
		t.Errorf("merged without home = %s, want %s", names(got), want)
	}
}

func TestMergeScoredCapCountsTruncated(t *testing.T) {
	lists := []memberList[scoredItem]{
		{repo: "alpha", items: []scoredItem{{"a1", 9}, {"a2", 1}}},
		{repo: "beta", items: []scoredItem{{"b1", 8}, {"b2", 7}, {"b3", 2}}},
		{repo: "empty"},
	}
	got, counts, truncated := mergeScored(lists, "", func(i scoredItem) float64 { return i.score }, 3)
	if want := "a1,b1,b2"; names(got) != want {
		t.Errorf("capped = %s, want %s", names(got), want)
	}
	if !truncated {
		t.Error("truncated = false, want true")
	}
	if counts["alpha"] != 2 || counts["beta"] != 3 || counts["empty"] != 0 {
		t.Errorf("counts are per member before the cap: %v", counts)
	}
	if _, ok := counts["empty"]; !ok {
		t.Error("a queried member with no matches must report a zero count")
	}

	_, _, truncated = mergeScored(lists, "", func(i scoredItem) float64 { return i.score }, 5)
	if truncated {
		t.Error("truncated = true when the merged list fits exactly")
	}
}

func TestMergeUnscoredHomeFirstThenSlug(t *testing.T) {
	lists := []memberList[string]{
		{repo: "gamma", items: []string{"g1"}},
		{repo: "alpha", items: []string{"a1", "a2"}},
		{repo: "beta", items: []string{"b1"}},
	}
	got, counts, truncated := mergeUnscored(lists, "beta", 0)
	if strings.Join(got, ",") != "b1,a1,a2,g1" {
		t.Errorf("unscored = %v", got)
	}
	if truncated || counts["alpha"] != 2 {
		t.Errorf("counts=%v truncated=%v", counts, truncated)
	}
	got, _, truncated = mergeUnscored(lists, "", 2)
	if strings.Join(got, ",") != "a1,a2" || !truncated {
		t.Errorf("capped unscored = %v truncated=%v", got, truncated)
	}
}

func TestOrderSlugs(t *testing.T) {
	if got := strings.Join(orderSlugs([]string{"gamma", "beta", "alpha"}, "gamma"), ","); got != "gamma,alpha,beta" {
		t.Errorf("orderSlugs = %s", got)
	}
	if got := strings.Join(orderSlugs([]string{"gamma", "beta", "alpha"}, ""), ","); got != "alpha,beta,gamma" {
		t.Errorf("orderSlugs without home = %s", got)
	}
}

// TestFanOutForNamedMemberIgnoresIndex: a member named directly (home or
// slug) answers without a completed code run, as a single-project server
// did; a cross-member query skips it as not_indexed.
func TestFanOutForNamedMemberIgnoresIndex(t *testing.T) {
	fresh := stubMember("fresh")
	fresh.indexed = func(context.Context) (bool, error) { return false, nil }
	gone := stubMember("gone")
	gone.notReady = "missing"
	fn := func(context.Context, *member) (int, error) { return 1, nil }

	if o := fanOutFor(context.Background(), resolution{targets: []*member{fresh}, single: true}, fn); o[0].reason != "" {
		t.Errorf("named unindexed member skipped: %q", o[0].reason)
	}
	if o := fanOutFor(context.Background(), resolution{targets: []*member{gone}, single: true}, fn); o[0].reason != "missing" {
		t.Errorf("named missing member reason = %q, want missing", o[0].reason)
	}
	if o := fanOutFor(context.Background(), resolution{targets: []*member{fresh}}, fn); o[0].reason != "not_indexed" {
		t.Errorf("cross-member reason = %q, want not_indexed", o[0].reason)
	}
}

// TestFanOutRecoversPanics: a member whose call panics is skipped with an
// error reason; the others still answer and the process survives.
func TestFanOutRecoversPanics(t *testing.T) {
	members := []*member{stubMember("alpha"), stubMember("boom"), stubMember("gamma")}
	outs := fanOut(context.Background(), members, func(_ context.Context, m *member) (string, error) {
		if m.slug == "boom" {
			panic("nil map write")
		}
		return m.slug, nil
	})
	if outs[0].val != "alpha" || outs[2].val != "gamma" || outs[0].reason != "" || outs[2].reason != "" {
		t.Fatalf("healthy members disturbed: %+v", outs)
	}
	if outs[1].reason != "error: panic: nil map write" || outs[1].err == nil {
		t.Fatalf("panicking member = %+v, want reason %q", outs[1], "error: panic: nil map write")
	}
}

// TestFanOutHonorsCancelledContext: members still waiting for a semaphore
// slot when the context ends are skipped with the context error.
func TestFanOutHonorsCancelledContext(t *testing.T) {
	var members []*member
	for i := 0; i < fanOutLimit+4; i++ {
		members = append(members, stubMember(string(rune('a'+i))))
	}
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	var started atomic.Int32
	done := make(chan []outcome[int])
	go func() {
		done <- fanOut(ctx, members, func(context.Context, *member) (int, error) {
			started.Add(1)
			<-release
			return 1, nil
		})
	}()
	for started.Load() < fanOutLimit {
		time.Sleep(time.Millisecond)
	}
	cancel()
	close(release)
	outs := <-done
	var answered, cancelled int
	for _, o := range outs {
		switch o.reason {
		case "":
			answered++
		case "error: " + context.Canceled.Error():
			cancelled++
		default:
			t.Errorf("%s: unexpected reason %q", o.repo, o.reason)
		}
	}
	// A waiter that has not yet observed ctx.Done when the busy slots free
	// may still win one; none may be lost, and the running ones always answer.
	if answered < fanOutLimit || cancelled > 4 || answered+cancelled != fanOutLimit+4 {
		t.Fatalf("answered=%d cancelled=%d, want >=%d answered, <=4 cancelled, all %d accounted for",
			answered, cancelled, fanOutLimit, fanOutLimit+4)
	}
}
