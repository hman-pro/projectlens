package httpeval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// chatServer answers POST /api/chat with content as the assistant message and
// keeps the last request body.
type chatServer struct {
	*httptest.Server
	calls atomic.Int64
	path  string
	body  []byte
}

func newChatServer(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) *chatServer {
	t.Helper()
	s := &chatServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.calls.Add(1)
		s.path = r.Method + " " + r.URL.Path
		s.body, _ = io.ReadAll(r.Body)
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func chatContent(content string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "qwen3-coder:30b", "done": true,
			"message": map[string]string{"role": "assistant", "content": content},
		})
	}
}

func newQwen(url string) *Qwen {
	return &Qwen{Endpoint: url, Model: "qwen3-coder:30b", HTTP: &http.Client{}, Timeout: 5 * time.Second}
}

func TestQwenRequest(t *testing.T) {
	s := newChatServer(t, chatContent(`{"choice":"none","confidence":0.5,"evidence":[]}`))
	q := promptQuestion()
	a := newQwen(s.URL).Decide(context.Background(), q)
	if a.Err != nil {
		t.Fatalf("Decide: %v", a.Err)
	}
	if s.path != "POST /api/chat" {
		t.Errorf("request %q, want POST /api/chat", s.path)
	}
	var req struct {
		Model   string `json:"model"`
		Stream  *bool  `json:"stream"`
		Options struct {
			Temperature *float64 `json:"temperature"`
		} `json:"options"`
		Messages []struct{ Role, Content string } `json:"messages"`
		Format   struct {
			Type       string `json:"type"`
			Properties struct {
				Choice struct {
					Type string   `json:"type"`
					Enum []string `json:"enum"`
				} `json:"choice"`
				Confidence struct {
					Type string `json:"type"`
				} `json:"confidence"`
				Evidence struct {
					Type  string `json:"type"`
					Items struct {
						Type       string                       `json:"type"`
						Properties map[string]map[string]string `json:"properties"`
						Required   []string                     `json:"required"`
					} `json:"items"`
				} `json:"evidence"`
			} `json:"properties"`
			Required []string `json:"required"`
		} `json:"format"`
	}
	if err := json.Unmarshal(s.body, &req); err != nil {
		t.Fatalf("decode request: %v\n%s", err, s.body)
	}
	if req.Model != "qwen3-coder:30b" || req.Stream == nil || *req.Stream {
		t.Errorf("model %q stream %v, want qwen3-coder:30b and stream:false", req.Model, req.Stream)
	}
	if req.Options.Temperature == nil || *req.Options.Temperature != 0 {
		t.Errorf("options.temperature %v, want 0", req.Options.Temperature)
	}
	f := req.Format
	if f.Type != "object" || !reflect.DeepEqual(f.Required, []string{"choice", "confidence", "evidence"}) {
		t.Errorf("format type %q required %v", f.Type, f.Required)
	}
	if f.Properties.Choice.Type != "string" || !reflect.DeepEqual(f.Properties.Choice.Enum, options(q)) {
		t.Errorf("choice schema %+v, want string enum %v", f.Properties.Choice, options(q))
	}
	if f.Properties.Confidence.Type != "number" || f.Properties.Evidence.Type != "array" {
		t.Errorf("confidence %+v evidence %+v", f.Properties.Confidence, f.Properties.Evidence.Type)
	}
	it := f.Properties.Evidence.Items
	if it.Type != "object" || it.Properties["file"]["type"] != "string" ||
		it.Properties["line_start"]["type"] != "integer" || it.Properties["line_end"]["type"] != "integer" ||
		!reflect.DeepEqual(it.Required, []string{"file", "line_start", "line_end"}) {
		t.Errorf("evidence items schema %+v", it)
	}
	if len(req.Messages) != 2 || req.Messages[0].Role != "system" || req.Messages[1].Role != "user" {
		t.Fatalf("messages %+v, want system then user", req.Messages)
	}
	if req.Messages[1].Content != PromptMaterial(q) {
		t.Errorf("user message is not PromptMaterial(q):\n%s", req.Messages[1].Content)
	}
}

func TestQwenReplyMapping(t *testing.T) {
	s := newChatServer(t, chatContent(`{"choice":"catalog-api:main.go:10","confidence":0.8,`+
		`"evidence":[{"file":"shop/billing_client.py","line_start":10,"line_end":11}]}`))
	qw := newQwen(s.URL)
	a := qw.Decide(context.Background(), promptQuestion())
	if a.Err != nil {
		t.Fatalf("Decide: %v", a.Err)
	}
	if a.Choice != "catalog-api:main.go:10" || !reflect.DeepEqual(a.Probs, map[string]float64{"catalog-api:main.go:10": 0.8}) {
		t.Errorf("answer %+v", a)
	}
	if !reflect.DeepEqual(a.Evidence, []LineRef{{File: "shop/billing_client.py", Start: 10, End: 11}}) {
		t.Errorf("evidence %+v", a.Evidence)
	}
	if qw.Name() != "qwen" || qw.ConfidenceKind() != "self_reported" {
		t.Errorf("name %q kind %q", qw.Name(), qw.ConfidenceKind())
	}
}

