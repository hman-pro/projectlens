package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// newEvalHTTPCmd is the hidden, experimental `lens eval-http` (spec 006,
// contracts/cli-eval-http.md). It reads the index and the member checkouts and
// writes nothing to either.
func newEvalHTTPCmd() *cobra.Command {
	var (
		cases, deciders                 string
		qwenEndpoint, autotrustEndpoint string
		qwenModel, autotrustModel       string
		timeout                         time.Duration
		asJSON                          bool
	)
	cmd := &cobra.Command{
		Use:    "eval-http",
		Short:  "Score HTTP cross-service link deciders against labelled cases (experimental)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			names, err := httpeval.ParseDeciders(deciders)
			if err != nil {
				return err
			}
			sc, err := loadScope(cmd)
			if err != nil {
				return err
			}
			declared, err := sc.Workspace.Members()
			if err != nil {
				return fmt.Errorf("eval-http: members of %s: %w", sc.Workspace.Slug, err)
			}
			if err := refuseInsideMember(cases, declared); err != nil {
				return err
			}
			cf, err := httpeval.LoadCases(cases)
			if err != nil {
				return err
			}
			rt, err := workspace.Open(ctx, sc.Registry, sc.Workspace)
			if err != nil {
				return err
			}
			defer rt.Close()
			// A member dropped from the registry can still have a checkout the
			// catalog knows about; refuse those paths too.
			for _, slug := range rt.Order {
				m := rt.Members[slug]
				if err := refuseInsideMember(cases, []workspace.Member{{Slug: slug, Path: m.Path}}); err != nil {
					return err
				}
			}

			var members []httpeval.MemberSource
			for _, slug := range rt.Order {
				m := rt.Members[slug]
				if m.DB == nil || m.NotReady != "" {
					fmt.Fprintf(cmd.ErrOrStderr(), "member %s skipped: %s\n", slug, notReadyReason(m.NotReady))
					continue
				}
				members = append(members, httpeval.MemberSource{Slug: slug, Root: m.Path, DB: m.DB})
			}
			if len(members) == 0 {
				return fmt.Errorf("eval-http: no member of workspace %s is ready", rt.Workspace.Slug)
			}

			in := httpeval.RunInput{Workspace: rt.Workspace.Slug, Cases: cf, Timeout: timeout}
			for _, n := range names {
				if n == "rules" {
					in.UseRules = true
				} else {
					// qwen and autotrust are recognised but not wired yet: they
					// report as unavailable and no model request is made.
					in.Unavailable = append(in.Unavailable, n)
				}
			}
			reportUnavailable(cmd.ErrOrStderr(), in.Unavailable)
			rep, warnings, err := httpeval.Evaluate(ctx, members, in)
			if err != nil {
				return err
			}
			for _, w := range warnings {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
			}
			if asJSON {
				return rep.WriteJSON(cmd.OutOrStdout())
			}
			return rep.WriteText(cmd.OutOrStdout())
		},
	}
	f := cmd.Flags()
	f.StringVar(&cases, "cases", "", "labelled cases file (required; must be outside every member repository)")
	f.StringVar(&deciders, "deciders", "rules", "comma list of deciders: rules, qwen, autotrust")
	f.StringVar(&qwenEndpoint, "qwen-endpoint", "", "Ollama host for qwen (default: the embeddings endpoint)")
	f.StringVar(&qwenModel, "qwen-model", "qwen3-coder:30b", "model for the qwen decider")
	f.StringVar(&autotrustEndpoint, "autotrust-endpoint", "", "Ollama host for autotrust (default: the embeddings endpoint)")
	f.StringVar(&autotrustModel, "autotrust-model", "autotrust-jev:9b", "model for the autotrust decider")
	f.DurationVar(&timeout, "timeout", 120*time.Second, "time limit per decision")
	f.BoolVar(&asJSON, "json", false, "print the report as JSON")
	_ = cmd.MarkFlagRequired("cases")
	return cmd
}

func notReadyReason(s string) string {
	if s == "" {
		return "not opened"
	}
	return s
}

// refuseInsideMember rejects a path that resolves inside any member
// repository: the cases file holds private paths and must not land in a repo.
func refuseInsideMember(path string, members []workspace.Member) error {
	p, err := resolveAllowMissing(path)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", path, err)
	}
	for _, m := range members {
		root, err := filepath.EvalSymlinks(m.Path)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(root, p)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%s is inside member repository %s (%s); keep it outside every repository", path, m.Slug, m.Path)
		}
	}
	return nil
}

// resolveAllowMissing makes path absolute and resolves symlinks in its
// longest existing prefix, so a not-yet-written output path resolves too.
func resolveAllowMissing(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rest := ""
	for p := abs; ; p = filepath.Dir(p) {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest), nil
		} else if !os.IsNotExist(err) || filepath.Dir(p) == p {
			return "", err
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
}

// reportUnavailable says on stderr which named deciders cannot run, so an
// available:false entry in the report is never silent.
func reportUnavailable(w io.Writer, names []string) {
	for _, n := range names {
		fmt.Fprintf(w, "%s: not available in this build\n", n)
	}
}
