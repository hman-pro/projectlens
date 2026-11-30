package mcpserver

import (
	"encoding/json"
	"net/http"
	"strings"
)

// NotReadyHandler returns an http.Handler that responds with 503 and a JSON
// body explaining how to bring the workspace online. lens-mcp mounts it for
// a workspace whose catalog cannot be opened (e.g., never migrated).
func NotReadyHandler(ws string, cause error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		body := map[string]string{
			"error":     "workspace not ready",
			"workspace": ws,
			"cause":     strings.TrimSpace(cause.Error()),
			"hint":      "lens migrate --workspace " + ws,
		}
		_ = json.NewEncoder(w).Encode(body)
	})
}