func TestQwenErrors(t *testing.T) {
	for name, content := range map[string]string{
		"malformed json":      `{"choice": "none", "confidence": `,
		"not an object":       `"none"`,
		"choice outside list": `{"choice":"orders:x.go:1","confidence":0.9,"evidence":[]}`,
		"empty choice":        `{"choice":"","confidence":0.9,"evidence":[]}`,
		"confidence above 1":  `{"choice":"none","confidence":1.5,"evidence":[]}`,
		"confidence below 0":  `{"choice":"none","confidence":-0.1,"evidence":[]}`,
		"no confidence":       `{"choice":"none","evidence":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newChatServer(t, chatContent(content))
			a := newQwen(s.URL).Decide(context.Background(), promptQuestion())
			if a.Err == nil || errors.Is(a.Err, ErrUnavailable) {
				t.Errorf("answer %+v, want an error (not unavailable)", a)
			}
		})
	}
	t.Run("model not found 404", func(t *testing.T) {
		s := newChatServer(t, func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"error":"model 'qwen3-coder:30b' not found"}`, http.StatusNotFound)
		})
		a := newQwen(s.URL).Decide(context.Background(), promptQuestion())
		if !errors.Is(a.Err, ErrUnavailable) {
			t.Errorf("a model-not-found 404 is unavailable: %+v", a)
		}
	})
	t.Run("server error 500", func(t *testing.T) {
		s := newChatServer(t, func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"error":"llama runner process has terminated"}`, http.StatusInternalServerError)
		})
		qw := newQwen(s.URL)
		for i := 0; i < 2; i++ {
			if a := qw.Decide(context.Background(), promptQuestion()); a.Err == nil || errors.Is(a.Err, ErrUnavailable) {
				t.Errorf("call %d: a 500 is an error, not unavailable: %+v", i, a)
			}
		}
		if n := s.calls.Load(); n != 2 {
			t.Errorf("requests = %d, want 2 (a 500 does not stop the decider)", n)
		}
	})
	t.Run("route missing", func(t *testing.T) {
		s := newChatServer(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
		qw := newQwen(s.URL)
		for i := 0; i < 2; i++ {
			if a := qw.Decide(context.Background(), promptQuestion()); !errors.Is(a.Err, ErrUnavailable) {
				t.Errorf("call %d: %v, want ErrUnavailable", i, a.Err)
			}
		}
		if n := s.calls.Load(); n != 1 {
			t.Errorf("requests = %d, want 1 (none after the 404)", n)
		}
	})
}

func TestQwenTimeout(t *testing.T) {
	s := newChatServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
		chatContent(`{"choice":"none","confidence":0.5,"evidence":[]}`)(w, r)
	})
	qw := newQwen(s.URL)
	qw.Timeout = 50 * time.Millisecond
	start := time.Now()
	a := qw.Decide(context.Background(), promptQuestion())
	if a.Err == nil || a.Choice != "" || errors.Is(a.Err, ErrUnavailable) {
		t.Errorf("answer %+v, want a timeout error", a)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Decide took %v with a 50ms timeout", d)
	}
}

// TestQwenFitGolden: a question under the limit sends the bytes the decider
// sent before fitting existed, plus options.num_ctx and nothing else (spec 007
// SC-002, FR-011).
func TestQwenFitGolden(t *testing.T) {
	s := newChatServer(t, chatContent(`{"choice":"none","confidence":0.5,"evidence":[]}`))
	if a := newQwen(s.URL).Decide(context.Background(), promptQuestion()); a.Err != nil {
		t.Fatalf("Decide: %v", a.Err)
	}
	old := string(recording(t, "qwen_fit_golden.json"))
	const from = `"options":{"temperature":0}`
	if !strings.Contains(old, from) {
		t.Fatalf("golden has no %s", from)
	}
	want := strings.Replace(old, from, `"options":{"num_ctx":32768,"temperature":0}`, 1)
	if string(s.body) != want {
		t.Errorf("request differs from the golden plus num_ctx:\n got %s\nwant %s", s.body, want)
	}
}

func sentNumCtx(t *testing.T, body []byte) int {
	t.Helper()
	var req struct {
		Options struct {
			NumCtx *int `json:"num_ctx"`
		} `json:"options"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.Options.NumCtx == nil {
		t.Fatalf("no options.num_ctx in %s (%v)", body, err)
	}
	return *req.Options.NumCtx
}

func TestQwenNumCtxPinned(t *testing.T) {
	s := newChatServer(t, chatContent(`{"choice":"none","confidence":0.5,"evidence":[]}`))
	d := newQwen(s.URL)
	d.Decide(context.Background(), promptQuestion())
	if got := sentNumCtx(t, s.body); got != 32768 {
		t.Errorf("default num_ctx %d, want 32768", got)
	}
	d.NumCtx = 8192
	d.Decide(context.Background(), promptQuestion())
	if got := sentNumCtx(t, s.body); got != 8192 {
		t.Errorf("num_ctx %d, want 8192", got)
	}
}

// bigConfigQuestion has n config values of about 400 bytes each.
func bigConfigQuestion(n int) Question {
	q := promptQuestion()
	q.Config = nil
	for i := 0; i < n; i++ {
		q.Config = append(q.Config, ConfigValue{Member: "storefront", File: "config.yaml", Line: i + 1,
			Key: fmt.Sprintf("services.key%d", i), Value: strings.Repeat("v", 400)})
	}
	return q
}

func TestQwenFitsTheInputLimit(t *testing.T) {
	s := newChatServer(t, chatContent(`{"choice":"none","confidence":0.5,"evidence":[]}`))
	d := newQwen(s.URL)
	d.NumCtx = 2304 // limit 1280 tokens = 3200 bytes; was 2048 before the system text gained the resolved-path clause
	q := bigConfigQuestion(30)
	if a := d.Decide(context.Background(), q); a.Err != nil {
		t.Fatalf("Decide: %v", a.Err)
	}
	var req struct {
		Messages []struct{ Role, Content string } `json:"messages"`
		Format   json.RawMessage                  `json:"format"`
	}
	if err := json.Unmarshal(s.body, &req); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(req.Messages[1].Content, strings.Repeat("v", 400)); n == 0 || n >= 30 {
		t.Errorf("%d of 30 config values sent, want some but not all", n)
	}
	if est := estimateTokens(len(qwenSystem) + len(req.Messages[1].Content) + len(req.Format)); est > 1280 {
		t.Errorf("estimate %d tokens over the limit 1280", est)
	}
	if st := d.Settings(); st.Asked != 1 || st.Fitted != 1 || st.TooLarge != 0 || st.Refitted != 0 {
		t.Errorf("settings %+v", st)
	}
}

func TestQwenTooLargeSendsNothing(t *testing.T) {
	s := newChatServer(t, chatContent(`{"choice":"none","confidence":0.5,"evidence":[]}`))
	d := newQwen(s.URL)
	d.NumCtx = 1100 // limit 76 tokens: the system prompt alone is over
	a := d.Decide(context.Background(), bigConfigQuestion(2))
	if a.Err == nil || ErrorReason(a.Err) != "question too large for the model" {
		t.Fatalf("err %v, want too large", a.Err)
	}
	if s.calls.Load() != 0 {
		t.Errorf("%d requests, want none", s.calls.Load())
	}
	if st := d.Settings(); st.Asked != 1 || st.TooLarge != 1 {
		t.Errorf("settings %+v", st)
	}
}

func chatWithCount(content string, evalCount int) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		reply := map[string]any{"model": "qwen3-coder:30b", "done": true,
			"message": map[string]string{"role": "assistant", "content": content}}
		if evalCount >= 0 {
			reply["prompt_eval_count"] = evalCount
		}
		_ = json.NewEncoder(w).Encode(reply)
	}
}

