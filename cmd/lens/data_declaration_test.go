package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const badDataConfig = `datastore:
  data:
    catalogs:
      - {language: python, class: shop_lib.catalog.Containers, kind: cosmos}
      - {language: python, class: shop_lib.catalog.Other, kinds: cosmos}
`

// malformedDataRegistry writes a workspace whose config has a malformed
// datastore.data and returns the registry path. No database is configured,
// so a command that got past validation would fail on the missing URL, not
// on the key path.
func malformedDataRegistry(t *testing.T, config string) string {
	t.Helper()
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "ws", "a"))
	if err := os.WriteFile(filepath.Join(dir, "index.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return writeRegistry(t, dir, "database_url: postgres://reg@127.0.0.1:1/x\nworkspaces:\n  - slug: ws\n    root: ws\n    config_path: index.yaml\n")
}

// T015: every index command that runs the code stage rejects a malformed
// datastore.data before any member or stage runs, naming the key path, with
// the generic failure code (docs/operations.md: 1, "An error").
func TestIndexCommandsRejectMalformedDataDeclaration(t *testing.T) {
	reg := malformedDataRegistry(t, badDataConfig)
	for _, c := range []string{"reindex", "bootstrap", "index-all", "index-datastore"} {
		t.Run(c, func(t *testing.T) {
			err := executeRoot(t, c, "--registry", reg)
			if err == nil {
				t.Fatal("want an error")
			}
			if !strings.Contains(err.Error(), "datastore.data.catalogs[1]") || !strings.Contains(err.Error(), `unknown key "kinds"`) {
				t.Fatalf("error lacks the key path: %v", err)
			}
			var ee *exitError
			if errors.As(err, &ee) && ee.code != 1 {
				t.Fatalf("exit code = %d, want 1", ee.code)
			}
		})
	}
}

// A well-formed declaration (or none) passes validation.
func TestValidateDataDeclarationAcceptsValidAndAbsent(t *testing.T) {
	for name, cfg := range map[string]string{
		"valid":  "datastore:\n  data:\n    catalogs:\n      - {language: python, class: a.B, kind: cosmos}\n",
		"absent": "resolution:\n  ambiguity_cap: 5\n",
	} {
		sc, err := probeScope(t, "--registry", malformedDataRegistry(t, cfg))
		if err != nil {
			t.Fatal(err)
		}
		if err := validateDataDeclaration(sc); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// lens status keeps working with a malformed declaration: it only reads the
// workspace config, never validates it.
func TestStatusScopeLoadsWithMalformedDataDeclaration(t *testing.T) {
	reg := malformedDataRegistry(t, badDataConfig)
	if _, err := probeScope(t, "--registry", reg); err != nil {
		t.Fatalf("loadScope failed on a malformed declaration: %v", err)
	}
}
