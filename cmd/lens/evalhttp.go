package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/httplink"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// newEvalHTTPCmd is the hidden, experimental `lens eval-http` (spec 006,
// contracts/cli-eval-http.md). It reads the index and the member checkouts and
// writes nothing to either.
func newEvalHTTPCmd() *cobra.Command {
	var (
		cases, deciders string
		mf              modelFlags
		asJSON, oracle  bool
		reextract       bool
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
			if err := validateInputFlags(cmd, mf); err != nil {
				return err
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
			if err := refuseCatalogMembers(cases, rt); err != nil {
				return err
			}
			members, err := readyMembers(cmd, rt)
			if err != nil {
				return err
			}
			if w, ok := httpeval.WorkspaceMismatch(cf, rt.Workspace.Slug); ok {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
			}

			// Model endpoints default to the embeddings endpoint of the
			// workspace config, after PROJECTLENS_OLLAMA_ENDPOINT (config.Load
			// applies the override); the config is read only when needed.
			embeddingsEndpoint := func() (string, error) {
				cfg, err := sc.Workspace.LoadConfig()
				if err != nil {
					return "", err
				}
				return cfg.Embeddings.Endpoint, nil
			}
			useRules, extra, err := buildDeciders(names, mf, embeddingsEndpoint)
			if err != nil {
				return err
			}
			// --timeout bounds each decision twice with the same value: the
			// model decider's own Timeout bounds its HTTP request (its error
			// names the limit), RunInput.Timeout bounds the whole Decide call.
			// Whichever deadline fires first, the answer is an error.
			// Coverage is measured with the workspace's own host map and the
			// link step's external-host rule, so it is the answer's measure.
			wcfg, err := sc.Workspace.LoadConfig()
			if err != nil {
				return err
			}
			if err := wcfg.HTTPLinks.Validate(); err != nil {
				return err
			}
			in := httpeval.RunInput{Workspace: rt.Workspace.Slug, Cases: cf, Timeout: mf.timeout, Oracle: oracle, Reextract: reextract,
				Placement: placementFor(wcfg.HTTPLinks.Members),
				UseRules:  useRules, Extra: extra, Unavailable: reportUnavailable(cmd.ErrOrStderr()),
				Errors: reportErrors(cmd.ErrOrStderr()), Capped: reportCap(cmd.ErrOrStderr()), Fitted: reportFit(cmd.ErrOrStderr()), Aliased: reportAliased(cmd.ErrOrStderr())}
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
	f.StringVar(&mf.qwenEndpoint, "qwen-endpoint", "", "Ollama host for qwen (default: the embeddings endpoint)")
	f.StringVar(&mf.qwenModel, "qwen-model", httpeval.DefaultQwenModel, "model for the qwen decider")
	f.StringVar(&mf.autotrustEndpoint, "autotrust-endpoint", "", "Ollama host for autotrust (default: the embeddings endpoint)")
	f.StringVar(&mf.autotrustModel, "autotrust-model", httpeval.DefaultAutotrustModel, "model for the autotrust decider")
	f.IntVar(&mf.qwenNumCtx, "qwen-num-ctx", httpeval.DefaultQwenNumCtx, "context size sent with every qwen request (must be above 1024, the reply reserve)")
	f.IntVar(&mf.autotrustInputLimit, "autotrust-input-limit", 0, "token limit autotrust fits each question to (default: the model table; must be > 0 when given)")
	f.DurationVar(&mf.timeout, "timeout", 120*time.Second, "time limit per decision")
	f.BoolVar(&oracle, "oracle", false, "oracle shortlist: put each case's expected endpoint among the first 15 candidates (measures deciders apart from retrieval)")
	f.BoolVar(&reextract, "reextract", false, "re-extract calls from the checkout text instead of scoring the stored facts (no value sets)")
	f.BoolVar(&asJSON, "json", false, "print the report as JSON")
	_ = cmd.MarkFlagRequired("cases")
	cmd.AddCommand(newEvalHTTPCandidatesCmd())
	return cmd
}

// placementFor is the eval-http placement of a workspace's declared host map
// (none when members is empty): the link step's HostMap.Place and ExternalHost.
func placementFor(members []config.HTTPMemberHosts) httpeval.Placement {
	hm := httplink.NewHostMap(members)
	return httpeval.Placement{Place: hm.Place, Hosts: hm.Hosts(), External: httplink.ExternalHost}
}

// refuseCatalogMembers refuses path when it is inside a member the catalog
// knows about. A member dropped from the registry can still have a checkout
// there, so this runs once workspace.Open ran, after the registry check.
func refuseCatalogMembers(path string, rt *workspace.Runtime) error {
	for _, slug := range rt.Order {
		m := rt.Members[slug]
		if err := refuseInsideMember(path, []workspace.Member{{Slug: slug, Path: m.Path}}); err != nil {
			return err
		}
	}
	return nil
}

// readyMembers are the opened members with a database, as corpus sources;
// the others are reported on stderr and skipped.
func readyMembers(cmd *cobra.Command, rt *workspace.Runtime) ([]httpeval.MemberSource, error) {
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
		return nil, fmt.Errorf("eval-http: no member of workspace %s is ready", rt.Workspace.Slug)
	}
	return members, nil
}

// newEvalHTTPCandidatesCmd is `lens eval-http candidates`: it writes a
// labelling file listing every caller with its shortlist and an empty expect,
// from the members' stored facts (--reextract: the checkout text). No decider
// runs and no model request is made. The file holds only text
// redacted upstream and the endpoints' display forms.
func newEvalHTTPCandidatesCmd() *cobra.Command {
	var (
		out       string
		sample    int
		seed      int64
		size      int
		reextract bool
	)
	cmd := &cobra.Command{
		Use:   "candidates",
		Short: "Write a labelling file: every caller with its shortlist (experimental)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			if sample < 0 {
				return fmt.Errorf("eval-http candidates: --sample must not be negative")
			}
			if size < 0 {
				return fmt.Errorf("eval-http candidates: --shortlist-size must not be negative")
			}
			if cmd.Flags().Changed("seed") && sample == 0 {
				return fmt.Errorf("eval-http candidates: --seed needs --sample")
			}
			sc, err := loadScope(cmd)
			if err != nil {
				return err
			}
			declared, err := sc.Workspace.Members()
			if err != nil {
				return fmt.Errorf("eval-http candidates: members of %s: %w", sc.Workspace.Slug, err)
			}
			// Every refusal comes before the file is created or truncated.
			if err := refuseInsideMember(out, declared); err != nil {
				return err
			}
			if err := requireOutDir(out); err != nil {
				return err
			}
			if err := refuseExisting(out); err != nil {
				return err
			}
			rt, err := workspace.Open(ctx, sc.Registry, sc.Workspace)
			if err != nil {
				return err
			}
			defer rt.Close()
			if err := refuseCatalogMembers(out, rt); err != nil {
				return err
			}
			members, err := readyMembers(cmd, rt)
			if err != nil {
				return err
			}
			callers, shortlists, warnings, err := httpeval.LoadShortlists(ctx, members, size, reextract)
			if err != nil {
				return err
			}
			for _, w := range warnings {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
			}
			var seedp *int64
			if sample > 0 {
				if !cmd.Flags().Changed("seed") {
					seed = time.Now().UnixNano()
				}
				seedp = &seed
				callers = httpeval.Sample(callers, sample, seed)
			}
			var buf bytes.Buffer
			if err := httpeval.WriteCandidates(&buf, rt.Workspace.Slug, callers, shortlists, seedp); err != nil {
				return err
			}
			if err := writeNew(out, buf.Bytes(), createPrivate); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "wrote %d callers to %s\n", len(callers), out)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&out, "out", "", "candidates file to write (required; must not exist; outside every member repository)")
	f.IntVar(&sample, "sample", 0, "list only N callers, drawn at random, spread across repositories (0 = all)")
	f.Int64Var(&seed, "seed", 0, "sampling seed (default: random, written into the file); needs --sample")
	f.BoolVar(&reextract, "reextract", false, "list shortlists from the checkout text instead of the stored facts (no value sets)")
	f.IntVar(&size, "shortlist-size", httpeval.ShortlistSize, "candidates listed per caller (0 = every endpoint; the depth curve of the benchmark)")
	_ = f.MarkHidden("shortlist-size")
	_ = cmd.MarkFlagRequired("out")
	return cmd
}

