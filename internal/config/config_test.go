package config

import (
	"os"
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
