package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/workspace"
)

func TestEvalHTTPFlags(t *testing.T) {
	cmd := newEvalHTTPCmd()
	if !cmd.Hidden {
		t.Error("eval-http must be hidden")
	}
	for name, want := range map[string]string{
		"deciders": "rules", "qwen-model": "qwen3-coder:30b", "autotrust-model": "autotrust-jev:9b",
		"timeout": (120 * time.Second).String(), "json": "false", "cases": "", "oracle": "false", "reextract": "false",
	} {
		f := cmd.Flags().Lookup(name)
		if f == nil {
			t.Errorf("missing flag --%s", name)
			continue
		}
		if f.DefValue != want {
			t.Errorf("--%s default %q, want %q", name, f.DefValue, want)
		}
	}
	for _, name := range []string{"qwen-endpoint", "autotrust-endpoint"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("missing flag --%s", name)
		}
	}

	run := func(args ...string) error {
		c := newEvalHTTPCmd()
		c.SetArgs(args)
		c.SetOut(&bytes.Buffer{})
		c.SetErr(&bytes.Buffer{})
		return c.Execute()
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), "cases") {
		t.Errorf("no --cases: err %v, want a required-flag error naming cases", err)
	}
	err := run("--cases", "x.yaml", "--deciders", "rules,gpt")
	if err == nil || !strings.Contains(err.Error(), `"gpt"`) || !strings.Contains(err.Error(), "rules, qwen, autotrust") {
		t.Errorf("unknown decider: err %v, want one naming gpt and listing valid names", err)
	}
}

// --oracle belongs to the run command only (spec 008 FR-001).
func TestOracleFlagNotOnCandidates(t *testing.T) {
	c := newEvalHTTPCmd()
	c.SetArgs([]string{"candidates", "--out", "x", "--oracle"})
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&bytes.Buffer{})
	err := c.Execute()
	if err == nil || !strings.Contains(err.Error(), "unknown flag: --oracle") {
		t.Errorf("err %v, want an unknown-flag error for --oracle", err)
	}
}

func TestRefuseInsideMember(t *testing.T) {
	root := t.TempDir()
	ms := []workspace.Member{{Slug: "orders", Path: root}}
	err := refuseInsideMember(root+"/new/cases.yaml", ms)
	if err == nil || !strings.Contains(err.Error(), "orders") {
		t.Errorf("a path under a member root must be refused naming the slug, got %v", err)
	}
	if err := refuseInsideMember(t.TempDir()+"/cases.yaml", ms); err != nil {
		t.Errorf("a path outside every member: %v", err)
	}
}

