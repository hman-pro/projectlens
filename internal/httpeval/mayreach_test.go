package httpeval

import "testing"

func TestMayReach(t *testing.T) {
	cases := []struct {
		name, pattern, tmpl string
		fold                bool
		want                bool
	}{
		{"empty pattern is anything", "", "/orders/{id}", false, true},
		{"star only", "*", "/orders/{id}", false, true},
		{"exact literal", "/orders", "/orders", false, true},
		{"exact literal differs", "/orders", "/items", false, false},
		{"anchored start differs", "/orders/x", "/v1/orders/{id}", false, false},
		{"star may hold a mount and the route", "/orders/*", "/v1/orders/{id}", false, true},
		{"unanchored start absorbs a prefix", "*/orders/*", "/v1/orders/{id}", false, true},
		{"star spans segments", "/api/*", "/api/v1/orders/{id}", false, true},
		// Under an unknown mount prefix "/api", the star may be "api".
		{"trailing star may be the route under a prefix", "/api/*", "/api", false, true},
		{"leading star may hold nothing", "*/api", "/api", false, true},
		{"leading star after slash may be a mount prefix", "/*/api", "/api", false, true},
		{"anchored end differs", "*/orders", "/orders/{id}/items", false, false},
		{"anchored end matches", "*/orders", "/v1/orders", false, true},
		{"literal segment may hold a parameter value", "/orders/active", "/orders/{id}", false, true},
		{"parameter takes one segment only", "/orders/a/b", "/orders/{id}", false, false},
		{"star spans a parameter", "/orders/*", "/orders/{id}/items", false, true},
		{"star before a literal after a parameter", "*/items", "/orders/{id}/items", false, true},
		{"mixed segment matches one segment", "/dags/dag-*/runs", "/dags/{dag_id}/runs", false, true},
		// Under a mount prefix "dags/dag-x", "dag-*" may hold "x/dags/other".
		{"mixed segment may start in the mount", "/dags/dag-*/runs", "/dags/other/runs", false, true},
		{"mixed segment suffix still binds", "/dags/dag-*.json", "/dags/other/runs", false, false},
		{"mixed segment glob matches literal", "/files/*.json", "/files/a.json", false, true},
		{"catch-all colon path", "/xcoms/a/b/c/d/e", "/xcoms/{k:path}", false, true},
		{"catch-all star form", "/files/a/b", "/files/{*rest}", false, true},
		{"catch-all angle form", "/files/a/b", "/files/<path:rest>", false, true},
		{"catch-all go form", "/files/a/b", "/files/{rest...}", false, true},
		{"asp.net catch-all may be empty", "/files", "/files/{*rest}", false, true},
		{"asp.net double catch-all may be empty", "/files", "/files/{**rest}", false, true},
		{"go catch-all may be empty", "/files", "/files/{rest...}", false, true},
		{"colon path catch-all needs one segment", "/files", "/files/{rest:path}", false, false},
		{"angle path catch-all needs one segment", "/files", "/files/<path:rest>", false, false},
		{"mixed segment spans segments", "/api*", "/api/orders/{id}", false, true},
		{"mixed prefix spans segments", "/orders*", "/orders/{id}", false, true},
		{"mixed segment spans segments inside", "/dags/dag-*/runs", "/dags/{a}/x/runs", false, true},
		{"mixed run may start in the mount", "/api*", "/v1/api/x", false, true},
		{"versioned mixed value under a mount", "/v*/users", "/x/users", false, true},
		{"mixed suffix mismatch under a mount", "/v*.json/users", "/x/orders", false, false},
		{"mixed run last must end with suffix", "/files/*.json", "/files/a/b.json", false, true},
		{"mixed run last suffix mismatch", "/files/*.json", "/files/a/b.xml", false, false},
		{"catch-all after literal then literal", "/files/a/b/edit", "/files/{*rest}", false, true},
		{"colon parameter", "/orders/x", "/orders/:id", false, true},
		{"measured miss shape matches", "*/xcoms/*", "/xcoms/{dag_id}/{run_id}/{task_id}/{key:path}", false, true},
		{"measured miss shape ruled out", "*/orders/7", "/xcoms/{id}", false, false},
		{"trailing star may hold the route", "*/orders/*", "/xcoms/{id}", false, true},
		{"case differs without fold", "/Orders", "/orders", false, false},
		{"case folds for C#", "/Orders", "/orders", true, true},
		{"query and trailing slash in template", "/orders", "/orders/", false, true},
		{"norm form", "*/orders/*", "/orders/{}/items", false, true},
		// The stored route may lack a mount prefix: it fits the value's tail.
		{"route under an unknown mount prefix", "*/v2/tasks/*", "/tasks/{task_id}", false, true},
		{"rooted value under a mount prefix", "/api/v2/tasks/7", "/tasks/{task_id}", false, true},
		{"tail literal differs", "*/v2/jobs/7", "/tasks/{task_id}", false, false},
		{"value shorter than the route", "/tasks", "/tasks/{task_id}", false, false},
		{"tail star spans segments", "/v2/jobs/*", "/tasks/{task_id}", false, true},
		{"catch-all under a mount prefix", "/app/static/a/b", "/static/{p:path}", false, true},
		{"catch-all under a prefix needs its segment", "/app/static", "/static/{p:path}", false, false},
		// A pattern "*" keeps its multi-segment meaning under a mount prefix.
		{"trailing star spans the mount and route", "/api/*", "/x/y", false, true},
		{"inner star spans route segments", "/v1/*/tasks", "/a/b/tasks", false, true},
		{"zero-length mount", "/tasks/7", "/tasks/{id}", false, true},
		{"literal mismatch stays unreachable", "/v1/jobs", "/v1/tasks", false, false},
	}
	for _, tc := range cases {
		if got := MayReach(tc.pattern, tc.tmpl, tc.fold); got != tc.want {
			t.Errorf("%s: MayReach(%q, %q, %v) = %v, want %v", tc.name, tc.pattern, tc.tmpl, tc.fold, got, tc.want)
		}
	}
}

func TestSharedLiterals(t *testing.T) {
	cases := []struct {
		pattern, tmpl string
		fold          bool
		want          int
	}{
		{"", "/orders/{id}", false, 0},
		{"*/orders/*", "/v1/orders/{id}", false, 1},
		{"/v1/orders/*", "/v1/orders/{id}", false, 2},
		{"*/xcoms/*", "/orders/{id}", false, 0},
		{"/Orders", "/orders", true, 1},
		{"/Orders", "/orders", false, 0},
		{"/a/a", "/a", false, 1},
	}
	for _, tc := range cases {
		if got := SharedLiterals(tc.pattern, tc.tmpl, tc.fold); got != tc.want {
			t.Errorf("SharedLiterals(%q, %q, %v) = %d, want %d", tc.pattern, tc.tmpl, tc.fold, got, tc.want)
		}
	}
}

// TestAnchoredReach: the route taken as the whole path keeps the anchored
// rules that the mount-prefix tail match relaxes.
func TestAnchoredReach(t *testing.T) {
	for _, tc := range [][2]string{{"/api/*", "/api"}, {"/*/api", "/api"}, {"/orders/*", "/v1/orders/{id}"}} {
		if anchoredReach(tc[0], tc[1], false) {
			t.Errorf("anchoredReach(%q, %q) = true, want false", tc[0], tc[1])
		}
	}
}
