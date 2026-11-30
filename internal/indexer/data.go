package indexer

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// Edge types and confidences of data-access edges (data-model.md § Edges
// written by the recogniser).
const (
	edgeReadsTable      = "reads_table"
	edgeWritesTable     = "writes_table"
	edgeReferencesTable = "references_table"

	confidenceExtracted = 1.0
	confidenceInferred  = 0.8
)

// hopCalls keeps the resolver edges the recogniser follows for helper hops:
// inferred calls edges whose endpoints are not declared by more than one
// file (the same filter resolveSyntaxEdges applies before storing).
func hopCalls(edges []resolve.Edge, shared map[string]map[string]bool) []resolve.Edge {
	var out []resolve.Edge
	for _, e := range edges {
		if e.EdgeType != resolve.EdgeCalls || e.ConfidenceClass != resolve.ClassInferred {
			continue
		}
		if shared[e.Language][e.SourceScip] || shared[e.Language][e.TargetScip] {
			continue
		}
		out = append(out, e)
	}
	return out
}

// dataStep recognises data access in the C#/Python parse and replaces the
// member's data_access rows (data-model.md § Lifecycle per code run, steps
// 3–5). calls are this run's hop edges (hopCalls). It returns the run's
// metrics.data, or nil when the workspace declares no data: then rows left by
// an earlier declaration are cleared instead.
func (idx *Indexer) dataStep(ctx context.Context, files []syntax.FileResult, calls []resolve.Edge) (map[string]any, error) {
	if idx.data == nil {
		had, err := idx.db.ClearDataAccess(ctx)
		if err != nil {
			return nil, fmt.Errorf("indexer: clear data access: %w", err)
		}
		if had {
			logger.Info("data access: cleared rows of an earlier declaration")
		}
		logger.Info("data access: no declaration, skipped")
		return nil, nil
	}

	start := time.Now()
	res := dataaccess.Recognise(files, calls, idx.data)
	edges, err := idx.dataEdges(ctx, files, res.Accesses)
	if err != nil {
		return nil, err
	}
	nodes := make([]storage.DataNode, 0, len(edges))
	for _, e := range edges {
		nodes = append(nodes, e.Node) // ReplaceDataAccess skips duplicates
	}
	values := make([]storage.CatalogValue, len(res.CatalogValues))
	for i, v := range res.CatalogValues {
		values[i] = storage.CatalogValue{Catalog: v.Catalog, Member: v.Member, Value: v.Value, FilePath: v.File, Line: v.Line}
	}
	if err := idx.db.ReplaceDataAccess(ctx, nodes, values, edges); err != nil {
		return nil, fmt.Errorf("indexer: store data access: %w", err)
	}

	m := dataMetrics(edges, res.MatchedDecls)
	logger.Info("data access", append(flatten(m), "elapsed", time.Since(start).Round(time.Millisecond))...)
	return m, nil
}

// dataMetrics counts the stored edges by class, references_table edges
// apart, and lists the declaration ids that matched (metrics.data).
func dataMetrics(edges []storage.DataEdge, matched []string) map[string]any {
	byClass := map[string]int{}
	refs := 0
	for _, e := range edges {
		byClass[e.ConfidenceClass]++
		if e.EdgeType == edgeReferencesTable {
			refs++
		}
	}
	if matched == nil {
		matched = []string{}
	}
	return map[string]any{
		"accesses":      len(edges),
		"extracted":     byClass[dataaccess.ClassExtracted],
		"inferred":      byClass[dataaccess.ClassInferred],
		"ambiguous":     byClass[dataaccess.ClassAmbiguous],
		"references":    refs,
		"matched_decls": matched,
	}
}

