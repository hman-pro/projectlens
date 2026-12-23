package indexer

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/log"

	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// TestLogResolveStats pins the operator line of spec 005 FR-013
// (contracts/diagnostics.md): one info line per language and project, the
// message "syntax resolution" and the counts as attributes in order.
func TestLogResolveStats(t *testing.T) {
	var buf bytes.Buffer
	prev := logger.L
	logger.L = log.NewWithOptions(&buf, log.Options{Level: log.InfoLevel})
	defer func() { logger.L = prev }()

	logResolveStats([]resolve.Stats{
		{Language: "csharp", Project: "src/App.csproj", Typed: 4, TypedOutside: 3, Kept: 2, Dispatch: 6, ByName: 1, NoEdge: 0},
		{Language: "python", Project: "app", Typed: 9, TypedOutside: 8, Kept: 7, Dispatch: 0, ByName: 6, NoEdge: 5},
	})

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	want := []string{
		"INFO syntax resolution language=csharp project=src/App.csproj typed=4 typed_outside=3 kept=2 dispatch=6 by_name=1 no_edge=0",
		"INFO syntax resolution language=python project=app typed=9 typed_outside=8 kept=7 dispatch=0 by_name=6 no_edge=5",
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d:\n%s", len(lines), len(want), buf.String())
	}
	for i, w := range want {
		if got := strings.Join(strings.Fields(lines[i]), " "); got != w {
			t.Errorf("line %d:\n got  %q\n want %q", i, got, w)
		}
	}
}
