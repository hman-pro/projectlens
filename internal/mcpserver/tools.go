package mcpserver

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// toolRegistration pairs an MCP tool definition with its handler. The
// registry below is the single source of truth — Handler(), MCPServer()
// and ToolNames() iterate it, so a new tool only needs to be added in one
// place.
type toolRegistration struct {
	tool    mcp.Tool
	handler server.ToolHandlerFunc
}

// toolRegistry returns every MCP tool, each handler bound to home (the
// endpoint's home member; "" for the workspace endpoint). Order is
// preserved for deterministic registration.
func (w *Workspace) toolRegistry(home string) []toolRegistration {
	bind := func(h func(context.Context, mcp.CallToolRequest, string) (*mcp.CallToolResult, error)) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return h(ctx, req, home)
		}
	}
	return []toolRegistration{
		{findSymbolTool(), bind(w.handleFindSymbol)},
		{searchCodeTool(), bind(w.handleSearchCode)},
		{getSymbolContextTool(), bind(w.handleGetSymbolContext)},
		{getPackageSummaryTool(), bind(w.handleGetPackageSummary)},
		{getTableContextTool(), bind(w.handleGetTableContext)},
		{indexStatusTool(), bind(w.handleIndexStatus)},
		{getChangeHistoryTool(), bind(w.handleGetChangeHistory)},
		{getCouplingTool(), bind(w.handleGetCoupling)},
		{saveKnowledgeTool(), bind(w.handleSaveKnowledge)},
		{searchKnowledgeTool(), bind(w.handleSearchKnowledge)},
	}
}

// repoParam is the optional repo argument every tool takes
// (contracts/mcp-tools.md, "The repo argument").
func repoParam() mcp.ToolOption {
	return mcp.WithString("repo",
		mcp.Description(`Optional workspace member: a member slug, or "*" for every member. Omitted: the endpoint's home member, or every member when the endpoint has no home. Every result names the member it came from.`),
	)
}

// languageParam is the optional language filter shared by find_symbol,
// search_code and get_package_summary (contracts/mcp-tools.md).
func languageParam(desc string) mcp.ToolOption {
	return mcp.WithString("language",
		mcp.Description(desc),
		mcp.Enum("go", "csharp", "python"),
	)
}

