package store

import "testing"

func TestResolveMCPURL(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"default port", nil, "http://localhost:8484/shop/billing/mcp"},
		{"PROJECTLENS_MCP_PORT", map[string]string{"PROJECTLENS_MCP_PORT": "9000"}, "http://localhost:9000/shop/billing/mcp"},
		{"PROJECTLENS_MCP_URL wins", map[string]string{"PROJECTLENS_MCP_URL": "http://h:1/x/mcp", "PROJECTLENS_MCP_PORT": "9000"}, "http://h:1/x/mcp"},
	}
	for _, c := range cases {
		if got := resolveMCPURL(env(c.env), "shop", "billing"); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
