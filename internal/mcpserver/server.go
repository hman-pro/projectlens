// Package mcpserver exposes ProjectLens's retrieval capabilities via the
// Model Context Protocol (MCP) over Streamable HTTP. A Workspace serves one
// workspace: each endpoint binds a home member (or none), and every tool
// takes an optional repo argument that picks one member or all of them
// (contracts/mcp-tools.md). The 10 tools (see toolRegistry) search symbols,
// query code semantically, inspect symbol context, summarize packages, look
// up database table schemas, check index freshness, show change history,
// analyse co-change coupling, and save/search captured knowledge.
package mcpserver

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// handlerTimeout caps every tool handler, fan-out included, so a slow query
// or stuck DB connection cannot wedge the MCP request indefinitely.
const handlerTimeout = 30 * time.Second

// withTimeout wraps a tool handler with a context deadline.
func withTimeout(d time.Duration, h server.ToolHandlerFunc) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		return h(ctx, req)
	}
}

// loggingHooks returns MCP hooks that log tool calls with their arguments,
// duration, and any errors, scoped to the workspace and the endpoint's home.
func (w *Workspace) loggingHooks(home string) *server.Hooks {
	starts := &sync.Map{}
	log := logger.L.With("workspace", w.slug, "home", home)
	hooks := &server.Hooks{}

	hooks.AddBeforeCallTool(func(_ context.Context, id any, msg *mcp.CallToolRequest) {
		starts.Store(id, time.Now())
		args, _ := json.Marshal(msg.Params.Arguments)
		log.Info("tool call", "name", msg.Params.Name, "args", string(args))
	})
	hooks.AddAfterCallTool(func(_ context.Context, id any, msg *mcp.CallToolRequest, _ any) {
		dur := "?"
		if t, ok := starts.LoadAndDelete(id); ok {
			dur = time.Since(t.(time.Time)).Round(time.Millisecond).String()
		}
		log.Info("tool done", "name", msg.Params.Name, "duration", dur)
	})
	hooks.AddOnError(func(_ context.Context, id any, method mcp.MCPMethod, _ any, err error) {
		starts.Delete(id)
		log.Error("tool error", "method", method, "err", err)
	})
	hooks.AddOnRegisterSession(func(_ context.Context, _ server.ClientSession) {
		log.Info("session connected")
	})
	hooks.AddOnUnregisterSession(func(_ context.Context, _ server.ClientSession) {
		log.Info("session disconnected")
	})
	return hooks
}
