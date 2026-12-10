package mcpserver

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// registryTools returns the canonical tool list via the live registry —
// the same list Start() and MCPServer() iterate.
func registryTools() []toolRegistration {
	return newWorkspace("test", nil, nil).toolRegistry("")
}

func TestRegistryCount(t *testing.T) {
	regs := registryTools()
	if got := len(regs); got != 12 {
		t.Fatalf("expected 12 tool registrations, got %d", got)
	}
}

func TestRegistryNames(t *testing.T) {
	expected := []string{
		"find_symbol",
		"get_change_history",
		"get_coupling",
		"get_data_context",
		"get_http_links",
		"get_package_summary",
		"get_symbol_context",
		"index_status",
		"list_data_containers",
		"save_knowledge",
		"search_code",
		"search_knowledge",
	}

	regs := registryTools()
	names := make([]string, len(regs))
	for i, r := range regs {
		names[i] = r.tool.Name
	}
	sort.Strings(names)

	for i, want := range expected {
		if names[i] != want {
			t.Errorf("tool[%d]: expected name %q, got %q", i, want, names[i])
		}
	}
}

func TestRegistryDescriptions(t *testing.T) {
	for _, r := range registryTools() {
		if r.tool.Description == "" {
			t.Errorf("tool %q has empty description", r.tool.Name)
		}
		if r.handler == nil {
			t.Errorf("tool %q has nil handler", r.tool.Name)
		}
	}
}

func TestFindSymbolSchema(t *testing.T) {
	tool := findSymbolTool()

	if tool.Name != "find_symbol" {
		t.Fatalf("expected name find_symbol, got %s", tool.Name)
	}

	// Check required fields.
	if len(tool.InputSchema.Required) != 1 || tool.InputSchema.Required[0] != "name" {
		t.Errorf("expected required=[name], got %v", tool.InputSchema.Required)
	}

	// Check properties exist.
	if _, ok := tool.InputSchema.Properties["name"]; !ok {
		t.Error("missing 'name' property")
	}
	if _, ok := tool.InputSchema.Properties["kind"]; !ok {
		t.Error("missing 'kind' property")
	}
}

func TestSearchCodeSchema(t *testing.T) {
	tool := searchCodeTool()

	if tool.Name != "search_code" {
		t.Fatalf("expected name search_code, got %s", tool.Name)
	}

	if len(tool.InputSchema.Required) != 1 || tool.InputSchema.Required[0] != "query" {
		t.Errorf("expected required=[query], got %v", tool.InputSchema.Required)
	}

	for _, prop := range []string{"query", "package_filter", "top_k"} {
		if _, ok := tool.InputSchema.Properties[prop]; !ok {
			t.Errorf("missing %q property", prop)
		}
	}
}

func TestGetSymbolContextSchema(t *testing.T) {
	tool := getSymbolContextTool()

	if tool.Name != "get_symbol_context" {
		t.Fatalf("expected name get_symbol_context, got %s", tool.Name)
	}

	if len(tool.InputSchema.Required) != 0 {
		t.Errorf("name and scip_symbol are alternatives, so none is required, got %v", tool.InputSchema.Required)
	}

	for _, prop := range []string{"name", "scip_symbol", "file_path"} {
		if _, ok := tool.InputSchema.Properties[prop]; !ok {
			t.Errorf("missing %q property", prop)
		}
	}
}

func TestGetPackageSummarySchema(t *testing.T) {
	tool := getPackageSummaryTool()

	if tool.Name != "get_package_summary" {
		t.Fatalf("expected name get_package_summary, got %s", tool.Name)
	}

	if len(tool.InputSchema.Required) != 1 || tool.InputSchema.Required[0] != "package_name" {
		t.Errorf("expected required=[package_name], got %v", tool.InputSchema.Required)
	}

	if _, ok := tool.InputSchema.Properties["package_name"]; !ok {
		t.Error("missing 'package_name' property")
	}
}

func TestGetDataContextSchema(t *testing.T) {
	tool := getDataContextTool()

	if tool.Name != "get_data_context" {
		t.Fatalf("expected name get_data_context, got %s", tool.Name)
	}
	if len(tool.InputSchema.Required) != 1 || tool.InputSchema.Required[0] != "name" {
		t.Errorf("expected required=[name], got %v", tool.InputSchema.Required)
	}
	for _, p := range []string{"name", "database", "kind", "repo"} {
		if _, ok := tool.InputSchema.Properties[p]; !ok {
			t.Errorf("missing %q property", p)
		}
	}
	for _, phrase := range []string{"SQL table", "data container", "every member", "database"} {
		if !strings.Contains(tool.Description, phrase) {
			t.Errorf("description lacks %q: %q", phrase, tool.Description)
		}
	}
}

