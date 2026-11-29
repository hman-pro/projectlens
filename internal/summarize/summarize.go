package summarize

import (
	"context"
	"fmt"
	"time"

	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/summaries"
)

// Stats holds the counters produced by a single SummarizeMissing run.
type Stats struct {
	Packages  int
	Summaries int
	Tokens    int
}

// SummarizeMissing finds packages without summaries and generates them.
// Returns Stats describing the run.
func SummarizeMissing(ctx context.Context, db *storage.DB, summarizer summaries.PackageSummarizer) (Stats, error) {
	startTime := time.Now()
	logger.Step("Summarize missing packages")

	allPackages, err := db.GetDistinctPackageNames(ctx)
	if err != nil {
		return Stats{}, fmt.Errorf("summarize: get packages: %w", err)
	}

	existing, err := db.GetAllSummaryPackageNames(ctx)
	if err != nil {
		return Stats{}, fmt.Errorf("summarize: get existing summaries: %w", err)
	}

	missing := missingPackages(allPackages, existing)

	if len(missing) == 0 {
		logger.Info("all packages already have summaries — nothing to do")
		return Stats{Packages: len(allPackages)}, nil
	}

	logger.Info("found packages missing summaries", "count", len(missing))

	summarized := 0
	for i, key := range missing {
		pkgName := key.Package
		logger.Progress("summarizing packages", i+1, len(missing), "language", key.Language, "package", pkgName)

		syms, err := db.GetSymbolsByPackage(ctx, key.Language, pkgName)
		if err != nil {
			logger.Warn("could not get symbols", "package", pkgName, "err", err)
			continue
		}

		sigs := exportedSignatures(syms)

		if len(sigs) == 0 {
			rec := &storage.SummaryRecord{
				Language:     key.Language,
				PackageName:  pkgName,
				SummaryText:  "Package has no exported symbols.",
				ModelVersion: "heuristic",
			}
			if err := db.UpsertSummary(ctx, rec); err == nil {
				summarized++
			}
			continue
		}

		summary, err := summarizer.GeneratePackageSummary(ctx, key.Language, pkgName, sigs)
		if err != nil {
			logger.Warn("could not summarize package", "package", pkgName, "err", err)
			continue
		}

		rec := &storage.SummaryRecord{
			Language:     key.Language,
			PackageName:  pkgName,
			SummaryText:  summary,
			ModelVersion: "llm",
		}
		if err := db.UpsertSummary(ctx, rec); err != nil {
			logger.Warn("could not store summary", "package", pkgName, "err", err)
			continue
		}
		summarized++
	}

	logger.Info("summarized packages", "count", summarized, "elapsed", time.Since(startTime).Round(time.Millisecond))
	return Stats{
		Packages:  len(allPackages),
		Summaries: summarized,
	}, nil
}

// missingPackages returns the (language, package) pairs in all that have no
// summary in existing, in all's order.
func missingPackages(all, existing []storage.PackageKey) []storage.PackageKey {
	have := make(map[storage.PackageKey]bool, len(existing))
	for _, k := range existing {
		have[k] = true
	}
	var missing []storage.PackageKey
	for _, k := range all {
		if !have[k] {
			missing = append(missing, k)
		}
	}
	return missing
}

// exportedSignatures returns the signatures of the symbols stored as
// exported, falling back to "<kind> <name>" when a signature is empty.
func exportedSignatures(syms []storage.SymbolRecord) []string {
	var sigs []string
	for _, s := range syms {
		if !s.Exported {
			continue
		}
		sig := s.Signature
		if sig == "" {
			sig = s.Kind + " " + s.Name
		}
		sigs = append(sigs, sig)
	}
	return sigs
}
