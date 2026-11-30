package mcpserver

import "github.com/mark3labs/mcp-go/mcp"

func saveKnowledgeTool() mcp.Tool {
	return mcp.NewTool("save_knowledge",
		mcp.WithDescription(
			"Persist a piece of durable knowledge captured during an agent session. "+
				"Use only when one of the 9 capture-knowledge signals fires "+
				"(see capture-knowledge skill). Anchors are optional but greatly improve "+
				"retrieval — prefer symbol > package > file > table > none. "+
				"scope \"repo\" (default) saves for one member; scope \"workspace\" saves for every "+
				"member of the workspace. Knowledge whose anchors name more than one member must "+
				"use scope \"workspace\"."),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithString("scope",
			mcp.Enum("repo", "workspace"),
			mcp.Description(`"repo" (default): the entry belongs to one member (see repo). `+
				`"workspace": the entry holds for every member and is found by every member's search.`)),
		mcp.WithString("repo",
			mcp.Description(`The member that owns a repo-scoped entry: a member slug. Omitted: the endpoint's home member; `+
				`required when the endpoint has no home. "*" is not allowed. With scope "workspace" it is the default member anchors resolve in.`)),
		mcp.WithString("category",
			mcp.Required(),
			mcp.Enum("lesson", "best_practice", "convention",
				"domain_knowledge", "how_to", "decision"),
			mcp.Description("Knowledge category"),
		),
		mcp.WithString("title", mcp.Required(),
			mcp.Description("Short, searchable headline (≤120 chars)")),
		mcp.WithString("body", mcp.Required(),
			mcp.Description("Markdown body. Include the *why*, not just the *what*.")),
		mcp.WithArray("tags",
			mcp.Description("Free-form tags for filtering (lowercase, hyphenated)"),
			mcp.Items(map[string]any{"type": "string"}),
		),
		mcp.WithArray("anchors",
			mcp.Description("Optional anchors. Each: {type: symbol|file|package|table, ref: string, repo?: member slug}. "+
				"repo is the member the anchor resolves in (default: the entry's repo, else home); "+
				"a repo-scoped entry's anchors must all be in its own repo."),
			mcp.Items(map[string]any{
				"type": "object",
				"properties": map[string]any{
					"type": map[string]any{"type": "string", "enum": []string{"symbol", "file", "package", "table"}},
					"ref":  map[string]any{"type": "string"},
					"repo": map[string]any{"type": "string"},
				},
				"required": []string{"type", "ref"},
			}),
		),
		mcp.WithString("session_id",
			mcp.Description("Optional session identifier (caller-supplied)")),
		mcp.WithString("source",
			mcp.Description("Originating agent identifier (e.g. \"claude\", \"codex\", \"cursor\"). "+
				"Defaults to \"agent\" when omitted. Free-form; used for filtering and audit.")),
	)
}

func searchKnowledgeTool() mcp.Tool {
	return mcp.NewTool("search_knowledge",
		mcp.WithDescription(
			"Search captured knowledge entries by natural-language query, "+
				"optional category, and optional anchor. Workspace-wide entries are always included; "+
				"each entry names its knowledge_scope (repo or workspace) and, for repo entries, its repo."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithString("repo",
			mcp.Description(`Optional workspace member whose entries are searched besides the workspace-wide ones: a member slug, or "*" for every member. `+
				`Omitted: the endpoint's home member, or every member when the endpoint has no home. An anchor is resolved in these members.`)),
		mcp.WithString("query",
			mcp.Description("Natural-language query (optional if anchor given)")),
		mcp.WithString("category",
			mcp.Description("Optional category filter"),
			mcp.Enum("lesson", "best_practice", "convention",
				"domain_knowledge", "how_to", "decision"),
		),
		mcp.WithString("anchor_type",
			mcp.Description("Anchor type: symbol|file|package|table"),
			mcp.Enum("symbol", "file", "package", "table"),
		),
		mcp.WithString("anchor_ref",
			mcp.Description("Anchor reference (scip_symbol|path|package_name|table_name)")),
		mcp.WithNumber("limit",
			mcp.Description("Max results (default 10)")),
	)
}