func TestUnavailableLines(t *testing.T) {
	var b bytes.Buffer
	report := reportUnavailable(&b)
	report("autotrust", fmt.Errorf("autotrust: %w: POST http://h/v1/systemone answered 404 page not found", httpeval.ErrUnavailable))
	report("qwen", httpeval.ErrUnavailable)
	want := "autotrust: unavailable: POST http://h/v1/systemone answered 404 page not found\nqwen: unavailable\n"
	if got := b.String(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestErrorSummaryLines(t *testing.T) {
	var b bytes.Buffer
	summary := reportErrors(&b)
	summary("qwen", []httpeval.ReasonCount{{Reason: "status 500", N: 2}, {Reason: "no answer within the time limit", N: 1}})
	summary("autotrust", []httpeval.ReasonCount{{Reason: "choice is not a listed option", N: 1}})
	want := "qwen: 3 decision errors: status 500 (2), no answer within the time limit (1)\n" +
		"autotrust: 1 decision error: choice is not a listed option (1)\n"
	if got := b.String(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestBuildDecidersNoRedirects: the model deciders' clients do not follow a
// redirect, so a prompt is never re-POSTed elsewhere (FR-016).
func TestBuildDecidersNoRedirects(t *testing.T) {
	_, extra, err := buildDeciders([]string{"qwen", "autotrust"}, modelFlags{qwenEndpoint: "http://a", autotrustEndpoint: "http://b"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, "http://a/api/chat", nil)
	for _, c := range []*http.Client{extra[0].(*httpeval.Qwen).HTTP, extra[1].(*httpeval.Autotrust).HTTP} {
		if c == nil || c.CheckRedirect == nil || !errors.Is(c.CheckRedirect(req, []*http.Request{req}), http.ErrUseLastResponse) {
			t.Errorf("client %+v follows redirects", c)
		}
	}
}

func TestBuildDeciders(t *testing.T) {
	loads := 0
	def := func() (string, error) { loads++; return "http://embeddings:11434", nil }
	f := modelFlags{qwenModel: "q:1", autotrustModel: "a:1", timeout: 7 * time.Second}

	useRules, extra, err := buildDeciders([]string{"rules"}, f, def)
	if err != nil || !useRules || len(extra) != 0 || loads != 0 {
		t.Errorf("rules only: rules %v extra %d err %v loads %d, want rules, no model decider, no config load", useRules, len(extra), err, loads)
	}

	useRules, extra, err = buildDeciders([]string{"rules", "qwen", "autotrust"}, f, def)
	if err != nil || !useRules || len(extra) != 2 {
		t.Fatalf("all: rules %v extra %d err %v", useRules, len(extra), err)
	}
	q, ok1 := extra[0].(*httpeval.Qwen)
	a, ok2 := extra[1].(*httpeval.Autotrust)
	if !ok1 || !ok2 {
		t.Fatalf("extra = %T, %T, want *Qwen, *Autotrust", extra[0], extra[1])
	}
	if q.Endpoint != "http://embeddings:11434" || q.Model != "q:1" || q.Timeout != 7*time.Second || q.HTTP == nil {
		t.Errorf("qwen %+v, want the embeddings endpoint, q:1, 7s and a client", q)
	}
	if a.Endpoint != "http://embeddings:11434" || a.Model != "a:1" || a.Timeout != 7*time.Second || a.HTTP == nil {
		t.Errorf("autotrust %+v, want the embeddings endpoint, a:1, 7s and a client", a)
	}

	f.qwenEndpoint, f.autotrustEndpoint = "http://gpu:11435", "http://mac:11434"
	loads = 0
	_, extra, err = buildDeciders([]string{"qwen", "autotrust"}, f, def)
	if err != nil || loads != 0 {
		t.Fatalf("explicit endpoints: err %v loads %d, want no config load", err, loads)
	}
	if e := extra[0].(*httpeval.Qwen).Endpoint; e != "http://gpu:11435" {
		t.Errorf("qwen endpoint %q", e)
	}
	if e := extra[1].(*httpeval.Autotrust).Endpoint; e != "http://mac:11434" {
		t.Errorf("autotrust endpoint %q", e)
	}

	_, _, err = buildDeciders([]string{"qwen"}, modelFlags{}, func() (string, error) { return "", errors.New("bad config") })
	if err == nil || !strings.Contains(err.Error(), "bad config") {
		t.Errorf("config load error: %v, want it returned", err)
	}
}

// An --out path (eval-http candidates) does not exist yet; writing it follows
// a dangling symlink, so the refusal must follow one too.
func TestRefuseInsideMemberOutPath(t *testing.T) {
	member := t.TempDir()
	ms := []workspace.Member{{Slug: "orders", Path: member}}
	outside := t.TempDir()

	dirLink := filepath.Join(outside, "dirlink")
	if err := os.Symlink(member, dirLink); err != nil {
		t.Fatal(err)
	}
	fileLink := filepath.Join(outside, "candidates.yaml")
	if err := os.Symlink(filepath.Join(member, "new", "candidates.yaml"), fileLink); err != nil {
		t.Fatal(err)
	}
	relLink := filepath.Join(outside, "rel.yaml")
	rel, err := filepath.Rel(outside, filepath.Join(member, "c.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, relLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(member, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	subLink := filepath.Join(outside, "sublink")
	if err := os.Symlink(filepath.Join(member, "sub"), subLink); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(dirLink, "sub", "candidates.yaml"), // missing file under a linked dir
		subLink + "/../candidates.yaml",                  // ".." climbs from the link target, not lexically
		fileLink,                                         // dangling link whose target is inside the member
		relLink,                                          // dangling relative link
	} {
		if err := refuseInsideMember(p, ms); err == nil || !strings.Contains(err.Error(), "orders") {
			t.Errorf("%s: want a refusal naming orders, got %v", p, err)
		}
	}

	loop := filepath.Join(outside, "loop.yaml")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	if err := refuseInsideMember(loop, ms); err == nil {
		t.Error("a symlink loop must be an error, not accepted")
	}
	if err := refuseInsideMember(filepath.Join(outside, "fresh", "candidates.yaml"), ms); err != nil {
		t.Errorf("a fresh path outside every member: %v", err)
	}
}

// On a case-insensitive file system (macOS default) a differently cased path
// names the same directory; the refusal compares by identity, not by text.
func TestRefuseInsideMemberCaseInsensitive(t *testing.T) {
	base := t.TempDir()
	member := filepath.Join(base, "Orders")
	if err := os.Mkdir(member, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "ORDERS")); err != nil {
		t.Skip("temp file system is case-sensitive")
	}
	ms := []workspace.Member{{Slug: "orders", Path: member}}
	for _, p := range []string{
		filepath.Join(base, "orders", "cases.yaml"),
		filepath.Join(base, "ORDERS", "x", "cases.yaml"),
		filepath.Join(base, "oRdErS"),
	} {
		if err := refuseInsideMember(p, ms); err == nil || !strings.Contains(err.Error(), "orders") {
			t.Errorf("%s: want a refusal naming orders, got %v", p, err)
		}
	}
	if err := refuseInsideMember(filepath.Join(base, "Ordersx", "cases.yaml"), ms); err != nil {
		t.Errorf("a sibling directory: %v", err)
	}
}

// A member whose checkout is missing still refuses paths under its declared
// root: the root resolves like any other path.
func TestRefuseInsideMissingMember(t *testing.T) {
	base := t.TempDir()
	ms := []workspace.Member{{Slug: "gone", Path: filepath.Join(base, "gone")}}
	if err := refuseInsideMember(filepath.Join(base, "gone", "c.yaml"), ms); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Errorf("want a refusal naming gone, got %v", err)
	}
}

// A member root that cannot be resolved (a symlink loop, no permission) is an
// error naming the member, never skipped.
func TestRefuseInsideMemberUnresolvableRoot(t *testing.T) {
	base := t.TempDir()
	loop := filepath.Join(base, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	ms := []workspace.Member{{Slug: "orders", Path: loop}}
	err := refuseInsideMember(filepath.Join(t.TempDir(), "cases.yaml"), ms)
	if err == nil || !strings.Contains(err.Error(), "resolve member orders") {
		t.Errorf("want an error naming the unresolvable member, got %v", err)
	}
}

// failingFile is a real created file whose Write or Close fails, standing in
// for a full disk or a failed flush.
type failingFile struct {
	f                    *os.File
	failWrite, failClose bool
}

func (w failingFile) Write(p []byte) (int, error) {
	if w.failWrite {
		_, _ = w.f.Write(p[:len(p)/2]) // a partial write reaches the disk
		return len(p) / 2, errors.New("disk full")
	}
	return w.f.Write(p)
}

func (w failingFile) Close() error {
	err := w.f.Close()
	if w.failClose {
		return errors.New("flush failed")
	}
	return err
}

// A write or close that fails must not leave a partial candidates file: the
// existing-file refusal would then block the next run.
func TestWriteNewRemovesPartialFile(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		failWrite, failClose bool
		want                 string
	}{
		{"write", true, false, "disk full"},
		{"close", false, true, "flush failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "candidates.yaml")
			create := func(p string) (io.WriteCloser, error) {
				f, err := createPrivate(p)
				if err != nil {
					return nil, err
				}
				return failingFile{f: f.(*os.File), failWrite: tc.failWrite, failClose: tc.failClose}, nil
			}
			err := writeNew(out, []byte("version: 1\ncallers: []\n"), create)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want one naming %q", err, tc.want)
			}
			if _, err := os.Lstat(out); !os.IsNotExist(err) {
				t.Errorf("partial file left at --out (lstat err %v)", err)
			}
			if err := refuseExisting(out); err != nil {
				t.Errorf("the next run is blocked: %v", err)
			}
		})
	}

	out := filepath.Join(t.TempDir(), "candidates.yaml")
	if err := writeNew(out, []byte("x\n"), createPrivate); err != nil {
		t.Fatalf("write: %v", err)
	}
	fi, err := os.Stat(out)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stat %v, mode %v, want 0600", err, fi.Mode().Perm())
	}
	if err := writeNew(out, []byte("y\n"), createPrivate); err == nil {
		t.Error("an existing file must not be overwritten")
	}
	if b, _ := os.ReadFile(out); string(b) != "x\n" {
		t.Errorf("existing file changed to %q", b)
	}
}

// --out's directory is checked before the corpus loads, with a clear error.
func TestRequireOutDir(t *testing.T) {
	dir := t.TempDir()
	if err := requireOutDir(filepath.Join(dir, "candidates.yaml")); err != nil {
		t.Errorf("existing directory: %v", err)
	}
	err := requireOutDir(filepath.Join(dir, "missing", "candidates.yaml"))
	if err == nil || !strings.Contains(err.Error(), "does not exist") || !strings.Contains(err.Error(), "missing") {
		t.Errorf("missing directory: %v, want an error naming it and saying it does not exist", err)
	}
	file := filepath.Join(dir, "plain")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err = requireOutDir(filepath.Join(file, "candidates.yaml"))
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("file as directory: %v, want a not-a-directory error", err)
	}
}