func TestIndexStatusSchema(t *testing.T) {
	tool := indexStatusTool()

	if tool.Name != "index_status" {
		t.Fatalf("expected name index_status, got %s", tool.Name)
	}

	// index_status has no required fields and no properties.
	if len(tool.InputSchema.Required) != 0 {
		t.Errorf("expected no required fields, got %v", tool.InputSchema.Required)
	}
}

func TestServerRegistersAllTools(t *testing.T) {
	mcpSrv := newWorkspace("test", nil, nil).MCPServer("")

	tools := mcpSrv.ListTools()
	if len(tools) != 12 {
		t.Fatalf("expected 12 registered tools, got %d", len(tools))
	}

	expected := map[string]bool{
		"find_symbol":          true,
		"search_code":          true,
		"get_symbol_context":   true,
		"get_package_summary":  true,
		"get_data_context":     true,
		"list_data_containers": true,
		"index_status":         true,
		"get_change_history":   true,
		"get_coupling":         true,
		"get_http_links":       true,
		"save_knowledge":       true,
		"search_knowledge":     true,
	}

	for name := range tools {
		if !expected[name] {
			t.Errorf("unexpected tool registered: %q", name)
		}
	}

	for name := range expected {
		if _, ok := tools[name]; !ok {
			t.Errorf("expected tool %q not registered", name)
		}
	}
}

// writingTools enumerates tools that mutate state — they must not carry
// ReadOnlyHint=true. Everything else in the registry is read-only.
var writingTools = map[string]bool{
	"save_knowledge": true,
}

func TestToolReadOnlyHints(t *testing.T) {
	for _, r := range registryTools() {
		ro := r.tool.Annotations.ReadOnlyHint
		if writingTools[r.tool.Name] {
			if ro != nil && *ro {
				t.Errorf("tool %q writes state but is marked read-only", r.tool.Name)
			}
			continue
		}
		if ro == nil || !*ro {
			t.Errorf("tool %q should be marked read-only", r.tool.Name)
		}
		if r.tool.Annotations.DestructiveHint == nil || *r.tool.Annotations.DestructiveHint {
			t.Errorf("tool %q should not be marked destructive", r.tool.Name)
		}
	}
}

func TestGetChangeHistorySchema(t *testing.T) {
	tool := getChangeHistoryTool()

	if tool.Name != "get_change_history" {
		t.Fatalf("expected name get_change_history, got %s", tool.Name)
	}

	if len(tool.InputSchema.Required) != 0 {
		t.Errorf("name and scip_symbol are alternatives, so none is required, got %v", tool.InputSchema.Required)
	}

	for _, prop := range []string{"name", "scip_symbol", "limit"} {
		if _, ok := tool.InputSchema.Properties[prop]; !ok {
			t.Errorf("missing %q property", prop)
		}
	}
}

func TestSaveKnowledgeSchema(t *testing.T) {
	tool := saveKnowledgeTool()

	if tool.Name != "save_knowledge" {
		t.Fatalf("expected name save_knowledge, got %s", tool.Name)
	}

	// category, title, body are required; source is optional and vendor-neutral.
	requiredSet := map[string]bool{}
	for _, r := range tool.InputSchema.Required {
		requiredSet[r] = true
	}
	for _, want := range []string{"category", "title", "body"} {
		if !requiredSet[want] {
			t.Errorf("expected %q to be required, got required=%v", want, tool.InputSchema.Required)
		}
	}
	if requiredSet["source"] {
		t.Errorf("source must be optional, found in required=%v", tool.InputSchema.Required)
	}
	if _, ok := tool.InputSchema.Properties["source"]; !ok {
		t.Error("missing 'source' property — agents need a way to declare their identity")
	}
}

func TestGetCouplingSchema(t *testing.T) {
	tool := getCouplingTool()

	if tool.Name != "get_coupling" {
		t.Fatalf("expected name get_coupling, got %s", tool.Name)
	}

	if len(tool.InputSchema.Required) != 1 || tool.InputSchema.Required[0] != "name" {
		t.Errorf("expected required=[name], got %v", tool.InputSchema.Required)
	}

	for _, prop := range []string{"name", "min_strength"} {
		if _, ok := tool.InputSchema.Properties[prop]; !ok {
			t.Errorf("missing %q property", prop)
		}
	}
}

