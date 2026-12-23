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
		if e.EdgeType != resolve.EdgeCalls || e.ConfidenceClass != resolve.ClassInferred || e.NarrowedBy == resolve.StepDeclared {
			continue // a declared call may run another body: the query-time join follows it
		}
		if shared[e.Language][e.SourceScip] || shared[e.Language][e.TargetScip] {
			continue
		}
		out = append(out, e)
	}
	return out
}

// dataLinks are the resolver's inputs to the data step: the hop edges the
// recogniser follows, and the member's outbound calls and Python re-exports.
type dataLinks struct {
	hops      []resolve.Edge
	outbound  []resolve.Outbound
	reexports []resolve.Reexport
}

// dataStep recognises data access in the C#/Python parse and replaces the
// member's data_access rows (data-model.md § Lifecycle per code run, steps
// 3–5) and its outbound calls, re-exports and data_excluded flags (spec 004
// R9). It returns the run's
// metrics.data, or nil when the workspace declares no data: then rows left by
// an earlier declaration are cleared instead.
func (idx *Indexer) dataStep(ctx context.Context, files []syntax.FileResult, links dataLinks) (map[string]any, error) {
	if idx.data == nil {
		had, err := idx.db.ClearDataAccess(ctx)
		if err != nil {
			return nil, fmt.Errorf("indexer: clear data access: %w", err)
		}
		if had {
			logger.Info("data access: cleared rows of an earlier declaration")
		}
		hadLinks, err := idx.db.ClearDataLinks(ctx)
		if err != nil {
			return nil, fmt.Errorf("indexer: clear data links: %w", err)
		}
		if hadLinks {
			logger.Info("data links: cleared rows of an earlier declaration")
		}
		logger.Info("data access: no declaration, skipped")
		return nil, nil
	}

	start := time.Now()
	res := dataaccess.Recognise(files, links.hops, idx.data)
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

	outbound, reexports, excluded, err := idx.dataLinkRows(ctx, files, links)
	if err != nil {
		return nil, err
	}
	if err := idx.db.ReplaceDataLinks(ctx, outbound, reexports, excluded); err != nil {
		return nil, fmt.Errorf("indexer: store data links: %w", err)
	}

	m := dataMetrics(edges, res.MatchedDecls)
	m["outbound_calls"] = len(outbound)
	m["reexports"] = len(reexports)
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
	better := dataaccess.Preferred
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

// dataLinkRows maps the resolver's outbound calls and re-exports to storage
// rows and the excluded definitions to symbol ids. A call from a data-excluded
// definition or file, and a re-export in an excluded file, is dropped: an
// excluded copy (a vendored library) must not stand in for the real one
// (research R4). A symbol source maps by SCIP id among the stored rows of its
// language; one whose id several files declare, or without a row, is skipped
// and counted. Module-level code (no SCIP id) maps to its file row.
func (idx *Indexer) dataLinkRows(ctx context.Context, files []syntax.FileResult, links dataLinks) ([]storage.OutboundCall, []storage.PythonReexport, []int64, error) {
	exclSyms := dataaccess.Excluded(files, idx.data)
	exclFiles := dataaccess.ExcludedFiles(files, idx.data)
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
	for _, o := range links.outbound {
		if o.SourceScip == "" && !exclFiles[o.File] {
			filePaths = append(filePaths, filepath.FromSlash(o.File))
		}
	}
	fileIDs, err := idx.db.FileIDsByPaths(ctx, filePaths)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("indexer: file ids: %w", err)
	}

	var outbound []storage.OutboundCall
	noRow, sharedID := 0, 0
	for _, o := range links.outbound {
		row := storage.OutboundCall{Language: o.Language, Name: o.Name, Line: o.Line, Mode: o.Mode,
			Targets: o.Targets, LocalCandidates: o.LocalCandidates, BoundTypes: o.BoundTypes, Declared: o.Declared}
		if o.SourceScip == "" {
			if exclFiles[o.File] {
				continue
			}
			id, ok := fileIDs[filepath.FromSlash(o.File)]
			if !ok {
				noRow++
				continue
			}
			row.SourceType, row.SourceID = "file", id
		} else {
			if exclSyms[o.SourceScip] || exclFiles[o.File] {
				continue
			}
			if shared[o.Language][o.SourceScip] {
				sharedID++
				continue
			}
			ids, err := symbolIDs(o.Language)
			if err != nil {
				return nil, nil, nil, err
			}
			id, ok := ids[o.SourceScip]
			if !ok {
				noRow++
				continue
			}
			row.SourceType, row.SourceID = "symbol", id
		}
		outbound = append(outbound, row)
	}
	if noRow > 0 || sharedID > 0 {
		logger.Info("data links: skipped outbound calls", "no_source_row", noRow, "shared_scip", sharedID)
	}

	var reexports []storage.PythonReexport
	for _, r := range links.reexports {
		if exclFiles[r.File] {
			continue
		}
		reexports = append(reexports, storage.PythonReexport{Module: r.Module, Name: r.Name,
			TargetModule: r.TargetModule, TargetName: r.TargetName, FilePath: r.File, Line: r.Line})
	}

	// Excluded SCIP ids to symbol rows; an id several files declare has no
	// single row, so it is not flagged.
	var excluded []int64
	for _, lang := range []string{"csharp", "python"} {
		ids, err := symbolIDs(lang)
		if err != nil {
			return nil, nil, nil, err
		}
		for scip := range exclSyms {
			if id, ok := ids[scip]; ok && !shared[lang][scip] {
				excluded = append(excluded, id)
			}
		}
	}
	return outbound, reexports, excluded, nil
}
