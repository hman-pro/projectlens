package mcpserver

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// stubWorkspace serves alpha, beta and gamma; the catalog also lists delta,
// which was added after the server started.
func stubWorkspace() *Workspace {
	return newWorkspace("acme",
		[]*member{stubMember("gamma"), stubMember("alpha"), stubMember("beta")},
		func(context.Context) ([]string, error) { return []string{"alpha", "beta", "delta", "gamma"}, nil })
}

func slugsOf(ms []*member) string {
	var out []string
	for _, m := range ms {
		out = append(out, m.slug)
	}
	return strings.Join(out, ",")
}

func TestResolveRepo(t *testing.T) {
	w := stubWorkspace()
	cases := []struct {
		home, repo, requested, targets string
		single                         bool
	}{
		{"beta", "", "home", "beta", true},
		{"", "", "*", "alpha,beta,gamma", false},
		{"beta", "*", "*", "beta,alpha,gamma", false},
		{"", "*", "*", "alpha,beta,gamma", false},
		{"beta", "gamma", "gamma", "gamma", true},
		{"", "alpha", "alpha", "alpha", true},
	}
	for _, c := range cases {
		res, err := w.resolve(context.Background(), c.home, c.repo)
		if err != nil {
			t.Errorf("resolve(home=%q, repo=%q): %v", c.home, c.repo, err)
			continue
		}
		if res.requested != c.requested || slugsOf(res.targets) != c.targets || res.single != c.single {
			t.Errorf("resolve(home=%q, repo=%q) = {%s %s %v}, want {%s %s %v}",
				c.home, c.repo, res.requested, slugsOf(res.targets), res.single, c.requested, c.targets, c.single)
		}
	}
}

func TestResolveUnknownRepo(t *testing.T) {
	w := stubWorkspace()
	_, err := w.resolve(context.Background(), "beta", "nope")
	if err == nil || err.Error() != `unknown repo "nope"; members: alpha, beta, gamma` {
		t.Fatalf("unknown slug error = %v", err)
	}
	_, err = w.resolve(context.Background(), "beta", "delta")
	if err == nil || err.Error() != `repo "delta" was added after the server started; restart lens-mcp` {
		t.Fatalf("added-after-start error = %v", err)
	}
}

// allToolArgs satisfies every tool's required arguments, so a call fails
// only on the repo argument.
func allToolArgs(repo string) map[string]any {
	return map[string]any{
		"repo": repo, "name": "Greeter", "query": "Greeter", "package_name": "greet",
		"table_name": "widgets", "category": "lesson", "title": "t", "body": "b",
	}
}

// TestEveryToolRejectsUnknownRepo covers FR-019/FR-021 for every tool.
func TestEveryToolRejectsUnknownRepo(t *testing.T) {
	w := stubWorkspace()
	for _, r := range w.toolRegistry("beta") {
		for repo, want := range map[string]string{
			"nope":  `unknown repo "nope"; members: alpha, beta, gamma`,
			"delta": `repo "delta" was added after the server started; restart lens-mcp`,
		} {
			res, err := r.handler(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Arguments: allToolArgs(repo)}})
			if err != nil {
				t.Fatalf("%s: %v", r.tool.Name, err)
			}
			if !res.IsError || !strings.Contains(resultText(res), want) {
				t.Errorf("%s repo=%s: want tool error %q, got %q", r.tool.Name, repo, want, resultText(res))
			}
		}
	}
}

func TestScopeFor(t *testing.T) {
	w := stubWorkspace()
	res, _ := w.resolve(context.Background(), "beta", "*")
	sc := scopeFor(res, map[string]int{"beta": 2}, []SkippedMember{{Repo: "gamma", Reason: "missing"}}, true)
	if sc.Requested != "*" || strings.Join(sc.Members, ",") != "beta,alpha,gamma" || sc.Counts["beta"] != 2 ||
		len(sc.Skipped) != 1 || !sc.Truncated {
		t.Fatalf("scope = %+v", sc)
	}
	sc = scopeFor(res, nil, nil, false)
	if sc.Counts == nil {
		t.Fatal("counts must be an empty map, not null")
	}
}

func resultText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestResolveUnknownRepoReportsCatalogFailure(t *testing.T) {
	w := newWorkspace("acme", []*member{stubMember("alpha")},
		func(context.Context) ([]string, error) { return nil, errors.New("conn refused") })
	_, err := w.resolve(context.Background(), "", "nope")
	if err == nil || err.Error() != `unknown repo "nope"; members: alpha (catalog check failed: conn refused)` {
		t.Fatalf("err = %v", err)
	}
}

// TestSingleMemberProbeKeepsScopeWhenSkipping: with one member answering
// and another skipped, the answer carries scope so the skip is visible.
func TestSingleMemberProbeKeepsScopeWhenSkipping(t *testing.T) {
	gone := stubMember("gone")
	gone.notReady = "missing"
	w := newWorkspace("acme", []*member{stubMember("alpha"), stubMember("beta"), gone}, nil)
	res, _ := w.resolve(context.Background(), "", "")
	fn := func(_ context.Context, m *member) (answer[SymbolContextPayload], error) {
		return answer[SymbolContextPayload]{p: SymbolContextPayload{Repo: m.slug, Query: "X", NotFound: m.slug != "beta"}}, nil
	}
	r := singleMemberTool(context.Background(), res, "X", fn,
		func(p SymbolContextPayload) bool { return p.NotFound },
		func(p SymbolContextPayload, sc *ScopeReport) SymbolContextPayload { p.Scope = sc; return p },
		func(sc *ScopeReport) (SymbolContextPayload, string) {
			return SymbolContextPayload{NotFound: true, Scope: sc}, ""
		})
	p, ok := r.StructuredContent.(SymbolContextPayload)
	if !ok || p.Repo != "beta" || p.Scope == nil || len(p.Scope.Skipped) != 1 || p.Scope.Skipped[0].Repo != "gone" {
		t.Fatalf("result = %+v", r.StructuredContent)
	}

	// Nothing skipped: the answer stays exactly the member's payload.
	w = newWorkspace("acme", []*member{stubMember("alpha"), stubMember("beta")}, nil)
	res, _ = w.resolve(context.Background(), "", "")
	r = singleMemberTool(context.Background(), res, "X", fn,
		func(p SymbolContextPayload) bool { return p.NotFound },
		func(p SymbolContextPayload, sc *ScopeReport) SymbolContextPayload { p.Scope = sc; return p },
		func(sc *ScopeReport) (SymbolContextPayload, string) {
			return SymbolContextPayload{NotFound: true, Scope: sc}, ""
		})
	if p := r.StructuredContent.(SymbolContextPayload); p.Scope != nil {
		t.Fatalf("scope set without skips: %+v", p.Scope)
	}
}
