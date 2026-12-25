// Package indexer orchestrates the full indexing pipeline: census, parsing
// (Go via go/packages, C# and Python via tree-sitter), chunking, graph
// building and syntax resolution, summarization, and embedding.
package indexer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hman-pro/projectlens/internal/census"
	"github.com/hman-pro/projectlens/internal/chunks"
	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/embeddings"
	"github.com/hman-pro/projectlens/internal/gitenv"
	"github.com/hman-pro/projectlens/internal/graph"
	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/summaries"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/csharp"
	"github.com/hman-pro/projectlens/internal/syntax/python"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
	"github.com/pgvector/pgvector-go"
)

// Indexer ties together all pipeline stages and stores results in the database.
type Indexer struct {
	db                *storage.DB
	embedder          embeddings.Embedder
	summarizer        summaries.PackageSummarizer
	repo              string // path to the target repo
	cfg               classifier.Config
	ambiguityCap      int                  // max candidates stored as ambiguous syntax edges
	data              *dataaccess.Compiled // nil: no data declaration
	python            []config.PythonProject
	embedIdentity     string           // captured from embedder.EmbedIdentity() at construction
	summarizeIdentity string           // captured from summarizer.SummaryIdentity()
	httpFactsLoad     httpCorpusLoader // loads the member corpus for the HTTP facts step; tests replace it
}

// Stats records what the pipeline produced.
type Stats struct {
	FilesProcessed     int
	SymbolsExtracted   int
	ChunksCreated      int
	EdgesCreated       int
	PackagesSummarized int
	ChunksEmbedded     int
	// Outcome explains a run that completed without indexing anything,
	// e.g. OutcomeNoSupportedFiles; empty otherwise.
	Outcome string
}

// Options carries optional indexer settings. The zero value uses defaults.
type Options struct {
	// AmbiguityCap is resolution.ambiguity_cap: the most candidates a C# or
	// Python reference may resolve to and still be stored as ambiguous edges.
	// Values below 1 mean config.DefaultAmbiguityCap.
	AmbiguityCap int
	// Data is the workspace's compiled data declaration; nil when the
	// workspace declares none, which skips data-access recognition and
	// clears rows an earlier declaration left (spec 003, research R9).
	Data *dataaccess.Compiled
	// Python is python.projects: the declared Python projects and their
	// import roots.
	Python []config.PythonProject
}

// New creates an Indexer. The embedder and summarizer may be nil if embedding
// and summarization should be skipped (e.g. dry-run or tests).
func New(db *storage.DB, embedder embeddings.Embedder, summarizer summaries.PackageSummarizer, repoPath string, cfg classifier.Config, opts Options) *Indexer {
	idx := &Indexer{
		db:           db,
		embedder:     embedder,
		summarizer:   summarizer,
		repo:         repoPath,
		cfg:          cfg,
		ambiguityCap: opts.AmbiguityCap,
		data:         opts.Data,
		python:       opts.Python,

		httpFactsLoad: httpeval.LoadCorpus,
	}
	if idx.ambiguityCap < 1 {
		idx.ambiguityCap = config.DefaultAmbiguityCap
	}
	if embedder != nil {
		idx.embedIdentity = embedder.EmbedIdentity().String()
	}
	if summarizer != nil {
		idx.summarizeIdentity = summarizer.SummaryIdentity().String()
	}
	return idx
}

// workItem tracks a census file entry together with the reason it was selected.
type workItem struct {
	entry census.FileEntry
	isNew bool
}

// Per-language status values in the code stage's metrics.languages
// (contracts/mcp-tools.md § index_status).
const (
	statusOK       = "ok"
	statusDegraded = "degraded"
	statusFailed   = "failed"
)

// OutcomeNoSupportedFiles is Stats.Outcome and the code run's
// metrics.outcome when the census found no Go, C# or Python file to index
// (spec Edge Cases): the run completes, but says so instead of reporting a
// silent success.
const OutcomeNoSupportedFiles = "no supported source files found"

// languageResult is one language's line in metrics.languages.
type languageResult struct {
	Files   int
	Symbols int
	Edges   int
	// DroppedEdges counts resolved syntax edges skipped because an endpoint's
	// SCIP id is declared by more than one file (sharedScips).
	DroppedEdges int
	Status       string // statusOK when empty
	Reason       string
}

// degrade marks the language degraded (or failed) with reason, keeping the
// first reason when called twice.
func (r *languageResult) degrade(status, reason string) {
	if r.Status == "" || r.Status == statusOK {
		r.Status, r.Reason = status, reason
	}
}

// languageMetrics renders metrics.languages: per language its files,
// symbols, edges and status, plus reason and dropped_edges when set.
// Languages with no files are omitted (FR-028, research R11).
func languageMetrics(results map[string]*languageResult) map[string]any {
	out := make(map[string]any, len(results))
	for lang, r := range results {
		if r == nil || r.Files == 0 {
			continue
		}
		status := r.Status
		if status == "" {
			status = statusOK
		}
		m := map[string]any{"files": r.Files, "symbols": r.Symbols, "edges": r.Edges, "status": status}
		if r.Reason != "" {
			m["reason"] = r.Reason
		}
		if r.DroppedEdges > 0 {
			m["dropped_edges"] = r.DroppedEdges
		}
		out[lang] = m
	}
	return out
}

// languageResults counts the candidate files per language.
func languageResults(candidates []census.FileEntry) map[string]*languageResult {
	out := make(map[string]*languageResult)
	for _, c := range candidates {
		r, ok := out[c.Language]
		if !ok {
			r = &languageResult{}
			out[c.Language] = r
		}
		r.Files++
	}
	return out
}

// fillLanguageTotals copies the stored symbol and edge totals into the
// per-language results. A failure only costs the counts, never the run.
func (idx *Indexer) fillLanguageTotals(ctx context.Context, langs map[string]*languageResult) {
	counts, err := idx.db.CountByLanguage(ctx)
	if err != nil {
		logger.Warn("per-language totals unavailable", "err", err)
		return
	}
	for lang, r := range langs {
		r.Symbols, r.Edges = counts[lang].Symbols, counts[lang].Edges
	}
}

