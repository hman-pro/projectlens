package smoketest

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
)

const fakeModelName = "qwen3-embedding:0.6b"

// systemoneRecording returns the path of the real /v1/systemone choice
// exchange recorded for spec 006 (see its NOTES.md), located from this source
// file so any working directory works.
func systemoneRecording() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return filepath.Join("..", "httpeval", "testdata", "systemone_choice_response.json")
	}
	return filepath.Join(filepath.Dir(file), "..", "httpeval", "testdata", "systemone_choice_response.json")
}

// chatReply is the canned /api/chat answer: a qwen-style structured reply
// (research R8) choosing "none", which is an option of every shortlist.
const chatReply = `{"choice":"none","confidence":0.5,"evidence":[]}`

// Request is one HTTP request the fake received.
type Request struct {
	Method, Path string
	Body         []byte
}

type embedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type embedResponse struct {
	Model      string      `json:"model"`
	Embeddings [][]float64 `json:"embeddings"`
}

// FakeOllama is an httptest server that counts the /api/embed requests it
// serves and records every request it receives, on any route. With
// SystemoneMissing set, /v1/systemone answers like an Ollama without that
// route: 404 "404 page not found".
type FakeOllama struct {
	*httptest.Server
	SystemoneMissing atomic.Bool
	embedCalls       atomic.Int64

	mu       sync.Mutex
	requests []Request
}

// Requests returns a copy of every request received so far, in arrival order.
func (f *FakeOllama) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.requests...)
}

// Calls returns how many requests, of any method, arrived for path.
func (f *FakeOllama) Calls(path string) int {
	n := 0
	for _, r := range f.Requests() {
		if r.Path == path {
			n++
		}
	}
	return n
}

// EmbedCalls returns how many POST /api/embed requests have been served.
func (f *FakeOllama) EmbedCalls() int64 { return f.embedCalls.Load() }

// NewFakeOllama starts an httptest server that mimics the Ollama endpoints
// ProjectLens uses: POST /api/embed and GET /api/tags, plus the eval-http
// model routes POST /api/chat (chatReply) and POST /v1/systemone (the
// recorded exchange replayed). Embeddings are deterministic functions of the
// input text with the given dimensionality.
func NewFakeOllama(dim int) *FakeOllama {
	f := &FakeOllama{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/embed", func(w http.ResponseWriter, r *http.Request) {
		f.embedCalls.Add(1)
		var req embedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		resp := embedResponse{Model: req.Model, Embeddings: make([][]float64, len(req.Input))}
		for i, text := range req.Input {
			resp.Embeddings[i] = FakeVector(text, dim)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("GET /api/tags", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"name":"` + fakeModelName + `"}]}`))
	})
	mux.HandleFunc("POST /api/chat", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"message": map[string]string{"role": "assistant", "content": chatReply},
			"done":    true,
		})
	})
	mux.HandleFunc("POST /v1/systemone", func(w http.ResponseWriter, r *http.Request) {
		if f.SystemoneMissing.Load() {
			http.NotFound(w, r)
			return
		}
		rec, err := os.ReadFile(systemoneRecording())
		if err != nil {
			http.Error(w, "fake ollama: read systemone recording: "+err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(rec)
	})
	f.Server = httptest.NewServer(f.record(mux))
	return f
}

// record wraps h so every request's method, path and full body are kept
// before h sees the (restored) body. A body that cannot be read in full is
// recorded as far as it was read and answered 500, never passed on.
func (f *FakeOllama) record(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		f.mu.Lock()
		f.requests = append(f.requests, Request{Method: r.Method, Path: r.URL.Path, Body: body})
		f.mu.Unlock()
		if err != nil {
			http.Error(w, "fake ollama: read request body: "+err.Error(), http.StatusInternalServerError)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		h.ServeHTTP(w, r)
	})
}

// FakeVector returns a deterministic unit-length vector of length dim derived
// from text: a PCG seeded by sha256(text) feeds NormFloat64, then L2-normalized.
func FakeVector(text string, dim int) []float64 {
	sum := sha256.Sum256([]byte(text))
	rng := rand.New(rand.NewPCG(binary.LittleEndian.Uint64(sum[0:8]), binary.LittleEndian.Uint64(sum[8:16])))
	vec := make([]float64, dim)
	var norm float64
	for i := range vec {
		vec[i] = rng.NormFloat64()
		norm += vec[i] * vec[i]
	}
	norm = math.Sqrt(norm)
	if norm == 0 {
		return vec
	}
	for i := range vec {
		vec[i] /= norm
	}
	return vec
}
