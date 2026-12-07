package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
		"timeout": (120 * time.Second).String(), "json": "false", "cases": "",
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
