package indexer

import (
	"context"
	"fmt"
	"time"

	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/storage"
)

// httpCorpusLoader loads a member corpus; httpeval.LoadCorpus in production.
type httpCorpusLoader func(context.Context, []httpeval.MemberSource, *httpeval.Redactor) (*httpeval.Corpus, error)

// httpFactsStep extracts the member's HTTP endpoints, outbound calls and
// tracked config values (spec 009 research R1) and replaces its stored facts.
// src answers the callers' value queries (spec 011); nil extracts without
// value sets. A failure is logged and recorded as a failed http_facts stage
// run; it never fails the code run, and the member keeps its previous facts.
func (idx *Indexer) httpFactsStep(ctx context.Context, commitSHA string, src httpeval.ValueSource) {
	logger.Step("Step 9c: HTTP facts")
	start := time.Now()
	facts, err := idx.extractHTTPFacts(ctx, commitSHA, src)
	if err != nil {
		logger.Warn("HTTP facts failed; previous facts kept", "error", err)
		// The run's context may be cancelled; record on a fresh one.
		bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = idx.db.RecordStageRun(bg, commitSHA, "http_facts", "failed", start, time.Now(),
			storage.RunProviders{}, nil, err.Error())
		return
	}
	m := facts.Metrics
	elapsed := time.Since(start)
	logger.Info("stored HTTP facts", "endpoints", m.Endpoints, "calls", m.Calls,
		"config", m.ConfigKept, "elapsed", elapsed.Round(time.Millisecond))
	bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = idx.db.RecordStageRun(bg, commitSHA, "http_facts", "completed", start, time.Now(),
		storage.RunProviders{}, map[string]any{
			"files_read":            m.FilesRead,
			"files_skipped_changed": m.FilesSkippedChanged,
			"files_skipped_missing": m.FilesSkippedMissing,
			"endpoints":             m.Endpoints,
			"endpoints_folded":      m.EndpointsFolded,
			"calls":                 m.Calls,
			"config_kept":           m.ConfigKept,
			"config_dropped":        m.ConfigDropped,
			"urls_stripped":         m.Redaction.URLsStripped,
			"excerpt_redactions":    m.Redaction.ExcerptRedactions,
		}, "")
}

func (idx *Indexer) extractHTTPFacts(ctx context.Context, commitSHA string, src httpeval.ValueSource) (httpeval.MemberFacts, error) {
	load := idx.httpFactsLoad
	if load == nil {
		load = httpeval.LoadCorpus
	}
	corpus, err := load(ctx, []httpeval.MemberSource{{Slug: "", Root: idx.repo, DB: idx.db}}, httpeval.NewRedactor())
	if err != nil {
		return httpeval.MemberFacts{}, wrapHTTP("load corpus", err)
	}
	if err := ctx.Err(); err != nil {
		return httpeval.MemberFacts{}, wrapHTTP("extract", err)
	}
	facts := httpeval.ExtractFacts(corpus, src)
	rows, err := httpeval.FactsToRows(facts, commitSHA)
	if err != nil {
		return httpeval.MemberFacts{}, wrapHTTP("convert facts", err)
	}
	if err := idx.db.ReplaceHTTPFacts(ctx, rows); err != nil {
		return httpeval.MemberFacts{}, wrapHTTP("store facts", err)
	}
	return facts, nil
}

func wrapHTTP(what string, err error) error { return fmt.Errorf("http facts: %s: %w", what, err) }