// dataEdges maps accesses to edges: a symbol source by its SCIP id among the
// stored definition rows of its language, a file source by path. An access
// whose source has no row, or whose SCIP id more than one file declares, is
// skipped and counted. readwrite yields a read and a write edge; one edge is
// kept per (source, node, edge type), a direct one over an inferred one, then
// the smallest line; a reference is dropped when that source reads or writes
// the node.
func (idx *Indexer) dataEdges(ctx context.Context, files []syntax.FileResult, accesses []dataaccess.Access) ([]storage.DataEdge, error) {
	byPath := make(map[string]*syntax.FileResult, len(files))
	for i := range files {
		byPath[files[i].Path] = &files[i]
	}
	shared := sharedScips(files)

	symIDs := map[string]map[string]int64{}
	symbolIDs := func(lang string) (map[string]int64, error) {
		if m, ok := symIDs[lang]; ok {
			return m, nil
		}
		m, err := idx.db.GetSymbolIDsByLanguage(ctx, lang)
		if err != nil {
			return nil, fmt.Errorf("indexer: symbol ids for %s: %w", lang, err)
		}
		symIDs[lang] = m
		return m, nil
	}
	var filePaths []string
	for _, a := range accesses {
		if a.FromSymbol < 0 {
			filePaths = append(filePaths, filepath.FromSlash(a.File))
		}
	}
	fileIDs, err := idx.db.FileIDsByPaths(ctx, filePaths)
	if err != nil {
		return nil, fmt.Errorf("indexer: file ids: %w", err)
	}

	type edgeKey struct {
		srcType  string
		srcID    int64
		node     storage.DataNode
		edgeType string
	}
	type candidate struct {
		edge   storage.DataEdge
		access dataaccess.Access
	}
	better := func(a, b dataaccess.Access) bool { // a preferred over b
		if (a.Class == dataaccess.ClassInferred) != (b.Class == dataaccess.ClassInferred) {
			return b.Class == dataaccess.ClassInferred
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Hops < b.Hops
	}
	index := map[edgeKey]int{}
	var kept []candidate
	noRow, sharedID := 0, 0
	for _, a := range accesses {
		srcType, srcID := "file", int64(0)
		if a.FromSymbol < 0 {
			id, ok := fileIDs[filepath.FromSlash(a.File)]
			if !ok {
				noRow++
				continue
			}
			srcID = id
		} else {
			fr := byPath[a.File]
			if fr == nil || a.FromSymbol >= len(fr.Symbols) {
				noRow++
				continue
			}
			scip := fr.Symbols[a.FromSymbol].Scip
			if shared[fr.Language][scip] {
				sharedID++
				continue
			}
			ids, err := symbolIDs(fr.Language)
			if err != nil {
				return nil, err
			}
			id, ok := ids[scip]
			if !ok {
				noRow++
				continue
			}
			srcType, srcID = "symbol", id
		}
		node := storage.DataNode{Kind: a.Node.Kind, Database: a.Node.Database, Name: a.Node.Name,
			Catalog: a.Node.Catalog, Member: a.Node.Member}
		for _, et := range dataEdgeTypes(a.Direction) {
			e := storage.DataEdge{
				SourceType: srcType, SourceID: srcID, Node: node, EdgeType: et,
				ConfidenceClass: a.Class, Confidence: dataConfidence(a), Properties: dataProperties(a),
			}
			k := edgeKey{srcType, srcID, node, et}
			if i, ok := index[k]; ok {
				if better(a, kept[i].access) {
					kept[i] = candidate{e, a}
				}
				continue
			}
			index[k] = len(kept)
			kept = append(kept, candidate{e, a})
		}
	}
	if noRow > 0 || sharedID > 0 {
		logger.Info("data access: skipped accesses", "no_source_row", noRow, "shared_scip", sharedID)
	}

	type srcNode struct {
		srcType string
		srcID   int64
		node    storage.DataNode
	}
	accessed := map[srcNode]bool{}
	for _, c := range kept {
		if c.edge.EdgeType != edgeReferencesTable {
			accessed[srcNode{c.edge.SourceType, c.edge.SourceID, c.edge.Node}] = true
		}
	}
	out := make([]storage.DataEdge, 0, len(kept))
	for _, c := range kept {
		if c.edge.EdgeType == edgeReferencesTable && accessed[srcNode{c.edge.SourceType, c.edge.SourceID, c.edge.Node}] {
			continue
		}
		out = append(out, c.edge)
	}
	return out, nil
}

// dataEdgeTypes maps an access direction to its edge types.
func dataEdgeTypes(direction string) []string {
	switch direction {
	case dataaccess.DirRead:
		return []string{edgeReadsTable}
	case dataaccess.DirWrite:
		return []string{edgeWritesTable}
	case dataaccess.DirReadWrite:
		return []string{edgeReadsTable, edgeWritesTable}
	case dataaccess.DirReference:
		return []string{edgeReferencesTable}
	}
	return nil
}

// dataConfidence is 1.0 extracted, 0.8 inferred and 1/n ambiguous, n being
// the number of candidate databases (1 when the database is unknown).
func dataConfidence(a dataaccess.Access) float64 {
	switch a.Class {
	case dataaccess.ClassInferred:
		return confidenceInferred
	case dataaccess.ClassAmbiguous:
		if n := len(a.CandidateDatabases); n > 1 {
			return 1 / float64(n)
		}
		return 1
	}
	return confidenceExtracted
}

// dataProperties is the edge's properties: line, plus via, via_scip and hops
// for an inferred access and candidate_databases for an ambiguous one.
func dataProperties(a dataaccess.Access) map[string]any {
	p := map[string]any{"line": a.Line}
	if a.Class == dataaccess.ClassInferred {
		p["via"] = a.Via
		p["via_scip"] = a.ViaScip
		p["hops"] = a.Hops
	}
	if a.Class == dataaccess.ClassAmbiguous && len(a.CandidateDatabases) > 0 {
		p["candidate_databases"] = a.CandidateDatabases
	}
	return p
}
