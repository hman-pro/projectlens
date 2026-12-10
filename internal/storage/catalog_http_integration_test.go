//go:build integration

package storage_test

import (
	"context"
	"testing"
)

// TestCatalogHTTPLinkChecks asserts the c002 CHECKs on http_link_calls reject
// each bad row and accept each good one.
func TestCatalogHTTPLinkChecks(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	const ins = `INSERT INTO http_link_calls(repo, file_path, line, symbol_name, language, method, url_expr,
		outcome, endpoint_identity, external_host, provenance, confidence_class, facts_commit, decided_at)
		VALUES ('r', 'f', 1, 's', 'go', 'GET', '/x', $1, $2, $3, $4, $5, 'c', now())`
	s := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}
	cases := []struct {
		name                         string
		outcome, ep, host, prov, cls string
		ok                           bool
	}{
		{"matched good", "matched", "m|/x|h", "", "http_rule", "inferred", true},
		{"model_linked good", "model_linked", "m|/x|h", "", "http_model", "inferred", true},
		{"possible good", "possible", "m|/x|h", "", "http_model", "ambiguous", true},
		{"external good", "external", "", "api.example.com", "http_rule", "inferred", true},
		{"unresolved good", "unresolved", "", "", "", "", true},
		{"matched without endpoint", "matched", "", "", "http_rule", "inferred", false},
		{"matched with host", "matched", "m|/x|h", "h.example", "http_rule", "inferred", false},
		{"external without host", "external", "", "", "http_rule", "inferred", false},
		{"external with endpoint", "external", "m|/x|h", "h.example", "http_rule", "inferred", false},
		{"unresolved with endpoint", "unresolved", "m|/x|h", "", "", "", false},
		{"unresolved with host", "unresolved", "", "h.example", "", "", false},
		{"unresolved with provenance", "unresolved", "", "", "http_rule", "", false},
		{"unresolved with class", "unresolved", "", "", "", "inferred", false},
		{"matched without provenance", "matched", "m|/x|h", "", "", "inferred", false},
		{"matched without class", "matched", "m|/x|h", "", "http_rule", "", false},
		{"bad outcome", "bogus", "m|/x|h", "", "http_rule", "inferred", false},
		{"bad provenance", "matched", "m|/x|h", "", "guess", "inferred", false},
		{"bad class", "matched", "m|/x|h", "", "http_rule", "certain", false},
	}
	for _, c := range cases {
		_, err := db.Pool.Exec(ctx, ins, c.outcome, s(c.ep), s(c.host), s(c.prov), s(c.cls))
		if c.ok && err != nil {
			t.Errorf("%s: rejected: %v", c.name, err)
		}
		if !c.ok && err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO http_link_runs(started_at, completed_at, trigger, status, summary) VALUES (now(), now(), 'x', 'running', '{}')`); err == nil {
		t.Error("run status running accepted")
	}
}
