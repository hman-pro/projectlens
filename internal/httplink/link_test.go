package httplink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/storage"
)

// jsonKeys is the sorted key set of v marshalled as a JSON object.
func jsonKeys(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func assertKeys(t *testing.T, name string, v any, want ...string) {
	t.Helper()
	sort.Strings(want)
	if got := jsonKeys(t, v); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s JSON keys:\n  got:  %v\n  want: %v", name, got, want)
	}
}

// TestSummaryJSONKeys pins the --json summary of contracts/cli.md.
func TestSummaryJSONKeys(t *testing.T) {
	s := Summary{
		Workspace: "http-demo", RunID: 12, Trigger: "index-links",
		Model:   ModelSummary{Name: "nimble:9b", Enabled: true},
		Members: map[string]MemberSummary{"storefront": {FactsCommit: "abc1234"}, "legacy": {NoFacts: true}},
	}
	assertKeys(t, "summary", s, "workspace", "run_id", "trigger", "counts", "decisions", "model", "redaction", "members", "duration_ms", "host_map")
	assertKeys(t, "host_map", s.HostMap, "declared", "entries")
	assertKeys(t, "counts", s.Counts, "matched", "model_linked", "possible", "unresolved", "external")
	assertKeys(t, "decisions", s.Decisions, "sent", "reused", "errors")
	assertKeys(t, "model", s.Model, "name", "digest", "enabled", "available", "reason", "cutoff")
	assertKeys(t, "redaction", s.Redaction, "config_dropped", "stripped", "masked")
	assertKeys(t, "member with facts", s.Members["storefront"], "facts_commit")
	assertKeys(t, "member without facts", s.Members["legacy"], "no_facts")
	counted := MemberSummary{FactsCommit: "c", PathStates: &PathStates{}, OpenReasons: &OpenReasons{}}
	assertKeys(t, "counted member", counted, "facts_commit", "path_states", "open_reasons", "path_sources", "value_sets")
	assertKeys(t, "path states", PathStates{}, "resolved", "several", "partial", "unresolved")
	assertKeys(t, "open reasons", OpenReasons{}, "unknown_binding", "library_call", "no_call_site", "too_many_values", "ambiguous_call", "go")
	if raw, _ := json.Marshal(counted); !strings.Contains(string(raw), `"open_reasons":{"unknown_binding":0,"library_call":0,"no_call_site":0,"too_many_values":0,"ambiguous_call":0,"go":0}`) ||
		!strings.Contains(string(raw), `"value_sets":false`) {
		t.Errorf("counted member JSON %s", raw)
	}

	failed := s
	failed.Error = "boom"
	assertKeys(t, "failed summary", failed, "workspace", "run_id", "trigger", "counts", "decisions", "model", "redaction", "members", "duration_ms", "host_map", "error")

	raw, _ := json.Marshal(s)
	if !strings.Contains(string(raw), `"cutoff":null`) || !strings.Contains(string(raw), `"no_facts":true`) {
		t.Errorf("summary JSON: %s", raw)
	}
	// An empty commit still reads as a member with facts.
	assertKeys(t, "member with empty commit", MemberSummary{}, "facts_commit")
	// Round trip, as status and MCP read the stored summary back.
	var back Summary
	if err := json.Unmarshal(raw, &back); err != nil || !back.Members["legacy"].NoFacts || back.Members["storefront"].FactsCommit != "abc1234" {
		t.Errorf("round trip: %+v %v", back, err)
	}
}

