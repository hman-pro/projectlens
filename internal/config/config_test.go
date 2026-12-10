package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewWithDefaults_SummarizationDisabled(t *testing.T) {
	cfg := NewWithDefaults()
	if cfg.Summarization.Enabled {
		t.Errorf("default summarization should be disabled; got %+v", cfg.Summarization)
	}
	if cfg.Summarization.Provider != "" {
		t.Errorf("default summarization provider should be empty; got %q", cfg.Summarization.Provider)
	}
}

func TestNewWithDefaults_EmbeddingsAreOllamaQwen(t *testing.T) {
	cfg := NewWithDefaults()
	if cfg.Embeddings.Provider != "ollama" {
		t.Errorf("default embed provider = %q, want ollama", cfg.Embeddings.Provider)
	}
	if cfg.Embeddings.Model != "qwen3-embedding:0.6b" {
		t.Errorf("default model = %q", cfg.Embeddings.Model)
	}
	if cfg.Embeddings.Dimensions != 1024 {
		t.Errorf("default dimensions = %d", cfg.Embeddings.Dimensions)
	}
}

func TestLoad_OllamaEndpointEnvOverridesConfiguredSummarizationEndpoint(t *testing.T) {
	path := t.TempDir() + "/index.yaml"
	yaml := `embeddings:
  provider: ollama
  endpoint: http://localhost:11434
summarization:
  enabled: true
  provider: ollama
  model: qwen2.5-coder:7b
  endpoint: http://localhost:11434
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROJECTLENS_OLLAMA_ENDPOINT", "http://gpu-host:11434")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Embeddings.Endpoint; got != "http://gpu-host:11434" {
		t.Errorf("embeddings endpoint = %q, want the env value", got)
	}
	if got := cfg.Summarization.Endpoint; got != "http://gpu-host:11434" {
		t.Errorf("summarization endpoint = %q, want the env value", got)
	}
}

func TestLoad_ConfiguredSummarizationEndpointKeptWithoutEnv(t *testing.T) {
	path := t.TempDir() + "/index.yaml"
	yaml := `summarization:
  enabled: true
  provider: ollama
  endpoint: http://localhost:11434
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROJECTLENS_OLLAMA_ENDPOINT", "")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Summarization.Endpoint; got != "http://localhost:11434" {
		t.Errorf("summarization endpoint = %q, want the configured value", got)
	}
}

func loadHTTPYAML(t *testing.T, yaml string) *Config {
	t.Helper()
	path := t.TempDir() + "/index.yaml"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg
}

func TestHTTPDecider_DefaultsWhenBlockAbsent(t *testing.T) {
	t.Setenv("PROJECTLENS_HTTP_DECIDER_ENDPOINT", "")
	t.Setenv("PROJECTLENS_OLLAMA_ENDPOINT", "")
	d := loadHTTPYAML(t, "resolution:\n  ambiguity_cap: 5\n").HTTPLinks.Decider
	if !d.On() || d.Endpoint != "http://localhost:11434" || d.Model != "nimble:9b" || d.TimeoutSeconds != 120 {
		t.Errorf("defaults = %+v (on=%v)", d, d.On())
	}
	if d := NewWithDefaults().HTTPLinks.Decider; !d.On() || d.Model != "nimble:9b" {
		t.Errorf("NewWithDefaults decider = %+v", d)
	}
}

func TestHTTPDecider_ExplicitDisabledAndValues(t *testing.T) {
	t.Setenv("PROJECTLENS_HTTP_DECIDER_ENDPOINT", "")
	d := loadHTTPYAML(t, `http_links:
  decider:
    enabled: false
    endpoint: http://gpu:11434
    model: other:1b
    timeout_seconds: 30
`).HTTPLinks.Decider
	if d.On() {
		t.Error("enabled: false must turn the decider off")
	}
	if d.Endpoint != "http://gpu:11434" || d.Model != "other:1b" || d.TimeoutSeconds != 30 {
		t.Errorf("explicit values lost: %+v", d)
	}
}

func TestHTTPDecider_EnvOverridesEndpoint(t *testing.T) {
	t.Setenv("PROJECTLENS_HTTP_DECIDER_ENDPOINT", "http://env-host:11434")
	d := loadHTTPYAML(t, "http_links:\n  decider:\n    endpoint: http://file-host:11434\n").HTTPLinks.Decider
	if d.Endpoint != "http://env-host:11434" {
		t.Errorf("endpoint = %q, want the env value", d.Endpoint)
	}
}

func TestHTTPDecider_OllamaEnvLeavesEndpointAlone(t *testing.T) {
	t.Setenv("PROJECTLENS_HTTP_DECIDER_ENDPOINT", "")
	t.Setenv("PROJECTLENS_OLLAMA_ENDPOINT", "http://gpu-host:11434")
	d := loadHTTPYAML(t, "resolution:\n  ambiguity_cap: 5\n").HTTPLinks.Decider
	if d.Endpoint != "http://localhost:11434" {
		t.Errorf("decider endpoint = %q, PROJECTLENS_OLLAMA_ENDPOINT must not change it", d.Endpoint)
	}
}

func TestHTTPLinksConfig_Validate(t *testing.T) {
	off := false
	tests := []struct {
		name    string
		c       HTTPLinksConfig
		wantErr bool
	}{
		{"defaults ok", HTTPLinksConfig{Decider: HTTPDeciderConfig{Model: "m", TimeoutSeconds: 120}}, false},
		{"negative timeout", HTTPLinksConfig{Decider: HTTPDeciderConfig{Model: "m", TimeoutSeconds: -1}}, true},
		{"empty model on", HTTPLinksConfig{Decider: HTTPDeciderConfig{TimeoutSeconds: 5}}, true},
		{"empty model off", HTTPLinksConfig{Decider: HTTPDeciderConfig{Enabled: &off, TimeoutSeconds: 5}}, false},
	}
	for _, tt := range tests {
		if err := tt.c.Validate(); (err != nil) != tt.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", tt.name, err, tt.wantErr)
		}
	}
}

func TestLoad_RejectsInvalidHTTPLinks(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "index.yaml")
	if err := os.WriteFile(p, []byte("http_links:\n  decider:\n    timeout_seconds: -3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "http_links.decider.timeout_seconds") {
		t.Fatalf("Load err = %v, want the timeout_seconds error", err)
	}
	if err := os.WriteFile(p, []byte("http_links:\n  decider:\n    model: \"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
}