// refuseExisting refuses to overwrite: the candidates file may hold labels
// the maintainer already filled in. A dangling symlink counts as existing.
func refuseExisting(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("eval-http candidates: %s exists; remove it or choose another --out", path)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("eval-http candidates: check %s: %w", path, err)
	}
	return nil
}

// createPrivate creates path only if absent (O_EXCL), private to the user.
func createPrivate(path string) (io.WriteCloser, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

// writeNew writes data to the new file create makes at path. A failed write
// or close removes the partial file: left in place, the existing-file refusal
// would block the next run.
func writeNew(path string, data []byte, create func(string) (io.WriteCloser, error)) error {
	f, err := create(path)
	if err != nil {
		return fmt.Errorf("eval-http candidates: create %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return fmt.Errorf("eval-http candidates: write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("eval-http candidates: close %s: %w", path, err)
	}
	return nil
}

// requireOutDir checks that the directory --out is written into exists, so a
// mistyped path fails before the corpus loads rather than after.
func requireOutDir(path string) error {
	dir := filepath.Dir(path)
	fi, err := os.Stat(dir)
	switch {
	case os.IsNotExist(err):
		return fmt.Errorf("eval-http candidates: directory %s of --out does not exist", dir)
	case err != nil:
		return fmt.Errorf("eval-http candidates: check directory %s of --out: %w", dir, err)
	case !fi.IsDir():
		return fmt.Errorf("eval-http candidates: %s (directory of --out) is not a directory", dir)
	}
	return nil
}

// modelFlags are the model decider flags of eval-http.
type modelFlags struct {
	qwenEndpoint, qwenModel           string
	autotrustEndpoint, autotrustModel string
	timeout                           time.Duration
	qwenNumCtx, autotrustInputLimit   int
}

// validateInputFlags rejects an unusable --qwen-num-ctx or --autotrust-input-limit
// before any network or database work.
func validateInputFlags(cmd *cobra.Command, f modelFlags) error {
	if f.qwenNumCtx <= httpeval.QwenReplyReserve {
		return fmt.Errorf("eval-http: --qwen-num-ctx %d must be above the %d-token reply reserve", f.qwenNumCtx, httpeval.QwenReplyReserve)
	}
	if cmd.Flags().Changed("autotrust-input-limit") && f.autotrustInputLimit <= 0 {
		return fmt.Errorf("eval-http: --autotrust-input-limit %d must be greater than 0", f.autotrustInputLimit)
	}
	return nil
}

// buildDeciders turns the --deciders names into the rules switch and the
// model deciders. A model decider without its endpoint flag gets
// defaultEndpoint, which is called only then. No model decider is built, and
// so no model request made, unless it is named.
func buildDeciders(names []string, f modelFlags, defaultEndpoint func() (string, error)) (bool, []httpeval.Decider, error) {
	useRules := false
	var extra []httpeval.Decider
	endpoint := func(flag string) (string, error) {
		if flag != "" {
			return flag, nil
		}
		ep, err := defaultEndpoint()
		if err != nil {
			return "", fmt.Errorf("eval-http: model endpoint: %w", err)
		}
		return ep, nil
	}
	for _, n := range names {
		switch n {
		case "rules":
			useRules = true
		case "qwen":
			ep, err := endpoint(f.qwenEndpoint)
			if err != nil {
				return false, nil, err
			}
			extra = append(extra, &httpeval.Qwen{Endpoint: ep, Model: f.qwenModel, NumCtx: f.qwenNumCtx, HTTP: httpeval.NewModelClient(), Timeout: f.timeout})
		case "autotrust":
			ep, err := endpoint(f.autotrustEndpoint)
			if err != nil {
				return false, nil, err
			}
			extra = append(extra, &httpeval.Autotrust{Endpoint: ep, Model: f.autotrustModel, InputTokens: f.autotrustInputLimit, HTTP: httpeval.NewModelClient(), Timeout: f.timeout})
		}
	}
	return useRules, extra, nil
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

// reportUnavailable returns the RunInput.Unavailable callback: one stderr
// line per decider that turned out unavailable, with the reason, so an
// available:false entry in the report is never silent. The line starts with
// the decider name; a model decider's error already does.
func reportUnavailable(w io.Writer) func(name string, err error) {
	return func(name string, err error) {
		line := err.Error()
		if !strings.HasPrefix(line, name+": ") {
			line = name + ": " + line
		}
		fmt.Fprintln(w, line)
	}
}

// reportErrors returns the RunInput.Errors callback: one stderr line per
// decider with decision errors, each printable reason with its count, so the
// error count in the report is never unexplained. The reasons are fixed text
// (httpeval.ErrorReason), never prompt or reply text.
func reportErrors(w io.Writer) func(name string, reasons []httpeval.ReasonCount) {
	return func(name string, reasons []httpeval.ReasonCount) {
		total := 0
		parts := make([]string, 0, len(reasons))
		for _, r := range reasons {
			total += r.N
			parts = append(parts, fmt.Sprintf("%s (%d)", r.Reason, r.N))
		}
		noun := "decision errors"
		if total == 1 {
			noun = "decision error"
		}
		fmt.Fprintf(w, "%s: %d %s: %s\n", name, total, noun, strings.Join(parts, ", "))
	}
}

// reportCap returns the RunInput.Capped callback: one stderr line saying the
// model's option limit removed shortlist candidates. Fixed text and counts.
func reportCap(w io.Writer) func(name string, s httpeval.CapStats) {
	return func(name string, s httpeval.CapStats) {
		fmt.Fprintf(w, "%s: shortlist capped at %d candidates for %d of %d questions (model limit %d options)\n",
			name, s.Candidates, s.Capped, s.Asked, s.Limit)
	}
}

// reportFit returns the RunInput.Fitted callback: one stderr line per decider
// whose questions were fitted, refitted or too large for the input limit.
// Fixed text and counts; not part of the JSON contract.
func reportFit(w io.Writer) func(name string, s httpeval.DeciderSettings) {
	return func(name string, s httpeval.DeciderSettings) {
		if s.Fitted+s.Refitted+s.TooLarge == 0 {
			return
		}
		limit := fmt.Sprintf("%d tokens", s.InputTokens)
		if s.InputBytes > 0 {
			limit += fmt.Sprintf(", %d bytes", s.InputBytes)
		}
		fmt.Fprintf(w, "%s: fitted %d of %d questions to the input limit (%s); refitted %d; too large %d\n",
			name, s.Fitted, s.Asked, limit, s.Refitted, s.TooLarge)
	}
}

// reportAliased returns the RunInput.Aliased callback: one stderr line with
// the number of cases moved to their stored fold representative.
func reportAliased(w io.Writer) func(n int) {
	return func(n int) {
		fmt.Fprintf(w, "%d cases aliased to the stored endpoint of their fold group\n", n)
	}
}
