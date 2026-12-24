package datalink

import (
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// An orm line (spec 013) never passes to a caller: only the code that makes
// the access is a reader or writer (FR-013).
func TestHelpersLeaveOutORMLines(t *testing.T) {
	line := storage.DataAccessLine{
		SourceType: "symbol", Language: "python", SymbolName: "open_orders", EdgeType: "reads_table",
		ConfidenceClass: "extracted", Provenance: "data_access",
	}
	if got := Helpers("shop", []storage.DataAccessLine{line}); len(got) != 1 {
		t.Fatalf("setup: data_access line gives %d helpers, want 1", len(got))
	}
	line.Provenance = "orm"
	if got := Helpers("shop", []storage.DataAccessLine{line}); len(got) != 0 {
		t.Errorf("orm line gives helpers: %+v", got)
	}
}