func TestTruncateDiff(t *testing.T) {
	t.Run("short diff unchanged", func(t *testing.T) {
		got := truncateDiff("short diff", 100)
		if got != "short diff" {
			t.Errorf("unexpected result: %q", got)
		}
	})

	t.Run("long diff truncated at newline", func(t *testing.T) {
		diff := "line1\nline2\nline3\nline4"
		got := truncateDiff(diff, 12)
		if got != "line1\nline2\n   ..." {
			t.Errorf("unexpected result: %q", got)
		}
	})
}

func TestFormatHelpers(t *testing.T) {
	t.Run("truncateDoc short", func(t *testing.T) {
		got := truncateDoc("Hello world.")
		if got != "Hello world." {
			t.Errorf("unexpected result: %q", got)
		}
	})

	t.Run("truncateDoc multiline", func(t *testing.T) {
		got := truncateDoc("First line.\nSecond line.")
		if got != "First line." {
			t.Errorf("expected only first line, got: %q", got)
		}
	})
}

func TestNewMember_NoSummarizer_ProbeProvidersSafe(t *testing.T) {
	m := newMember(MemberParts{Slug: "demo"}, nil)
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("panic on probeProviders without summarizer: %v", r)
		}
	}()
	_ = m.probeProviders(context.Background())
}

// TestEveryToolTakesRepo pins the optional repo argument on every tool
// (contracts/mcp-tools.md, "The repo argument").
func TestEveryToolTakesRepo(t *testing.T) {
	for _, r := range registryTools() {
		if _, ok := r.tool.InputSchema.Properties["repo"]; !ok {
			t.Errorf("tool %q lacks the repo argument", r.tool.Name)
		}
		for _, req := range r.tool.InputSchema.Required {
			if req == "repo" {
				t.Errorf("tool %q: repo must stay optional", r.tool.Name)
			}
		}
	}
}

func TestVersion(t *testing.T) {
	if Version != "0.1.0-alpha" {
		t.Fatalf("Version = %q, want 0.1.0-alpha (research R20)", Version)
	}
}

// enumOf returns the enum values of a tool's string property, or nil.
func enumOf(t *testing.T, tool mcp.Tool, prop string) []string {
	t.Helper()
	raw, ok := tool.InputSchema.Properties[prop]
	if !ok {
		t.Fatalf("tool %q: missing %q property", tool.Name, prop)
	}
	m, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("tool %q: property %q is %T, want map", tool.Name, prop, raw)
	}
	var out []string
	switch e := m["enum"].(type) {
	case []string:
		out = e
	case []any:
		for _, v := range e {
			out = append(out, v.(string))
		}
	}
	return out
}

// TestLanguageParams pins the optional language enum on the three tools that
// take it (contracts/mcp-tools.md); none of them makes it required.
func TestLanguageParams(t *testing.T) {
	for _, tool := range []mcp.Tool{findSymbolTool(), searchCodeTool(), getPackageSummaryTool()} {
		got := enumOf(t, tool, "language")
		if strings.Join(got, ",") != "go,csharp,python" {
			t.Errorf("%s language enum = %v, want [go csharp python]", tool.Name, got)
		}
		for _, r := range tool.InputSchema.Required {
			if r == "language" {
				t.Errorf("%s: language must stay optional", tool.Name)
			}
		}
	}
}

func TestFindSymbolKindEnum(t *testing.T) {
	want := "func,method,struct,interface,const,var,type,class,record,enum,delegate,constructor,property,field,event,module_var"
	if got := strings.Join(enumOf(t, findSymbolTool(), "kind"), ","); got != want {
		t.Errorf("find_symbol kind enum:\n  got:  %s\n  want: %s", got, want)
	}
}

// TestDescriptionsLanguageNeutral: tools that work for every language no
// longer describe themselves as Go-only.
func TestDescriptionsLanguageNeutral(t *testing.T) {
	for _, tool := range []mcp.Tool{findSymbolTool(), searchCodeTool(), getPackageSummaryTool(), getDataContextTool()} {
		if strings.Contains(tool.Description, "Go code") || strings.Contains(tool.Description, "Go symbol") ||
			strings.Contains(tool.Description, "Go package including") {
			t.Errorf("%s description is Go-only: %q", tool.Name, tool.Description)
		}
	}
	if d := findSymbolTool().Description; !strings.Contains(d, "Go, C#, or Python") {
		t.Errorf("find_symbol description should name the languages: %q", d)
	}
	if d := getPackageSummaryTool().Description; !strings.Contains(d, "C# namespace") || !strings.Contains(d, "Python module") {
		t.Errorf("get_package_summary description should name namespace and module: %q", d)
	}
}
