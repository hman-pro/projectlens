package indexer

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// DispatchFactsVersion names what the stored dispatch facts mean (spec 012).
// A member with another version, or none, stores them again on its next code
// run, changed files or not.
const DispatchFactsVersion = "1"

// dispatchCurrent reports whether the member's stored facts need no refresh.
func (idx *Indexer) dispatchCurrent(ctx context.Context) (bool, error) {
	m, ok, err := idx.db.DispatchMeta(ctx)
	if err != nil {
		return false, fmt.Errorf("indexer: %w", err)
	}
	return ok && m.Version == DispatchFactsVersion, nil
}

// dispatchStep replaces the member's dispatch facts with those of one
// resolution pass (spec 012 research R3, R4). It runs right after the syntax
// edges and before the HTTP facts step, which reads the calls. A SCIP id that
// several files declare, or that has no row, is skipped, as for edges.
func (idx *Indexer) dispatchStep(ctx context.Context, files []syntax.FileResult, res resolve.Resolution) error {
	start := time.Now()
	shared := sharedScips(files)
	ids := map[string]map[string]int64{}
	skipped := 0
	id := func(lang, scip string) (int64, bool) {
		if shared[lang][scip] {
			return 0, false
		}
		v, ok := ids[lang][scip]
		return v, ok
	}
	all := func(lang string, scips []string) []int64 {
		var out []int64
		for _, s := range scips {
			if v, ok := id(lang, s); ok {
				out = append(out, v)
			} else {
				skipped++
			}
		}
		return out
	}
	if len(files) > 0 {
		for _, lang := range []string{"csharp", "python"} {
			m, err := idx.db.GetSymbolIDsByLanguage(ctx, lang)
			if err != nil {
				return fmt.Errorf("indexer: symbol ids for %s: %w", lang, err)
			}
			ids[lang] = m
		}
	}

	// With a data declaration the data step stores the re-exports, without
	// those of excluded files.
	facts := storage.DispatchFacts{Version: DispatchFactsVersion, KeepReexports: idx.data != nil && len(files) > 0}
	for _, b := range res.Bases {
		src, ok := id(b.Language, b.SourceScip)
		if !ok {
			skipped++
			continue
		}
		own := all(b.Language, b.Bases)
		facts.Bases = append(facts.Bases, storage.TypeBase{SourceID: src, Language: b.Language, Name: b.Name,
			BaseIDs: own, Targets: b.Targets, Guessed: b.Guessed || len(own) < len(b.Bases)})
	}

	facts.Explicit = map[int64]string{}
	for _, f := range files {
		for _, s := range f.Symbols {
			if s.ExplicitInterface == "" {
				continue
			}
			if v, ok := id(f.Language, s.Scip); ok {
				facts.Explicit[v] = s.ExplicitInterface
			}
		}
	}

	var paths []string
	for _, c := range res.AbstractCalls {
		if c.SourceScip == "" {
			paths = append(paths, filepath.FromSlash(c.File))
		}
	}
	fileIDs, err := idx.db.FileIDsByPaths(ctx, paths)
	if err != nil {
		return fmt.Errorf("indexer: file ids: %w", err)
	}
	for _, c := range res.AbstractCalls {
		row := storage.DispatchCall{SourceType: "symbol", Language: c.Language, Name: c.Name, Line: c.Line,
			TypeIDs: all(c.Language, c.Types), Targets: c.Targets, Types: c.TypeCount, NameCandidates: all(c.Language, c.Candidates)}
		var ok bool
		if c.SourceScip == "" {
			row.SourceType = "file"
			row.SourceID, ok = fileIDs[filepath.FromSlash(c.File)]
		} else {
			row.SourceID, ok = id(c.Language, c.SourceScip)
		}
		if !ok {
			skipped++
			continue
		}
		facts.Calls = append(facts.Calls, row)
	}
	for _, r := range res.Reexports {
		facts.Reexports = append(facts.Reexports, storage.PythonReexport{Module: r.Module, Name: r.Name,
			TargetModule: r.TargetModule, TargetName: r.TargetName, FilePath: r.File, Line: r.Line})
	}
	if err := idx.db.ReplaceDispatchFacts(ctx, facts); err != nil {
		return fmt.Errorf("indexer: store dispatch facts: %w", err)
	}
	logger.Info("stored dispatch facts", "bases", len(facts.Bases), "calls", len(facts.Calls), "skipped", skipped,
		"elapsed", time.Since(start).Round(time.Millisecond))
	return nil
}
