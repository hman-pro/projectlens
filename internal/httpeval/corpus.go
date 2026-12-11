package httpeval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/storage"
)

// MemberSource is one workspace member: its checkout root and its scoped
// storage pool. The command opens the pool; LoadCorpus only reads from it.
type MemberSource struct {
	Slug, Root string
	DB         *storage.DB
}

// CorpusStats counts what LoadCorpus skipped; it feeds the report totals.
type CorpusStats struct {
	FilesSkippedChanged int // checkout text differs from the indexed checksum
	FilesSkippedMissing int // indexed file not readable in the checkout
	ConfigDropped       int // config values dropped by the secret-key rule
}

// Corpus is the text of every member's indexed source files, the redacted
// config values, and the call sites of wrapper symbols.
type Corpus struct {
	Files    []FileText
	Config   []ConfigValue
	Stats    CorpusStats
	Warnings []string
	// Redactor is the single redactor for the run; BuildCallers and the
	// report counts use it.
	Redactor *Redactor

	index map[[2]string]int
	sites map[symKey][]CallSite
}

// symKey identifies a symbol within a member.
type symKey struct {
	Member string
	ID     int64
}

// file returns the corpus file for a member and path.
func (c *Corpus) file(member, path string) (FileText, bool) {
	if c.index == nil || len(c.index) != len(c.Files) {
		c.index = make(map[[2]string]int, len(c.Files))
		for i, f := range c.Files {
			c.index[[2]string{f.Member, f.Path}] = i
		}
	}
	i, ok := c.index[[2]string{member, path}]
	if !ok {
		return FileText{}, false
	}
	return c.Files[i], true
}

// CallersOf returns the call sites of a wrapper symbol (loaded from the call
// graph, one per caller symbol). Symbols that no raw call wraps have none.
func (c *Corpus) CallersOf(member string, symbolID int64) []CallSite {
	return c.sites[symKey{member, symbolID}]
}

// LoadCorpus reads every member's indexed, non-test, non-generated source
// files from its checkout. A file that is missing, or whose SHA-256 differs
// from the indexed checksum (so index line numbers would be wrong), is
// skipped and counted. Config values arrive redacted from ReadConfig.
func LoadCorpus(ctx context.Context, members []MemberSource, red *Redactor) (*Corpus, error) {
	if red == nil {
		red = NewRedactor()
	}
	c := &Corpus{Redactor: red, sites: map[symKey][]CallSite{}}
	for _, m := range members {
		if err := c.loadMember(ctx, m); err != nil {
			return nil, fmt.Errorf("load corpus: member %s: %w", m.Slug, err)
		}
	}
	return c, nil
}

func supportedLanguage(l string) bool {
	return l == classifier.LangGo || l == classifier.LangCSharp || l == classifier.LangPython
}

func (c *Corpus) loadMember(ctx context.Context, m MemberSource) error {
	recs, err := m.DB.ListFiles(ctx)
	if err != nil {
		return fmt.Errorf("list files: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(m.Root)
	if err != nil {
		return fmt.Errorf("resolve root: %w", err)
	}
	first := len(c.Files)
	for _, r := range recs {
		if r.IsTest || r.IsGenerated || !supportedLanguage(r.Language) {
			continue
		}
		text, ok := readCheckout(realRoot, r.Path)
		if !ok {
			c.Stats.FilesSkippedMissing++
			continue
		}
		sum := sha256.Sum256(text)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), r.Checksum) {
			c.Stats.FilesSkippedChanged++
			continue
		}
		syms, err := m.DB.GetSymbolsByFileID(ctx, r.ID)
		if err != nil {
			return fmt.Errorf("symbols of %s: %w", r.Path, err)
		}
		f := FileText{Member: m.Slug, Path: r.Path, Language: r.Language, Lines: splitLines(string(text))}
		for _, s := range syms {
			span := SymbolSpan{ID: s.ID, Name: s.Name, Signature: s.Signature, Start: s.LineStart, End: s.LineEnd}
			if s.ScipSymbol != nil {
				span.Scip = *s.ScipSymbol
			}
			f.Symbols = append(f.Symbols, span)
		}
		c.Files = append(c.Files, f)
	}

	vals, dropped, err := ReadConfig(ctx, m.Slug, m.Root, c.Redactor)
	switch {
	case errors.Is(err, ErrNotWorkTree):
		c.Warnings = append(c.Warnings, fmt.Sprintf("member %s: not a git work tree, no configuration read", m.Slug))
	case err != nil:
		return fmt.Errorf("read config: %w", err)
	}
	c.Config = append(c.Config, vals...)
	c.Stats.ConfigDropped += dropped

	return c.loadCallSites(ctx, m, c.Files[first:])
}

// loadCallSites loads the call sites of every symbol that wraps an HTTP call.
func (c *Corpus) loadCallSites(ctx context.Context, m MemberSource, files []FileText) error {
	var raw []RawCall
	for _, f := range files {
		raw = append(raw, ExtractCalls(f)...)
	}
	ids := WrapperSymbolIDs(raw)
	if len(ids) == 0 {
		return nil
	}
	rows, err := m.DB.CallSitesInto(ctx, ids)
	if err != nil {
		return fmt.Errorf("call sites: %w", err)
	}
	byPath := map[string]FileText{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	// One site per (wrapper, caller symbol). A site is ambiguous when any of
	// its edges is: the first row's class alone would depend on row order.
	ambiguous := map[[2]int64]bool{}
	for _, r := range rows {
		if r.ConfidenceClass == "ambiguous" {
			ambiguous[[2]int64{r.TargetID, r.Other.ID}] = true
		}
	}
	seen := map[[2]int64]bool{}
	for _, r := range rows {
		f, ok := byPath[r.Other.FilePath]
		if !ok || seen[[2]int64{r.TargetID, r.Other.ID}] {
			continue
		}
		var span SymbolSpan
		found := false
		for _, s := range f.Symbols {
			if s.ID == r.Other.ID {
				span, found = s, true
				break
			}
		}
		if !found {
			continue
		}
		seen[[2]int64{r.TargetID, r.Other.ID}] = true
		k := symKey{m.Slug, r.TargetID}
		c.sites[k] = append(c.sites[k], CallSite{Member: m.Slug, Caller: span, File: f.Path, Line: r.Line,
			Ambiguous: ambiguous[[2]int64{r.TargetID, r.Other.ID}]})
	}
	for _, s := range c.sites {
		sort.SliceStable(s, func(i, j int) bool {
			if s[i].File != s[j].File {
				return s[i].File < s[j].File
			}
			if s[i].Line != s[j].Line {
				return s[i].Line < s[j].Line
			}
			return s[i].Caller.ID < s[j].Caller.ID
		})
	}
	return nil
}

// readCheckout reads an indexed path from the checkout. It refuses paths that
// leave the root, directly or through symlinks.
func readCheckout(realRoot, rel string) ([]byte, bool) {
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return nil, false
	}
	full := filepath.Join(realRoot, filepath.FromSlash(rel))
	if !underRoot(realRoot, full) {
		return nil, false
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return nil, false
	}
	return b, true
}

// splitLines splits text into lines without line terminators; a final newline
// does not add an empty line.
func splitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}
