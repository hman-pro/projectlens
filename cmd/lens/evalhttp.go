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
// repository: the cases and candidates files hold private paths and must not
// land in a repo. Every path flag (--cases, and --out of eval-http candidates)
// goes through it twice: against the registry members before the path is read
// or written, and against the catalog member paths once workspace.Open ran.
//
// Paths are compared by identity as well as by text: on a case-insensitive
// file system (macOS default) `…/orders` names the member root `…/Orders`, so
// each existing ancestor of the resolved path is matched with os.SameFile
// against every member root. A member root that does not exist yet is
// resolved like any other path and still refuses by text; one that cannot be
// resolved at all (a symlink loop, no permission) is an error, never skipped.
func refuseInsideMember(path string, members []workspace.Member) error {
	p, err := resolveAllowMissing(path)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", path, err)
	}
	refuse := func(m workspace.Member) error {
		return fmt.Errorf("%s is inside member repository %s (%s); keep it outside every repository", path, m.Slug, m.Path)
	}
	type memberRoot struct {
		m  workspace.Member
		fi os.FileInfo // nil when the root does not exist
	}
	roots := make([]memberRoot, 0, len(members))
	for _, m := range members {
		root, err := resolveAllowMissing(m.Path)
		if err != nil {
			return fmt.Errorf("resolve member %s: %w", m.Slug, err)
		}
		rel, err := filepath.Rel(root, p)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return refuse(m)
		}
		fi, _ := os.Stat(root)
		roots = append(roots, memberRoot{m: m, fi: fi})
	}
	for a := p; ; a = filepath.Dir(a) {
		if fi, err := os.Stat(a); err == nil {
			for _, r := range roots {
				if r.fi != nil && os.SameFile(fi, r.fi) {
					return refuse(r.m)
				}
			}
		}
		if filepath.Dir(a) == a {
			return nil
		}
	}
}

// maxLinkHops bounds symlink expansion, as the OS does (ELOOP).
const maxLinkHops = 40

// resolveAllowMissing returns path made absolute with every symlink resolved
// the way the OS resolves it on open or create: ".." after a symlink climbs
// from the link's target, not lexically, and a dangling symlink resolves to the
// target that writing it would create. Missing components are kept as they
// are, so a not-yet-written output path (--out) resolves too.
func resolveAllowMissing(path string) (string, error) {
	sep := string(filepath.Separator)
	if !filepath.IsAbs(path) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		path = wd + sep + path // no filepath.Join: it would clean ".." lexically
	}
	todo := strings.Split(path, sep)
	resolved, hops := sep, 0
	for len(todo) > 0 {
		c := todo[0]
		todo = todo[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved) // resolved holds no symlink
			continue
		}
		next := filepath.Join(resolved, c)
		fi, err := os.Lstat(next)
		switch {
		case os.IsNotExist(err):
			resolved = next
		case err != nil:
			return "", err
		case fi.Mode()&os.ModeSymlink != 0:
			if hops++; hops > maxLinkHops {
				return "", fmt.Errorf("too many levels of symbolic links in %s", path)
			}
			target, err := os.Readlink(next)
			if err != nil {
				return "", err
			}
			if filepath.IsAbs(target) {
				resolved = sep
			}
			todo = append(strings.Split(target, sep), todo...)
		default:
			resolved = next
		}
	}
	return resolved, nil
}

// reportUnavailable says on stderr which named deciders cannot run, so an
// available:false entry in the report is never silent.
func reportUnavailable(w io.Writer, names []string) {
	for _, n := range names {
		fmt.Fprintf(w, "%s: not available in this build\n", n)
	}
}
