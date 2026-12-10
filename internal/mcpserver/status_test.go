package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/indexstate"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

func statusWorkspace() *Workspace {
	gone := &member{slug: "gone", notReady: "missing"}
	unready := &member{slug: "unready", notReady: "not_ready: no config"}
	a := &member{slug: "a", notReady: "missing"}
	return newWorkspace("w", []*member{unready, a, gone}, nil)
}

func callIndexStatus(t *testing.T, w *Workspace, home string, args map[string]any) (*mcp.CallToolResult, IndexStatusPayload) {
	t.Helper()
	res, err := w.handleIndexStatus(context.Background(),
		mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "index_status", Arguments: args}}, home)
	if err != nil {
		t.Fatal(err)
	}
	var p IndexStatusPayload
	if !res.IsError {
		raw, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
	}
	return res, p
}

// No home and no repo lists every member, including missing and not-ready
// ones (FR-022), sorted by slug.
func TestIndexStatusWorkspaceListsEveryMember(t *testing.T) {
	res, p := callIndexStatus(t, statusWorkspace(), "", nil)
	if res.IsError {
		t.Fatalf("tool error: %v", res.Content)
	}
	var got []string
	for _, m := range p.Members {
		got = append(got, m.Repo+"="+m.State)
	}
	if strings.Join(got, ",") != "a=missing,gone=missing,unready=not_ready" {
		t.Fatalf("members = %v", got)
	}
	if p.Workspace != "w" || p.Home != "" || p.Scope == nil || p.Scope.Requested != "*" {
		t.Fatalf("payload = %+v scope %+v", p, p.Scope)
	}
	if p.Providers == nil {
		t.Fatal("providers must be an empty list, not null")
	}
}

// With a home, the default scope is that member alone; "*" is everyone,
// home first.
func TestIndexStatusHomeScopes(t *testing.T) {
	w := statusWorkspace()
	_, p := callIndexStatus(t, w, "unready", nil)
	if len(p.Members) != 1 || p.Members[0].Repo != "unready" || p.Home != "unready" || p.Scope.Requested != "home" {
		t.Fatalf("home scope = %+v", p)
	}
	_, p = callIndexStatus(t, w, "unready", map[string]any{"repo": "*"})
	if len(p.Members) != 3 || p.Members[0].Repo != "unready" {
		t.Fatalf("* scope = %+v", p.Members)
	}
	res, _ := callIndexStatus(t, w, "", map[string]any{"repo": "nope"})
	if !res.IsError {
		t.Fatal("unknown repo must be a tool error")
	}
}

