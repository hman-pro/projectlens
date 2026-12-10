package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Config holds the top-level application configuration.
type Config struct {
	RepoPath      string              `yaml:"repo_path"`
	DatabaseURL   string              `yaml:"database_url"`
	Index         IndexConfig         `yaml:"index"`
	Embeddings    EmbeddingsConfig    `yaml:"embeddings"`
	Summarization SummarizationConfig `yaml:"summarization"`
	Datastore     DatastoreConfig     `yaml:"datastore"`
	History       HistoryConfig       `yaml:"history"`
	Resolution    ResolutionConfig    `yaml:"resolution"`
	HTTPLinks     HTTPLinksConfig     `yaml:"http_links"`
}

// HTTPLinksConfig controls cross-service HTTP links (contracts/config.md).
type HTTPLinksConfig struct {
	Decider HTTPDeciderConfig `yaml:"decider"`
}

// HTTPDeciderConfig configures the model that decides ambiguous HTTP links.
type HTTPDeciderConfig struct {
	Enabled        *bool  `yaml:"enabled"` // nil = default true
	Endpoint       string `yaml:"endpoint"`
	Model          string `yaml:"model"`
	TimeoutSeconds int    `yaml:"timeout_seconds"`
}

// On reports whether the decider is enabled; an unset key means on.
func (d HTTPDeciderConfig) On() bool { return d.Enabled == nil || *d.Enabled }

// Validate rejects a negative timeout and an empty model while the decider
// is on. Load applies defaults first, so in a loaded config a 0 timeout and
// an empty model mean unset and already hold the defaults (120 s and
// nimble:9b); only a negative timeout fails there.
func (c HTTPLinksConfig) Validate() error {
	d := c.Decider
	if d.TimeoutSeconds <= 0 {
		return fmt.Errorf("http_links.decider.timeout_seconds must be > 0, got %d", d.TimeoutSeconds)
	}
	if d.On() && d.Model == "" {
		return fmt.Errorf("http_links.decider.model must not be empty when the decider is enabled")
	}
	return nil
}

// DefaultAmbiguityCap is the default resolution.ambiguity_cap.
const DefaultAmbiguityCap = 5

// ResolutionConfig controls syntax-based reference resolution for C# and
// Python (contracts/config.md § resolution).
type ResolutionConfig struct {
	// AmbiguityCap is the most candidates a reference may resolve to and
	// still be stored, as one "ambiguous" edge per candidate. It is at least
	// 1; an unset key means DefaultAmbiguityCap.
	AmbiguityCap int `yaml:"ambiguity_cap"`
}

// UnmarshalYAML tells an unset ambiguity_cap (default) from an explicit
// invalid value (error).
func (r *ResolutionConfig) UnmarshalYAML(node *yaml.Node) error {
	var raw struct {
		AmbiguityCap yaml.Node `yaml:"ambiguity_cap"`
	}
	if err := node.Decode(&raw); err != nil {
		return fmt.Errorf("decoding resolution: %w", err)
	}
	if raw.AmbiguityCap.Kind == 0 { // key absent
		r.AmbiguityCap = DefaultAmbiguityCap
		return nil
	}
	// yaml.v3 would truncate 2.5 into an int, so require an !!int scalar.
	var n int
	if raw.AmbiguityCap.ShortTag() != "!!int" || raw.AmbiguityCap.Decode(&n) != nil {
		return fmt.Errorf("resolution.ambiguity_cap must be an integer >= 1, got %q", raw.AmbiguityCap.Value)
	}
	if n < 1 {
		return fmt.Errorf("resolution.ambiguity_cap must be an integer >= 1, got %d", n)
	}
	r.AmbiguityCap = n
	return nil
}

// DatastoreConfig controls datastore indexing: migration discovery and SQL scanning.
type DatastoreConfig struct {
	Engines      []DatastoreEngine `yaml:"engines"`
	SQLScanPaths []string          `yaml:"sql_scan_paths"`
	// Data is the shared-data-container declaration; nil when absent. Load
	// decodes it leniently; DataDeclaration.Validate checks it.
	Data *DataDeclaration `yaml:"data"`
}

// DatastoreEngine defines migration paths for a database engine.
type DatastoreEngine struct {
	Name           string   `yaml:"name"`
	MigrationPaths []string `yaml:"migration_paths"`
}

// HistoryConfig controls git history indexing parameters.
type HistoryConfig struct {
	WindowMonths         int `yaml:"window_months"`
	MinCommitsPerFile    int `yaml:"min_commits_per_file"`
	CouplingMinCoChanges int `yaml:"coupling_min_cochanges"`
	CouplingMaxFiles     int `yaml:"coupling_exclude_max_files"`
}

