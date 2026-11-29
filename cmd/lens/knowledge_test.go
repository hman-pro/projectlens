package main

import "testing"

// TestKnowledgeScopeFlag: every knowledge subcommand takes --scope, and a
// value other than repo or workspace fails before any I/O.
func TestKnowledgeScopeFlag(t *testing.T) {
	for _, c := range [][]string{
		{"knowledge", "list"},
		{"knowledge", "show", "1"},
		{"knowledge", "delete", "1"},
		{"knowledge", "search", "--anchor", "symbol:X"},
	} {
		args := append(append([]string{}, c...), "--scope", "team", "--registry", "/nonexistent/workspaces.yaml")
		err := executeRoot(t, args...)
		if err == nil || err.Error() != `--scope must be "repo" or "workspace", got "team"` {
			t.Errorf("%v: got %v", c, err)
		}
	}
}

// TestKnowledgeWorkspaceScopeRejectsRepo: workspace entries belong to no
// member, so an explicit --repo on list, show and delete is an error, before
// any I/O.
func TestKnowledgeWorkspaceScopeRejectsRepo(t *testing.T) {
	for _, c := range [][]string{
		{"knowledge", "list"},
		{"knowledge", "show", "1"},
		{"knowledge", "delete", "1"},
	} {
		args := append(append([]string{}, c...), "--scope", "workspace", "--repo", "alpha", "--registry", "/nonexistent/workspaces.yaml")
		err := executeRoot(t, args...)
		if err == nil || err.Error() != "--repo does not apply to --scope workspace: workspace entries belong to no member" {
			t.Errorf("%v: got %v", c, err)
		}
	}
}
