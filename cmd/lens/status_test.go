package main

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/workspace"
)

func keysOf(t *testing.T, raw []byte) string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return strings.Join(ks, ",")
}

func TestStatusReportJSONKeys(t *testing.T) {
	no := false
	full := statusReport{Workspace: "w",
		Members: []workspace.MemberStatus{{Repo: "a", State: "ready", Stale: &no,
			LastRun: &workspace.LastRun{Stage: "code", Status: "completed"},
			Data:    &workspace.MemberData{Accesses: 1}}},
		WorkspaceRun: &workspace.WorkspaceRunView{ID: 1, Command: "index-all", Status: "completed",
			StartedAt: "x", CompletedAt: "y", Members: map[string]workspace.MemberOutcomeView{"a": {Outcome: "succeeded"}}}}
	raw, _ := json.Marshal(full)
	if got, want := keysOf(t, raw), "members,workspace,workspace_run"; got != want {
		t.Errorf("report keys = %s, want %s", got, want)
	}
	var back struct {
		Members      []json.RawMessage `json:"members"`
		WorkspaceRun json.RawMessage   `json:"workspace_run"`
	}
	_ = json.Unmarshal(raw, &back)
	if got, want := keysOf(t, back.Members[0]), "data,dirty,last_run,repo,stale,state"; got != want {
		t.Errorf("member keys = %s, want %s", got, want)
	}
	if got, want := keysOf(t, back.WorkspaceRun), "command,completed_at,id,members,started_at,status"; got != want {
		t.Errorf("workspace_run keys = %s, want %s", got, want)
	}
	withLinks, _ := json.Marshal(statusReport{Workspace: "w", Members: []workspace.MemberStatus{},
		HTTPLinks: &workspace.HTTPLinkRunView{RunID: 2, Trigger: "index-all", Status: "completed",
			Counts: &workspace.HTTPLinkCounts{}, Model: &workspace.HTTPLinkModel{}, Members: map[string]workspace.HTTPLinkMember{"a": {NoFacts: true}}}})
	if got, want := keysOf(t, withLinks), "http_links,members,workspace"; got != want {
		t.Errorf("report with http_links keys = %s, want %s", got, want)
	}
	var links struct {
		HTTPLinks json.RawMessage `json:"http_links"`
	}
	_ = json.Unmarshal(withLinks, &links)
	if got, want := keysOf(t, links.HTTPLinks), "completed_at,counts,members,model,run_id,started_at,status,trigger"; got != want {
		t.Errorf("http_links keys = %s, want %s", got, want)
	}
	var out bytes.Buffer
	renderStatusReport(&out, statusReport{Workspace: "w", HTTPLinks: &workspace.HTTPLinkRunView{RunID: 2, Status: "completed",
		CompletedAt: "T", Counts: &workspace.HTTPLinkCounts{Matched: 5}, Model: &workspace.HTTPLinkModel{Name: "m", Enabled: true, Available: true}}})
	if !strings.Contains(out.String(), "http links: run 2 completed at T: matched 5, model_linked 0, possible 0, unresolved 0, external 0; model m available") {
		t.Errorf("text output lacks the http links line:\n%s", out.String())
	}
	out.Reset()
	renderStatusReport(&out, statusReport{Workspace: "w", HTTPLinks: &workspace.HTTPLinkRunView{RunID: 2, Status: "completed",
		HostMap: &workspace.HTTPLinkHostMap{Declared: true, Entries: 2},
		Members: map[string]workspace.HTTPLinkMember{"web": {FactsCommit: "a", PathSources: true, ValueSets: true, OpenReasons: &workspace.HTTPLinkOpenReasons{UnknownBinding: 2}, PathStates: &workspace.HTTPLinkPathStates{Resolved: 4, Several: 3, Partial: 1, Unresolved: 2}}}}})
	for _, line := range []string{"  host map: declared, 2 entries\n", "  web: paths 4 resolved, 3 several, 1 partial, 2 unresolved; open: 2 unknown_binding\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("status text lacks %q:\n%s", line, out.String())
		}
	}
	withMap, _ := json.Marshal(workspace.HTTPLinkRunView{RunID: 2, HostMap: &workspace.HTTPLinkHostMap{Declared: true, Entries: 2},
		Members: map[string]workspace.HTTPLinkMember{"web": {FactsCommit: "a", PathStates: &workspace.HTTPLinkPathStates{}}}})
	if got, want := keysOf(t, withMap), "completed_at,host_map,members,run_id,started_at,status,trigger"; got != want {
		t.Errorf("http_links keys with a host map = %s, want %s", got, want)
	}
	raw, _ = json.Marshal(statusReport{Workspace: "w", Members: []workspace.MemberStatus{}})
	if got, want := keysOf(t, raw), "members,workspace"; got != want {
		t.Errorf("report without a run keys = %s, want %s", got, want)
	}
	// Judged with nothing unmatched: the key is present as [].
	raw, _ = json.Marshal(statusReport{Workspace: "w", Members: []workspace.MemberStatus{}, DataDeclarationsUnmatched: []string{}})
	if got, want := keysOf(t, raw), "data_declarations_unmatched,members,workspace"; got != want {
		t.Errorf("judged report keys = %s, want %s", got, want)
	}
}

func TestRenderStatusReport(t *testing.T) {
	yes := true
	var b bytes.Buffer
	renderStatusReport(&b, statusReport{Workspace: "w", Members: []workspace.MemberStatus{
		{Repo: "a", State: "ready", IndexedCommit: "1234567890", LastIndexedAt: "t", Head: "abcdef0123", Stale: &yes,
			LastRun: &workspace.LastRun{Stage: "code", Status: "completed"},
			Data:    &workspace.MemberData{Accesses: 12, Extracted: 9, Inferred: 2, Ambiguous: 1, References: 1, Unresolved: 3}},
		{Repo: "b", State: "not_indexed", LastRun: &workspace.LastRun{Stage: "code", Status: "failed", Error: "boom"}},
		{Repo: "c", State: "missing"},
	}, WorkspaceRun: &workspace.WorkspaceRunView{ID: 2, Command: "reindex", Status: "failed",
		Members: map[string]workspace.MemberOutcomeView{"b": {Outcome: "failed", Reason: "boom"}}}})
	out := b.String()
	for _, want := range []string{
		"repo: a  [ready]", "indexed commit: 1234567", "stale:         true",
		"data:          accesses=12 extracted=9 inferred=2 ambiguous=1 references=1 unresolved=3",
		"repo: b  [not_indexed]", "code failed (boom)", "repo: c  [missing]",
		"workspace run 2: reindex failed", "b: failed (boom)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}
