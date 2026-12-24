package mcpserver

import (
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/workspace"
)

func TestRenderIndexStatusModelTables(t *testing.T) {
	p := IndexStatusPayload{Workspace: "w", Members: []workspace.MemberStatus{
		{Repo: "a", State: "ready", ModelTables: workspace.ModelTablesStatus{Reported: true,
			Counts: &workspace.ModelTableCounts{Tables: 4, Accesses: 7}}},
		{Repo: "b", State: "ready", ModelTables: workspace.ModelTablesStatus{Reported: true}},
		{Repo: "c", State: "not_indexed"},
	}}
	text := renderIndexStatus(p)
	for _, want := range []string{
		"  model tables: 4, 7 accesses, 0 unattached\n",
		"  model tables: unknown, re-index\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if n := strings.Count(text, "model tables:"); n != 2 {
		t.Errorf("%d model tables lines, want 2:\n%s", n, text)
	}
}
