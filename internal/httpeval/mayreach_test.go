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
		{"anchored start differs", "/orders/*", "/v1/orders/{id}", false, false},
		{"unanchored start absorbs a prefix", "*/orders/*", "/v1/orders/{id}", false, true},
		{"star spans segments", "/api/*", "/api/v1/orders/{id}", false, true},
		{"trailing star segment needs a segment", "/api/*", "/api", false, false},
		{"leading star may hold nothing", "*/api", "/api", false, true},
		{"leading star after slash needs a segment", "/*/api", "/api", false, false},
		{"anchored end differs", "*/orders", "/orders/{id}/items", false, false},
		{"anchored end matches", "*/orders", "/v1/orders", false, true},
		{"literal segment may hold a parameter value", "/orders/active", "/orders/{id}", false, true},
		{"parameter takes one segment only", "/orders/a/b", "/orders/{id}", false, false},
		{"star spans a parameter", "/orders/*", "/orders/{id}/items", false, true},
		{"star before a literal after a parameter", "*/items", "/orders/{id}/items", false, true},
		{"mixed segment matches one segment", "/dags/dag-*/runs", "/dags/{dag_id}/runs", false, true},
		{"mixed segment against literal", "/dags/dag-*/runs", "/dags/other/runs", false, false},
		{"mixed segment glob matches literal", "/files/*.json", "/files/a.json", false, true},
		{"catch-all colon path", "/xcoms/a/b/c/d/e", "/xcoms/{k:path}", false, true},
		{"catch-all star form", "/files/a/b", "/files/{*rest}", false, true},
		{"catch-all angle form", "/files/a/b", "/files/<path:rest>", false, true},
		{"catch-all go form", "/files/a/b", "/files/{rest...}", false, true},
		{"catch-all needs one segment", "/files", "/files/{*rest}", false, false},
		{"catch-all after literal then literal", "/files/a/b/edit", "/files/{*rest}", false, true},
		{"colon parameter", "/orders/x", "/orders/:id", false, true},
		{"measured miss shape matches", "*/xcoms/*", "/xcoms/{dag_id}/{run_id}/{task_id}/{key:path}", false, true},
		{"measured miss shape ruled out", "*/orders/*", "/xcoms/{id}", false, false},
		{"case differs without fold", "/Orders", "/orders", false, false},
		{"case folds for C#", "/Orders", "/orders", true, true},
		{"query and trailing slash in template", "/orders", "/orders/", false, true},
		{"norm form", "*/orders/*", "/orders/{}/items", false, true},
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