func TestRenderIndexStatusLines(t *testing.T) {
	no := false
	p := IndexStatusPayload{Workspace: "w", Members: []workspace.MemberStatus{
		{Repo: "a", State: "ready", IndexedCommit: "1234567890", Head: "1234567890", Stale: &no,
			LastRun: &workspace.LastRun{Stage: "code", Status: "completed"}},
		{Repo: "b", State: "not_indexed", Head: "abcdef0123",
			LastRun: &workspace.LastRun{Stage: "code", Status: "failed", Error: "boom"}},
		{Repo: "c", State: "missing"},
	}, WorkspaceRun: &workspace.WorkspaceRunView{ID: 3, Command: "index-all", Status: "failed",
		Members: map[string]workspace.MemberOutcomeView{"a": {Outcome: "succeeded"}, "b": {Outcome: "failed"}}}}
	text := renderIndexStatus(p)
	for _, want := range []string{
		"a ready indexed=1234567 head=1234567 stale=false last_run=completed",
		"b not_indexed indexed= head=abcdef0 last_run=failed (boom)",
		"c missing\n",
		"workspace run 3: index-all failed (b=failed)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}

// A status failure in a fan-out keeps the member listed as not_ready and
// reports it in scope.skipped; a single member makes it a tool error.
func TestIndexStatusErrorInFanOut(t *testing.T) {
	// A DB with no pool panics on first use; fanOut records that as the
	// member's error.
	broken := &member{slug: "broken", db: &storage.DB{}}
	w := newWorkspace("w", []*member{broken, {slug: "gone", notReady: "missing"}}, nil)
	res, p := callIndexStatus(t, w, "", nil)
	if res.IsError {
		t.Fatalf("fan-out must not fail: %v", res.Content)
	}
	if len(p.Members) != 2 || p.Members[0].Repo != "broken" || p.Members[0].State != "not_ready" {
		t.Fatalf("members = %+v", p.Members)
	}
	if len(p.Scope.Skipped) != 1 || p.Scope.Skipped[0].Repo != "broken" || !strings.HasPrefix(p.Scope.Skipped[0].Reason, "error: ") {
		t.Fatalf("skipped = %+v", p.Scope.Skipped)
	}
	if res, _ := callIndexStatus(t, w, "broken", nil); !res.IsError {
		t.Fatal("single member failure must be a tool error")
	}
}

func TestRenderIndexStatusStages(t *testing.T) {
	no := false
	p := IndexStatusPayload{Workspace: "w", Members: []workspace.MemberStatus{{
		Repo: "a", State: "ready", Stale: &no,
		Stages: map[string]indexstate.StageFreshness{
			"code":  {Stage: "code", Status: "completed", CompletedAt: "x", AgeMinutes: 3000},
			"embed": {Stage: "embed", Status: "failed"},
		}}}}
	text := renderIndexStatus(p)
	for _, want := range []string{"stages: code=completed(3000m ago) embed=failed", "WARNING: code stage is 50h old"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}

func TestRenderIndexStatusData(t *testing.T) {
	p := IndexStatusPayload{Workspace: "w", Members: []workspace.MemberStatus{{
		Repo: "a", State: "ready",
		Data: &workspace.MemberData{Accesses: 12, Extracted: 9, Inferred: 2, Ambiguous: 1, References: 1, Unresolved: 3},
	}}, DataDeclarationsUnmatched: []string{"catalogs[1] x.Y"}}
	text := renderIndexStatus(p)
	for _, want := range []string{
		"data: accesses=12 extracted=9 inferred=2 ambiguous=1 references=1 unresolved=3",
		"declarations matching nothing: catalogs[1] x.Y",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}

// The unmatched list is only computed when every member is indexed with a
// data metric; a missing member leaves it out rather than guessing.
func TestIndexStatusUnmatchedOmittedWhenNotJudgeable(t *testing.T) {
	w := statusWorkspace()
	w.data = &config.DataDeclaration{Catalogs: []config.DataCatalog{{Class: "a.B"}}}
	res, p := callIndexStatus(t, w, "", nil)
	if res.IsError {
		t.Fatalf("tool error: %v", res.Content)
	}
	if p.DataDeclarationsUnmatched != nil {
		t.Fatalf("unmatched = %v, want omitted", p.DataDeclarationsUnmatched)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	if strings.Contains(string(raw), "data_declarations_unmatched") {
		t.Fatalf("payload has the key: %s", raw)
	}
}

func TestRenderIndexStatusHTTPLinks(t *testing.T) {
	p := IndexStatusPayload{Workspace: "w", HTTPLinks: &workspace.HTTPLinkRunView{RunID: 7, Status: "completed", CompletedAt: "T",
		Counts: &workspace.HTTPLinkCounts{Matched: 1, External: 2}, Model: &workspace.HTTPLinkModel{Name: "m"}}}
	want := "http links: run 7 completed at T: matched 1, model_linked 0, possible 0, unresolved 0, external 2; model m off"
	if text := renderIndexStatus(p); !strings.Contains(text, want) {
		t.Errorf("missing %q in:\n%s", want, text)
	}
	if text := renderIndexStatus(IndexStatusPayload{Workspace: "w"}); strings.Contains(text, "http links") {
		t.Errorf("no run, no line:\n%s", text)
	}
}
