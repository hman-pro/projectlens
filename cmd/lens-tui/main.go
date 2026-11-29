package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"
	_ "github.com/joho/godotenv/autoload"

	"github.com/hman-pro/projectlens/internal/tui/app"
	"github.com/hman-pro/projectlens/internal/tui/jobs"
	"github.com/hman-pro/projectlens/internal/tui/sections"
	cfgsec "github.com/hman-pro/projectlens/internal/tui/sections/config"
	"github.com/hman-pro/projectlens/internal/tui/sections/health"
	jobssec "github.com/hman-pro/projectlens/internal/tui/sections/jobs"
	"github.com/hman-pro/projectlens/internal/tui/sections/pipeline"
	"github.com/hman-pro/projectlens/internal/tui/sections/runs"
	"github.com/hman-pro/projectlens/internal/tui/sections/storage"
	"github.com/hman-pro/projectlens/internal/tui/store"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// bakedCheckout is the projectlens checkout the binary was built from (set by
// the Makefile with -X main.bakedCheckout); empty for any other build.
var bakedCheckout string

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get working directory: %w", err)
	}
	regPath, err := workspace.FindRegistry("", os.Getenv, cwd, bakedCheckout)
	if err != nil {
		return fmt.Errorf("%w\n(lens-tui needs a workspace registry: run from the checkout, or set PROJECTLENS_REGISTRY)", err)
	}
	reg, err := workspace.LoadRegistry(regPath)
	if err != nil {
		return fmt.Errorf("load registry: %w", err)
	}
	ws, err := reg.Workspace(os.Getenv("WORKSPACE"))
	if err != nil {
		return fmt.Errorf("select workspace (set WORKSPACE): %w", err)
	}
	found, err := ws.Members()
	if err != nil {
		return fmt.Errorf("list members of workspace %s: %w", ws.Slug, err)
	}
	member, err := pickMember(found, os.Getenv("REPO"), cwd)
	if err != nil {
		return fmt.Errorf("workspace %s: %w", ws.Slug, err)
	}
	dbURL, err := reg.ConnectionURL()
	if err != nil {
		return err
	}
	rt, err := workspace.OpenMember(ctx, reg, ws, member.Slug)
	if err != nil {
		return fmt.Errorf("open %s/%s: %w", ws.Slug, member.Slug, err)
	}
	defer rt.Close()
	mr, err := rt.Member(member.Slug)
	if err != nil {
		return err
	}
	if mr.DB == nil || mr.Config == nil {
		return fmt.Errorf("member %s/%s is not usable: %s", ws.Slug, member.Slug, mr.NotReady)
	}
	cfg := mr.Config

	s := store.NewPG(mr.DB.Pool, cfg, member.Path)

	secs := []sections.Section{
		health.New(ctx, s),
		pipeline.New(ctx, s),
		storage.New(ctx, s),
		runs.New(ctx, s),
		cfgsec.New(ctx, s),
		jobssec.New(ctx),
	}

	// Resolve lens binary for the runner. Empty path is fine —
	// the app shows a toast on action keys when the binary is missing.
	binPath, berr := jobs.ResolveBinary()
	if berr != nil {
		log.Printf("lens binary not resolvable: %v", berr)
	}
	target := jobs.RunnerTarget{
		BinaryPath:   binPath,
		DatabaseURL:  dbURL,
		RegistryPath: regPath,
		Workspace:    ws.Slug,
		Repo:         member.Slug,
	}
	runner := jobs.NewRunner(target, nil)
	registry := jobs.DefaultRegistry(cfg)

	m := app.New(ctx, secs).WithJobs(s, runner, registry, target)
	app.InitLogger()
	prog := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx))
	// Wire program Send into the runner now that prog exists. Order
	// is fine: no jobs message dispatched until prog.Run() executes.
	runner.SetSend(prog.Send)

	_, err = prog.Run()
	return err
}