// TestCandidatesOutDirCheckedBeforeOpen: a mistyped --out directory fails
// before the workspace is opened and the corpus loads (the registry's database
// is unreachable, so reaching it would fail differently).
func TestCandidatesOutDirCheckedBeforeOpen(t *testing.T) {
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "a"))
	reg := writeRegistry(t, dir, "database_url: postgres://u@127.0.0.1:1/db\nworkspaces:\n  - slug: w\n    repos:\n      - slug: a\n        path: a\n")
	out := filepath.Join(t.TempDir(), "no-such-dir", "c.yaml")
	err := executeRoot(t, "--registry", reg, "--workspace", "w", "eval-http", "candidates", "--out", out)
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v, want the --out directory refusal", err)
	}
}

func TestCapLine(t *testing.T) {
	var b bytes.Buffer
	reportCap(&b)("autotrust", httpeval.CapStats{Asked: 40, Capped: 40, Candidates: 15, Limit: 16})
	want := "autotrust: shortlist capped at 15 candidates for 40 of 40 questions (model limit 16 options)\n"
	if got := b.String(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestFitLine(t *testing.T) {
	var b bytes.Buffer
	report := reportFit(&b)
	report("autotrust", httpeval.DeciderSettings{InputTokens: 8192, InputBytes: 20480, Asked: 40, Fitted: 12, Refitted: 2, TooLarge: 1})
	want := "autotrust: fitted 12 of 40 questions to the input limit (8192 tokens, 20480 bytes); refitted 2; too large 1\n"
	if got := b.String(); got != want {
		t.Errorf("with bytes: got %q, want %q", got, want)
	}
	b.Reset()
	report("qwen", httpeval.DeciderSettings{InputTokens: 31744, Asked: 5, Fitted: 5})
	want = "qwen: fitted 5 of 5 questions to the input limit (31744 tokens); refitted 0; too large 0\n"
	if got := b.String(); got != want {
		t.Errorf("without bytes: got %q, want %q", got, want)
	}
	b.Reset()
	report("qwen", httpeval.DeciderSettings{InputTokens: 31744, Asked: 5, Capped: 3})
	if b.Len() != 0 {
		t.Errorf("all fit counts zero: got %q, want no line", b.String())
	}
}

func TestInputFlagsReachDeciders(t *testing.T) {
	def := func() (string, error) { return "http://e:1", nil }
	_, extra, err := buildDeciders([]string{"qwen", "autotrust"}, modelFlags{qwenNumCtx: 16384, autotrustInputLimit: 4000}, def)
	if err != nil {
		t.Fatal(err)
	}
	if n := extra[0].(*httpeval.Qwen).NumCtx; n != 16384 {
		t.Errorf("qwen NumCtx %d, want 16384", n)
	}
	if n := extra[1].(*httpeval.Autotrust).InputTokens; n != 4000 {
		t.Errorf("autotrust InputTokens %d, want 4000", n)
	}
	if v := newEvalHTTPCmd().Flags().Lookup("qwen-num-ctx").DefValue; v != "32768" {
		t.Errorf("--qwen-num-ctx default %q, want 32768", v)
	}
	if v := newEvalHTTPCmd().Flags().Lookup("autotrust-input-limit").DefValue; v != "0" {
		t.Errorf("--autotrust-input-limit default %q, want 0", v)
	}
}

// The smallest valid values pass the flag check: a later error (the cases file
// does not exist) must not be about the flag.
func TestInputFlagValidationAcceptsBoundary(t *testing.T) {
	for _, tc := range []struct{ flag, val string }{
		{"--qwen-num-ctx", "1025"}, {"--autotrust-input-limit", "1"},
	} {
		c := newEvalHTTPCmd()
		c.SetArgs([]string{"--cases", "x.yaml", tc.flag, tc.val})
		c.SetOut(&bytes.Buffer{})
		c.SetErr(&bytes.Buffer{})
		if err := c.Execute(); err != nil && strings.Contains(err.Error(), tc.flag) {
			t.Errorf("%s %s: rejected: %v", tc.flag, tc.val, err)
		}
	}
}

func TestInputFlagValidation(t *testing.T) {
	for _, tc := range []struct{ flag, val string }{
		{"--autotrust-input-limit", "0"}, {"--autotrust-input-limit", "-5"},
		{"--qwen-num-ctx", "1024"}, {"--qwen-num-ctx", "512"}, {"--qwen-num-ctx", "0"},
	} {
		c := newEvalHTTPCmd()
		c.SetArgs([]string{"--cases", "x.yaml", tc.flag, tc.val})
		c.SetOut(&bytes.Buffer{})
		c.SetErr(&bytes.Buffer{})
		err := c.Execute()
		if err == nil || !strings.Contains(err.Error(), tc.flag) {
			t.Errorf("%s %s: err %v, want one naming the flag", tc.flag, tc.val, err)
		}
	}
}

// --shortlist-size belongs to candidates only, defaults to the answer's 20 and
// refuses a negative size before any work (spec 010 R7).
func TestShortlistSizeFlag(t *testing.T) {
	cand := newEvalHTTPCandidatesCmd()
	f := cand.Flags().Lookup("shortlist-size")
	if f == nil || f.DefValue != "20" || !f.Hidden {
		t.Fatalf("--shortlist-size on candidates: %+v, want a hidden flag defaulting to 20", f)
	}
	if newEvalHTTPCmd().Flags().Lookup("shortlist-size") != nil {
		t.Error("--shortlist-size belongs to candidates, not to eval-http")
	}
	c := newEvalHTTPCmd()
	c.SetArgs([]string{"candidates", "--out", "x", "--shortlist-size", "-1"})
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&bytes.Buffer{})
	if err := c.Execute(); err == nil || !strings.Contains(err.Error(), "--shortlist-size") {
		t.Errorf("err %v, want a refusal naming --shortlist-size", err)
	}
}

// TestPlacementFromConfig: eval-http places calls with the link step's own
// host map and external-host rule.
func TestPlacementFromConfig(t *testing.T) {
	pl := placementFor([]config.HTTPMemberHosts{{Member: "api", Hosts: []string{"api.internal"}, ConfigKeys: []string{"Services.Api"}}})
	if mem, ok := pl.Place(httpeval.Resolution{BaseHost: "api.internal"}); !ok || mem != "api" {
		t.Errorf("Place = %q, %v, want api", mem, ok)
	}
	if !pl.Hosts["api.internal"] {
		t.Errorf("hosts %v, want the declared host", pl.Hosts)
	}
	cl := httpeval.Caller{Res: &httpeval.Resolution{Full: "http://other.example/x", Host: "other.example"}}
	if got := pl.External(cl, map[string]bool{}); got != "other.example" {
		t.Errorf("External = %q, want other.example", got)
	}
	if pl := placementFor(nil); pl.Place == nil || len(pl.Hosts) != 0 {
		t.Errorf("no map: %+v, want a Place that places nothing", pl)
	}
}