// EmbeddingsConfig controls which provider and model are used for generating
// vector embeddings during indexing.
type EmbeddingsConfig struct {
	Provider   string `yaml:"provider"`   // "ollama"
	Model      string `yaml:"model"`      // e.g., "qwen3-embedding:0.6b"
	Dimensions int    `yaml:"dimensions"` // e.g., 1024
	Endpoint   string `yaml:"endpoint"`   // for ollama, e.g., "http://localhost:11434"
}

// SummarizationConfig controls package summarization.
// Disabled by default for public quick start.
type SummarizationConfig struct {
	Enabled  bool   `yaml:"enabled"`
	Provider string `yaml:"provider"` // "ollama" only in public alpha
	Model    string `yaml:"model"`    // e.g. "qwen3-coder:30b"
	Endpoint string `yaml:"endpoint"` // e.g. "http://localhost:11434"
}

// IndexConfig holds settings that control which files are indexed.
type IndexConfig struct {
	IncludePatterns  []string `yaml:"include_patterns"`
	ExcludePatterns  []string `yaml:"exclude_patterns"`
	GeneratedMarkers []string `yaml:"generated_markers"`
}

// Load reads a YAML config file from path and returns a Config.
// Environment variables PROJECTLENS_DATABASE_URL, PROJECTLENS_REPO_PATH,
// and PROJECTLENS_OLLAMA_ENDPOINT override the corresponding fields when set.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", path, err)
	}

	applyEnvAndDefaults(&cfg)
	if err := cfg.HTTPLinks.Validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return &cfg, nil
}

// NewWithDefaults returns a Config populated only from environment
// variables and built-in defaults. Used when a project registry entry
// omits config_path — the file-less path must still yield a runnable
// provider configuration.
func NewWithDefaults() *Config {
	cfg := &Config{}
	applyEnvAndDefaults(cfg)
	return cfg
}

func applyEnvAndDefaults(cfg *Config) {
	// Defaults first — env overrides win last so PROJECTLENS_OLLAMA_ENDPOINT
	// is not clobbered by the embeddings-provider default block.
	if cfg.Embeddings.Provider == "" {
		cfg.Embeddings.Provider = "ollama"
		cfg.Embeddings.Model = "qwen3-embedding:0.6b"
		cfg.Embeddings.Dimensions = 1024
	}
	if cfg.Embeddings.Endpoint == "" {
		cfg.Embeddings.Endpoint = "http://localhost:11434"
	}
	// Summarization has no default provider; users opt in by editing
	// the config file (e.g. ollama + qwen3-coder:30b).

	if cfg.History.WindowMonths == 0 {
		cfg.History.WindowMonths = 12
	}
	if cfg.History.MinCommitsPerFile == 0 {
		cfg.History.MinCommitsPerFile = 5
	}
	if cfg.History.CouplingMinCoChanges == 0 {
		cfg.History.CouplingMinCoChanges = 5
	}
	if cfg.History.CouplingMaxFiles == 0 {
		cfg.History.CouplingMaxFiles = 20
	}
	if cfg.Resolution.AmbiguityCap == 0 {
		// Unset (no resolution block); explicit values are validated in
		// ResolutionConfig.UnmarshalYAML.
		cfg.Resolution.AmbiguityCap = DefaultAmbiguityCap
	}

	if cfg.HTTPLinks.Decider.Endpoint == "" {
		cfg.HTTPLinks.Decider.Endpoint = "http://localhost:11434"
	}
	if cfg.HTTPLinks.Decider.Model == "" {
		cfg.HTTPLinks.Decider.Model = "nimble:9b"
	}
	if cfg.HTTPLinks.Decider.TimeoutSeconds == 0 {
		cfg.HTTPLinks.Decider.TimeoutSeconds = 120
	}

	if v := os.Getenv("PROJECTLENS_DATABASE_URL"); v != "" {
		cfg.DatabaseURL = v
	}
	// Separate from PROJECTLENS_OLLAMA_ENDPOINT so the decider and the
	// embeddings can live on different hosts.
	if v := os.Getenv("PROJECTLENS_HTTP_DECIDER_ENDPOINT"); v != "" {
		cfg.HTTPLinks.Decider.Endpoint = v
	}
	if v := os.Getenv("PROJECTLENS_REPO_PATH"); v != "" {
		cfg.RepoPath = v
	}
	if v := os.Getenv("PROJECTLENS_OLLAMA_ENDPOINT"); v != "" {
		cfg.Embeddings.Endpoint = v
		// The env var names the Ollama host, so it redirects an Ollama
		// summarizer even when the config file pins an endpoint.
		if cfg.Summarization.Provider == "ollama" || cfg.Summarization.Endpoint == "" {
			cfg.Summarization.Endpoint = v
		}
	}
}
