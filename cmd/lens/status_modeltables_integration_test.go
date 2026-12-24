//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// lens status reports model_tables without a data declaration (spec 013
// US5): a current member, one indexed before the feature, one with no model.
func TestStatusReportModelTables(t *testing.T) {
	ctx := context.Background()
	member := func(slug string, metrics map[string]any) *workspace.MemberRuntime {
		db := statusMemberDB(t, map[string]any{})
		if metrics != nil {
			facts := storage.ModelTablesFacts{Version: storage.ModelTablesVersion, Metrics: metrics}
			if err := db.ReplaceModelTables(ctx, facts); err != nil {
				t.Fatal(err)
			}
		}
		return &workspace.MemberRuntime{Slug: slug, Config: &config.Config{}, DB: db}
	}
	rt := &workspace.Runtime{
		Workspace: &workspace.Workspace{Slug: "w"},
		Members: map[string]*workspace.MemberRuntime{
			"current": member("current", map[string]any{"tables": 334, "models_without_table": 1, "accesses": 5012,
				"unattached": map[string]int{"unknown_model": 41}}),
			"old": member("old", nil),
			"plain": member("plain", map[string]any{"tables": 0, "models_without_table": 0, "accesses": 0,
				"unattached": nil}),
		},
		Order: []string{"current", "old", "plain"},
	}
	r, err := buildStatusReport(ctx, rt, rt.Order, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Members []map[string]json.RawMessage `json:"members"`
	}
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{
		`{"tables":334,"models_without_table":1,"accesses":5012,"unattached":{"unknown_model":41}}`,
		`null`,
		`{"tables":0,"models_without_table":0,"accesses":0,"unattached":{}}`,
	} {
		var got bytes.Buffer
		if err := json.Compact(&got, back.Members[i]["model_tables"]); err != nil {
			t.Fatalf("member %d: %v", i, err)
		}
		if got.String() != want {
			t.Errorf("member %d model_tables = %s, want %s", i, got.String(), want)
		}
	}
	var text strings.Builder
	renderStatusReport(&text, r)
	for _, want := range []string{
		"model tables: 334 (1 model without a table name), 5012 accesses, 41 unattached (unknown_model=41)",
		"model tables: unknown, re-index",
		"model tables: 0, 0 accesses, 0 unattached",
	} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("text lacks %q", want)
		}
	}
	t.Logf("text:\n%s", text.String())
	t.Logf("json:\n%s", raw)
}
