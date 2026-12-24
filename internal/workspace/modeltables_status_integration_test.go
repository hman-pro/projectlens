//go:build integration

package workspace

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

func TestIntegration_MemberStatusModelTables(t *testing.T) {
	ctx := context.Background()
	db := testdb.Scratch(t, "mt_status")
	status := func() string {
		t.Helper()
		st, err := BuildMemberStatus(ctx, "a", "", db, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(raw, &keys); err != nil {
			t.Fatal(err)
		}
		v, ok := keys["model_tables"]
		if !ok {
			return "absent"
		}
		return string(v)
	}
	check := func(when, want string) {
		t.Helper()
		if got := status(); got != want {
			t.Errorf("%s: model_tables = %s, want %s", when, got, want)
		}
	}
	store := func(version string, metrics map[string]any) {
		t.Helper()
		if err := db.ReplaceModelTables(ctx, storage.ModelTablesFacts{Version: version, Metrics: metrics}); err != nil {
			t.Fatal(err)
		}
	}

	check("not indexed", "absent")
	id, err := db.StartRun(ctx, "abc", storage.RunProviders{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CompleteRun(ctx, id, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	check("indexed before spec 013", "null")
	store("0", map[string]any{"tables": 9})
	check("old version", "null")
	store(storage.ModelTablesVersion, map[string]any{"tables": 0, "models_without_table": 0, "accesses": 0, "unattached": nil})
	check("no models", `{"tables":0,"models_without_table":0,"accesses":0,"unattached":{}}`)
	store(storage.ModelTablesVersion, map[string]any{"tables": 2, "models_without_table": 1, "accesses": 5,
		"unattached": map[string]int{"unknown_model": 3}})
	check("current", `{"tables":2,"models_without_table":1,"accesses":5,"unattached":{"unknown_model":3}}`)
	if _, err := db.Pool.Exec(ctx, `DROP TABLE model_tables_meta`); err != nil {
		t.Fatal(err)
	}
	check("no migration 017", "null")
}
