package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/hman-pro/projectlens/internal/httplink"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// linkStepAnnotation marks a command whose RunE addLinkStep wrapped.
const linkStepAnnotation = "projectlens/link-step"

// runLinkStep runs the workspace link step (research R9): the workspace
// config is validated, the active members are the inputs (one not ready to
// read is listed without facts; a workspace with none ready still writes an
// empty link set), and httplink.Run does the rest.
func runLinkStep(ctx context.Context, sc *scope, trigger string) (httplink.Summary, error) {
	cfg, err := sc.Workspace.LoadConfig()
	if err != nil {
		return httplink.Summary{}, err
	}
	if err := cfg.HTTPLinks.Validate(); err != nil {
		return httplink.Summary{}, err
	}
	rt, err := workspace.Open(ctx, sc.Registry, sc.Workspace)
	if err != nil {
		return httplink.Summary{}, err
	}
	defer rt.Close()

	d := cfg.HTTPLinks.Decider
	return httplink.Run(ctx, httplink.Input{
		Workspace: rt.Workspace.Slug,
		Trigger:   trigger,
		Members:   linkMembers(rt),
		Catalog:   rt.Catalog,
		HostMap:   httplink.NewHostMap(cfg.HTTPLinks.Members),
		Decider: httplink.DeciderSettings{
			On: d.On(), Endpoint: d.Endpoint, Model: d.Model,
			Timeout: time.Duration(d.TimeoutSeconds) * time.Second,
		},
	})
}

// linkMembers are the link step's inputs in slug order: every active
// member. One that is not ready to read goes in without a pool, so the step
// lists it as without facts instead of reading its silence as no callers
// (FR-016a); only a member the registry marks missing is left out.
func linkMembers(rt *workspace.Runtime) []httplink.Member {
	var members []httplink.Member
	for _, slug := range rt.Order {
		m := rt.Members[slug]
		if m.Status != "active" {
			continue
		}
		var db *storage.DB
		if m.NotReady == "" {
			db = m.DB
		}
		members = append(members, httplink.Member{Slug: slug, DB: db})
	}
	return members
}

// newIndexLinksCmd is `lens index-links`: the link step alone
// (contracts/cli.md).
func newIndexLinksCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "index-links",
		Short: "Link HTTP calls to endpoints across the workspace (cross-service links)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			if flagString(cmd, "repo") != "" {
				return errors.New("index-links is workspace-wide; drop --repo")
			}
			sc, err := loadScope(cmd)
			if err != nil {
				return err
			}
			sum, err := runLinkStep(ctx, sc, "index-links")
			if err != nil {
				return fmt.Errorf("index-links: %w", err)
			}
			return writeLinkSummary(cmd.OutOrStdout(), sum, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the summary as JSON")
	return cmd
}

func writeLinkSummary(w io.Writer, sum httplink.Summary, asJSON bool) error {
	if !asJSON {
		return sum.WriteText(w)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(sum); err != nil {
		return fmt.Errorf("index-links: write json: %w", err)
	}
	return nil
}

// linkDeps are the seams of the after-index hook: validate checks the config
// before the index runs, step runs the link step.
type linkDeps struct {
	validate func(cmd *cobra.Command) error
	step     func(ctx context.Context, cmd *cobra.Command, trigger string) (httplink.Summary, error)
}

func realLinkDeps() linkDeps {
	return linkDeps{
		validate: func(cmd *cobra.Command) error {
			sc, err := loadScope(cmd)
			if err != nil {
				return err // the command would report the same error
			}
			cfg, err := sc.Workspace.LoadConfig()
			if err != nil {
				return err
			}
			return cfg.HTTPLinks.Validate()
		},
		step: func(ctx context.Context, cmd *cobra.Command, trigger string) (httplink.Summary, error) {
			sc, err := loadScope(cmd)
			if err != nil {
				return httplink.Summary{}, err
			}
			return runLinkStep(ctx, sc, trigger)
		},
	}
}

// addLinkStep makes cmd run the link step after its index body.
func addLinkStep(cmd *cobra.Command, trigger string) {
	cmd.RunE = withLinkStepUsing(realLinkDeps(), trigger, cmd.RunE)
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[linkStepAnnotation] = trigger
}

func linkWrapped(cmd *cobra.Command) bool {
	_, ok := cmd.Annotations[linkStepAnnotation]
	return ok
}

// withLinkStepUsing wraps run: the config is validated first (a bad
// http_links block fails before indexing); after run, unless this is a
// reindex --dry-run, the link step runs when run succeeded or failed with
// member failures (an exit-1 *exitError) and the command was not cancelled.
// The step reports on stderr and never changes the returned error.
func withLinkStepUsing(d linkDeps, trigger string, run func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if err := d.validate(cmd); err != nil {
			return err
		}
		runErr := run(cmd, args)
		if dry, _ := cmd.Flags().GetBool("dry-run"); dry {
			return runErr
		}
		var ee *exitError
		if runErr != nil && !(errors.As(runErr, &ee) && ee.code == 1) {
			return runErr
		}
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		if ctx.Err() != nil {
			return runErr
		}
		sum, err := d.step(ctx, cmd, trigger)
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "http links: failed: %v\n", err)
			return runErr
		}
		c := sum.Counts
		fmt.Fprintf(cmd.ErrOrStderr(), "http links: matched %d, model_linked %d, possible %d, unresolved %d, external %d (model %s)\n",
			c.Matched, c.ModelLinked, c.Possible, c.Unresolved, c.External, sum.ModelText())
		return runErr
	}
}
