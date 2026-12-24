package workspace

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/storage"
)

// ModelTablesStatus is a member's model_tables (spec 013 contracts/mcp-tools.md
// index_status). The zero value is left out: the member is not indexed.
// Reported with nil Counts is null: its facts are missing or old.
type ModelTablesStatus struct {
	Reported bool
	Counts   *ModelTableCounts
}

// ModelTableCounts are the counts the latest code run stored with its facts
// (data-model.md model_tables_meta.metrics).
type ModelTableCounts struct {
	Tables             int `json:"tables"`
	ModelsWithoutTable int `json:"models_without_table"`
	Accesses           int `json:"accesses"`
	// Unattached counts the unattached accesses by reason.
	Unattached map[string]int `json:"unattached"`
}

// MarshalJSON writes the counts, or null when they are unknown.
func (s ModelTablesStatus) MarshalJSON() ([]byte, error) { return json.Marshal(s.Counts) }

// UnmarshalJSON reads a present model_tables key, null included.
func (s *ModelTablesStatus) UnmarshalJSON(b []byte) error {
	s.Reported, s.Counts = true, nil
	return json.Unmarshal(b, &s.Counts)
}

// Line is the text form of lens status and index_status; "" when the key is
// left out.
func (s ModelTablesStatus) Line() string {
	if !s.Reported {
		return ""
	}
	c := s.Counts
	if c == nil {
		return "model tables: unknown, re-index"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "model tables: %d", c.Tables)
	switch n := c.ModelsWithoutTable; {
	case n == 1:
		b.WriteString(" (1 model without a table name)")
	case n > 1:
		fmt.Fprintf(&b, " (%d models without a table name)", n)
	}
	total := 0
	var reasons []string
	for _, reason := range slices.Sorted(maps.Keys(c.Unattached)) {
		total += c.Unattached[reason]
		reasons = append(reasons, fmt.Sprintf("%s=%d", reason, c.Unattached[reason]))
	}
	fmt.Fprintf(&b, ", %d accesses, %d unattached", c.Accesses, total)
	if len(reasons) > 0 {
		fmt.Fprintf(&b, " (%s)", strings.Join(reasons, " "))
	}
	return b.String()
}

// modelTablesFromMeta reads the stored facts' counts (JSONB, so numbers are
// float64); ok is false when no run stored any.
func modelTablesFromMeta(m storage.ModelTablesMeta, ok bool) ModelTablesStatus {
	if !ok || m.Version != storage.ModelTablesVersion {
		return ModelTablesStatus{Reported: true}
	}
	c := &ModelTableCounts{
		Tables:             metricInt(m.Metrics["tables"]),
		ModelsWithoutTable: metricInt(m.Metrics["models_without_table"]),
		Accesses:           metricInt(m.Metrics["accesses"]),
		Unattached:         map[string]int{},
	}
	reasons, _ := m.Metrics["unattached"].(map[string]any)
	for reason, n := range reasons {
		c.Unattached[reason] = metricInt(n)
	}
	return ModelTablesStatus{Reported: true, Counts: c}
}