func TestSummaryWriteText(t *testing.T) {
	c := 0.9
	s := Summary{
		Counts:    Counts{Matched: 4, Possible: 1, Unresolved: 2, External: 1},
		Decisions: Decisions{Sent: 3},
		Model:     ModelSummary{Name: "nimble:9b", Enabled: true, Available: true, Cutoff: &c},
		Members:   map[string]MemberSummary{"storefront": {FactsCommit: "abc"}, "legacy": {NoFacts: true}, "aaa": {NoFacts: true}},
	}
	var b bytes.Buffer
	if err := s.WriteText(&b); err != nil {
		t.Fatal(err)
	}
	want := "http links: 4 matched, 0 model_linked, 1 possible, 2 unresolved, 1 external\n" +
		"decisions: 3 sent, 0 reused, 0 errors\n" +
		"model nimble:9b: available, cutoff 0.9\n" +
		"host map: none declared\n" +
		"aaa: no HTTP facts, re-index\n" +
		"legacy: no HTTP facts, re-index\n"
	if b.String() != want {
		t.Errorf("text:\n%s\nwant:\n%s", b.String(), want)
	}
	// A declared map and member path states add their lines (spec 010 FR-015).
	s.HostMap = HostMapSummary{Declared: true, Entries: 2}
	s.Members["storefront"] = MemberSummary{FactsCommit: "abc", PathStates: &PathStates{Resolved: 4, Several: 3, Partial: 1, Unresolved: 2},
		OpenReasons: &OpenReasons{UnknownBinding: 2, LibraryCall: 1}, PathSources: true, ValueSets: true}
	s.Members["v1"] = MemberSummary{FactsCommit: "d", PathStates: &PathStates{Resolved: 1}, OpenReasons: &OpenReasons{}}
	s.Members["v2"] = MemberSummary{FactsCommit: "e", PathStates: &PathStates{Resolved: 1}, OpenReasons: &OpenReasons{}, PathSources: true}
	b.Reset()
	if err := s.WriteText(&b); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"host map: declared, 2 entries\n", "storefront: paths 4 resolved, 3 several, 1 partial, 2 unresolved; open: 2 unknown_binding, 1 library_call\n",
		"v1: paths 1 resolved, 0 several, 0 partial, 0 unresolved; no path sources, re-index\n",
		"v2: paths 1 resolved, 0 several, 0 partial, 0 unresolved; no value sets, re-index\n"} {
		if !strings.Contains(b.String(), line) {
			t.Errorf("text lacks %q:\n%s", line, b.String())
		}
	}
	for _, tc := range []struct {
		m    ModelSummary
		want string
	}{
		{ModelSummary{Enabled: true, Available: true}, "available"},
		{ModelSummary{Enabled: true, Reason: "cannot connect"}, "unavailable: cannot connect"},
		{ModelSummary{}, "off"},
	} {
		if got := (Summary{Model: tc.m}).ModelText(); got != tc.want {
			t.Errorf("ModelText(%+v) = %q, want %q", tc.m, got, tc.want)
		}
	}
}

// TestDedupeByIdentity: one folded endpoint expands to one Endpoint per
// method; a shortlist keeps the first (best-ranked) per identity (Ruling R-b).
func TestDedupeByIdentity(t *testing.T) {
	eps := httpeval.ExpandEndpoints("b", []httpeval.FactEndpoint{
		{Key: "/items/{}|get", Methods: []string{"GET", "POST"}, Language: "python", Template: "/items/<id>", Norm: "/items/{}", Handler: "get", File: "a.py", Line: 3},
		{Key: "/x|h", Language: "python", Template: "/x", Norm: "/x", Handler: "h", File: "a.py", Line: 9},
	})
	if len(eps) != 3 {
		t.Fatalf("expanded %d", len(eps))
	}
	short := []httpeval.Endpoint{eps[1], eps[2], eps[0]} // POST first, as for a POST caller
	got, ids := httpeval.DedupeByIdentity(short)
	if len(got) != 2 || got[0].Method != "POST" || got[1].Template != "/x" {
		t.Fatalf("deduped: %+v", got)
	}
	if strings.Join(ids, ",") != "b|/items/{}|get,b|/x|h" {
		t.Errorf("ids %v", ids)
	}
}

// unitMembers builds member facts in memory: a caller member "a" (a rule
// match, an unsettled call, an external call) and an endpoint member "b".
func unitMembers() []loaded {
	ep := httpeval.FactEndpoint{Key: "/items/{}|getItem", Methods: []string{"GET"}, Language: "go",
		Template: "/items/{id}", Norm: "/items/{}", Handler: "getItem", ShownTemplate: "/items/{id}", ShownHandler: "getItem", File: "main.go", Line: 10}
	call := func(line int, full, host string, segs ...string) httpeval.Caller {
		return httpeval.Caller{Ref: httpeval.Ref{Member: "a", File: "c.py", Line: line}, Language: "python", Method: "GET",
			URLExpr: `"` + full + `"`, Symbol: "f", Res: &httpeval.Resolution{Full: full, Host: host, Segments: segs}}
	}
	return []loaded{
		{slug: "a", commit: "ca", facts: httpeval.MemberFacts{Calls: []httpeval.Caller{
			call(3, "http://cat:80/items/7", "cat", "items"),
			call(5, "http://cat:80/nowhere", "cat", "nowhere"),
			call(7, "https://api.example.com/items/7", "api.example.com", "items"),
		}, Config: []httpeval.ConfigValue{{Member: "a", File: "c.yaml", Line: 1, Key: "cat.url", Value: "http://cat:80"}},
			Metrics: httpeval.FactsMetrics{ConfigDropped: 2, Redaction: httpeval.RedactionCounts{URLsStripped: 1}}}},
		{slug: "b", commit: "cb", facts: httpeval.MemberFacts{Endpoints: []httpeval.FactEndpoint{ep}}},
	}
}

