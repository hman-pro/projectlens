package httpeval

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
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
		if a.Err == nil || errors.Is(a.Err, ErrUnavailable) {
			t.Errorf("a model-not-found 404 is an error, not unavailable: %+v", a)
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
