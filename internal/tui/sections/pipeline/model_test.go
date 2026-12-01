package pipeline_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/tui/sections"
	"github.com/hman-pro/projectlens/internal/tui/sections/pipeline"
	"github.com/hman-pro/projectlens/internal/tui/store"
)

func TestPipeline_RendersStages(t *testing.T) {
	f := store.NewFake()
	f.SetPipeline(store.PipelineSnapshot{Stages: []store.StageStat{
		{Name: "code", LastRunStartedAt: time.Now(), Status: "ok", Items: 4150, ItemsLabel: "files", Duration: 95 * time.Second},
		{Name: "embed", LastRunStartedAt: time.Now(), Status: "running", Items: 100, ItemsLabel: "chunks"},
		{Name: "history", LastRunStartedAt: time.Now(), Status: "completed", Items: 4, ItemsLabel: "commits"},
	}})
	m := pipeline.New(context.Background(), f)
	next, _ := m.Update(sections.SizeMsg{SectionID: "pipeline", W: 80, H: 40})
	msg := next.Refresh()()
	next, _ = next.Update(msg)
	v := next.View()
	for _, want := range []string{"Code", "Embed", "running", "files: 4150", "4150 files indexed", "chunks: 100", "commits: 4"} {
		if !strings.Contains(v, want) {
			t.Errorf("view missing %q\n%s", want, v)
		}
	}
	// A stage with items drops its zero-items hint.
	if strings.Contains(v, "no commits indexed yet") {
		t.Errorf("history with 4 commits still shows the zero hint\n%s", v)
	}
}

func TestPipeline_RendersAllStageCards(t *testing.T) {
	f := store.NewFake()
	m := pipeline.New(context.Background(), f)
	next, _ := m.Update(sections.SizeMsg{SectionID: "pipeline", W: 80, H: 40})
	msg := next.Refresh()()
	next, _ = next.Update(msg)
	v := next.View()
	for _, want := range []string{"Code", "Embed", "Summarize", "History", "Datastore", "Docs", "planned", "never run", "[D run]"} {
		if !strings.Contains(v, want) {
			t.Errorf("cards missing %q\n%s", want, v)
		}
	}
}

func TestPipeline_RendersFooterHints(t *testing.T) {
	f := store.NewFake()
	m := pipeline.New(context.Background(), f)
	next, _ := m.Update(sections.SizeMsg{SectionID: "pipeline", W: 80, H: 30})
	msg := next.Refresh()()
	next, _ = next.Update(msg)
	v := next.View()
	for _, want := range []string{"R reindex", "F reindex --full", "A index-all", "↑/↓"} {
		if !strings.Contains(v, want) {
			t.Errorf("footer missing %q\n%s", want, v)
		}
	}
}

func TestPipeline_ImplementsActionableSection(t *testing.T) {
	var _ sections.ActionableSection = pipeline.New(context.Background(), store.NewFake())
}