// Run executes the full indexing pipeline. When full is true every handwritten
// file is processed; otherwise only new or changed files are included.
func (idx *Indexer) Run(ctx context.Context, full bool) (_ *Stats, runErr error) {
	pipelineStart := time.Now()
	stats := &Stats{}

	// Before anything is stored: files a failed run stored count as unchanged
	// in the next run, which would then not embed them.
	if err := idx.checkMigrated(ctx); err != nil {
		return nil, err
	}

	// ── Step 1: Census ──────────────────────────────────────────────────
	logger.Step("Step 1: Census")
	stepStart := time.Now()
	censusResult, err := census.WalkProjects(idx.repo, idx.cfg, idx.python)
	if err != nil {
		return nil, fmt.Errorf("indexer: census: %w", err)
	}
	logger.Info("census complete",
		"handwritten", censusResult.Handwritten,
		"test", censusResult.Test,
		"generated", censusResult.Generated,
		"excluded", censusResult.Excluded,
		"elapsed", time.Since(stepStart).Round(time.Millisecond))
	logSkipped(censusResult.Skipped)
	logWarnings(censusResult.Warnings)

	// Only handwritten, non-test, non-generated Go, C# and Python files are
	// candidates.
	candidates := supportedCandidates(censusResult.Files)
	snapshots := modelSnapshots(censusResult.Files)
	langs := languageResults(candidates)

	// ── Step 2: Parse C# and Python ─────────────────────────────────────
	// Every C#/Python file is parsed on every run (research R4): resolution
	// runs over the complete parse, and partial-type ownership is a pure
	// function of the current file set.
	syntaxFiles, unstored := idx.parseSyntax(candidates, censusResult.Projects, langs)
	partialParts := syntax.CanonicalizePartials(syntaxFiles)
	syntaxByPath := make(map[string]*syntax.FileResult, len(syntaxFiles))
	for i := range syntaxFiles {
		syntaxByPath[syntaxFiles[i].Path] = &syntaxFiles[i]
	}

	// ── Step 3: Determine work list ─────────────────────────────────────
	work, deleted, err := idx.workList(ctx, full, candidates, syntaxByPath, partialParts, unstored)
	if err != nil {
		return nil, err
	}

	if len(candidates) == 0 {
		return idx.completeWithoutSources(ctx, stats, deleted, snapshots)
	}
	// Every file keeps its symbol bodies until the HTTP facts step: value
	// sets read them to find functions named as values (spec 011), so an
	// unchanged file's body counts as much as a changed one's.

	// The no-op shortcut is only safe when the previous code run left a
	// healthy index. After an interrupted run or a degraded language, run
	// the pipeline anyway: the Go graph is rebuilt over the whole module and
	// syntax edges are fully re-resolved, which repairs what that run missed.
	declared := idx.pythonProjects(censusResult.Projects)
	healthy := idx.lastCodeRunHealthy(ctx, declared)
	if len(work) == 0 && deleted == 0 && !healthy {
		logger.Info("no file changed, but the previous code run was interrupted or degraded, or python.projects changed; re-resolving edges")
	}
	// A member indexed before spec 012 has edges to name-matched methods and
	// no dispatch facts: both come from a new resolution.
	dispatchOK, err := idx.dispatchCurrent(ctx)
	if err != nil {
		return nil, err
	}
	if len(work) == 0 && deleted == 0 && healthy && !dispatchOK && len(syntaxFiles) > 0 {
		logger.Info("no file changed, but the dispatch facts are missing or old; re-resolving edges")
		healthy = false
	}
	if len(work) == 0 && deleted == 0 && healthy {
		logger.Info("nothing to do — index is up to date")
		// Model facts are read from the parse alone: a member indexed before
		// spec 013 or 014, or with a new EF Core snapshot, needs no new
		// resolution.
		modelsOK, err := idx.modelTablesCurrent(ctx, snapshots)
		if err != nil {
			return nil, err
		}
		if !modelsOK {
			if err := idx.modelTablesStep(ctx, syntaxFiles, snapshots); err != nil {
				return nil, err
			}
		}
		// A declaration change takes effect without a file change: recognise
		// again, with hop edges from an in-memory resolution (research R9).
		var links dataLinks
		var values *resolve.ValueIndex // the value index of an in-memory resolution, when one ran
		if !dispatchOK {               // no C# or Python source: empty facts
			if err := idx.dispatchStep(ctx, nil, resolve.Resolution{}); err != nil {
				return nil, err
			}
		}
		if idx.data != nil && len(syntaxFiles) > 0 {
			res := resolve.ResolveAll(syntaxFiles, idx.ambiguityCap, true)
			links = dataLinks{hops: hopCalls(res.Edges, sharedScips(syntaxFiles)), outbound: res.Outbound, reexports: res.Reexports}
			values = res.Values
		}
		dataMetrics, err := idx.dataStep(ctx, syntaxFiles, links)
		if err != nil {
			return nil, err
		}
		// HTTP facts are re-extracted when they are missing (a member
		// indexed before spec 009), come from an older extractor, or sit at
		// another commit: a commit that changes only tracked config is a
		// no-op for the code stage but not for the facts, and a facts step
		// that failed on an earlier run is retried here.
		commitSHA, herr := gitOutput(idx.repo, "rev-parse", "HEAD")
		if meta, ok, merr := idx.db.HTTPFactsMeta(ctx); merr != nil {
			logger.Warn("HTTP facts: reading the facts meta failed; step skipped", "error", merr)
		} else if !ok || meta.ExtractorVersion != httpeval.FactsVersion() || meta.CommitSHA != commitSHA {
			if herr != nil {
				logger.Warn("HTTP facts: git rev-parse HEAD failed; step skipped", "error", herr)
			} else {
				// Value sets need a resolution pass (spec 011 research R7):
				// reuse the data step's, else run one only now.
				if values == nil && len(syntaxFiles) > 0 {
					values = resolve.ResolveAll(syntaxFiles, idx.ambiguityCap, false).Values
				}
				idx.httpFactsStep(ctx, commitSHA, valueSource{values: values})
			}
		}
		// Record a zero-work completed run so the Pipeline view
		// reflects the just-confirmed up-to-date state instead of
		// keeping a stale failed row as latest.
		now := time.Now()
		bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		idx.fillLanguageTotals(bg, langs)
		metrics := map[string]any{"files": 0, "symbols": 0, "edges": 0, "chunks": 0, "languages": languageMetrics(langs)}
		recordPythonProjects(metrics, declared)
		if dataMetrics != nil {
			metrics["data"] = dataMetrics
		}
		_ = idx.db.RecordStageRun(bg, commitSHA, "code", "completed", now, now,
			storage.RunProviders{Embed: idx.embedIdentity, Summarize: idx.summarizeIdentity},
			metrics, "")
		return stats, nil
	}

	// ── Step 4: Git state ───────────────────────────────────────────────
	logger.Step("Step 4: Git state")
	stepStart = time.Now()
	commitSHA, err := gitOutput(idx.repo, "rev-parse", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("indexer: git rev-parse HEAD: %w", err)
	}
	branch, err := gitOutput(idx.repo, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("indexer: git branch: %w", err)
	}

	runID, err := idx.db.StartRun(ctx, commitSHA, storage.RunProviders{
		Embed:     idx.embedIdentity,
		Summarize: idx.summarizeIdentity,
	})
	if err != nil {
		return nil, fmt.Errorf("indexer: start run: %w", err)
	}
	logger.Info("git state", "branch", branch, "commit", commitSHA, "elapsed", time.Since(stepStart).Round(time.Millisecond))
	// On failure, mark the run as failed. Use a background context
	// here so cancellation/signal teardown can't prevent the UPDATE
	// from reaching the database — otherwise rows stay "running"
	// forever after Ctrl+C or a TUI quit.
	var runCompleted bool
	defer func() {
		if !runCompleted {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			msg := ""
			if runErr != nil {
				msg = runErr.Error()
			}
			_ = idx.db.FailRun(cleanup, runID, msg)
		}
	}()

	// ── Step 5: Parse Go ────────────────────────────────────────────────
	// Go runs only when the census found Go files. A load failure degrades
	// the Go stage and the run continues with the other languages (FR-003).
	goOK := langs[classifier.LangGo] != nil
	goSymbols := map[string][]parser.Symbol{} // relPath → parsed Go symbols
	if goOK {
		logger.Step("Step 5: Parse Go")
		stepStart = time.Now()
		parseResult, err := idx.parseGo(ctx, stepStart)
		if err != nil && ctx.Err() != nil {
			return nil, fmt.Errorf("indexer: parse: %w", err)
		}
		if err != nil {
			goOK = false
			langs[classifier.LangGo].degrade(statusDegraded, "parse: "+err.Error())
			logger.Warn("Go parse failed; Go is degraded for this run, other languages continue", "err", err)
			// Go files whose symbols could not be read are not recorded, so
			// the next run retries them.
			work = withoutLanguage(work, classifier.LangGo)
		} else {
			for _, fr := range parseResult.Files {
				relPath, err := relativeToRepo(idx.repo, fr.Path)
				if err != nil {
					continue
				}
				goSymbols[relPath] = fr.Symbols
			}
		}
	}

	// fileSymbols maps each work-list relPath to the symbols to store.
	fileSymbols := make(map[string][]parser.Symbol, len(work))
	symbolCount := 0
	for _, w := range work {
		rp := w.entry.RelPath
		if w.entry.Language == classifier.LangGo {
			fileSymbols[rp] = goSymbols[rp]
		} else if fr := syntaxByPath[filepath.ToSlash(rp)]; fr != nil {
			fileSymbols[rp] = fr.Symbols
		}
		symbolCount += len(fileSymbols[rp])
	}
	logger.Info("symbols to store", "symbols", symbolCount, "files", len(work))
	stats.SymbolsExtracted = symbolCount
	stats.FilesProcessed = len(work)

	// ── Step 6: Store files and symbols ─────────────────────────────────
	logger.Step("Step 6: Store files and symbols")
	stepStart = time.Now()
	// fileID tracks the database ID for each work-list file (keyed by relPath).
	fileIDMap := make(map[string]int64)

	for fileNum, w := range work {
		rp := w.entry.RelPath
		if (fileNum+1)%500 == 0 || fileNum == len(work)-1 {
			logger.Progress("storing files and symbols", fileNum+1, len(work))
		}
		pkg := w.entry.PackageName
		if fr := syntaxByPath[filepath.ToSlash(rp)]; fr != nil && w.entry.Language != classifier.LangGo {
			pkg = fr.Package
		}
		summary := summaries.HeuristicFileSummary(fileSymbols[rp], "")
		rec := &storage.FileRecord{
			Path:             rp,
			PackageName:      pkg,
			Checksum:         w.entry.Checksum,
			Language:         w.entry.Classification.Language,
			IsGenerated:      w.entry.Classification.IsGenerated,
			IsTest:           w.entry.Classification.IsTest,
			LineCount:        w.entry.LineCount,
			HeuristicSummary: &summary,
			CommitSHA:        commitSHA,
		}
		fid, err := idx.db.UpsertFile(ctx, rec)
		if err != nil {
			return nil, fmt.Errorf("indexer: upsert file %s: %w", rp, err)
		}
		fileIDMap[rp] = fid

		// Clean old symbols for this file, then insert new ones.
		if err := idx.db.DeleteSymbolsByFileID(ctx, fid); err != nil {
			return nil, fmt.Errorf("indexer: delete symbols for %s: %w", rp, err)
		}

		syms := fileSymbols[rp]
		if len(syms) == 0 {
			continue
		}
		records := make([]storage.SymbolRecord, len(syms))
		for i, s := range syms {
			records[i] = toSymbolRecord(fid, rp, s)
		}
		if err := idx.db.InsertSymbols(ctx, records); err != nil {
			return nil, fmt.Errorf("indexer: insert symbols for %s: %w", rp, err)
		}
	}

	// Edges of deleted or replaced symbols are dangling now: drop them,
	// for every provenance except knowledge anchors (FR-027).
	orphans, err := idx.db.DeleteOrphanSymbolEdges(ctx)
	if err != nil {
		return nil, fmt.Errorf("indexer: delete orphan edges: %w", err)
	}
	logger.Info("stored files and symbols", "count", len(work), "orphan_edges_deleted", orphans,
		"elapsed", time.Since(stepStart).Round(time.Millisecond))

	// ── Step 7: Chunk ───────────────────────────────────────────────────
	logger.Step("Step 7: Chunk")
	stepStart = time.Now()
	// We need to read back symbol IDs from the database so we can link chunks.
	// chunkInfo tracks the mapping between a chunk and its symbol ID.
	type chunkInfo struct {
		symbolID int64
		chunk    chunks.Chunk
	}
	var allChunks []chunkInfo

	for _, w := range work {
		rp := w.entry.RelPath
		fid := fileIDMap[rp]
		// Non-canonical partial parts (roles = 0) are not chunked: search
		// and embeddings cover definitions only.
		syms := definitions(fileSymbols[rp])
		if len(syms) == 0 {
			continue
		}

		batch := chunks.CreateBatch(syms, "")

		// Read back stored symbol IDs for this file.
		storedSymbols, err := idx.db.GetSymbolsByFileID(ctx, fid)
		if err != nil {
			return nil, fmt.Errorf("indexer: get symbols for chunking %s: %w", rp, err)
		}

		// Match chunks to stored symbols by name + line range.
		symIDByKey := make(map[string]int64)
		for _, ss := range storedSymbols {
			key := fmt.Sprintf("%s:%d:%d", ss.Name, ss.LineStart, ss.LineEnd)
			symIDByKey[key] = ss.ID
		}

		for i, ch := range batch {
			if i >= len(syms) {
				break
			}
			sym := syms[i]
			key := fmt.Sprintf("%s:%d:%d", sym.Name, sym.LineStart, sym.LineEnd)
			sid, ok := symIDByKey[key]
			if !ok {
				continue
			}
			allChunks = append(allChunks, chunkInfo{symbolID: sid, chunk: ch})
		}
	}

	// Store chunks.
	chunkIDMap := make(map[int]int64) // allChunks index → chunk DB ID
	for i, ci := range allChunks {
		sid := ci.symbolID
		rec := &storage.ChunkRecord{
			SymbolID:   &sid,
			Content:    ci.chunk.Content,
			TokenCount: ci.chunk.TokenCount,
			SourceType: "code",
		}
		cid, err := idx.db.UpsertChunk(ctx, rec)
		if err != nil {
			return nil, fmt.Errorf("indexer: upsert chunk: %w", err)
		}
		chunkIDMap[i] = cid
	}
	stats.ChunksCreated = len(allChunks)
	logger.Info("created chunks", "count", stats.ChunksCreated, "elapsed", time.Since(stepStart).Round(time.Millisecond))

	// ── Step 8: Go graph ────────────────────────────────────────────────
	if goOK {
		logger.Step("Step 8: Go graph")
		stepStart = time.Now()
		graphResult, err := idx.loadGoGraph(ctx, stepStart)
		if err != nil && ctx.Err() != nil {
			return nil, fmt.Errorf("indexer: graph build: %w", err)
		}
		if err != nil {
			langs[classifier.LangGo].degrade(statusDegraded, "call graph: "+err.Error())
			logger.Warn("Go call graph failed; Go is degraded for this run, other languages continue", "err", err)
		} else {
			n, err := idx.storeGoEdges(ctx, graphResult)
			if err != nil {
				return nil, err
			}
			stats.EdgesCreated += n
			logger.Info("created Go edges", "count", n, "elapsed", time.Since(stepStart).Round(time.Millisecond))
		}
	}

	// ── Step 9: Resolve C# and Python ───────────────────────────────────
	var links dataLinks            // this run's hop edges, outbound calls and re-exports for the data step
	var values *resolve.ValueIndex // the same pass's value index, for the HTTP facts step
	if len(syntaxFiles) > 0 {
		logger.Step("Step 9: Resolve C# and Python")
		stepStart = time.Now()
		n, dropped, dl, vi, err := idx.resolveSyntaxEdges(ctx, syntaxFiles)
		if err != nil {
			return nil, err
		}
		links, values = dl, vi
		for lang, d := range dropped {
			if r := langs[lang]; r != nil {
				r.DroppedEdges = d
			}
		}
		stats.EdgesCreated += n
		logger.Info("created syntax edges", "count", n, "elapsed", time.Since(stepStart).Round(time.Millisecond))
	} else if err := idx.dispatchStep(ctx, nil, resolve.Resolution{}); err != nil {
		return nil, err // no C# or Python source: empty facts, so the member needs no re-index
	}

	// ── Step 9a: Model tables ───────────────────────────────────────────
	if err := idx.modelTablesStep(ctx, syntaxFiles, snapshots); err != nil {
		return nil, err
	}

	// ── Step 9b: Data access ────────────────────────────────────────────
	if idx.data != nil {
		logger.Step("Step 9b: Data access")
	}
	dataMetrics, err := idx.dataStep(ctx, syntaxFiles, links)
	if err != nil {
		return nil, err
	}

	// ── Step 9c: HTTP facts ─────────────────────────────────────────────
	idx.httpFactsStep(ctx, commitSHA, valueSource{values: values})

	// ── Step 10: Summarize packages ─────────────────────────────────────
	logger.Step("Step 10: Summarize packages")
	stepStart = time.Now()
	summarizeStart := stepStart
	if idx.summarizer != nil {
		byLang := packageSymbols(work, fileSymbols)

		// Skip packages that already have summaries.
		skipped, total := 0, 0
		for lang, pkgSymMap := range byLang {
			for pkgName := range pkgSymMap {
				existing, _ := idx.db.GetSummaryByPackage(ctx, lang, pkgName)
				if existing != nil {
					delete(pkgSymMap, pkgName)
					skipped++
				}
			}
			total += len(pkgSymMap)
		}
		if skipped > 0 {
			logger.Info("skipping packages with existing summaries", "count", skipped)
		}

		for _, lang := range goFirst(byLang) {
			pkgSummaries, err := summaries.GeneratePackageSummaries(ctx, idx.summarizer, byLang[lang])
			if err != nil {
				return nil, fmt.Errorf("indexer: generate package summaries: %w", err)
			}
			for pkgName, text := range pkgSummaries {
				rec := &storage.SummaryRecord{
					Language:     lang,
					PackageName:  pkgName,
					SummaryText:  text,
					ModelVersion: "llm",
				}
				if err := idx.db.UpsertSummary(ctx, rec); err != nil {
					return nil, fmt.Errorf("indexer: upsert summary for %s %s: %w", lang, pkgName, err)
				}
			}
			stats.PackagesSummarized += len(pkgSummaries)
		}
		logger.Info("summarized packages", "count", stats.PackagesSummarized, "elapsed", time.Since(stepStart).Round(time.Millisecond))
		if err := idx.db.RecordStageRun(ctx, commitSHA, "summarize", "completed",
			summarizeStart, time.Now(),
			storage.RunProviders{Summarize: idx.summarizeIdentity},
			map[string]any{"packages": total + skipped, "summaries": stats.PackagesSummarized},
			""); err != nil {
			logger.Warn("record summarize stage run failed", "err", err)
		}
	} else {
		logger.Warn("skipping package summarization (no summarizer configured)")
	}

	// ── Step 11: Embed ──────────────────────────────────────────────────
	logger.Step("Step 11: Embed")
	stepStart = time.Now()
	embedStart := stepStart
	if idx.embedder != nil && len(allChunks) > 0 {
		logger.Info("embedding chunks...", "count", len(allChunks))
		contents := make([]string, len(allChunks))
		for i, ci := range allChunks {
			contents[i] = ci.chunk.Content
		}

		embResults, err := embeddings.EmbedChunks(ctx, idx.embedder, contents)
		if err != nil {
			return nil, fmt.Errorf("indexer: embed chunks: %w", err)
		}

		for _, er := range embResults {
			cid, ok := chunkIDMap[er.ChunkIndex]
			if !ok {
				continue
			}
			rec := &storage.EmbeddingRecord{
				ChunkID:      cid,
				ModelVersion: "embedding-model",
				Embedding:    pgvector.NewHalfVector(er.Vector),
			}
			if err := idx.db.UpsertEmbedding(ctx, rec); err != nil {
				return nil, fmt.Errorf("indexer: upsert embedding: %w", err)
			}
		}
		stats.ChunksEmbedded = len(embResults)
		logger.Info("embedded chunks", "count", stats.ChunksEmbedded, "elapsed", time.Since(stepStart).Round(time.Millisecond))
		if err := idx.db.RecordStageRun(ctx, commitSHA, "embed", "completed",
			embedStart, time.Now(),
			storage.RunProviders{Embed: idx.embedIdentity},
			map[string]any{"chunks": stats.ChunksEmbedded},
			""); err != nil {
			logger.Warn("record embed stage run failed", "err", err)
		}
	} else if idx.embedder == nil {
		logger.Warn("skipping embedding (no embedder configured)")
	}

	// ── Step 12: Complete ───────────────────────────────────────────────
	logger.Step("Step 12: Complete")
	idx.fillLanguageTotals(ctx, langs)
	languages := languageMetrics(langs)
	for lang, m := range languages {
		logger.Info("language", append([]any{"language", lang}, flatten(m.(map[string]any))...)...)
	}
	runMetrics := map[string]any{
		"files":     stats.FilesProcessed,
		"symbols":   stats.SymbolsExtracted,
		"edges":     stats.EdgesCreated,
		"chunks":    stats.ChunksCreated,
		"languages": languages,
	}
	recordPythonProjects(runMetrics, declared)
	if dataMetrics != nil {
		runMetrics["data"] = dataMetrics
	}
	if err := idx.db.CompleteRun(ctx, runID, runMetrics); err != nil {
		return nil, fmt.Errorf("indexer: complete run: %w", err)
	}
	runCompleted = true

	if err := idx.db.UpsertGitRef(ctx, branch, commitSHA); err != nil {
		return nil, fmt.Errorf("indexer: upsert git ref: %w", err)
	}

	logger.Info("indexing complete", "total_time", time.Since(pipelineStart).Round(time.Millisecond))
	return stats, nil
}

