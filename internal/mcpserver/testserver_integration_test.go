//go:build integration

package mcpserver

import (
	"context"
	"testing"

	"github.com/hman-pro/projectlens/internal/retrieval"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// testServer is a one-member Workspace (home "demo") with the handler names
// the per-project tests used before workspaces, so those tests keep their
// assertions: a home session on one member answers as the old server did.
type testServer struct {
	db *storage.DB
	h  map[string]server.ToolHandlerFunc
}

func newTestServer(db *storage.DB, embedder retrieval.QueryEmbedder, repoPath string) *testServer {
	w := NewWorkspaceFromParts("test", nil,
		[]MemberParts{{Slug: "demo", StorageSchema: "demo", RepoPath: repoPath, DB: db}}, embedder)
	s := &testServer{db: db, h: map[string]server.ToolHandlerFunc{}}
	for _, r := range w.toolRegistry("demo") {
		s.h[r.tool.Name] = r.handler
	}
	return s
}

func (s *testServer) handleFindSymbol(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.h["find_symbol"](ctx, r)
}

func (s *testServer) handleSearchCode(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.h["search_code"](ctx, r)
}

func (s *testServer) handleGetSymbolContext(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.h["get_symbol_context"](ctx, r)
}

func (s *testServer) handleGetPackageSummary(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.h["get_package_summary"](ctx, r)
}

func (s *testServer) handleGetTableContext(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.h["get_table_context"](ctx, r)
}

func (s *testServer) handleIndexStatus(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.h["index_status"](ctx, r)
}

func (s *testServer) handleGetChangeHistory(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.h["get_change_history"](ctx, r)
}

func (s *testServer) handleGetCoupling(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.h["get_coupling"](ctx, r)
}

func (s *testServer) handleSaveKnowledge(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.h["save_knowledge"](ctx, r)
}

func (s *testServer) handleSearchKnowledge(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.h["search_knowledge"](ctx, r)
}

// onlyPackage returns the single package of a one-member summary.
func onlyPackage(t *testing.T, p PackageSummaryListPayload) PackageSummary {
	t.Helper()
	if len(p.Packages) != 1 {
		t.Fatalf("packages = %+v, want exactly one", p.Packages)
	}
	return p.Packages[0]
}
