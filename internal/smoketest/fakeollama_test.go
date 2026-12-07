package smoketest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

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