// countingDecider answers none and counts its questions.
type countingDecider struct{ n int }

func (*countingDecider) Name() string { return "fake" }
func (d *countingDecider) Decide(context.Context, httpeval.Question) httpeval.Answer {
	d.n++
	return httpeval.Answer{Choice: "none", Probs: map[string]float64{"none": 1}}
}

// TestComputeModelOff (T027): with the decider off no model is asked and no
// digest is read; unsettled calls are unresolved with model_off.
func TestComputeModelOff(t *testing.T) {
	dec := &countingDecider{}
	digests := 0
	in := Input{Workspace: "w", Trigger: "index-links",
		Decider:    DeciderSettings{On: false, Model: "m"},
		NewDecider: func(DeciderSettings) httpeval.Decider { return dec },
		Digest:     func(context.Context, DeciderSettings) (string, error) { digests++; return "d", nil },
	}
	lookups := 0
	lookup := func(context.Context, []string) (map[string]storage.HTTPDecisionRow, error) {
		lookups++
		return nil, nil
	}
	set, sum, err := compute(context.Background(), in, unitMembers(), []string{"z"}, lookup, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if dec.n != 0 || digests != 0 || lookups != 0 {
		t.Fatalf("decider %d, digest %d, lookups %d calls; want 0", dec.n, digests, lookups)
	}
	if sum.Counts != (Counts{Matched: 1, Unresolved: 1, External: 1}) {
		t.Errorf("counts %+v", sum.Counts)
	}
	if sum.Model.Enabled || sum.Model.Available || sum.Model.Name != "m" || sum.ModelText() != "off" {
		t.Errorf("model %+v", sum.Model)
	}
	if !sum.Members["z"].NoFacts || sum.Members["a"].FactsCommit != "ca" || sum.Redaction.ConfigDropped != 2 || sum.Redaction.Stripped != 1 {
		t.Errorf("members/redaction %+v %+v", sum.Members, sum.Redaction)
	}
	byLine := map[int]storage.HTTPLinkCallRow{}
	for _, c := range set.Calls {
		byLine[c.Line] = c
	}
	if c := byLine[5]; c.Outcome != "unresolved" || c.ModelNote != NoteOff || c.Evidence != "" || c.FactsCommit != "ca" || len(c.Candidates) != 1 {
		t.Errorf("unsettled call %+v", c)
	}
	if c := byLine[3]; c.Outcome != "matched" || c.EndpointIdentity != "b|/items/{}|getItem" || c.Provenance != ProvRule {
		t.Errorf("matched call %+v", c)
	}
	if c := byLine[7]; c.Outcome != "external" || c.ExternalHost != "api.example.com" || len(c.Candidates) != 0 {
		t.Errorf("external call %+v", c)
	}
	if len(set.Endpoints) != 1 || set.Endpoints[0].Identity != "b|/items/{}|getItem" || set.Endpoints[0].FactsCommit != "cb" || set.Endpoints[0].Repo != "b" {
		t.Errorf("endpoints %+v", set.Endpoints)
	}
	if len(set.Decisions) != 0 || set.PruneDecisions {
		t.Errorf("decisions %+v prune %v: a run with the model off keeps the cache", set.Decisions, set.PruneDecisions)
	}
}

func onInput(dec httpeval.Decider) Input {
	return Input{Workspace: "w", Trigger: "index-links",
		Decider:    DeciderSettings{On: true, Model: "m"},
		NewDecider: func(DeciderSettings) httpeval.Decider { return dec },
		Digest:     func(context.Context, DeciderSettings) (string, error) { return "d", nil },
		Cutoff:     func(string, string) (float64, bool) { return 0, false },
	}
}

func noLookup(context.Context, []string) (map[string]storage.HTTPDecisionRow, error) { return nil, nil }

// TestComputeNoCandidates: with no endpoint in the workspace a call is
// plainly unresolved: no model question, no decision row, no model fields.
func TestComputeNoCandidates(t *testing.T) {
	dec := &countingDecider{}
	members := unitMembers()[:1] // the caller member only
	var keys []string
	lookup := func(_ context.Context, k []string) (map[string]storage.HTTPDecisionRow, error) {
		keys = append(keys, k...)
		return nil, nil
	}
	set, sum, err := compute(context.Background(), onInput(dec), members, nil, lookup, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if dec.n != 0 || len(keys) != 0 {
		t.Fatalf("decider asked %d times, %d keys looked up; want 0", dec.n, len(keys))
	}
	if sum.Decisions != (Decisions{}) || len(set.Decisions) != 0 {
		t.Errorf("decisions %+v %+v", sum.Decisions, set.Decisions)
	}
	if sum.Counts != (Counts{Unresolved: 2, External: 1}) {
		t.Errorf("counts %+v", sum.Counts)
	}
	for _, c := range set.Calls {
		if c.Outcome != "unresolved" {
			continue
		}
		if c.ModelNote != "" || c.Model != "" || c.ModelDigest != "" || c.Evidence != "" || c.Confidence != nil || len(c.Candidates) != 0 {
			t.Errorf("call without candidates %+v", c)
		}
	}
	if !set.PruneDecisions {
		t.Error("an available model run prunes the cache")
	}
}

// TestComputeModelNotFound: a service without the model is unavailable with
// the reason "model not found", not "cannot connect".
func TestComputeModelNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"model \"m\" not found, try pulling it first"}`))
	}))
	defer srv.Close()
	in := onInput(nil)
	in.Decider.Endpoint = srv.URL
	in.NewDecider = nil // the real Autotrust decider
	set, sum, err := compute(context.Background(), in, unitMembers(), nil, noLookup, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Model.Available || sum.Model.Reason != ReasonModelNotFound {
		t.Errorf("model %+v", sum.Model)
	}
	for _, c := range set.Calls {
		if c.Line == 5 && c.ModelNote != NoteUnavailable {
			t.Errorf("unsettled call %+v", c)
		}
	}
	if !set.PruneDecisions {
		t.Error("the keys were looked up while the model was available, so the run prunes")
	}
}

// TestComputeNoRoute: a stock Ollama without /v1/systemone (a plain-text
// 404) is unavailable with its own reason, not "cannot connect".
func TestComputeNoRoute(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("404 page not found"))
	}))
	defer srv.Close()
	in := onInput(nil)
	in.Decider.Endpoint = srv.URL
	in.NewDecider = nil // the real Autotrust decider
	_, sum, err := compute(context.Background(), in, unitMembers(), nil, noLookup, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Model.Available || sum.Model.Reason != ReasonNoRoute {
		t.Errorf("model %+v", sum.Model)
	}
}

// TestComputeLookupError: a failed cache lookup is returned with the summary
// as far as it got.
func TestComputeLookupError(t *testing.T) {
	boom := errors.New("lookup down")
	lookup := func(context.Context, []string) (map[string]storage.HTTPDecisionRow, error) { return nil, boom }
	_, sum, err := compute(context.Background(), onInput(&countingDecider{}), unitMembers(), []string{"z"}, lookup, time.Now())
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if sum.Workspace != "w" || sum.Members["a"].FactsCommit != "ca" || !sum.Members["z"].NoFacts || sum.Redaction.ConfigDropped != 2 {
		t.Errorf("partial summary %+v", sum)
	}
}

// TestComputePathFacts (T010): each stored call row carries its path state,
// pattern, source and source name, each endpoint row its raw template, and the
// summary counts path states per member; path_sources is false for facts of
// extractor version 1.
func TestComputePathFacts(t *testing.T) {
	ms := unitMembers()
	ms[0].version = "2.1"
	ms[0].facts.Calls[0].Res.State = httpeval.StateResolved
	ms[0].facts.Calls[1].Res.State = httpeval.StatePartial
	ms[0].facts.Calls[1].Res.Pattern = "/nowhere/*"
	ms[0].facts.Calls[2].Res.State = httpeval.StateUnresolved
	ms[0].facts.Calls[2].Res.Source = httpeval.SourceParameter
	ms[0].facts.Calls[2].Res.SourceName = "base"
	ms[1].version = "1.1"
	ms[1].facts.Endpoints[0].Template = "/items/{id:path}"
	in := Input{Workspace: "w", Trigger: "index-links"}
	set, sum, err := compute(context.Background(), in, ms, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	by := map[int]storage.HTTPLinkCallRow{}
	for _, c := range set.Calls {
		by[c.Line] = c
	}
	if c := by[3]; c.PathState != "resolved" || c.PathSource != "" || len(c.PathPatterns) != 0 || c.PathValues != 0 {
		t.Errorf("resolved call %+v", c)
	}
	if c := by[5]; c.PathState != "partial" || len(c.PathPatterns) != 1 || c.PathPatterns[0] != "/nowhere/*" {
		t.Errorf("partial call %+v", c)
	}
	if c := by[5]; c.PathValues != 0 {
		t.Errorf("open call stores a value count: %+v", c)
	}
	if c := by[7]; c.PathState != "unresolved" || c.PathSource != "parameter" || c.PathSourceName != "base" {
		t.Errorf("unresolved call %+v", c)
	}
	if set.Endpoints[0].Template != "/items/{id:path}" {
		t.Errorf("endpoint %+v", set.Endpoints[0])
	}
	a, b := sum.Members["a"], sum.Members["b"]
	if a.PathStates == nil || *a.PathStates != (PathStates{Resolved: 1, Partial: 1, Unresolved: 1}) || !a.PathSources {
		t.Errorf("member a %+v", a)
	}
	if b.PathStates == nil || *b.PathStates != (PathStates{}) || b.PathSources {
		t.Errorf("member b (version 1) %+v", b)
	}
	raw, _ := json.Marshal(a)
	if !strings.Contains(string(raw), `"path_states":{"resolved":1,"several":0,"partial":1,"unresolved":1}`) || !strings.Contains(string(raw), `"path_sources":true`) {
		t.Errorf("member JSON %s", raw)
	}
}

// hostMapMembers adds to unitMembers a call to a host no config value names
// (placed by the map in member "b") and a second endpoint member "c" with the
// same route.
func hostMapMembers() []loaded {
	ms := unitMembers()
	ms[0].facts.Calls = append(ms[0].facts.Calls,
		httpeval.Caller{Ref: httpeval.Ref{Member: "a", File: "c.py", Line: 11}, Language: "python", Method: "GET",
			URLExpr: `"http://gw.internal/items/7"`, Symbol: "g",
			Res: &httpeval.Resolution{Full: "http://gw.internal/items/7", Host: "gw.internal", BaseHost: "gw.internal", Segments: []string{"items"}}},
		httpeval.Caller{Ref: httpeval.Ref{Member: "a", File: "c.py", Line: 13}, Language: "python", Method: "GET",
			URLExpr: "base + path", Symbol: "h",
			Res: &httpeval.Resolution{State: httpeval.StatePartial, Pattern: "/*", BaseKey: "B_URL", Segments: []string{"items"}}})
	ep := httpeval.FactEndpoint{Key: "/items/{}|getItem", Methods: []string{"GET"}, Language: "go",
		Template: "/items/{id}", Norm: "/items/{}", Handler: "getItem", ShownTemplate: "/items/{id}", ShownHandler: "getItem", File: "main.go", Line: 10}
	return append(ms, loaded{slug: "c", commit: "cc", facts: httpeval.MemberFacts{Endpoints: []httpeval.FactEndpoint{ep}}})
}

// TestComputeHostMap (T029): a declared host joins the workspace hosts (its
// call is not external), a placed call's shortlist holds only its member's
// endpoints and its row records placed_repo; the summary records the map.
func TestComputeHostMap(t *testing.T) {
	hm := NewHostMap([]config.HTTPMemberHosts{{Member: "b", Hosts: []string{"gw.internal"}, ConfigKeys: []string{"B_URL"}}})
	run := func(h HostMap) (storage.HTTPLinkSet, Summary) {
		in := Input{Workspace: "w", Trigger: "index-links", HostMap: h}
		set, sum, err := compute(context.Background(), in, hostMapMembers(), nil, nil, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return set, sum
	}
	by := func(set storage.HTTPLinkSet) map[int]storage.HTTPLinkCallRow {
		m := map[int]storage.HTTPLinkCallRow{}
		for _, c := range set.Calls {
			m[c.Line] = c
		}
		return m
	}

	set, sum := run(hm)
	rows := by(set)
	if c := rows[11]; c.Outcome == "external" || c.PlacedRepo != "b" {
		t.Errorf("declared-host call = outcome %q placed %q, want not external and placed in b", c.Outcome, c.PlacedRepo)
	} else {
		for _, id := range c.Candidates {
			if !strings.HasPrefix(id, "b|") {
				t.Errorf("placed call candidate %q is outside member b", id)
			}
		}
		if len(c.Candidates) == 0 && c.Outcome != "matched" {
			t.Errorf("placed call has no candidates: %+v", c)
		}
	}
	if c := rows[13]; c.PlacedRepo != "b" {
		t.Errorf("config-key call placed %q, want b", c.PlacedRepo)
	} else {
		for _, id := range c.Candidates {
			if !strings.HasPrefix(id, "b|") {
				t.Errorf("config-key call candidate %q is outside member b", id)
			}
		}
	}
	if rows[3].PlacedRepo != "" || rows[5].PlacedRepo != "" {
		t.Errorf("calls the map does not name are placed: %q %q", rows[3].PlacedRepo, rows[5].PlacedRepo)
	}
	if sum.HostMap != (HostMapSummary{Declared: true, Entries: 1}) {
		t.Errorf("summary host_map = %+v", sum.HostMap)
	}

	// No map: nothing is placed, the gateway call is external as before.
	set, sum = run(HostMap{})
	rows = by(set)
	if rows[11].Outcome != "external" || rows[11].PlacedRepo != "" || rows[13].PlacedRepo != "" {
		t.Errorf("no map: call 11 = %q placed %q, call 13 placed %q", rows[11].Outcome, rows[11].PlacedRepo, rows[13].PlacedRepo)
	}
	if sum.HostMap != (HostMapSummary{}) {
		t.Errorf("no map: host_map = %+v", sum.HostMap)
	}
}

// TestHasPathSources: only a readable extractor version of 2 or later records
// path sources; an empty or unparsable one counts as old, so the member is
// named "re-index for path sources".
func TestHasPathSources(t *testing.T) {
	for version, want := range map[string]bool{"1.1": false, "2.1": true, "10.3": true, "": false, "x.1": false, "garbage": false} {
		if got := hasPathSources(version); got != want {
			t.Errorf("hasPathSources(%q) = %v, want %v", version, got, want)
		}
	}
}

// TestComputeResolvedByTextIsNotOpen: a call the text rules resolve while its
// value set stayed open is not open: the summary counts no open reason for
// it, its row stores no open reason, and no stored pattern is empty.
func TestComputeResolvedByTextIsNotOpen(t *testing.T) {
	ms := unitMembers()
	ms[0].version = "4.1"
	for i := range ms[0].facts.Calls {
		ms[0].facts.Calls[i].Res.ValueSets = true
	}
	ms[0].facts.Calls[0].Res.State = httpeval.StateResolved
	ms[0].facts.Calls[0].Res.OpenReason = httpeval.ReasonUnknownBinding
	ms[0].facts.Calls[1].Res.State = httpeval.StatePartial
	ms[0].facts.Calls[1].Res.Pattern = ""
	ms[0].facts.Calls[1].Res.OpenReason = httpeval.ReasonLibraryCall
	ms[0].facts.Calls[2].Res.State = httpeval.StateResolved
	set, sum, err := compute(context.Background(), Input{Workspace: "w", Trigger: "index-links"}, ms, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if r := sum.Members["a"].OpenReasons; r == nil || *r != (OpenReasons{LibraryCall: 1}) {
		t.Errorf("open reasons %+v, want only the partial call's", r)
	}
	for _, c := range set.Calls {
		if slices.Contains(c.PathPatterns, "") {
			t.Errorf("line %d stores an empty pattern: %q", c.Line, c.PathPatterns)
		}
		if c.PathState == httpeval.StateResolved && c.PathOpenReason != "" {
			t.Errorf("resolved line %d stores open reason %q", c.Line, c.PathOpenReason)
		}
	}
}

// TestComputeValueSetColumns: a closed set stores every pattern and its value
// count; an open call stores its one pattern and its open reason.
func TestComputeValueSetColumns(t *testing.T) {
	ms := unitMembers()
	ms[0].version = "2.1"
	ms[0].facts.Calls[0].Res = &httpeval.Resolution{State: httpeval.StateSeveral, Closed: true,
		Patterns: []string{"/a", "/b"}, Values: []httpeval.ValueRes{{}, {}}}
	ms[0].facts.Calls[1].Res = &httpeval.Resolution{State: httpeval.StatePartial, Pattern: "*/x",
		OpenReason: httpeval.ReasonUnknownBinding}
	set, _, err := compute(context.Background(), Input{Workspace: "w", Trigger: "index-links"}, ms, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	by := map[int]storage.HTTPLinkCallRow{}
	for _, c := range set.Calls {
		by[c.Line] = c
	}
	closed, open := by[3], by[5]
	if closed.PathState != "several" || !slices.Equal(closed.PathPatterns, []string{"/a", "/b"}) || closed.PathValues != 2 || closed.PathOpenReason != "" {
		t.Errorf("closed call %+v", closed)
	}
	if !slices.Equal(open.PathPatterns, []string{"*/x"}) || open.PathValues != 0 || open.PathOpenReason != "unknown_binding" {
		t.Errorf("open call %+v", open)
	}
}

// TestComputeOpenReasonCounts (T037): a member's summary counts several and
// every open reason (zeros included) and says whether its facts carry value
// sets (extractor version 3 or later).
func TestComputeOpenReasonCounts(t *testing.T) {
	ms := unitMembers()
	ms[0].version = "3.1"
	for i := range ms[0].facts.Calls {
		ms[0].facts.Calls[i].Res.ValueSets = true
	}
	ms[0].facts.Calls[0].Res.State = httpeval.StateSeveral
	ms[0].facts.Calls[0].Res.Closed = true
	ms[0].facts.Calls[1].Res.State = httpeval.StateUnresolved
	ms[0].facts.Calls[1].Res.OpenReason = httpeval.ReasonUnknownBinding
	ms[0].facts.Calls[2].Res.State = httpeval.StatePartial
	ms[0].facts.Calls[2].Res.OpenReason = httpeval.ReasonLibraryCall
	ms[1].version = "2.1"
	_, sum, err := compute(context.Background(), Input{Workspace: "w", Trigger: "index-links"}, ms, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a, b := sum.Members["a"], sum.Members["b"]
	if a.PathStates == nil || *a.PathStates != (PathStates{Several: 1, Partial: 1, Unresolved: 1}) {
		t.Errorf("member a path states %+v", a.PathStates)
	}
	if a.OpenReasons == nil || *a.OpenReasons != (OpenReasons{UnknownBinding: 1, LibraryCall: 1}) || !a.ValueSets {
		t.Errorf("member a %+v reasons %+v", a, a.OpenReasons)
	}
	if b.OpenReasons == nil || *b.OpenReasons != (OpenReasons{}) || b.ValueSets {
		t.Errorf("version-2 member b %+v", b)
	}
	openCalls := 0
	for _, c := range ms[0].facts.Calls {
		if c.Res.OpenReason != "" {
			openCalls++
		}
	}
	if r := a.OpenReasons; r.UnknownBinding+r.LibraryCall+r.NoCallSite+r.TooManyValues+r.AmbiguousCall+r.Go != openCalls {
		t.Errorf("reason counts %+v do not sum to %d open calls", r, openCalls)
	}
	raw, _ := json.Marshal(a)
	if !strings.Contains(string(raw), `"open_reasons":{"unknown_binding":1,"library_call":1,"no_call_site":0,"too_many_values":0,"ambiguous_call":0,"go":0}`) ||
		!strings.Contains(string(raw), `"value_sets":true`) {
		t.Errorf("member JSON %s", raw)
	}
	withSets := []httpeval.Caller{{Res: &httpeval.Resolution{ValueSets: true}}}
	without := []httpeval.Caller{{Res: &httpeval.Resolution{}}, {}}
	for _, tc := range []struct {
		version string
		calls   []httpeval.Caller
		want    bool
	}{
		{"2.1", withSets, false}, {"x", withSets, false}, {"3.1", withSets, true},
		{"3.1", without, false}, {"3.1", nil, true}, {"2.1", nil, false},
	} {
		if got := hasValueSets(tc.version, tc.calls); got != tc.want {
			t.Errorf("hasValueSets(%q, %d calls) = %v, want %v", tc.version, len(tc.calls), got, tc.want)
		}
	}
}
