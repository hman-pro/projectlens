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
		{getHTTPLinksTool(), bind(w.handleGetHTTPLinks)},
		{getPackageSummaryTool(), bind(w.handleGetPackageSummary)},
		{getDataContextTool(), bind(w.handleGetDataContext)},
		{listDataContainersTool(), bind(w.handleListDataContainers)},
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

// getHTTPLinksTool defines the get_http_links tool (spec 009).
func getHTTPLinksTool() mcp.Tool {
	return mcp.NewTool("get_http_links",
		mcp.WithDescription("Cross-service HTTP links of the workspace, read from the link step's stored results. mode=callers lists who calls an HTTP endpoint (named by its handler symbol, or by repo + method + route), grouped by link label: matched, model_linked, possible, plus the unresolved calls that name it as a candidate. mode=dependencies lists the calls a member (repo) makes, by endpoint reached, external host and unresolved call with its candidates. mode=dependents lists which members call a member (repo), with counts per label. mode=map is the workspace's service map: member-to-member call counts, self calls, external hosts, unresolved calls. Links are inferred or ambiguous, never certain."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		repoParam(),
		mcp.WithString("mode",
			mcp.Required(),
			mcp.Description("callers: who calls an endpoint. dependencies: the calls repo makes. dependents: who calls repo. map: every member-to-member link."),
			mcp.Enum("callers", "dependencies", "dependents", "map"),
		),
		mcp.WithString("symbol",
			mcp.Description("callers: the endpoint's handler, as a SCIP id or a name; without repo only the home member is searched (pass repo=\"*\" for every member)"),
		),
		mcp.WithString("method",
			mcp.Description("callers: HTTP method, with route (omitted: any method)"),
		),
		mcp.WithString("route",
			mcp.Description("callers: the endpoint's route, as a template (/invoices/{id}) or a concrete path (/invoices/42); needs repo"),
		),
		mcp.WithString("unresolved_repo",
			mcp.Description("callers: list the unresolved and not_ruled_out callers from this member only, without the cap of 50"),
		),
		mcp.WithString("not_fit_repo",
			mcp.Description("callers: list the not_fit callers (values that cannot reach the endpoint) of this member, or of every member with \"*\"; without it only the counts are given"),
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

// getDataContextTool defines the get_data_context tool (replaces
// get_table_context; spec 003).
func getDataContextTool() mcp.Tool {
	return mcp.NewTool("get_data_context",
		mcp.WithDescription("Who reads and writes one SQL table or data container (e.g. a document-database container), across every member of the workspace by default. Lines are grouped by repo with direction (read, write, both, reference), symbol, file:line and trust (extracted, inferred with the helper it goes through, which may be defined in another repo (via_repo), ambiguous with its candidate databases); per-repo counts are always complete, lines are capped at 200. unresolved_calls lists calls that several helpers match; none is attributed. SQL tables come from .sql migrations (with columns) and from Django model classes and EF Core entities (models lists the classes; their lines have provenance orm, and a reference there is an access of unknown direction; for_classes on a line of a generic base class names the subclasses it touches the table for; code that uses a generic repository such as IRepository<Order> is listed itself, with the repository's function in via). When a name exists in more than one database, or the same table name in several repos, the answer is ambiguous and lists the candidates: call again with database (and kind), or with repo. model_tables_missing lists repos to re-index before trusting that no Python or C# code uses a table."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithString("repo",
			mcp.Description(`Optional workspace member whose accesses to list, or "*". Default: every member, even on a member endpoint. Catalog values are read from every member either way.`),
		),
		mcp.WithString("name",
			mcp.Required(),
			mcp.Description("Stored name: a container name (e.g. 'users') or a table name, optionally schema-qualified (e.g. 'edges' or 'public.edges')"),
		),
		mcp.WithString("database",
			mcp.Description("Optional database; needed when the name exists in more than one database"),
		),
		mcp.WithString("kind",
			mcp.Description("Optional store kind (e.g. 'postgres', 'cosmos'; 'sql' for tables of Django models and EF Core entities)"),
		),
	)
}

// listDataContainersTool defines the list_data_containers tool (spec 003).
func listDataContainersTool() mcp.Tool {
	return mcp.NewTool("list_data_containers",
		mcp.WithDescription("List every data container and SQL table across the workspace, grouped by store kind and database, with the number of readers, writers and references of each and the repos that touch it. Use it to see what data the workspace has before asking get_data_context about one container; a database of '' holds SQL tables (from .sql migrations, Django model classes and EF Core entities, listed per repo even when no code uses them) and containers whose database is unknown. model_tables_missing lists repos whose model tables are unknown until they are re-indexed. unresolved_count is the number of catalog members that no indexed member gives a value; unresolved_call_count is the number of calls that several helpers match or that match no definition."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithString("repo",
			mcp.Description(`Optional workspace member whose accesses to count, or "*". Default: every member, even on a member endpoint.`),
		),
		mcp.WithString("kind",
			mcp.Description("Optional store kind (e.g. 'postgres', 'cosmos'; 'sql' for tables of Django models and EF Core entities)"),
		),
		mcp.WithString("database",
			mcp.Description("Optional database"),
		),
	)
}

// indexStatusTool defines the index_status tool.
func indexStatusTool() mcp.Tool {
	return mcp.NewTool("index_status",
		mcp.WithDescription("Check index freshness per workspace member: state, indexed commit vs git HEAD, staleness, last run, per-stage freshness, per-language results, the latest workspace run, and provider health. The home member by default; repo \"*\" lists every member, including missing and not-indexed ones. Returns a human-readable summary plus structured content with fields workspace, home, members[].{repo, state, last_indexed_at, indexed_commit, head, dirty, stale, last_run, stages.<stage>.{status, age_minutes, completed_at, metrics}, languages.<lang>.{files, symbols, edges, status, reason}, data.{accesses, extracted, inferred, ambiguous, references, unresolved} (when the workspace declares its data), model_tables.{tables, models_without_table, accesses, unattached.<reason>} (null: re-index the member)}, data_declarations_unmatched, workspace_run, providers, and scope."),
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
