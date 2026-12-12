//go:build integration

package httpeval

import (
	"context"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// TestEvaluateStoredMatchesReextract stores a member's facts through the real
// rows round trip (FactsToRows, ReplaceHTTPFacts, LoadHTTPFacts) and checks
// the default stored run scores like the text run; only value_sets differs,
// because the stored call is marked as carrying value sets.
func TestEvaluateStoredMatchesReextract(t *testing.T) {
	ctx := context.Background()
	db := testdb.Scratch(t, "he019")
	root := t.TempDir()
	routes := "from fastapi import FastAPI\napp = FastAPI()\napp.add_api_route(\"/items/{id}\", h, methods=[\"GET\"])\ndef h(id): ...\n"
	client := "import requests\n\n\ndef show():\n    return requests.get(\"http://svc:8080/items/7\").json()\n"
	writeFile(t, root, "routes.py", routes)
	writeFile(t, root, "client.py", client)
	writeFile(t, root, "config.yaml", "api:\n  base_url: http://svc:8080\n")
	gitRun(t, root, "init", "-q")
	gitRun(t, root, "add", "-A")
	var ids = map[string]int64{}
	for _, f := range []struct{ path, body string }{{"routes.py", routes}, {"client.py", client}} {
		id, err := db.UpsertFile(ctx, &storage.FileRecord{Path: f.path, Checksum: sum(f.body), Language: "python", CommitSHA: "s"})
		if err != nil {
			t.Fatal(err)
		}
		ids[f.path] = id
	}
	if err := db.InsertSymbols(ctx, []storage.SymbolRecord{
		{FileID: ids["routes.py"], Name: "h", Kind: "func", Signature: "def h(id)", LineStart: 4, LineEnd: 4, Checksum: "1", Roles: 1, Language: "python", ScipSymbol: ptr("scip h")},
		{FileID: ids["client.py"], Name: "show", Kind: "func", Signature: "def show()", LineStart: 4, LineEnd: 5, Checksum: "2", Roles: 1, Language: "python", ScipSymbol: ptr("scip show")},
	}); err != nil {
		t.Fatal(err)
	}
	members := []MemberSource{{Slug: "svc", Root: root, DB: db}}

	// No stored facts yet: the default run fails naming the member.
	cf := CaseFile{Cases: []Case{{Caller: "svc:client.py:5", Expect: "svc:routes.py:3"}}}
	in := RunInput{Workspace: "w", Cases: cf, UseRules: true}
	if _, _, err := Evaluate(ctx, members, in); err == nil || !strings.Contains(err.Error(), "svc") || !strings.Contains(err.Error(), "re-index") {
		t.Fatalf("no facts: err %v, want one naming svc and re-index", err)
	}

	c, err := LoadCorpus(ctx, members, NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	facts := ExtractFacts(c, nil)
	if len(facts.Calls) != 1 || len(facts.Endpoints) != 1 {
		t.Fatalf("facts: %d calls, %d endpoints", len(facts.Calls), len(facts.Endpoints))
	}
	facts.Calls[0].Res.ValueSets = true
	rows, err := FactsToRows(facts, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceHTTPFacts(ctx, rows); err != nil {
		t.Fatal(err)
	}

	stored, _, err := Evaluate(ctx, members, in)
	if err != nil {
		t.Fatalf("stored run: %v", err)
	}
	in.Reextract = true
	text, _, err := Evaluate(ctx, members, in)
	if err != nil {
		t.Fatalf("reextract run: %v", err)
	}
	if !stored.Totals.ValueSets || text.Totals.ValueSets {
		t.Errorf("value_sets stored %v text %v, want true and false", stored.Totals.ValueSets, text.Totals.ValueSets)
	}
	st, tt := stored.Totals, text.Totals
	st.ValueSets, tt.ValueSets = false, false
	if st.Cases != tt.Cases || st.Stale != tt.Stale || st.Covered != tt.Covered || st.LinkCases != tt.LinkCases ||
		st.ShortlistRecall != tt.ShortlistRecall || st.ConfigDropped != tt.ConfigDropped ||
		st.URLsStripped != tt.URLsStripped || st.ExcerptRedactions != tt.ExcerptRedactions {
		t.Errorf("totals differ: stored %+v, text %+v", st, tt)
	}
	sd, td := stored.Deciders[0], text.Deciders[0]
	if sd.Counts[CorrectLink] != 1 || td.Counts[CorrectLink] != 1 {
		t.Errorf("counts stored %v text %v, want a correct link each", sd.Counts, td.Counts)
	}
	if sd.Cases[0].PathState != td.Cases[0].PathState || sd.Cases[0].Covered != td.Cases[0].Covered {
		t.Errorf("case stored %+v text %+v", sd.Cases[0], td.Cases[0])
	}

	// `eval-http candidates` (LoadShortlists): a member whose stored facts
	// are stale fails naming it and --reextract; --reextract lists from the
	// checkout text.
	if callers, _, _, err := LoadShortlists(ctx, members, ShortlistSize, false); err != nil || len(callers) != 1 {
		t.Fatalf("candidates over current facts: %d callers, err %v", len(callers), err)
	}
	if _, err := db.Pool.Exec(ctx, `UPDATE http_facts_meta SET extractor_version = '2.1'`); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := LoadShortlists(ctx, members, ShortlistSize, false); err == nil ||
		!strings.Contains(err.Error(), "svc") || !strings.Contains(err.Error(), "--reextract") {
		t.Fatalf("candidates over stale facts: err %v, want one naming svc and --reextract", err)
	}
	callers, short, _, err := LoadShortlists(ctx, members, ShortlistSize, true)
	if err != nil || len(callers) != 1 || len(short[callers[0].ID()]) == 0 {
		t.Fatalf("candidates --reextract over stale facts: %d callers, err %v", len(callers), err)
	}
}
