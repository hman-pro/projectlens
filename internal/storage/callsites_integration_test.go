//go:build integration

package storage_test

import (
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func TestCallSitesInto(t *testing.T) {
	f := newLinksFixture(t)
	half := float32(0.5)
	prop := func(s string) *[]byte { b := []byte(s); return &b }
	mk := func(src, dst int64, prov, class, props string) storage.EdgeRecord {
		e := storage.EdgeRecord{SourceType: "symbol", SourceID: src, TargetType: "symbol", TargetID: dst, EdgeType: "calls",
			Confidence: &half, Provenance: prov, ConfidenceClass: class}
		if props != "" {
			e.Properties = prop(props)
		}
		return e
	}
	if err := f.db.InsertEdges(f.ctx, []storage.EdgeRecord{
		mk(f.load, f.helper, "callgraph", "inferred", `{"line": 3}`),
		mk(f.save, f.helper, "syntax", "ambiguous", `{"line": 5}`),
		mk(f.helper, f.load, "syntax", "ambiguous", `{"line": 1}`), // different target
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := f.db.CallSitesInto(f.ctx, []int64{f.helper})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	byID := map[int64]storage.CallEdgeRow{}
	for _, r := range rows {
		byID[r.SourceID] = r
	}
	if r := byID[f.load]; r.TargetID != f.helper || r.Line != 3 || r.Other.Name != "load" || r.Other.FilePath != "svc/repo.py" ||
		r.ConfidenceClass != "inferred" {
		t.Fatalf("callgraph row = %+v", r)
	}
	if r := byID[f.save]; r.Line != 5 || r.Other.Name != "save" || r.ConfidenceClass != "ambiguous" {
		t.Fatalf("ambiguous row = %+v", r)
	}
	if got, err := f.db.CallSitesInto(f.ctx, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty = %+v, %v", got, err)
	}
}
