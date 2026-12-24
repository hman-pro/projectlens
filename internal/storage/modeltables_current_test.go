package storage

import "testing"

func TestModelTablesMetaCurrent(t *testing.T) {
	for _, tc := range []struct {
		name string
		meta ModelTablesMeta
		want bool
	}{
		{"no stored facts", ModelTablesMeta{}, false},
		{"another version", ModelTablesMeta{Version: "0"}, false},
		{"this version", ModelTablesMeta{Version: ModelTablesVersion}, true},
	} {
		if got := tc.meta.Current(); got != tc.want {
			t.Errorf("%s: Current() = %v, want %v", tc.name, got, tc.want)
		}
	}
}
