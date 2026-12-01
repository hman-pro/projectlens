package storage

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/pgvector/pgvector-go"
)

// TestRecordStructs verifies that all record structs can be instantiated
// with expected field types. This is a compile-time + basic sanity check.
func TestRecordStructs(t *testing.T) {
	now := time.Now()
	summary := "test summary"

	_ = FileRecord{
		ID: 1, Path: "/test.go", PackageName: "main", Checksum: "abc",
		Language: "go", IsGenerated: false, IsTest: false, LineCount: 100,
		HeuristicSummary: &summary, CommitSHA: "sha1", IndexedAt: now,
	}

	receiver := "MyType"
	doc := "// Doc comment"
	scip := "go . main . Foo()"
	_ = SymbolRecord{
		ID: 1, FileID: 1, Name: "Foo", Kind: "function", PackageName: "main",
		Receiver: &receiver, Signature: "func Foo()", DocComment: &doc,
		LineStart: 1, LineEnd: 10, Checksum: "abc", IndexedAt: now,
		ScipSymbol: &scip, Roles: 1,
	}

	symbolID := int64(1)
	_ = ChunkRecord{
		ID: 1, SymbolID: &symbolID, Content: "func Foo() {}", TokenCount: 5,
		SourceType: "code",
	}

	vec := pgvector.NewHalfVector([]float32{0.1, 0.2, 0.3})
	_ = EmbeddingRecord{
		ID: 1, ChunkID: 1, ModelVersion: "text-embedding-3-large",
		Embedding: vec,
	}

	_ = SemanticSearchResult{
		ChunkID: 1, SymbolName: "Foo", SymbolKind: "function",
		PackageName: "main", FilePath: "/test.go",
		LineStart: 1, LineEnd: 10, Distance: 0.5,
		SourceType: "code",
	}

	_ = SummaryRecord{
		ID: 1, PackageName: "main", SummaryText: "a package",
		ModelVersion: "gpt-4o", GeneratedAt: now,
	}

	_ = EdgeRecord{
		ID: 1, SourceType: "symbol", SourceID: 1,
		TargetType: "symbol", TargetID: 2, EdgeType: "calls",
	}

	_ = EdgeResult{
		EdgeID: 1, EdgeType: "calls", SymbolID: 2, SymbolName: "Bar",
		SymbolKind: "function", PackageName: "main", FilePath: "/test.go",
		LineStart: 20, LineEnd: 30,
	}

	completed := now
	_ = IndexRunRecord{
		ID: 1, StartedAt: now, CompletedAt: &completed, CommitSHA: "sha1",
		Status: "completed", Metrics: map[string]any{"files": 10},
	}

	_ = GitRefRecord{
		ID: 1, Branch: "main", CommitSHA: "sha1", IndexedAt: now,
	}

	_ = DatastoreTableRecord{
		ID: 1, Name: "users", Engine: "postgres",
		Columns:   json.RawMessage(`[{"name":"id","type":"bigint"}]`),
		IndexedAt: now,
	}

	url := "https://example.com"
	body := "page content"
	_ = DocumentRecord{
		ID: 1, SourceType: "confluence", ExternalID: "12345",
		Title: "Test Page", URL: &url, BodyText: &body,
		LastSyncedAt: now,
	}

	diff := "- old\n+ new"
	_ = SymbolHistoryRecord{
		ID: 1, SymbolID: 1, CommitHash: "abc123", Author: "dev",
		CommittedAt: now, ChangeType: "modified", DiffSnippet: &diff,
	}

	_ = FileHistoryRecord{
		ID: 1, FileID: 1, CommitHash: "abc123", Author: "dev",
		CommittedAt: now, ChangeType: "modified", DiffSnippet: &diff,
	}
}

// TestIndexRunItems checks that Items reads the stage's primary metric, from
// in-process ints and from JSONB-decoded float64s alike.
func TestIndexRunItems(t *testing.T) {
	cases := []struct {
		name string
		run  IndexRunRecord
		want int
	}{
		{"history from JSON", IndexRunRecord{Stage: "history", Metrics: map[string]any{"commits": float64(7)}}, 7},
		{"code in process", IndexRunRecord{Stage: "code", Metrics: map[string]any{"files": 3}}, 3},
		{"embed chunks", IndexRunRecord{Stage: "embed", Metrics: map[string]any{"chunks": float64(12)}}, 12},
		{"unknown stage", IndexRunRecord{Stage: "parse", Metrics: map[string]any{"files": 3}}, 0},
		{"missing key", IndexRunRecord{Stage: "datastore", Metrics: map[string]any{"migrations": 2}}, 0},
		{"nil metrics", IndexRunRecord{Stage: "summarize"}, 0},
		{"not a number", IndexRunRecord{Stage: "code", Metrics: map[string]any{"files": "3"}}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.run.Items(); got != tc.want {
				t.Fatalf("Items() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestMetricInt(t *testing.T) {
	m := map[string]any{
		"int": 4, "int64": int64(5), "float": float64(6), "number": json.Number("7"),
		"bad_number": json.Number("x"), "string": "8", "nested": map[string]any{},
	}
	for key, want := range map[string]int{
		"int": 4, "int64": 5, "float": 6, "number": 7,
		"bad_number": 0, "string": 0, "nested": 0, "absent": 0,
	} {
		if got := MetricInt(m, key); got != want {
			t.Errorf("MetricInt(%q) = %d, want %d", key, got, want)
		}
	}
	if got := MetricInt(nil, "int"); got != 0 {
		t.Errorf("MetricInt(nil) = %d, want 0", got)
	}
}

func TestHalfVectorRoundTrip(t *testing.T) {
	input := []float32{0.1, 0.2, 0.3, 0.4, 0.5}
	hv := pgvector.NewHalfVector(input)

	got := hv.Slice()
	if len(got) != len(input) {
		t.Fatalf("expected %d elements, got %d", len(input), len(got))
	}
	for i, v := range got {
		if v != input[i] {
			t.Errorf("element %d: expected %f, got %f", i, input[i], v)
		}
	}

	// Test string round trip.
	str := hv.String()
	var parsed pgvector.HalfVector
	if err := parsed.Scan(str); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(parsed.Slice()) != len(input) {
		t.Fatalf("after parse: expected %d elements, got %d", len(input), len(parsed.Slice()))
	}
}
