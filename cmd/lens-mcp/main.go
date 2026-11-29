// Command lens-mcp serves every workspace in the registry over Streamable
// HTTP MCP: /{ws}/{repo}/mcp for each catalog member (that member is the
// session's home) and /{ws}/mcp with no home (contracts/mcp-tools.md).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/mcpserver"
	"github.com/hman-pro/projectlens/internal/providers/ollama"
	"github.com/hman-pro/projectlens/internal/workspace"
	_ "github.com/joho/godotenv/autoload"
)

// bakedCheckout is the projectlens checkout the binary was built from, so
// lens-mcp finds <checkout>/configs/workspaces.yaml from any directory. The
// Makefile sets it with -ldflags "-X main.bakedCheckout=<dir>"; it is empty
// for a plain go build.
var bakedCheckout string

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	registry := flag.String("registry", "", "path to workspaces.yaml (default: $PROJECTLENS_REGISTRY, then ./configs/workspaces.yaml, then the build checkout's)")
	flag.Parse()

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("working directory: %w", err)
	}
	reg, err := loadRegistry(*registry, os.Getenv, cwd)
	if err != nil {
		return err
	}
	if _, err := reg.ConnectionURL(); err != nil {
		return err
	}

	mux := http.NewServeMux()
	var runtimes []*workspace.Runtime
	defer func() {
		for _, rt := range runtimes {
			rt.Close()
		}
	}()
	for i := range reg.Workspaces {
		ws := &reg.Workspaces[i]
		rt, err := workspace.Open(ctx, reg, ws)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warn: workspace %q not ready: %v\n", ws.Slug, err)
			mux.Handle("/"+ws.Slug+"/", mcpserver.NotReadyHandler(ws.Slug, err))
			continue
		}
		runtimes = append(runtimes, rt)
		w := buildWorkspace(rt)
		for _, p := range w.Mount(mux) {
			log.Printf("mounted %s", p)
		}
		for _, slug := range rt.Order {
			if m := rt.Members[slug]; m.NotReady != "" {
				log.Printf("warn: %s/%s is %s; its calls are skipped", ws.Slug, slug, m.NotReady)
			}
		}
	}

	addr := fmt.Sprintf(":%d", portFromEnv())
	log.Printf("projectlens MCP server %s listening on %s (registry %s)", mcpserver.Version, addr, reg.Path)
	httpSrv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.ListenAndServe() }()
	select {
	case <-ctx.Done():
		log.Println("shutting down MCP server...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return httpSrv.Shutdown(shutdownCtx)
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// loadRegistry finds and loads the registry (explicit --registry, then
// $PROJECTLENS_REGISTRY, ./configs/workspaces.yaml, the build checkout's)
// and applies the database URL precedence of contracts/registry.md:
// $PROJECTLENS_DATABASE_URL, then the registry's database_url (lens-mcp has
// no --db).
func loadRegistry(explicit string, getenv func(string) string, cwd string) (*workspace.Registry, error) {
	path, err := workspace.FindRegistry(explicit, getenv, cwd, bakedCheckout)
	if err != nil {
		return nil, err
	}
	reg, err := workspace.LoadRegistry(path)
	if err != nil {
		return nil, err
	}
	reg.ApplyDatabaseURL("", getenv)
	return reg, nil
}

// buildWorkspace wires an opened workspace: one embedder for the workspace
// (FR-005 guarantees a single embedding model), memoized inside
// mcpserver.Workspace, and one summarizer prober.
func buildWorkspace(rt *workspace.Runtime) *mcpserver.Workspace {
	cfg := workspaceConfig(rt)
	embedder := ollama.NewClient(cfg.Embeddings.Endpoint, cfg.Embeddings.Model, cfg.Embeddings.Dimensions)
	return mcpserver.NewWorkspace(rt, embedder, newSummarizerProber(cfg))
}

// workspaceConfig returns the config the workspace's providers come from:
// the first member's loaded config, else the workspace's own config_path,
// else the defaults.
func workspaceConfig(rt *workspace.Runtime) *config.Config {
	for _, slug := range rt.Order {
		if m := rt.Members[slug]; m.Config != nil {
			return m.Config
		}
	}
	if cfg, err := workspace.LoadMemberConfig(rt.Workspace, workspace.Member{Slug: rt.Workspace.Slug}, ""); err == nil {
		return cfg
	}
	return config.NewWithDefaults()
}

// portFromEnv returns the MCP listen port, honoring PROJECTLENS_MCP_PORT when set.
func portFromEnv() int {
	port := 8484
	if v := os.Getenv("PROJECTLENS_MCP_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 {
			port = p
		}
	}
	return port
}

// summarizerProberFunc adapts the configured summarization provider to
// the mcpserver.SummarizerProber interface. configured is mandatory;
// ping is optional. When ping is nil and configured returns true the
// prober reports "configured" (credentials present, no probe run) —
// suitable for providers where probing costs tokens (e.g. Anthropic).
type summarizerProberFunc struct {
	name       string
	configured func() bool
	ping       func(ctx context.Context) error
}

func (f summarizerProberFunc) ProbeSummarizer(ctx context.Context) (string, string, error) {
	if !f.configured() {
		return f.name, "not_configured", nil
	}
	if f.ping == nil {
		// Credentials present but no probe available.
		return f.name, "configured", nil
	}
	if err := f.ping(ctx); err != nil {
		return f.name, "error", err
	}
	return f.name, "reachable", nil
}

// disabledSummarizerProber reports state "disabled" so the index_status
// handler can render `summarization: disabled` without dereferencing a
// nil summarizer.
type disabledSummarizerProber struct{}

func (disabledSummarizerProber) ProbeSummarizer(_ context.Context) (string, string, error) {
	return "", "disabled", nil
}

// newSummarizerProber returns an mcpserver.SummarizerProber backed by
// the provider named in cfg.Summarization.Provider. When summarization
// is disabled, the prober reports state "disabled". Returns nil only
// when summarization is enabled but the provider name is unknown.
func newSummarizerProber(cfg *config.Config) mcpserver.SummarizerProber {
	if !cfg.Summarization.Enabled {
		return disabledSummarizerProber{}
	}
	if cfg.Summarization.Provider != "ollama" {
		return nil
	}
	return summarizerProberFunc{
		name:       "ollama",
		configured: func() bool { return true },
	}
}
