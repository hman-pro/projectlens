package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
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
	if err := refuseInsideMember(root+"/new/cases.yaml", []string{root}); err == nil {
		t.Error("a path under a member root must be refused")
	}
	if err := refuseInsideMember(t.TempDir()+"/cases.yaml", []string{root}); err != nil {
		t.Errorf("a path outside every member: %v", err)
	}
}
