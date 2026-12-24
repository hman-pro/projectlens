package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/workspace"
)

func modelTablesMembers() []workspace.MemberStatus {
	return []workspace.MemberStatus{
		{Repo: "current", State: "ready", ModelTables: workspace.ModelTablesStatus{Reported: true,
			Counts: &workspace.ModelTableCounts{Tables: 4, ModelsWithoutTable: 1, Accesses: 7,
				Unattached: map[string]int{"unknown_model": 2}}}},
		{Repo: "old", State: "ready", ModelTables: workspace.ModelTablesStatus{Reported: true}},
		{Repo: "fresh", State: "not_indexed"},
	}
}

func TestStatusReportModelTablesKeys(t *testing.T) {
	raw, err := json.Marshal(statusReport{Workspace: "w", Members: modelTablesMembers()})
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Members []json.RawMessage `json:"members"`
	}
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"dirty,model_tables,repo,state", "dirty,model_tables,repo,state", "dirty,repo,state"} {
		if got := keysOf(t, back.Members[i]); got != want {
			t.Errorf("member %d keys = %s, want %s", i, got, want)
		}
	}
	var current struct {
		ModelTables json.RawMessage `json:"model_tables"`
	}
	if err := json.Unmarshal(back.Members[0], &current); err != nil {
		t.Fatal(err)
	}
	if got, want := keysOf(t, current.ModelTables), "accesses,models_without_table,tables,unattached"; got != want {
		t.Errorf("model_tables keys = %s, want %s", got, want)
	}
}

func TestRenderStatusReportModelTables(t *testing.T) {
	var b bytes.Buffer
	renderStatusReport(&b, statusReport{Workspace: "w", Members: modelTablesMembers()})
	out := b.String()
	for _, want := range []string{
		"  model tables: 4 (1 model without a table name), 7 accesses, 2 unattached (unknown_model=2)\n",
		"  model tables: unknown, re-index\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "model tables:"); n != 2 {
		t.Errorf("%d model tables lines, want 2 (none for a member not indexed):\n%s", n, out)
	}
}
