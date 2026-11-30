package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

// executeRoot runs the real root command with args and returns the error.
func executeRoot(t *testing.T, args ...string) error {
	t.Helper()
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	return root.Execute()
}

// TestRemovedFlagsAreUnknown pins the breaking change in contracts/cli.md:
// --config, --project and --projects are gone, and passing one is a cobra
// "unknown flag" error raised before any I/O.
func TestRemovedFlagsAreUnknown(t *testing.T) {
	commands := [][]string{
		{"status"},
		{"migrate"},
		{"index-all"},
		{"bootstrap"},
		{"census"},
		{"report"},
		{"export", "graph"},
		{"inspect-symbol", "Foo"},
		{"inspect-package", "pkg"},
		{"unlock", "--force"},
		{"knowledge", "list"},
		{"knowledge", "show", "1"},
		{"workspace", "list"},
	}
	for _, flag := range []string{"--config", "--project", "--projects"} {
		for _, c := range commands {
			args := append(append([]string{}, c...), flag, "x")
			err := executeRoot(t, args...)
			if err == nil || !strings.Contains(err.Error(), "unknown flag: "+flag) {
				t.Errorf("%v: got %v, want unknown flag %s", args, err, flag)
			}
		}
	}
}

func TestProjectsCommandRemoved(t *testing.T) {
	err := executeRoot(t, "projects", "list")
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("got %v, want unknown command", err)
	}
}

func TestRootPersistentFlags(t *testing.T) {
	root := newRootCmd()
	for _, f := range []string{"registry", "workspace", "repo", "db"} {
		if root.PersistentFlags().Lookup(f) == nil {
			t.Errorf("missing root flag --%s", f)
		}
	}
	n := 0
	root.PersistentFlags().VisitAll(func(_ *pflag.Flag) { n++ })
	if n != 4 {
		t.Errorf("root has %d persistent flags, want exactly 4", n)
	}
}
