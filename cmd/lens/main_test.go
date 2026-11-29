package main

import (
	"context"
	"testing"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/storage"
)

// TestIndexSummarizeStage_DisabledIsNoop pins the contract that the
// summarize stage does no work and never dereferences a nil summarizer
// when the config disables summarization. Passing a nil DB is safe
// here because the disabled branch returns before touching it.
func TestIndexSummarizeStage_DisabledIsNoop(t *testing.T) {
	cfg := &config.Config{}
	cfg.Summarization.Enabled = false
	if err := indexSummarizeStage(context.Background(), nil, cfg, "."); err != nil {
		t.Fatalf("disabled stage should return nil, got %v", err)
	}
}

// TestExportedSymbolRecords checks that inspect-package lists symbols by the
// stored exported flag, not by the name's case (research R6).
func TestExportedSymbolRecords(t *testing.T) {
	syms := []storage.SymbolRecord{
		{Name: "Run", Exported: true},
		{Name: "helper", Exported: false},
		{Name: "make_report", Exported: true},
		{Name: "Helper", Exported: false},
	}
	got := exportedSymbolRecords(syms)
	if len(got) != 2 || got[0].Name != "Run" || got[1].Name != "make_report" {
		t.Fatalf("got %+v, want Run and make_report", got)
	}
}
