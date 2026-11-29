package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeYAML(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "index.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoad_AmbiguityCapDefault(t *testing.T) {
	cfg, err := Load(writeYAML(t, "repo_path: /repo\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Resolution.AmbiguityCap != DefaultAmbiguityCap || DefaultAmbiguityCap != 5 {
		t.Errorf("AmbiguityCap = %d, want 5", cfg.Resolution.AmbiguityCap)
	}
}

func TestLoad_AmbiguityCapSet(t *testing.T) {
	cfg, err := Load(writeYAML(t, "resolution:\n  ambiguity_cap: 3\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Resolution.AmbiguityCap != 3 {
		t.Errorf("AmbiguityCap = %d, want 3", cfg.Resolution.AmbiguityCap)
	}
}

func TestLoad_AmbiguityCapEmptyBlockUsesDefault(t *testing.T) {
	cfg, err := Load(writeYAML(t, "resolution: {}\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Resolution.AmbiguityCap != 5 {
		t.Errorf("AmbiguityCap = %d, want 5", cfg.Resolution.AmbiguityCap)
	}
}

func TestLoad_AmbiguityCapInvalid(t *testing.T) {
	for _, v := range []string{"0", "-1", "abc", "2.5"} {
		t.Run(v, func(t *testing.T) {
			_, err := Load(writeYAML(t, "resolution:\n  ambiguity_cap: "+v+"\n"))
			if err == nil {
				t.Fatalf("Load with ambiguity_cap %s: want error, got nil", v)
			}
			if !strings.Contains(err.Error(), "ambiguity_cap") {
				t.Errorf("error %q does not name ambiguity_cap", err)
			}
		})
	}
}

func TestNewWithDefaults_AmbiguityCap(t *testing.T) {
	if got := NewWithDefaults().Resolution.AmbiguityCap; got != 5 {
		t.Errorf("AmbiguityCap = %d, want 5", got)
	}
}

// TestShippedConfig pins the index and resolution blocks of configs/index.yaml
// to contracts/config.md (specs/001-multi-language-indexing).
func TestShippedConfig(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "configs", "index.yaml"))
	if err != nil {
		t.Fatalf("Load shipped config: %v", err)
	}
	wantInclude := []string{"**/*.go", "**/*.cs", "**/*.py"}
	// Only language-agnostic entries: the lists are global, and the C# and
	// Python defaults are built into the classifier per language, so Go files
	// under bin/ or obj/, or with an @generated header, keep their pre-feature
	// classification (FR-026).
	wantExclude := []string{
		"**/vendor/**", "**/third_party/**", "**/testdata/**", "**/node_modules/**",
	}
	// Go's pre-feature markers, unchanged.
	wantMarkers := []string{
		"Code generated", "DO NOT EDIT",
		".pb.go", "_gen.go", "_generated.go", "_grpc.go", "_string.go", "zz_generated",
	}
	if !reflect.DeepEqual(cfg.Index.IncludePatterns, wantInclude) {
		t.Errorf("include_patterns = %v, want %v", cfg.Index.IncludePatterns, wantInclude)
	}
	if !reflect.DeepEqual(cfg.Index.ExcludePatterns, wantExclude) {
		t.Errorf("exclude_patterns = %v, want %v", cfg.Index.ExcludePatterns, wantExclude)
	}
	if !reflect.DeepEqual(cfg.Index.GeneratedMarkers, wantMarkers) {
		t.Errorf("generated_markers = %v, want %v", cfg.Index.GeneratedMarkers, wantMarkers)
	}
	if cfg.Resolution.AmbiguityCap != 5 {
		t.Errorf("resolution.ambiguity_cap = %d, want 5", cfg.Resolution.AmbiguityCap)
	}
}
