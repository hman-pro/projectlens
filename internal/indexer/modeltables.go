package indexer

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hman-pro/projectlens/internal/census"
	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/dataaccess/efcore"
	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/csharp"
)

// modelTablesCurrent reports whether the member's stored model facts need no
// refresh: they are of this version and read from the same snapshots, which
// the work list does not know as they are generated code.
func (idx *Indexer) modelTablesCurrent(ctx context.Context, snapshots []string) (bool, error) {
	m, _, err := idx.db.ModelTablesMeta(ctx)
	if err != nil {
		return false, fmt.Errorf("indexer: %w", err)
	}
	return m.Current() && m.Metrics["snapshots"] == idx.snapshotDigest(snapshots), nil
}

// modelSnapshots returns the paths of EF Core's model snapshots, sorted. They
// are generated code, so they are no candidates of the code stage.
func modelSnapshots(files []census.FileEntry) []string {
	var out []string
	for _, f := range files {
		if f.Language == classifier.LangCSharp && !f.Classification.IsTest && strings.HasSuffix(f.RelPath, "ModelSnapshot.cs") {
			out = append(out, filepath.ToSlash(f.RelPath))
		}
	}
	slices.Sort(out)
	return out
}

// snapshotDigest identifies the snapshots' contents; "" when there are none.
func (idx *Indexer) snapshotDigest(snapshots []string) string {
	if len(snapshots) == 0 {
		return ""
	}
	h := sha256.New()
	for _, p := range snapshots {
		src, err := idx.source(p)
		fmt.Fprintf(h, "%s\x00%d\x00%t\x00", p, len(src), err == nil)
		h.Write(src)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (idx *Indexer) source(rel string) ([]byte, error) {
	return os.ReadFile(filepath.Join(idx.repo, filepath.FromSlash(rel)))
}

// recogniseModels runs the reader of each ORM over the member's parse.
func (idx *Indexer) recogniseModels(files []syntax.FileResult, snapshots []string) (dataaccess.ORMResult, error) {
	res := dataaccess.RecogniseModels(files, idx.ambiguityCap)
	if len(snapshots) == 0 && !slices.ContainsFunc(files, func(f syntax.FileResult) bool { return f.Language == classifier.LangCSharp }) {
		return res, nil
	}
	trees, err := csharp.NewTreeParser()
	if err != nil {
		return res, fmt.Errorf("indexer: C# trees: %w", err)
	}
	defer trees.Close()
	return res.Merge(efcore.Recognise(efcore.Input{
		Files: files, Snapshots: snapshots, Source: idx.source, Parse: trees.Parse, AmbiguityCap: idx.ambiguityCap,
	})), nil
}

// checkMigrated fails when the storage schema lacks the newest tables a code
// run writes. It does not migrate: that is `lens migrate`'s job.
func (idx *Indexer) checkMigrated(ctx context.Context) error {
	if ok, err := idx.db.ModelTablesMigrated(ctx); err != nil {
		return fmt.Errorf("indexer: %w", err)
	} else if !ok {
		return errors.New("indexer: the schema is not migrated (migration 017): run `lens migrate`")
	}
	return nil
}

// modelTablesStep replaces the member's mapped tables, models and orm edges
// with those of the C#/Python parse and of EF Core's snapshots (spec 013
// research R7, spec 014 plan). It needs no data declaration, and a
// declaration's exclusions do not apply to it (spec 013 FR-013).
func (idx *Indexer) modelTablesStep(ctx context.Context, files []syntax.FileResult, snapshots []string) error {
	start := time.Now()
	res, err := idx.recogniseModels(files, snapshots)
	if err != nil {
		return err
	}
	edges, err := idx.modelEdges(ctx, files, res.Accesses)
	if err != nil {
		return err
	}

	facts := storage.ModelTablesFacts{Version: storage.ModelTablesVersion, Edges: edges}
	tables := map[string]bool{}
	unreadable := 0
	for _, m := range res.Models {
		facts.Models = append(facts.Models, storage.MappedModel{Framework: m.Framework, Model: m.Model,
			Table: m.Table, NameSource: m.NameSource, FilePath: m.File, Line: m.Line})
		if m.Table == "" {
			unreadable++
		} else {
			tables[m.Table] = true
		}
	}
	facts.Metrics = map[string]any{"tables": len(tables), "models_without_table": unreadable,
		"accesses": len(edges), "unattached": res.Unattached, "snapshots": idx.snapshotDigest(snapshots)}
	if err := idx.db.ReplaceModelTables(ctx, facts); err != nil {
		return fmt.Errorf("indexer: store model tables: %w", err)
	}
	logged := maps.Clone(facts.Metrics)
	logged["snapshots"] = len(snapshots)
	logger.Info("stored model tables", append(flatten(logged), "elapsed", time.Since(start).Round(time.Millisecond))...)
	return nil
}

// modelClassRank orders the accesses of one source to one table, most
// certain first. Unlike a data access, an ambiguous one does not know its
// table, so it ranks below an inferred one.
var modelClassRank = map[string]int{dataaccess.ClassExtracted: 0, dataaccess.ClassInferred: 1, dataaccess.ClassAmbiguous: 2}

// compareTableAccess puts the access whose edge is kept first: the most
// certain, then the fewest candidates, then the smallest line.
func compareTableAccess(a, b dataaccess.TableAccess) int {
	return cmp.Or(
		cmp.Compare(modelClassRank[a.Class], modelClassRank[b.Class]),
		cmp.Compare(a.Candidates, b.Candidates),
		cmp.Compare(a.Line, b.Line),
		cmp.Compare(a.Via, b.Via),
	)
}

// modelEdges maps accesses to orm edges, one per (source, table, edge type).
// readwrite yields a read and a write edge, and a reference is dropped when
// its source reads or writes the table, as for data access. An access whose
// source is not stored is skipped and counted.
func (idx *Indexer) modelEdges(ctx context.Context, files []syntax.FileResult, accesses []dataaccess.TableAccess) ([]storage.TableEdge, error) {
	var modulePaths []string
	for _, a := range accesses {
		if a.FromSymbol < 0 {
			modulePaths = append(modulePaths, a.File)
		}
	}
	sources, err := idx.newSources(ctx, files, modulePaths)
	if err != nil {
		return nil, err
	}

	type sourceTable struct {
		srcType string
		srcID   int64
		table   string
	}
	type edgeKey struct {
		sourceTable
		edgeType string
	}
	sorted := slices.Clone(accesses)
	slices.SortStableFunc(sorted, compareTableAccess)
	seen := map[edgeKey]bool{}
	accessed := map[sourceTable]bool{}
	classes := map[sourceTable]*forClasses{}
	var kept []storage.TableEdge
	for _, a := range sorted {
		srcType, srcID, ok, err := sources.of(ctx, a.File, a.FromSymbol)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		st := sourceTable{srcType, srcID, a.Table}
		if classes[st] == nil {
			classes[st] = &forClasses{}
		}
		classes[st].add(a.For)
		for _, et := range dataEdgeTypes(a.Direction) {
			k := edgeKey{st, et}
			if seen[k] {
				continue
			}
			seen[k] = true
			if et != edgeReferencesTable {
				accessed[k.sourceTable] = true
			}
			kept = append(kept, storage.TableEdge{SourceType: srcType, SourceID: srcID, Table: a.Table, EdgeType: et,
				ConfidenceClass: a.Class, Confidence: modelConfidence(a), Properties: modelProperties(a)})
		}
	}
	sources.logSkipped("model tables: skipped accesses")
	for _, e := range kept {
		if c := classes[sourceTable{e.SourceType, e.SourceID, e.Table}]; !c.own {
			e.Properties["for_classes"] = c.names
		}
	}
	return slices.DeleteFunc(kept, func(e storage.TableEdge) bool {
		return e.EdgeType == edgeReferencesTable && accessed[sourceTable{e.SourceType, e.SourceID, e.Table}]
	}), nil
}

// forClasses are the classes a function touches a table for (spec 015 FR-013).
type forClasses struct {
	names []string // sorted
	own   bool     // it also touches the table for itself: no class is named
}

func (c *forClasses) add(names []string) {
	c.own = c.own || len(names) == 0
	for _, n := range names {
		if i, ok := slices.BinarySearch(c.names, n); !ok {
			c.names = slices.Insert(c.names, i, n)
		}
	}
}

// modelConfidence is 1.0 extracted, 0.8 inferred and 1/n ambiguous, n being
// the number of candidate tables.
func modelConfidence(a dataaccess.TableAccess) float64 {
	switch a.Class {
	case dataaccess.ClassInferred:
		return confidenceInferred
	case dataaccess.ClassAmbiguous:
		return 1 / float64(max(a.Candidates, 1))
	}
	return confidenceExtracted
}

// modelProperties is the edge's properties: line, plus via and via_scip for
// an access through a project method. modelEdges adds for_classes.
func modelProperties(a dataaccess.TableAccess) map[string]any {
	p := map[string]any{"line": a.Line}
	if a.Via != "" {
		p["via"], p["via_scip"] = a.Via, a.ViaScip
	}
	return p
}
