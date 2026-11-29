package main

import (
	"os"
	"path/filepath"
	"testing"
)

// writeRegistry writes <dir>/configs/workspaces.yaml with a one-member
// workspace and the given database_url (omitted when empty).
func writeRegistry(t *testing.T, dbURL string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "repo", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "workspaces:\n  - slug: demo\n    repos:\n      - slug: repo\n        path: ../repo\n"
	if dbURL != "" {
		body = "database_url: " + dbURL + "\n" + body
	}
	if err := os.WriteFile(filepath.Join(dir, "configs", "workspaces.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// The database URL precedence is PROJECTLENS_DATABASE_URL, then the
// registry's database_url (contracts/registry.md); lens-mcp has no --db.
func TestLoadRegistryDatabaseURLPrecedence(t *testing.T) {
	dir := writeRegistry(t, "postgres://registry/db")

	reg, err := loadRegistry("", envOf(map[string]string{"PROJECTLENS_DATABASE_URL": "postgres://env/db"}), dir)
	if err != nil {
		t.Fatal(err)
	}
	if u, err := reg.ConnectionURL(); err != nil || u != "postgres://env/db" {
		t.Fatalf("env must beat the registry: %q, %v", u, err)
	}

	reg, err = loadRegistry("", envOf(nil), dir)
	if err != nil {
		t.Fatal(err)
	}
	if u, err := reg.ConnectionURL(); err != nil || u != "postgres://registry/db" {
		t.Fatalf("registry fallback: %q, %v", u, err)
	}
}

func TestLoadRegistryExplicitPathAndEnvRegistry(t *testing.T) {
	dir := writeRegistry(t, "postgres://registry/db")
	path := filepath.Join(dir, "configs", "workspaces.yaml")

	reg, err := loadRegistry(path, envOf(nil), t.TempDir())
	if err != nil || len(reg.Workspaces) != 1 {
		t.Fatalf("--registry: %v", err)
	}
	reg, err = loadRegistry("", envOf(map[string]string{"PROJECTLENS_REGISTRY": path}), t.TempDir())
	if err != nil || len(reg.Workspaces) != 1 {
		t.Fatalf("PROJECTLENS_REGISTRY: %v", err)
	}
}