// findSymbolTool defines the find_symbol tool.
func findSymbolTool() mcp.Tool {
	return mcp.NewTool("find_symbol",
		mcp.WithDescription("Find a symbol (Go, C#, or Python) by name. Returns matching symbols with file path, line range, signature, package (Go package, C# namespace, or Python module), and language. A dotted name like 'Widget.Save' matches Save inside Widget."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		repoParam(),
		mcp.WithString("name",
			mcp.Required(),
			mcp.Description("Symbol name to search for"),
		),
		mcp.WithString("kind",
			mcp.Description("Optional symbol kind filter"),
			mcp.Enum("func", "method", "struct", "interface", "const", "var",
				"type", "class", "record", "enum", "delegate", "constructor", "property", "field", "event", "module_var"),
		),
		languageParam("Optional language filter"),
	)
}

// searchCodeTool defines the search_code tool (renamed from
// search_go_context).
func searchCodeTool() mcp.Tool {
	return mcp.NewTool("search_code",
		mcp.WithDescription("Search code (Go, C#, Python) by natural language query. Returns relevant symbols ranked by relevance. An identifier-only query (CamelCase, snake_case, or dotted like 'Widget.Save') is an exact-symbol lookup."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		repoParam(),
		mcp.WithString("query",
			mcp.Required(),
			mcp.Description("Natural language search query"),
		),
		mcp.WithString("package_filter",
			mcp.Description("Optional package name to restrict results"),
		),
		mcp.WithNumber("top_k",
			mcp.Description("Maximum number of results to return (default 10)"),
		),
		languageParam("Optional language filter"),
	)
}

// getSymbolContextTool defines the get_symbol_context tool.
func getSymbolContextTool() mcp.Tool {
	return mcp.NewTool("get_symbol_context",
		mcp.WithDescription("Get full context for a symbol including callers and callees (call edges only), implementors, base types, and derived types."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		repoParam(),
		mcp.WithString("name",
			mcp.Description("Symbol name, or Receiver.Name / package.Name; ambiguous names return candidates"),
		),
		mcp.WithString("scip_symbol",
			mcp.Description("Exact symbol id (from find_symbol or a candidates list); overrides name"),
		),
		mcp.WithString("file_path",
			mcp.Description("Optional repo-relative file path: keep only candidates declared in that file"),
		),
	)
}

// getPackageSummaryTool defines the get_package_summary tool.
func getPackageSummaryTool() mcp.Tool {
	return mcp.NewTool("get_package_summary",
		mcp.WithDescription("Get a summary of a package (Go package, C# namespace, or Python module) including its purpose, exported symbols, and dependencies."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		repoParam(),
		mcp.WithString("package_name",
			mcp.Required(),
			mcp.Description("Package name: a Go package or import path, a C# namespace (e.g., 'Acme.Billing'), or a Python dotted module (e.g., 'billing.service')"),
		),
		languageParam("Optional language filter; disambiguates a name that exists in more than one language"),
	)
}

// getTableContextTool defines the get_table_context tool.
func getTableContextTool() mcp.Tool {
	return mcp.NewTool("get_table_context",
		mcp.WithDescription("Get database table schema, columns, and which code reads/writes it. Use with table names like 'rounding.sets' or just 'sets'."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		repoParam(),
		mcp.WithString("table_name",
			mcp.Required(),
			mcp.Description("Table name, optionally schema-qualified (e.g., 'rounding.sets' or 'sets')"),
		),
	)
}

// indexStatusTool defines the index_status tool.
func indexStatusTool() mcp.Tool {
	return mcp.NewTool("index_status",
		mcp.WithDescription("Check index freshness per workspace member: state, indexed commit vs git HEAD, staleness, last run, per-stage freshness, per-language results, the latest workspace run, and provider health. The home member by default; repo \"*\" lists every member, including missing and not-indexed ones. Returns a human-readable summary plus structured content with fields workspace, home, members[].{repo, state, last_indexed_at, indexed_commit, head, dirty, stale, last_run, stages.<stage>.{status, age_minutes, completed_at, files_processed}, languages.<lang>.{files, symbols, edges, status, reason}}, workspace_run, providers, and scope."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		repoParam(),
	)
}

// getChangeHistoryTool defines the get_change_history tool.
func getChangeHistoryTool() mcp.Tool {
	return mcp.NewTool("get_change_history",
		mcp.WithDescription("Show recent git commits that changed a file or symbol. For symbols, shows only commits that modified the symbol's code."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		repoParam(),
		mcp.WithString("name",
			mcp.Description("File path (e.g., 'core/funding/store.go'), or symbol name, or Receiver.Name / package.Name; ambiguous names return candidates"),
		),
		mcp.WithString("scip_symbol",
			mcp.Description("Exact symbol id (from find_symbol or a candidates list); overrides name"),
		),
		mcp.WithString("file_path",
			mcp.Description("Repo-relative file path that narrows an ambiguous symbol name to the definition declared there"),
		),
		mcp.WithNumber("limit",
			mcp.Description("Maximum number of commits to return (default: 10)"),
		),
	)
}

// getCouplingTool defines the get_coupling tool.
func getCouplingTool() mcp.Tool {
	return mcp.NewTool("get_coupling",
		mcp.WithDescription("Show files that frequently change together with the given file (co-change coupling analysis). Higher strength means stronger coupling."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		repoParam(),
		mcp.WithString("name",
			mcp.Required(),
			mcp.Description("File path (e.g., 'core/funding/store.go')"),
		),
		mcp.WithNumber("min_strength",
			mcp.Description("Minimum coupling strength 0.0-1.0 (default: 0.3)"),
		),
	)
}