func TestQwenPromptCut(t *testing.T) {
	const ok = `{"choice":"none","confidence":0.5,"evidence":[]}`
	for _, tc := range []struct {
		name  string
		count int
		cut   bool
	}{
		{"below", 32768 - 1025, false},
		{"at the limit", 32768 - 1024, true},
		{"full context", 32768, true},
		{"absent", -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newChatServer(t, chatWithCount(ok, tc.count))
			a := newQwen(s.URL).Decide(context.Background(), promptQuestion())
			if !tc.cut {
				if a.Err != nil {
					t.Fatalf("err %v", a.Err)
				}
				return
			}
			if a.Err == nil || ErrorReason(a.Err) != "prompt may have been cut" {
				t.Errorf("err %v, want prompt may have been cut", a.Err)
			}
		})
	}
}

func TestQwenSettings(t *testing.T) {
	s := newChatServer(t, chatContent(`{"choice":"none","confidence":0.5,"evidence":[]}`))
	d := newQwen(s.URL)
	d.Decide(context.Background(), promptQuestion())
	want := DeciderSettings{Model: "qwen3-coder:30b", InputTokens: 32768 - 1024, NumCtx: 32768, Asked: 1}
	if got := d.Settings(); got != want {
		t.Errorf("settings %+v, want %+v", got, want)
	}
}
