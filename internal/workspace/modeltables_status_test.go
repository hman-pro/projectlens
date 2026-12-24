package workspace

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func TestModelTablesFromMeta(t *testing.T) {
	meta := func(version, metrics string) storage.ModelTablesMeta {
		m := storage.ModelTablesMeta{Version: version}
		if err := json.Unmarshal([]byte(metrics), &m.Metrics); err != nil {
			t.Fatal(err)
		}
		return m
	}
	const full = `{"tables": 334, "models_without_table": 1, "accesses": 5012, "unattached": {"unknown_model": 41}}`
	tests := []struct {
		name string
		meta storage.ModelTablesMeta
		want string
	}{
		{"missing", storage.ModelTablesMeta{}, `null`},
		{"old version", meta("0", full), `null`},
		{"facts of spec 013", meta("1", full), `null`},
		{"facts of spec 014", meta("2", full), `null`},
		{"current", meta(storage.ModelTablesVersion, full),
			`{"tables":334,"models_without_table":1,"accesses":5012,"unattached":{"unknown_model":41}}`},
		// Spec 014's reasons pass through; the snapshot digest stays inside.
		{"EF Core", meta(storage.ModelTablesVersion, `{"tables":3,"models_without_table":0,"accesses":9,"snapshots":"ab12","unattached":{"generic_entity":4,"raw_sql":1,"no_table":2}}`),
			`{"tables":3,"models_without_table":0,"accesses":9,"unattached":{"generic_entity":4,"no_table":2,"raw_sql":1}}`},
		// The indexer stores a null map when nothing is unattached.
		{"no models", meta(storage.ModelTablesVersion, `{"tables":0,"models_without_table":0,"accesses":0,"unattached":null}`),
			`{"tables":0,"models_without_table":0,"accesses":0,"unattached":{}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(modelTablesFromMeta(tc.meta))
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != tc.want {
				t.Errorf("json = %s, want %s", raw, tc.want)
			}
		})
	}
}

// model_tables is absent, null or a block (contracts/mcp-tools.md), and each
// survives a round trip.
func TestMemberStatusModelTablesKey(t *testing.T) {
	block := &ModelTableCounts{Tables: 2, Unattached: map[string]int{}}
	for _, tc := range []struct {
		name string
		in   ModelTablesStatus
		want string // "" = absent
	}{
		{"not indexed", ModelTablesStatus{}, ""},
		{"unknown", ModelTablesStatus{Reported: true}, "null"},
		{"block", ModelTablesStatus{Reported: true, Counts: block},
			`{"tables":2,"models_without_table":0,"accesses":0,"unattached":{}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(MemberStatus{Repo: "a", ModelTables: tc.in})
			if err != nil {
				t.Fatal(err)
			}
			var keys map[string]json.RawMessage
			if err := json.Unmarshal(raw, &keys); err != nil {
				t.Fatal(err)
			}
			got, ok := keys["model_tables"]
			if ok != (tc.want != "") || string(got) != tc.want {
				t.Errorf("model_tables = %q (present %v), want %q", got, ok, tc.want)
			}
			var back MemberStatus
			if err := json.Unmarshal(raw, &back); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(back.ModelTables, tc.in) {
				t.Errorf("round trip = %+v, want %+v", back.ModelTables, tc.in)
			}
		})
	}
}

func TestModelTablesStatusLine(t *testing.T) {
	for _, tc := range []struct {
		in   *ModelTableCounts
		want string
	}{
		{nil, "model tables: unknown, re-index"},
		{&ModelTableCounts{}, "model tables: 0, 0 accesses, 0 unattached"},
		{&ModelTableCounts{Tables: 334, ModelsWithoutTable: 1, Accesses: 5012, Unattached: map[string]int{"unknown_model": 41}},
			"model tables: 334 (1 model without a table name), 5012 accesses, 41 unattached (unknown_model=41)"},
		{&ModelTableCounts{Tables: 3, ModelsWithoutTable: 2, Accesses: 4,
			Unattached: map[string]int{"unknown_model": 1, "abstract_model": 2}},
			"model tables: 3 (2 models without a table name), 4 accesses, 3 unattached (abstract_model=2 unknown_model=1)"},
	} {
		if got := (ModelTablesStatus{Reported: true, Counts: tc.in}).Line(); got != tc.want {
			t.Errorf("Line() = %q, want %q", got, tc.want)
		}
	}
	if got := (ModelTablesStatus{}).Line(); got != "" {
		t.Errorf("not indexed: Line() = %q, want empty", got)
	}
}
