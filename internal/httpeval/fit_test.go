package httpeval

import (
	"fmt"
	"reflect"
	"sync"
	"testing"
)

func TestEstimateTokens(t *testing.T) {
	for n, want := range map[int]int{0: 0, 1: 1, 2: 1, 3: 2, 5: 2, 25: 10, 26: 11} {
		if got := estimateTokens(n); got != want {
			t.Errorf("estimateTokens(%d) = %d, want %d", n, got, want)
		}
	}
}

func fitQuestion(keys ...string) Question {
	q := Question{
		Caller:     Caller{URLExpr: "catalogBaseUrl + path", Symbol: "CatalogClient.Fetch", Snippet: "var u = billingHost"},
		Candidates: []Endpoint{{}},
	}
	for i, k := range keys {
		q.Config = append(q.Config, ConfigValue{Member: "m", File: "f.yml", Line: i + 1, Key: k, Value: "v" + k})
	}
	return q
}

func TestRelatedness(t *testing.T) {
	q := fitQuestion()
	q.Caller.Wrapper = &WrapperSite{Symbol: "Gateway.Send", Param: "storefrontTarget", URLExpr: "shipping", Snippet: "x"}
	cases := map[string]int{
		"catalog.base_url":     1, // catalog; base and url are common
		"catalog.catalog.name": 1, // distinct
		"billing.host":         1, // billing in snippet; host common
		"url.host.api":         0, // all common
		"ab.catalog":           1, // "ab" too short
		"storefront.shipping":  2, // wrapper param and URL expr
		"gateway.send":         2, // wrapper symbol
		"unrelated.key":        0,
	}
	for key, want := range cases {
		if got := relatedness(q.Caller, key); got != want {
			t.Errorf("relatedness(%q) = %d, want %d", key, got, want)
		}
	}
}

func TestDropOrder(t *testing.T) {
	// relatedness: 0:1 (catalog), 1:0, 2:1 (billing), 3:0, 4:2
	q := fitQuestion("catalog.a", "zzz.a", "billing.a", "yyy.a", "catalog.billing")
	got := dropOrder(q)
	want := []int{3, 1, 2, 0, 4}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("dropOrder = %v, want %v", got, want)
	}
}

// sized fits when the config values' total size is at most budget.
func sized(budget int) func(Question) bool {
	return func(q Question) bool {
		n := 0
		for _, c := range q.Config {
			n += len(c.Value)
		}
		return n <= budget
	}
}

func configKeys(q Question) []string {
	var ks []string
	for _, c := range q.Config {
		ks = append(ks, c.Key)
	}
	return ks
}

func TestFitConfig(t *testing.T) {
	q := fitQuestion("catalog.a", "zzz.a", "billing.a", "yyy.a", "catalog.billing")
	orig := configKeys(q)

	t.Run("fits unchanged", func(t *testing.T) {
		got, res := fitConfig(q, func(Question) bool { return true })
		if res != fitNone || !reflect.DeepEqual(got, q) {
			t.Errorf("res=%v got=%v", res, configKeys(got))
		}
	})
	t.Run("drops the smallest k", func(t *testing.T) {
		// each value is len("v"+key); drop order 3,1,2,0,4.
		total := 0
		for _, c := range q.Config {
			total += len(c.Value)
		}
		budget := total - len(q.Config[3].Value) - len(q.Config[1].Value)
		got, res := fitConfig(q, sized(budget))
		if res != fitTrimmed {
			t.Fatalf("res = %v", res)
		}
		if want := []string{"catalog.a", "billing.a", "catalog.billing"}; !reflect.DeepEqual(configKeys(got), want) {
			t.Errorf("kept %v, want %v", configKeys(got), want)
		}
		got2, res2 := fitConfig(q, sized(budget))
		if res2 != res || !reflect.DeepEqual(got, got2) {
			t.Error("not deterministic")
		}
		if !reflect.DeepEqual(got.Caller, q.Caller) || !reflect.DeepEqual(got.Candidates, q.Candidates) {
			t.Error("caller or candidates changed")
		}
	})
	t.Run("zero config still over", func(t *testing.T) {
		_, res := fitConfig(q, func(q Question) bool { return false })
		if res != fitTooLarge {
			t.Errorf("res = %v", res)
		}
	})
	t.Run("zero config fits", func(t *testing.T) {
		got, res := fitConfig(q, func(q Question) bool { return len(q.Config) == 0 })
		if res != fitTrimmed || len(got.Config) != 0 {
			t.Errorf("res=%v kept=%v", res, configKeys(got))
		}
	})
	t.Run("input not mutated", func(t *testing.T) {
		fitConfig(q, sized(10))
		if !reflect.DeepEqual(configKeys(q), orig) {
			t.Errorf("input changed: %v", configKeys(q))
		}
	})
}

func TestFitStatsSnapshot(t *testing.T) {
	var s FitStats
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); s.asked.Add(1); s.fitted.Add(1); s.refitted.Add(1); s.tooLarge.Add(1) }()
	}
	wg.Wait()
	want := FitSnapshot{Asked: 50, Fitted: 50, Refitted: 50, TooLarge: 50}
	if got := s.Snapshot(); got != want {
		t.Errorf("snapshot = %+v, want %+v", got, want)
	}
	_ = fmt.Sprint(reasonTooLarge, reasonPromptCut)
}
