package indexer

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// sources maps the places a recogniser reports accesses in to the stored rows
// an edge starts from, and counts those it cannot map.
type sources struct {
	idx           *Indexer
	byPath        map[string]*syntax.FileResult
	shared        map[string]map[string]bool
	symIDs        map[string]map[string]int64
	fileIDs       map[string]int64
	noRow, sharID int
}

// newSources prepares the mapping; modulePaths are the files whose
// module-level code is a source.
func (idx *Indexer) newSources(ctx context.Context, files []syntax.FileResult, modulePaths []string) (*sources, error) {
	s := &sources{idx: idx, byPath: make(map[string]*syntax.FileResult, len(files)),
		shared: sharedScips(files), symIDs: map[string]map[string]int64{}}
	for i := range files {
		s.byPath[files[i].Path] = &files[i]
	}
	paths := make([]string, len(modulePaths))
	for i, p := range modulePaths {
		paths[i] = filepath.FromSlash(p)
	}
	var err error
	if s.fileIDs, err = idx.db.FileIDsByPaths(ctx, paths); err != nil {
		return nil, fmt.Errorf("indexer: file ids: %w", err)
	}
	return s, nil
}

// of returns the source of an access in symbol fromSymbol of file, or of its
// module-level code when fromSymbol is negative: a symbol by its SCIP id
// among the stored definition rows of its language, a file by path. ok is
// false when there is no row, or more than one file declares the SCIP id.
func (s *sources) of(ctx context.Context, file string, fromSymbol int) (srcType string, id int64, ok bool, err error) {
	if fromSymbol < 0 {
		if id, ok = s.fileIDs[filepath.FromSlash(file)]; !ok {
			s.noRow++
		}
		return "file", id, ok, nil
	}
	fr := s.byPath[file]
	if fr == nil || fromSymbol >= len(fr.Symbols) {
		s.noRow++
		return "", 0, false, nil
	}
	scip := fr.Symbols[fromSymbol].Scip
	if s.shared[fr.Language][scip] {
		s.sharID++
		return "", 0, false, nil
	}
	ids, loaded := s.symIDs[fr.Language]
	if !loaded {
		if ids, err = s.idx.db.GetSymbolIDsByLanguage(ctx, fr.Language); err != nil {
			return "", 0, false, fmt.Errorf("indexer: symbol ids for %s: %w", fr.Language, err)
		}
		s.symIDs[fr.Language] = ids
	}
	if id, ok = ids[scip]; !ok {
		s.noRow++
	}
	return "symbol", id, ok, nil
}

// logSkipped reports the accesses that had no source.
func (s *sources) logSkipped(msg string) {
	if s.noRow > 0 || s.sharID > 0 {
		logger.Info(msg, "no_source_row", s.noRow, "shared_scip", s.sharID)
	}
}
