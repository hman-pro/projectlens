//go:build integration

package report_test

import (
	"context"
	"testing"

	"github.com/hman-pro/projectlens/internal/indexstate"
	"github.com/hman-pro/projectlens/internal/report"
	"github.com/hman-pro/projectlens/internal/storage/writelock"
	"github.com/hman-pro/projectlens/internal/testdb"
	"github.com/hman-pro/projectlens/migrations"
)

type stubInspector struct {
	providers []indexstate.ProviderHealth
	git       indexstate.GitState
}

func (s stubInspector) ProbeProviders(_ context.Context) []indexstate.ProviderHealth {
	return s.providers
}
func (s stubInspector) GitHeadAndDirty(_ context.Context) indexstate.GitState { return s.git }

func TestBuilder_DegradedFromProviderError(t *testing.T) {
	db, schema := testdb.ScratchFrom(t, "report", migrations.FS)
	insp := stubInspector{
		providers: []indexstate.ProviderHealth{
			{Role: "embedder", Provider: "ollama", State: "error", Error: "conn refused"},
		},
	}
	b := report.NewBuilder(db, insp, "", schema, report.Options{TopN: 5})
	r, err := b.Build(context.Background())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var seen bool
	for _, d := range r.Degraded {
		if d.Reason == "conn refused" {
			seen = true
		}
	}
	if !seen {
		t.Errorf("provider error degradation missing: %+v", r.Degraded)
	}
}

// TestBuilder_WriterActiveFlipsWithLiveHolder checks that WriterActive
// follows a live writer holding the member schema's lock.
func TestBuilder_WriterActiveFlipsWithLiveHolder(t *testing.T) {
	db, schema := testdb.ScratchFrom(t, "reportlock", migrations.FS)
	ctx := context.Background()
	b := report.NewBuilder(db, stubInspector{}, "", schema, report.Options{})

	writerActive := func(step string) bool {
		t.Helper()
		r, err := b.Build(ctx)
		if err != nil {
			t.Fatalf("build %s: %v", step, err)
		}
		return r.WriterActive
	}

	if writerActive("baseline") {
		t.Fatalf("baseline: WriterActive = true, want false")
	}
	lock, err := writelock.Acquire(ctx, db, "test", schema)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if !writerActive("held") {
		t.Errorf("held: WriterActive = false, want true")
	}
	if err := lock.Release(ctx); err != nil {
		t.Fatalf("release: %v", err)
	}
	if writerActive("released") {
		t.Errorf("released: WriterActive = true, want false")
	}
}