// lastCodeRunHealthy reports whether the latest code run completed with
// every language in metrics.languages ok. Any doubt (no run, a read error)
// counts as unhealthy, so the caller runs the pipeline rather than skip it.
func (idx *Indexer) lastCodeRunHealthy(ctx context.Context, declared string) bool {
	runs, err := idx.db.GetLatestRunsByStage(ctx)
	if err != nil {
		logger.Warn("cannot read the latest code run; running the pipeline", "err", err)
		return false
	}
	run, ok := runs["code"]
	if !ok || run.Status != "completed" {
		return false
	}
	// Declared import roots decide which imports resolve. A nested root, or an
	// unindexed file that hides a module, changes no name, so the work list does
	// not show it.
	if last, _ := run.Metrics[metricPythonProjects].(string); last != declared {
		return false
	}
	langs, _ := run.Metrics["languages"].(map[string]any)
	for _, v := range langs {
		m, _ := v.(map[string]any)
		if status, _ := m["status"].(string); status != statusOK {
			return false
		}
	}
	return true
}

// metricPythonProjects is the code-run metric that holds the python.projects
// the run resolved with, and a digest of the modules their import roots offered.
const metricPythonProjects = "python_projects"

// pythonProjects renders the declaration for metricPythonProjects; "" when
// nothing is declared, as for runs from before the metric.
func (idx *Indexer) pythonProjects(projects *syntax.ProjectIndex) string {
	if len(idx.python) == 0 {
		return ""
	}
	var b strings.Builder
	for _, p := range idx.python {
		fmt.Fprintf(&b, "%q:%q;", p.Path, p.ImportRoots)
	}
	return b.String() + " layout " + projects.PythonLayout()
}

