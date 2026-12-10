package smoketest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/providers/ollama"
)

func TestFakeOllama_RealClientRoundTrip(t *testing.T) {
	srv := NewFakeOllama(1024)
	defer srv.Close()

	c := ollama.NewClient(srv.URL, "qwen3-embedding:0.6b", 1024)
	ctx := context.Background()

	vecs, err := c.EmbedBatch(ctx, []string{"a", "b", "a"})
	if err != nil {
		t.Fatalf("EmbedBatch: %v", err)
	}
	if got := srv.EmbedCalls(); got != 1 {
		t.Fatalf("EmbedCalls = %d, want 1", got)
	}
	if len(vecs) != 3 {
		t.Fatalf("got %d vectors, want 3", len(vecs))
	}
	if len(vecs[0]) != 1024 {
		t.Fatalf("got %d dims, want 1024", len(vecs[0]))
	}
	differs := false
	for i := range vecs[0] {
		if vecs[0][i] != vecs[2][i] {
			t.Fatalf("vecs[0] != vecs[2] at %d: not deterministic", i)
		}
		if vecs[0][i] != vecs[1][i] {
			differs = true
		}
	}
	if !differs {
		t.Fatal("vecs[0] equals vecs[1]; distinct texts must differ")
	}
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}

func TestFakeVector_UnitLength(t *testing.T) {
	var sum float64
	for _, v := range FakeVector("x", 1024) {
		sum += v * v
	}
	if math.Abs(sum-1.0) > 1e-6 {
		t.Fatalf("sum of squares = %v, want 1.0", sum)
	}
}

func TestFakeOllamaRecords(t *testing.T) {
	srv := NewFakeOllama(8)
	defer srv.Close()
	post := func(path, body string) map[string]any {
		t.Helper()
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST %s: status %d", path, resp.StatusCode)
		}
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("POST %s: decode: %v", path, err)
		}
		return out
	}

	chat := post("/api/chat", `{"model":"qwen3-coder:30b","stream":false,"messages":[{"role":"user","content":"chat-marker"}]}`)
	msg, _ := chat["message"].(map[string]any)
	var reply struct {
		Choice     *string  `json:"choice"`
		Confidence *float64 `json:"confidence"`
		Evidence   []any    `json:"evidence"`
	}
	if content, _ := msg["content"].(string); json.Unmarshal([]byte(content), &reply) != nil || reply.Choice == nil || reply.Confidence == nil || reply.Evidence == nil {
		t.Errorf("chat reply %v: want message.content holding {choice, confidence, evidence}", chat)
	}
	if chat["done"] != true {
		t.Errorf("chat reply %v: want done true", chat)
	}

	so := post("/v1/systemone", `{"model":"autotrust-jev:9b","state":"systemone-marker","questions":{}}`)
	want, err := os.ReadFile(systemoneRecording())
	if err != nil {
		t.Fatal(err)
	}
	var wantJSON map[string]any
	if err := json.Unmarshal(want, &wantJSON); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(so, wantJSON) {
		t.Errorf("systemone reply %v, want the recording %v", so, wantJSON)
	}

	post("/api/embed", `{"model":"m","input":["embed-marker"]}`)
	if resp, err := http.Get(srv.URL + "/nowhere"); err == nil {
		resp.Body.Close()
	}

	got := srv.Requests()
	paths := make([]string, len(got))
	for i, r := range got {
		paths[i] = r.Method + " " + r.Path
	}
	if want := []string{"POST /api/chat", "POST /v1/systemone", "POST /api/embed", "GET /nowhere"}; !reflect.DeepEqual(paths, want) {
		t.Fatalf("recorded %v, want %v", paths, want)
	}
	for i, marker := range []string{"chat-marker", "systemone-marker", "embed-marker"} {
		if !strings.Contains(string(got[i].Body), marker) {
			t.Errorf("request %d body %q, want it to hold %q", i, got[i].Body, marker)
		}
	}
	if n := srv.Calls("/api/chat"); n != 1 {
		t.Errorf("Calls(/api/chat) = %d, want 1", n)
	}
	if srv.EmbedCalls() != 1 {
		t.Errorf("EmbedCalls = %d, want 1", srv.EmbedCalls())
	}
}

