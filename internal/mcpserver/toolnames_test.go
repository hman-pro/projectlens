package mcpserver

import (
	"slices"
	"testing"
)

func TestToolNames(t *testing.T) {
	names := ToolNames()
	if len(names) == 0 {
		t.Fatal("no tool names")
	}
	if !slices.IsSorted(names) {
		t.Errorf("not sorted: %v", names)
	}
	for _, want := range []string{"find_symbol", "get_data_context", "index_status", "search_code"} {
		if !slices.Contains(names, want) {
			t.Errorf("missing %q in %v", want, names)
		}
	}
	if slices.Contains(names, "get_table_context") {
		t.Errorf("get_table_context was replaced by get_data_context: %v", names)
	}
	if slices.Contains(names, "search_go_context") {
		t.Errorf("search_go_context was renamed to search_code: %v", names)
	}
}