// recordPythonProjects adds the declaration to a code run's metrics, which
// status output shows; nothing declared adds nothing.
func recordPythonProjects(metrics map[string]any, declared string) {
	if declared != "" {
		metrics[metricPythonProjects] = declared
	}
}

// completeWithoutSources finishes a run whose census found no supported
// source file: it records a completed code run with an explicit outcome and
// logs it, instead of reporting a silent success (T027). Rows of files that
// were deleted since the last run are already gone; their dangling edges are
// dropped here.
func (idx *Indexer) completeWithoutSources(ctx context.Context, stats *Stats, deleted int64, snapshots []string) (*Stats, error) {
	if deleted > 0 {
		if _, err := idx.db.DeleteOrphanSymbolEdges(ctx); err != nil {
			return nil, fmt.Errorf("indexer: delete orphan edges: %w", err)
		}
	}
	// With no source file there is no data access to keep (research R9).
	if had, err := idx.db.ClearDataAccess(ctx); err != nil {
		return nil, fmt.Errorf("indexer: clear data access: %w", err)
	} else if had {
		logger.Info("data access: cleared, no source files")
	}
	if err := idx.dispatchStep(ctx, nil, resolve.Resolution{}); err != nil {
		return nil, err
	}
	if err := idx.modelTablesStep(ctx, nil, snapshots); err != nil {
		return nil, err
	}
	logger.Warn(OutcomeNoSupportedFiles+": nothing to index (looked for .go, .cs and .py files)", "repo", idx.repo)
	stats.Outcome = OutcomeNoSupportedFiles
	commitSHA, _ := gitOutput(idx.repo, "rev-parse", "HEAD")
	// Tracked config still counts: store (empty) HTTP facts so the member is
	// not reported as never indexed.
	if commitSHA != "" {
		idx.httpFactsStep(ctx, commitSHA, nil)
	}
	now := time.Now()
	if err := idx.db.RecordStageRun(ctx, commitSHA, "code", "completed", now, now,
		storage.RunProviders{Embed: idx.embedIdentity, Summarize: idx.summarizeIdentity},
		map[string]any{
			"files": 0, "symbols": 0, "edges": 0, "chunks": 0,
			"languages": map[string]any{},
			"outcome":   OutcomeNoSupportedFiles,
		}, ""); err != nil {
		return nil, fmt.Errorf("indexer: record code run: %w", err)
	}
	return stats, nil
}