// The systemone recording is found from the source tree, whatever the
// working directory.
func TestFakeOllamaSystemoneAnyCwd(t *testing.T) {
	srv := NewFakeOllama(8)
	defer srv.Close()
	t.Chdir(t.TempDir())
	resp, err := http.Post(srv.URL+"/v1/systemone", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Answers map[string]any `json:"answers"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&out) != nil || out.Answers["endpoint"] == nil {
		t.Errorf("systemone from another cwd: status %d, answers %v", resp.StatusCode, out.Answers)
	}
}

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("boom") }
func (failingBody) Close() error             { return nil }

// A body that cannot be read is answered 500 and still recorded, never
// passed on half-read.
func TestFakeOllamaRecordReadError(t *testing.T) {
	f := &FakeOllama{}
	called := false
	h := f.record(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	req := httptest.NewRequest(http.MethodPost, "/api/chat", nil)
	req.Body = failingBody{}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError || called {
		t.Errorf("status %d, handler called %v; want 500 and no handler", w.Code, called)
	}
	if got := f.Requests(); len(got) != 1 || got[0].Path != "/api/chat" {
		t.Errorf("recorded %+v, want the failed request", got)
	}
}

// With SystemoneMissing set, /v1/systemone answers like an Ollama without the
// route: 404 with the plain-text body "404 page not found". It is still recorded.
func TestFakeOllamaSystemoneMissing(t *testing.T) {
	srv := NewFakeOllama(8)
	defer srv.Close()
	srv.SystemoneMissing.Store(true)
	resp, err := http.Post(srv.URL+"/v1/systemone", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusNotFound || strings.TrimSpace(string(body)) != "404 page not found" {
		t.Errorf("status %d body %q, want 404 page not found", resp.StatusCode, body)
	}
	if n := srv.Calls("/v1/systemone"); n != 1 {
		t.Errorf("Calls(/v1/systemone) = %d, want 1", n)
	}
}

func postJSON(t *testing.T, url, body string) map[string]any {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

// A chat request with a choice enum gets the first option at 0.8, citing the
// caller's file and line from the prompt.
func TestFakeOllamaChatChoosesFirstOption(t *testing.T) {
	srv := NewFakeOllama(8)
	defer srv.Close()
	prompt := "Caller\n  member: storefront\n  file: shop/c.py\n  line: 13\n  symbol: f\n\nWrapper\n  file: shop/w.py\n  line: 4\n"
	req, _ := json.Marshal(map[string]any{
		"model": "q", "stream": false,
		"messages": []map[string]string{{"role": "system", "content": "s"}, {"role": "user", "content": prompt}},
		"format":   map[string]any{"properties": map[string]any{"choice": map[string]any{"enum": []string{"b:y.go:2", "a:x.go:1", "none"}}}},
	})
	out := postJSON(t, srv.URL+"/api/chat", string(req))
	msg, _ := out["message"].(map[string]any)
	content, _ := msg["content"].(string)
	var got struct {
		Choice     string  `json:"choice"`
		Confidence float64 `json:"confidence"`
		Evidence   []struct {
			File      string `json:"file"`
			LineStart int    `json:"line_start"`
			LineEnd   int    `json:"line_end"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal([]byte(content), &got); err != nil {
		t.Fatalf("content %q: %v", content, err)
	}
	if got.Choice != "b:y.go:2" || got.Confidence != 0.8 || len(got.Evidence) != 1 ||
		got.Evidence[0].File != "shop/c.py" || got.Evidence[0].LineStart != 13 || got.Evidence[0].LineEnd != 13 {
		t.Errorf("reply %+v, want b:y.go:2 at 0.8 citing shop/c.py:13", got)
	}
}

// A systemone request whose options do not hold the recorded choice gets the
// recording re-keyed onto its own options (top probability to the state's
// "1." candidate, else the first non-none key); one that does, or with
// SystemoneVerbatim set, gets the recording verbatim.
func TestFakeOllamaSystemoneRekeys(t *testing.T) {
	srv := NewFakeOllama(8)
	defer srv.Close()
	const req = `{"model":"a","state":"Candidates\n  1. other:q.go:9\n","questions":{"endpoint":{"type":"choice","instructions":"i",` +
		`"criteria":{"c:z.go:3":"x","b:y.go:2":"y","a:x.go:1":"z","none":"n"}}}}`
	out := postJSON(t, srv.URL+"/v1/systemone", req)
	ans := out["answers"].(map[string]any)["endpoint"].(map[string]any)
	probs := ans["probabilities"].(map[string]any)
	if ans["choice"] != "c:z.go:3" || probs["c:z.go:3"] != 0.9682350407518616 || probs["none"] != 0.03168506057859045 {
		t.Errorf("answer %v, want c:z.go:3 (first option) with the recorded top and none probabilities", ans)
	}
	top, none := 0.9682350407518616, 0.03168506057859045 // float64 arithmetic, as the fake does
	rest := 1 - top - none
	if len(probs) != 4 || probs["b:y.go:2"] != rest/2 || probs["a:x.go:1"] != rest/2 {
		t.Errorf("probabilities %v, want the remaining mass %v split over the other two options", probs, rest)
	}

	// The state's "1." candidate (the top-ranked one) gets the top probability.
	ranked := strings.Replace(req, `"state":"Candidates\n  1. other:q.go:9\n"`, `"state":"Candidates (answer with one id, or none)\n  1. a:x.go:1\n     GET /x\n  2. c:z.go:3\n"`, 1)
	ans = postJSON(t, srv.URL+"/v1/systemone", ranked)["answers"].(map[string]any)["endpoint"].(map[string]any)
	probs = ans["probabilities"].(map[string]any)
	if ans["choice"] != "a:x.go:1" || probs["a:x.go:1"] != top || probs["c:z.go:3"] != rest/2 || probs["b:y.go:2"] != rest/2 {
		t.Errorf("answer %v, want a:x.go:1 (the state's 1.) with the recorded top probability", ans)
	}

	want, _ := os.ReadFile(systemoneRecording())
	var wantJSON map[string]any
	_ = json.Unmarshal(want, &wantJSON)
	recorded := `{"model":"a","state":"s","questions":{"endpoint":{"type":"choice","instructions":"i",` +
		`"criteria":{"billing-api:Controllers/InvoicesController.cs:31":"x","none":"n"}}}}`
	if out := postJSON(t, srv.URL+"/v1/systemone", recorded); !reflect.DeepEqual(out, wantJSON) {
		t.Errorf("recorded choice listed: %v, want the recording verbatim", out)
	}
	srv.SystemoneVerbatim.Store(true)
	if out := postJSON(t, srv.URL+"/v1/systemone", req); !reflect.DeepEqual(out, wantJSON) {
		t.Errorf("SystemoneVerbatim: %v, want the recording verbatim", out)
	}
}

func layoutQuestion() httpeval.Question {
	mk := func(file string, line int) httpeval.Endpoint {
		return httpeval.Endpoint{Ref: httpeval.Ref{Member: "catalog-api", File: file, Line: line},
			Method: "GET", ShownTemplate: "/items/{}", ShownHandler: "getItem"}
	}
	return httpeval.Question{
		Caller: httpeval.Caller{
			Ref:      httpeval.Ref{Member: "storefront", File: "shop/catalog_client.py", Line: 13},
			Language: "python", Method: "GET", URLExpr: `"/items/1"`, Symbol: "fetch",
			Snippet: "requests.get('/items/1')", SnippetStart: 13,
		},
		Candidates: []httpeval.Endpoint{mk("main.go", 10), mk("admin.go", 8)},
	}
}

// The fake's prompt parsers must keep reading what httpeval.PromptMaterial
// writes; a layout change shows here instead of silently skewing smoke results.
func TestFakePromptParsersReadPromptMaterial(t *testing.T) {
	prompt := httpeval.PromptMaterial(layoutQuestion())
	file, line := callerSite(prompt)
	if file != "shop/catalog_client.py" || line != 13 {
		t.Errorf("callerSite = %q, %d, want shop/catalog_client.py, 13", file, line)
	}
	if got := firstCandidate(prompt); got != "catalog-api:main.go:10" {
		t.Errorf("firstCandidate = %q, want catalog-api:main.go:10", got)
	}
}

func TestFakeAnswers500WhenPromptLayoutNotRecognised(t *testing.T) {
	srv := NewFakeOllama(8)
	defer srv.Close()
	post := func(path, body string) (int, string) {
		t.Helper()
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	chat := func(content string) string {
		b, _ := json.Marshal(map[string]any{
			"messages": []map[string]string{{"role": "user", "content": content}},
			"format":   map[string]any{"properties": map[string]any{"choice": map[string]any{"enum": []string{"a", "none"}}}},
		})
		return string(b)
	}
	so := func(state string) string {
		b, _ := json.Marshal(map[string]any{"state": state,
			"questions": map[string]any{"endpoint": map[string]any{"criteria": map[string]any{"a": "x", "none": "y"}}}})
		return string(b)
	}
	for name, c := range map[string]struct{ path, body string }{
		"chat":      {"/api/chat", chat("no caller section here")},
		"systemone": {"/v1/systemone", so("no candidate list here")},
	} {
		if code, body := post(c.path, c.body); code != 500 || !strings.Contains(body, "fake: prompt layout not recognised") {
			t.Errorf("%s: %d %q, want 500 fake: prompt layout not recognised", name, code, body)
		}
	}
	// A recognised layout still answers 200.
	p := httpeval.PromptMaterial(layoutQuestion())
	if code, body := post("/api/chat", chat(p)); code != 200 {
		t.Errorf("recognised chat prompt: %d %q, want 200", code, body)
	}
	if code, body := post("/v1/systemone", so(p)); code != 200 {
		t.Errorf("recognised systemone state: %d %q, want 200", code, body)
	}
	// No enum / no criteria: not a choice request, answered as before.
	if code, _ := post("/api/chat", `{"messages":[]}`); code != 200 {
		t.Errorf("chat without enum: %d, want 200", code)
	}
}

// The fake refuses a choice outside 2-16 options with the real service's 400.
func TestFakeOllamaSystemoneOptionLimit(t *testing.T) {
	srv := NewFakeOllama(8)
	defer srv.Close()
	srv.SystemoneVerbatim.Store(true) // the state has no prompt layout to rekey
	for n, want := range map[int]int{1: 400, 2: 200, 16: 200, 17: 400} {
		crit := make([]string, n)
		for i := range crit {
			crit[i] = fmt.Sprintf(`"o%d":"x"`, i)
		}
		body := `{"state":"","questions":{"endpoint":{"type":"choice","criteria":{` + strings.Join(crit, ",") + `}}}}`
		resp, err := http.Post(srv.URL+"/v1/systemone", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%d options: status %d, want %d", n, resp.StatusCode, want)
		}
		if want == 400 && !strings.Contains(string(b), "requires 2–16 options") {
			t.Errorf("%d options: body %q", n, b)
		}
	}
}

func systemoneRequest(file string, line int, opts ...string) string {
	crit := make([]string, 0, len(opts)+1)
	for _, o := range opts {
		crit = append(crit, fmt.Sprintf("%q:\"x\"", o))
	}
	crit = append(crit, `"none":"n"`)
	state := fmt.Sprintf("Caller\n  member: storefront\n  file: %s\n  line: %d\n  symbol: f\n\nCandidates\n  1. %s\n", file, line, opts[0])
	b, _ := json.Marshal(state)
	return `{"model":"nimble:9b","state":` + string(b) + `,"questions":{"endpoint":{"type":"choice","instructions":"i","criteria":{` + strings.Join(crit, ",") + `}}}}`
}

func answerOf(out map[string]any) (string, map[string]any) {
	ans := out["answers"].(map[string]any)["endpoint"].(map[string]any)
	return ans["choice"].(string), ans["probabilities"].(map[string]any)
}

// /api/tags lists nimble:9b with FakeNimbleDigest next to the embedding model.
func TestFakeOllamaTagsListNimble(t *testing.T) {
	srv := NewFakeOllama(8)
	defer srv.Close()
	if len(FakeNimbleDigest) != 64 {
		t.Fatalf("FakeNimbleDigest has %d chars, want 64", len(FakeNimbleDigest))
	}
	resp, err := http.Get(srv.URL + "/api/tags")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Models []struct{ Name, Model, Digest string } `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, m := range out.Models {
		names[m.Name] = m.Digest
	}
	if _, ok := names[fakeModelName]; !ok || names["nimble:9b"] != FakeNimbleDigest {
		t.Errorf("tags %v, want %s and nimble:9b with digest %s", names, fakeModelName, FakeNimbleDigest)
	}
}

// SetChoice answers the option for a request naming the caller (by body text or
// by the caller site in the state), spreading the rest over every other option;
// an unmatched request answers none at 0.9 once any rule exists.
func TestFakeOllamaSetChoice(t *testing.T) {
	srv := NewFakeOllama(8)
	defer srv.Close()
	srv.SetChoice("storefront:shop/a.py:9", "x:main.go:10", 0.95)
	srv.SetChoice("nowhere:", "x:main.go:10", 0.5)

	choice, probs := answerOf(postJSON(t, srv.URL+"/v1/systemone", systemoneRequest("shop/a.py", 9, "x:main.go:10", "x:main.go:11")))
	if choice != "x:main.go:10" || probs["x:main.go:10"] != 0.95 || len(probs) != 3 {
		t.Errorf("matched: %s %v", choice, probs)
	}
	var sum float64
	for _, p := range probs {
		sum += p.(float64)
	}
	if math.Abs(sum-1) > 1e-9 {
		t.Errorf("probabilities sum to %v, want 1", sum)
	}

	// A rule naming an option the request does not list answers none.
	choice, probs = answerOf(postJSON(t, srv.URL+"/v1/systemone", systemoneRequest("shop/a.py", 9, "y:other.go:1", "y:other.go:2")))
	if choice != "none" || len(probs) != 3 {
		t.Errorf("unlisted option: %s %v, want none with all options", choice, probs)
	}

	choice, probs = answerOf(postJSON(t, srv.URL+"/v1/systemone", systemoneRequest("shop/b.py", 1, "x:main.go:10")))
	if choice != "none" || probs["none"] != 0.9 || math.Abs(probs["x:main.go:10"].(float64)-0.1) > 1e-9 {
		t.Errorf("unmatched: %s %v, want none at 0.9", choice, probs)
	}
	if n := srv.Calls("/v1/systemone"); n != 3 {
		t.Errorf("Calls = %d, want 3", n)
	}
}

func TestFakeOllamaBodies(t *testing.T) {
	srv := NewFakeOllama(8)
	defer srv.Close()
	postJSON(t, srv.URL+"/api/embed", `{"model":"m","input":["one"]}`)
	postJSON(t, srv.URL+"/api/embed", `{"model":"m","input":["two"]}`)
	got := srv.Bodies("/api/embed")
	if len(got) != 2 || !strings.Contains(got[0], "one") || !strings.Contains(got[1], "two") {
		t.Errorf("Bodies = %q", got)
	}
	if len(srv.Bodies("/none")) != 0 {
		t.Error("Bodies of an unused path must be empty")
	}
}

// Down: /api/tags answers 503 and the other routes drop the connection;
// SetDown(false) restores service.
func TestFakeOllamaSetDown(t *testing.T) {
	srv := NewFakeOllama(8)
	defer srv.Close()
	srv.SetDown(true)
	resp, err := http.Get(srv.URL + "/api/tags")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("down tags status %d, want 503", resp.StatusCode)
	}
	if r, err := http.Post(srv.URL+"/v1/systemone", "application/json", strings.NewReader(`{}`)); err == nil {
		r.Body.Close()
		t.Errorf("down systemone answered %d, want a dropped connection", r.StatusCode)
	}
	if n := srv.Calls("/v1/systemone"); n != 1 {
		t.Errorf("Calls while down = %d, want 1", n)
	}
	srv.SetDown(false)
	resp, err = http.Get(srv.URL + "/api/tags")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("after SetDown(false): %v %v", resp, err)
	}
	resp.Body.Close()
}
