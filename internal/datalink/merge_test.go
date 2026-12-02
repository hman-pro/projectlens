package datalink

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// stored is a stored line of source id into users.
func stored(id int64, edge, class string, line, hops int) storage.DataAccessLine {
	l := storage.DataAccessLine{
		NodeID: 9, Node: users, EdgeType: edge, Provenance: "data_access", ConfidenceClass: class,
		SourceType: "symbol", SourceID: id, SymbolName: fmt.Sprintf("s%d", id), FilePath: "src/svc.py", Line: line,
		Properties: map[string]any{"line": float64(line)},
	}
	if class == "inferred" {
		l.Properties["hops"] = float64(hops)
		l.Properties["via"] = "Local.helper"
	}
	return l
}

func linked(repo string, id int64, dir string, line, hops int) Linked {
	return Linked{
		Repo: repo, SourceType: "symbol", SourceID: id, SymbolName: fmt.Sprintf("s%d", id), FilePath: "src/svc.py",
		Line: line, NodeID: 3, Node: users, Direction: dir, Hops: hops, Via: "MainDb.find_user", ViaScip: "scip fu", ViaRepo: "shop-lib",
	}
}

func mergeString(m map[string][]storage.DataAccessLine) []string {
	var out []string
	for repo, ls := range m {
		for _, l := range ls {
			s := fmt.Sprintf("%s s%d %s %s @%d", repo, l.SourceID, l.EdgeType, l.ConfidenceClass, l.Line)
			if h, ok := l.Properties["hops"]; ok {
				s += fmt.Sprintf(" hops=%v", h)
			}
			if r, ok := l.Properties["via_repo"]; ok {
				s += fmt.Sprintf(" via_repo=%v", r)
			}
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func TestMerge(t *testing.T) {
	cases := []struct {
		name   string
		stored map[string][]storage.DataAccessLine
		linked []Linked
		want   []string
	}{
		{
			name:   "a direct (extracted) access beats a linked line with a smaller line",
			stored: map[string][]storage.DataAccessLine{"orders-svc": {stored(1, "reads_table", "extracted", 50, 0)}},
			linked: []Linked{linked("orders-svc", 1, "read", 10, 1)},
			want:   []string{"orders-svc s1 reads_table extracted @50"},
		},
		{
			name:   "ambiguous beats inferred",
			stored: map[string][]storage.DataAccessLine{"orders-svc": {stored(1, "reads_table", "ambiguous", 50, 0)}},
			linked: []Linked{linked("orders-svc", 1, "read", 10, 1)},
			want:   []string{"orders-svc s1 reads_table ambiguous @50"},
		},
		{
			name:   "a linked line with a smaller line beats a stored inferred one",
			stored: map[string][]storage.DataAccessLine{"orders-svc": {stored(1, "reads_table", "inferred", 30, 1)}},
			linked: []Linked{linked("orders-svc", 1, "read", 12, 2)},
			want:   []string{"orders-svc s1 reads_table inferred @12 hops=2 via_repo=shop-lib"},
		},
		{
			name:   "a stored inferred line with a smaller line stays",
			stored: map[string][]storage.DataAccessLine{"orders-svc": {stored(1, "reads_table", "inferred", 12, 2)}},
			linked: []Linked{linked("orders-svc", 1, "read", 20, 1)},
			want:   []string{"orders-svc s1 reads_table inferred @12 hops=2"},
		},
		{
			name:   "same line: fewer hops wins (linked)",
			stored: map[string][]storage.DataAccessLine{"orders-svc": {stored(1, "writes_table", "inferred", 12, 3)}},
			linked: []Linked{linked("orders-svc", 1, "write", 12, 1)},
			want:   []string{"orders-svc s1 writes_table inferred @12 hops=1 via_repo=shop-lib"},
		},
		{
			name:   "same line: fewer hops wins (stored)",
			stored: map[string][]storage.DataAccessLine{"orders-svc": {stored(1, "writes_table", "inferred", 12, 1)}},
			linked: []Linked{linked("orders-svc", 1, "write", 12, 2)},
			want:   []string{"orders-svc s1 writes_table inferred @12 hops=1"},
		},
		{
			name:   "a read and a write of one source stay two lines",
			stored: map[string][]storage.DataAccessLine{"orders-svc": {stored(1, "reads_table", "extracted", 50, 0)}},
			linked: []Linked{linked("orders-svc", 1, "write", 10, 1)},
			want: []string{
				"orders-svc s1 reads_table extracted @50",
				"orders-svc s1 writes_table inferred @10 hops=1 via_repo=shop-lib",
			},
		},
		{
			name:   "references are left alone",
			stored: map[string][]storage.DataAccessLine{"orders-svc": {stored(1, "references_table", "extracted", 5, 0)}},
			linked: []Linked{linked("orders-svc", 1, "read", 10, 1)},
			want: []string{
				"orders-svc s1 reads_table inferred @10 hops=1 via_repo=shop-lib",
				"orders-svc s1 references_table extracted @5",
			},
		},
		{
			name: "repos and sources are independent; a repo with no stored lines gets its own",
			stored: map[string][]storage.DataAccessLine{
				"orders-svc": {stored(1, "reads_table", "extracted", 50, 0), stored(2, "reads_table", "inferred", 40, 1)},
				"shop-lib":   {stored(1, "reads_table", "extracted", 7, 0)},
			},
			linked: []Linked{linked("orders-svc", 2, "read", 41, 1), linked("billing-svc", 1, "read", 8, 2)},
			want: []string{
				"billing-svc s1 reads_table inferred @8 hops=2 via_repo=shop-lib",
				"orders-svc s1 reads_table extracted @50",
				"orders-svc s2 reads_table inferred @40 hops=1",
				"shop-lib s1 reads_table extracted @7",
			},
		},
		{
			name:   "two linked lines of one source and direction keep the preferred",
			linked: []Linked{linked("orders-svc", 1, "read", 20, 1), linked("orders-svc", 1, "read", 15, 3)},
			want:   []string{"orders-svc s1 reads_table inferred @15 hops=3 via_repo=shop-lib"},
		},
		{
			name: "two stored lines of one source (two nodes of the container) both give way",
			stored: map[string][]storage.DataAccessLine{"orders-svc": {
				stored(1, "reads_table", "inferred", 30, 1),
				func() storage.DataAccessLine {
					l := stored(1, "reads_table", "inferred", 31, 1)
					l.Node = storage.DataNode{Kind: "sql", Catalog: "Containers", Member: "USERS"}
					return l
				}(),
			}},
			linked: []Linked{linked("orders-svc", 1, "read", 12, 1)},
			want:   []string{"orders-svc s1 reads_table inferred @12 hops=1 via_repo=shop-lib"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeString(Merge(tc.stored, tc.linked))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}

func TestMergeDoesNotChangeInput(t *testing.T) {
	in := map[string][]storage.DataAccessLine{"orders-svc": {stored(1, "reads_table", "inferred", 30, 1)}}
	_ = Merge(in, []Linked{linked("orders-svc", 1, "read", 12, 1)})
	if len(in["orders-svc"]) != 1 || in["orders-svc"][0].Line != 30 {
		t.Fatalf("input changed: %+v", in)
	}
}

func TestAccessLine(t *testing.T) {
	l := linked("orders-svc", 1, "write", 12, 2)
	l.Calls, l.SymbolKind, l.Receiver, l.Scip, l.Package, l.Language = "MainDb.load", "method", "Api", "scip s1", "orders_svc.api", "python"
	got := l.AccessLine()
	want := storage.DataAccessLine{
		Node: users, EdgeType: "writes_table", Provenance: "data_access", ConfidenceClass: "inferred", Confidence: 0.8,
		Properties: map[string]any{
			"line": float64(12), "hops": float64(2), "via": "MainDb.find_user", "via_scip": "scip fu",
			"calls": "MainDb.load", "via_repo": "shop-lib",
		},
		SourceType: "symbol", SourceID: 1, SymbolName: "s1", SymbolKind: "method", Receiver: "Api", Scip: "scip s1",
		FilePath: "src/svc.py", Package: "orders_svc.api", Language: "python", Line: 12,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AccessLine =\n%+v\nwant\n%+v", got, want)
	}
	l.Calls = ""
	if _, ok := l.AccessLine().Properties["calls"]; ok {
		t.Fatal("calls set when the called function is via")
	}
}