// parseSyntax extracts every C# and Python candidate, with one extractor
// per language created for this run and closed before it returns. Results
// are sorted by path. Files of a language whose extractor cannot be created
// are returned in unstored (that language is marked failed) so they stay
// new or changed and are retried next run. A file that cannot be read or
// fails extraction is returned with no symbols, degrades its language, and is
// also put in unstored, so its new checksum is not recorded (a stored row
// keeps its previous checksum and symbols) and the next run retries it.
func (idx *Indexer) parseSyntax(candidates []census.FileEntry, projects *syntax.ProjectIndex, langs map[string]*languageResult) ([]syntax.FileResult, map[string]bool) {
	extractors := map[string]syntax.Extractor{}
	broken := map[string]bool{}
	defer func() {
		for _, ex := range extractors {
			ex.Close()
		}
	}()
	extractorFor := func(lang string) syntax.Extractor {
		if ex, ok := extractors[lang]; ok || broken[lang] {
			return ex
		}
		var ex syntax.Extractor
		var err error
		switch lang {
		case classifier.LangCSharp:
			ex, err = csharpExtractor()
		case classifier.LangPython:
			ex, err = pythonExtractor()
		}
		if err != nil {
			broken[lang] = true
			langs[lang].degrade(statusFailed, "extractor: "+err.Error())
			logger.Warn("cannot create extractor; skipping language", "language", lang, "err", err)
			return nil
		}
		extractors[lang] = ex
		return ex
	}

	var out []syntax.FileResult
	unstored := map[string]bool{}
	failed := map[string]int{}
	withErrors := map[string]int{}
	for _, c := range candidates {
		if c.Language != classifier.LangCSharp && c.Language != classifier.LangPython {
			continue
		}
		ex := extractorFor(c.Language)
		if ex == nil {
			unstored[c.RelPath] = true
			continue
		}
		rel := filepath.ToSlash(c.RelPath)
		fc := syntax.FileContext{RelPath: rel, Project: c.Project}
		if c.Language == classifier.LangPython && projects != nil {
			fc.Module = projects.PythonModulePath(rel)
			fc.Import = projects.PythonImports(rel)
		}
		empty := syntax.FileResult{Path: rel, Language: c.Language, Package: fc.Module}
		src, err := os.ReadFile(c.Path)
		if err != nil {
			failed[c.Language]++
			unstored[c.RelPath] = true
			logger.Warn("cannot read source file; it will be retried next run", "path", rel, "err", err)
			out = append(out, empty)
			continue
		}
		fr, err := ex.Extract(fc, src)
		if err != nil {
			failed[c.Language]++
			unstored[c.RelPath] = true
			logger.Warn("cannot parse source file; it will be retried next run", "path", rel, "err", err)
			out = append(out, empty)
			continue
		}
		if fr.ErrorNodes > 0 {
			withErrors[c.Language]++
		}
		out = append(out, fr)
	}
	for lang, n := range failed {
		langs[lang].degrade(statusDegraded, fmt.Sprintf("%d file(s) could not be read or parsed", n))
	}
	for lang, n := range withErrors {
		logger.Info("files with syntax errors indexed best-effort", "language", lang, "files", n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, unstored
}

// csharpExtractor and pythonExtractor build the tree-sitter extractors.
// They are variables so a test can simulate a failure.
var (
	csharpExtractor = func() (syntax.Extractor, error) { return csharp.New() }
	pythonExtractor = func() (syntax.Extractor, error) { return python.New() }
)

// workList selects the files to (re)store. Full runs take every candidate;
// incremental runs take new and changed files, plus C#/Python files whose
// checksum is unchanged but whose package or definition SCIP ids differ from
// the stored ones (a project marker was added, moved or removed). Either way
// every other part
// file of a C# partial type with a part in the work list, or in a deleted
// file, is added so canonical ownership is recomputed (data-model.md
// § Lifecycle step 2), and stored files that are no longer candidates are
// deleted. Paths in unstored are never selected. It returns the work list
// and the number of stale file rows deleted.
func (idx *Indexer) workList(ctx context.Context, full bool, candidates []census.FileEntry, syntaxByPath map[string]*syntax.FileResult, partialParts map[string][]string, unstored map[string]bool) ([]workItem, int64, error) {
	var work []workItem
	inWork := map[string]bool{}
	byPath := make(map[string]census.FileEntry, len(candidates))
	allPaths := make([]string, len(candidates))
	for i, c := range candidates {
		byPath[c.RelPath] = c
		allPaths[i] = c.RelPath
	}
	add := func(c census.FileEntry, isNew bool) {
		if unstored[c.RelPath] || inWork[c.RelPath] {
			return
		}
		inWork[c.RelPath] = true
		work = append(work, workItem{entry: c, isNew: isNew})
	}

	var newCount, changedCount, reidCount int
	var unchangedSyntax []string // C#/Python paths with an unchanged checksum
	for _, c := range candidates {
		if full {
			add(c, true)
			continue
		}
		existing, err := idx.db.GetFileByPath(ctx, c.RelPath)
		if err != nil {
			return nil, 0, fmt.Errorf("indexer: checking file %s: %w", c.RelPath, err)
		}
		if existing == nil {
			add(c, true)
			newCount++
		} else if existing.Checksum != c.Checksum {
			add(c, false)
			changedCount++
		} else if c.Language == classifier.LangCSharp || c.Language == classifier.LangPython {
			unchangedSyntax = append(unchangedSyntax, c.RelPath)
		}
	}

	// Identifier changes without a content change: a project marker moves a
	// file to another project or module path, which changes its package and
	// SCIP ids (contracts/scip-ids.md § Stability).
	if len(unchangedSyntax) > 0 {
		stored, err := idx.db.GetScipsByFilePaths(ctx, unchangedSyntax)
		if err != nil {
			return nil, 0, fmt.Errorf("indexer: stored identifiers: %w", err)
		}
		for _, p := range unchangedSyntax {
			fr := syntaxByPath[filepath.ToSlash(p)]
			st, ok := stored[p]
			if fr == nil || !ok {
				continue
			}
			if fr.Package != st.Package || !equalStrings(definitionScips(fr), st.Scips) {
				add(byPath[p], false)
				reidCount++
			}
		}
	}

	stale, err := idx.db.StaleFilePaths(ctx, allPaths)
	if err != nil {
		return nil, 0, fmt.Errorf("indexer: listing stale files: %w", err)
	}

	if !full {
		// Partial-type expansion: parts in the current parse that share a
		// type with a work file, plus stored parts that share a type with a
		// work file or a deleted file (its rows are still in the DB here).
		touched := make([]string, 0, len(work)+len(stale))
		for _, w := range work {
			touched = append(touched, w.entry.RelPath)
		}
		touched = append(touched, stale...)
		extra := map[string]bool{}
		for _, paths := range partialParts {
			hit := false
			for _, p := range paths {
				if inWork[filepath.FromSlash(p)] {
					hit = true
					break
				}
			}
			if hit {
				for _, p := range paths {
					extra[filepath.FromSlash(p)] = true
				}
			}
		}
		siblings, err := idx.db.PartialSiblingPaths(ctx, touched)
		if err != nil {
			return nil, 0, fmt.Errorf("indexer: partial part files: %w", err)
		}
		for _, p := range siblings {
			extra[p] = true
		}
		expanded := 0
		for _, p := range sortedKeys(extra) {
			if c, ok := byPath[p]; ok && !inWork[p] && !unstored[p] {
				add(c, false)
				expanded++
			}
		}
		logger.Info("work list", "files", len(work), "new", newCount, "changed", changedCount,
			"identifiers_changed", reidCount, "partial_parts", expanded)
	} else {
		logger.Info("work list", "files", len(work), "mode", "full reindex")
	}

	var deleted int64
	if len(stale) > 0 {
		deleted, err = idx.db.DeleteStaleFiles(ctx, allPaths)
		if err != nil {
			return nil, 0, fmt.Errorf("indexer: deleting stale files: %w", err)
		}
		logger.Info("deleted stale files", "count", deleted)
	}
	return work, deleted, nil
}

// definitionScips returns the sorted SCIP ids of fr's roles = 1 symbols, the
// set GetScipsByFilePaths returns for the stored file.
func definitionScips(fr *syntax.FileResult) []string {
	out := []string{}
	for _, s := range fr.Symbols {
		if s.Roles == 1 && s.Scip != "" {
			out = append(out, s.Scip)
		}
	}
	sort.Strings(out)
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// parseGo loads every Go package with go/packages, logging progress while
// it runs.
func (idx *Indexer) parseGo(ctx context.Context, stepStart time.Time) (*parser.ParseResult, error) {
	logger.Info("parsing all packages via go/packages (this may take a while)...")
	done := make(chan struct{})
	go tick(done, stepStart, "still parsing...")
	defer close(done)
	return parser.Parse(ctx, idx.repo, []string{"./..."})
}

// loadGoGraph builds the Go call graph with go/packages, logging progress
// while it runs.
func (idx *Indexer) loadGoGraph(ctx context.Context, stepStart time.Time) (*graph.BuildResult, error) {
	logger.Info("building call graph via go/packages (this may take a while)...")
	done := make(chan struct{})
	go tick(done, stepStart, "still building graph...")
	defer close(done)
	return graph.Build(ctx, idx.repo, []string{"./..."})
}

// storeGoEdges stores the Go call-graph edges, matched to Go definition rows
// by exact SCIP id (declared name, receiver and directory); there is no name
// fallback. An edge whose endpoint has no row, or lies outside the repo, is
// skipped, and every imports edge is skipped. Go edges are replaced each run:
// once the id map is loaded, every callgraph and parser edge is deleted before
// the new set is inserted, so stale wrong-target edges cannot survive an
// incremental run. It returns the number stored.
func (idx *Indexer) storeGoEdges(ctx context.Context, graphResult *graph.BuildResult) (int, error) {
	ids, err := idx.db.GetSymbolIDsByLanguage(ctx, classifier.LangGo)
	if err != nil {
		return 0, fmt.Errorf("indexer: symbol ids for go: %w", err)
	}
	// Resolve the repo path once: relativeToRepo calls filepath.Abs, which
	// reads the working directory for a relative path. Abs of an absolute
	// path is a no-op, so the result is identical.
	repo := idx.repo
	if abs, err := filepath.Abs(repo); err == nil {
		repo = abs
	}
	lookup := func(file, recv, name string) int64 {
		rel, err := relativeToRepo(repo, file)
		if err != nil {
			return 0
		}
		return ids[goScip(filepath.ToSlash(filepath.Dir(rel)), recv, name)]
	}

	// Only Go edges carry callgraph or parser provenance (edgeProvenance).
	deleted := int64(0)
	for _, prov := range []string{"callgraph", "parser"} {
		n, err := idx.db.DeleteEdgesByProvenance(ctx, prov)
		if err != nil {
			return 0, fmt.Errorf("indexer: delete go %s edges: %w", prov, err)
		}
		deleted += n
	}
	logger.Info("replaced go edges", "deleted", deleted)

	var edgeRecords []storage.EdgeRecord
	noSymbol, importsSkipped := 0, 0
	for _, e := range graphResult.Edges {
		if e.EdgeType == "imports" {
			importsSkipped++
			continue
		}
		sourceID := lookup(e.SourceFile, e.SourceRecv, e.SourceName)
		targetID := lookup(e.TargetFile, e.TargetRecv, e.TargetName)
		if sourceID == 0 || targetID == 0 {
			noSymbol++
			continue
		}
		prov, class := edgeProvenance(e.EdgeType)
		edgeRecords = append(edgeRecords, storage.EdgeRecord{
			SourceType:      "symbol",
			SourceID:        sourceID,
			TargetType:      "symbol",
			TargetID:        targetID,
			EdgeType:        e.EdgeType,
			Provenance:      prov,
			ConfidenceClass: class,
		})
	}
	if noSymbol > 0 || importsSkipped > 0 {
		logger.Info("skipped go edges", "no_symbol_row", noSymbol, "imports_skipped", importsSkipped)
	}

	if err := idx.db.InsertEdges(ctx, edgeRecords); err != nil {
		return 0, fmt.Errorf("indexer: insert edges: %w", err)
	}
	return len(edgeRecords), nil
}

// logResolveStats writes one info line per language and project with the
// resolver's diagnostic counts (spec 005 FR-013, contracts/diagnostics.md).
// The counts are not stored or served (FR-010). stats arrives sorted by
// language and project.
func logResolveStats(stats []resolve.Stats) {
	for _, s := range stats {
		logger.Info("syntax resolution",
			"language", s.Language, "project", s.Project,
			"typed", s.Typed, "typed_outside", s.TypedOutside, "kept", s.Kept, "dispatch", s.Dispatch,
			"by_name", s.ByName, "no_edge", s.NoEdge)
	}
}

// resolveSyntaxEdges replaces every provenance='syntax' edge with the
// resolution of the complete C#/Python parse (data-model.md § Lifecycle
// step 4), so unchanged files are re-resolved whenever candidate sets
// change (FR-027). SCIP ids are mapped to stored definition rows per
// language; an edge whose endpoint has no row, or whose SCIP id is declared
// by more than one file, is skipped. Returns the number of edges stored, per
// language the number skipped for a shared SCIP id, when the workspace
// declares data, the data step's inputs from the same resolver pass (the hop
// edges (hopCalls), outbound calls and Python re-exports), and the pass's
// value index for the HTTP facts step (spec 011 research R7).
func (idx *Indexer) resolveSyntaxEdges(ctx context.Context, files []syntax.FileResult) (int, map[string]int, dataLinks, *resolve.ValueIndex, error) {
	if _, err := idx.db.DeleteEdgesByProvenance(ctx, "syntax"); err != nil {
		return 0, nil, dataLinks{}, nil, fmt.Errorf("indexer: delete syntax edges: %w", err)
	}

	ids := map[string]map[string]int64{}
	for _, lang := range []string{classifier.LangCSharp, classifier.LangPython} {
		m, err := idx.db.GetSymbolIDsByLanguage(ctx, lang)
		if err != nil {
			return 0, nil, dataLinks{}, nil, fmt.Errorf("indexer: symbol ids for %s: %w", lang, err)
		}
		ids[lang] = m
	}
	shared := sharedScips(files)

	var records []storage.EdgeRecord
	unmapped, collided := 0, 0
	dropped := map[string]int{}
	res := resolve.ResolveAll(files, idx.ambiguityCap, idx.data != nil)
	var links dataLinks
	if idx.data != nil {
		links = dataLinks{hops: hopCalls(res.Edges, shared), outbound: res.Outbound, reexports: res.Reexports}
	}
	logResolveStats(res.Stats)
	if err := idx.dispatchStep(ctx, files, res); err != nil {
		return 0, nil, dataLinks{}, nil, err
	}
	for _, e := range res.Edges {
		if shared[e.Language][e.SourceScip] || shared[e.Language][e.TargetScip] {
			collided++
			dropped[e.Language]++
			continue
		}
		src, okS := ids[e.Language][e.SourceScip]
		dst, okT := ids[e.Language][e.TargetScip]
		if !okS || !okT {
			unmapped++
			continue
		}
		p := map[string]any{"candidates": e.Candidates, "narrowed_by": e.NarrowedBy}
		if e.Line > 0 {
			p["line"] = e.Line // the first call site (spec 004)
		}
		props, err := json.Marshal(p)
		if err != nil {
			return 0, nil, dataLinks{}, nil, fmt.Errorf("indexer: edge properties: %w", err)
		}
		conf := e.Confidence
		records = append(records, storage.EdgeRecord{
			SourceType:      "symbol",
			SourceID:        src,
			TargetType:      "symbol",
			TargetID:        dst,
			EdgeType:        e.EdgeType,
			Properties:      &props,
			Confidence:      &conf,
			Provenance:      "syntax",
			ConfidenceClass: e.ConfidenceClass,
		})
	}
	if unmapped > 0 || collided > 0 {
		logger.Info("skipped syntax edges", "no_symbol_row", unmapped, "shared_scip", collided)
	}
	if err := idx.db.InsertEdges(ctx, records); err != nil {
		return 0, nil, dataLinks{}, nil, fmt.Errorf("indexer: insert syntax edges: %w", err)
	}
	return len(records), dropped, links, res.Values, nil
}

// sharedScips returns, per language, the SCIP ids that more than one file
// declares as a definition (roles <> 0). Such an id cannot be mapped to one
// symbol row, so edges touching it would risk crossing a project.
func sharedScips(files []syntax.FileResult) map[string]map[string]bool {
	owner := map[string]map[string]string{}
	out := map[string]map[string]bool{}
	for _, f := range files {
		for _, s := range f.Symbols {
			if s.Roles == 0 || s.Scip == "" {
				continue
			}
			if owner[f.Language] == nil {
				owner[f.Language] = map[string]string{}
			}
			if prev, ok := owner[f.Language][s.Scip]; ok && prev != f.Path {
				if out[f.Language] == nil {
					out[f.Language] = map[string]bool{}
				}
				out[f.Language][s.Scip] = true
				continue
			}
			owner[f.Language][s.Scip] = f.Path
		}
	}
	return out
}

// packageSymbols groups the definitions of the work files by language and
// package for summarization. C# and Python symbols outside any namespace or
// module ("") are not a summary unit.
func packageSymbols(work []workItem, fileSymbols map[string][]parser.Symbol) map[string]map[string][]parser.Symbol {
	out := map[string]map[string][]parser.Symbol{}
	for _, w := range work {
		for _, s := range definitions(fileSymbols[w.entry.RelPath]) {
			lang := s.Language
			if lang == "" {
				lang = classifier.LangGo
			}
			if s.Package == "" && lang != classifier.LangGo {
				continue
			}
			if out[lang] == nil {
				out[lang] = map[string][]parser.Symbol{}
			}
			out[lang][s.Package] = append(out[lang][s.Package], s)
		}
	}
	return out
}

// goFirst returns the map's languages, Go first, then sorted.
func goFirst[V any](m map[string]V) []string {
	keys := sortedKeys(m)
	sort.SliceStable(keys, func(i, j int) bool { return keys[i] == classifier.LangGo && keys[j] != classifier.LangGo })
	return keys
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// definitions drops non-canonical partial parts (roles = 0).
func definitions(syms []parser.Symbol) []parser.Symbol {
	out := syms[:0:0]
	for _, s := range syms {
		if s.Roles != 0 {
			out = append(out, s)
		}
	}
	return out
}

// withoutLanguage drops the work items of one language.
func withoutLanguage(work []workItem, lang string) []workItem {
	out := work[:0:0]
	for _, w := range work {
		if w.entry.Language != lang {
			out = append(out, w)
		}
	}
	return out
}

// tick logs msg every 30s until done is closed.
func tick(done <-chan struct{}, start time.Time, msg string) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			logger.Info(msg, "elapsed", time.Since(start).Round(time.Second))
		}
	}
}

// flatten turns a metrics map into sorted key/value log arguments.
func flatten(m map[string]any) []any {
	out := make([]any, 0, 2*len(m))
	for _, k := range sortedKeys(m) {
		out = append(out, k, m[k])
	}
	return out
}

// DryRun runs only the census and work-list determination and returns what
// would be indexed without making any changes.
func (idx *Indexer) DryRun(ctx context.Context) error {
	censusResult, err := census.WalkProjects(idx.repo, idx.cfg, idx.python)
	if err != nil {
		return fmt.Errorf("indexer: census: %w", err)
	}

	fmt.Printf("Census: %d handwritten, %d test, %d generated, %d excluded\n",
		censusResult.Handwritten, censusResult.Test, censusResult.Generated, censusResult.Excluded)
	logSkipped(censusResult.Skipped)
	logWarnings(censusResult.Warnings)

	candidates := supportedCandidates(censusResult.Files)

	var newFiles, changedFiles, unchangedFiles int
	for _, c := range candidates {
		existing, err := idx.db.GetFileByPath(ctx, c.RelPath)
		if err != nil {
			return fmt.Errorf("indexer: checking file %s: %w", c.RelPath, err)
		}
		if existing == nil {
			newFiles++
			fmt.Printf("  NEW      %s\n", c.RelPath)
		} else if existing.Checksum != c.Checksum {
			changedFiles++
			fmt.Printf("  CHANGED  %s\n", c.RelPath)
		} else {
			unchangedFiles++
		}
	}

	fmt.Printf("\nSummary: %d new, %d changed, %d unchanged\n", newFiles, changedFiles, unchangedFiles)
	return nil
}

// supportedCandidates returns the handwritten (non-test, non-generated)
// Go, C# and Python files: the code stage's candidates.
func supportedCandidates(files []census.FileEntry) []census.FileEntry {
	var out []census.FileEntry
	for _, f := range files {
		switch f.Language {
		case classifier.LangGo, classifier.LangCSharp, classifier.LangPython:
		default:
			continue
		}
		if f.Classification.IsTest || f.Classification.IsGenerated {
			continue
		}
		out = append(out, f)
	}
	return out
}

// logSkipped warns about source files the census could not read as text.
func logSkipped(skipped []census.SkippedFile) {
	for _, s := range skipped {
		logger.Warn("skipping source file", "path", s.RelPath, "reason", s.Reason)
	}
}

// logWarnings warns about declared Python import roots without effect.
func logWarnings(warnings []string) {
	for _, w := range warnings {
		logger.Warn(w)
	}
}

// gitOutput runs a git command in the repo directory and returns trimmed stdout.
func gitOutput(repoPath string, args ...string) (string, error) {
	cmd := gitenv.Command(context.Background(), repoPath, args...)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// relativeToRepo computes the path of absPath relative to repoPath.
func relativeToRepo(repoPath, absPath string) (string, error) {
	// go/packages yields absolute file paths, while repoPath may be relative
	// (e.g. the documented `REPO=.` demo). Resolve repoPath to an absolute
	// path first so the prefix strip below matches; otherwise every parsed
	// file is dropped and the index ends up empty.
	if abs, err := filepath.Abs(repoPath); err == nil {
		repoPath = abs
	}
	// filepath.Rel can be used but for safety we do a simple prefix strip.
	repoPath = strings.TrimSuffix(repoPath, "/") + "/"
	if strings.HasPrefix(absPath, repoPath) {
		return absPath[len(repoPath):], nil
	}
	return "", fmt.Errorf("path %s not under repo %s", absPath, repoPath)
}

// goScip builds the SCIP id of a Go definition: "go . <dir> . <name>" for a
// function or type (recv == ""), "go . <dir> . <recv>.<name>()" for a method.
func goScip(dir, recv, name string) string {
	if recv == "" {
		return fmt.Sprintf("go . %s . %s", dir, name)
	}
	return fmt.Sprintf("go . %s . %s.%s()", dir, recv, name)
}

// toSymbolRecord maps a parsed symbol in the file at repo-relative path rp
// to its storage row. Language, Exported and Roles come from the parser.
// A symbol without a Scip identifier (Go) gets the Go form built from the
// file's directory: "go . <dir> . <Name>" or "go . <dir> . <Recv>.<Name>()".
func toSymbolRecord(fileID int64, rp string, s parser.Symbol) storage.SymbolRecord {
	var recv *string
	if s.Receiver != "" {
		r := s.Receiver
		recv = &r
	}
	var doc *string
	if s.DocComment != "" {
		d := s.DocComment
		doc = &d
	}

	scip := s.Scip
	if scip == "" {
		recvName := ""
		if s.Kind == "method" {
			recvName = s.Receiver
		}
		scip = goScip(filepath.Dir(rp), recvName, s.Name)
	}

	return storage.SymbolRecord{
		FileID:      fileID,
		Name:        s.Name,
		Kind:        s.Kind,
		PackageName: s.Package,
		Receiver:    recv,
		Signature:   s.Signature,
		DocComment:  doc,
		LineStart:   s.LineStart,
		LineEnd:     s.LineEnd,
		Checksum:    sha256Hex(s.Body),
		ScipSymbol:  &scip,
		Roles:       s.Roles,
		Language:    s.Language,
		Exported:    s.Exported,
		Abstract:    s.Abstract,
	}
}

// sha256Hex returns the hex SHA-256 digest of s.
func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return fmt.Sprintf("%x", h)
}

// edgeProvenance returns (provenance, confidence_class) for an edge type
// emitted by the Go graph builder. CHA-derived call edges are over-
// approximate so they are classed as 'inferred'; type-checker facts
// (implements, imports) are 'extracted'.
func edgeProvenance(edgeType string) (string, string) {
	switch edgeType {
	case "calls":
		return "callgraph", "inferred"
	case "implements", "imports":
		return "parser", "extracted"
	default:
		return "", ""
	}
}
