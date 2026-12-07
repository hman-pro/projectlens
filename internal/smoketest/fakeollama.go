package smoketest

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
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

// chatReply is the canned /api/chat answer to a request without a choice
// enum: a qwen-style structured reply (research R8) choosing "none".
const chatReply = `{"choice":"none","confidence":0.5,"evidence":[]}`

// chatConfidence is the fake qwen's confidence in its choice.
const chatConfidence = 0.8

type chatRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	Format struct {
		Properties struct {
			Choice struct {
				Enum []string `json:"enum"`
			} `json:"choice"`
		} `json:"properties"`
	} `json:"format"`
}

// chatAnswer is the fake qwen's reply: the first option of the request's
// choice enum (the top-ranked candidate) at chatConfidence, citing the
// caller's file and line as the prompt's Caller section states them; without
// an enum, chatReply. A choice request whose prompt has no Caller section is
// an error, never an evidence-less answer.
func chatAnswer(req chatRequest) (string, error) {
	enum := req.Format.Properties.Choice.Enum
	if len(enum) == 0 {
		return chatReply, nil
	}
	type evidence struct {
		File      string `json:"file"`
		LineStart int    `json:"line_start"`
		LineEnd   int    `json:"line_end"`
	}
	ev := []evidence{}
	for _, m := range req.Messages {
		if m.Role != "user" {
			continue
		}
		file, line := callerSite(m.Content)
		if file == "" || line <= 0 {
			return "", errPromptLayout
		}
		ev = append(ev, evidence{File: file, LineStart: line, LineEnd: line})
	}
	if len(ev) == 0 {
		return "", errPromptLayout
	}
	out, _ := json.Marshal(map[string]any{"choice": enum[0], "confidence": chatConfidence, "evidence": ev})
	return string(out), nil
}

// errPromptLayout is answered 500 when a choice request's prompt does not
// have the layout httpeval.PromptMaterial writes.
var errPromptLayout = errors.New("fake: prompt layout not recognised")

// callerSite reads the first "  file: " and "  line: " lines of a prompt,
// which belong to its Caller section.
func callerSite(prompt string) (string, int) {
	file, line := "", 0
	for _, l := range strings.Split(prompt, "\n") {
		switch {
		case file == "" && strings.HasPrefix(l, "  file: "):
			file = strings.TrimPrefix(l, "  file: ")
		case line == 0 && strings.HasPrefix(l, "  line: "):
			line, _ = strconv.Atoi(strings.TrimPrefix(l, "  line: "))
		}
	}
	return file, line
}

// rekeySystemone moves the recorded answer onto the request's own options
// when the recorded choice is not one of them: the recorded top probability
// goes to the state's "1." candidate (the top-ranked one, as the fake qwen
// picks), else to the first non-none option in the request's key order, and
// that option is the choice; the recorded none probability goes to none, and
// the remaining mass is split evenly over the other options. ok is false (replay verbatim) when the
// request has no criteria, no non-none option, or lists the recorded choice.
func rekeySystemone(rec, reqBody []byte) ([]byte, bool, error) {
	var req struct {
		State     string `json:"state"`
		Questions map[string]struct {
			Criteria json.RawMessage `json:"criteria"`
		} `json:"questions"`
	}
	if json.Unmarshal(reqBody, &req) != nil {
		return nil, false, nil
	}
	var resp map[string]any
	if json.Unmarshal(rec, &resp) != nil {
		return nil, false, nil
	}
	answers, _ := resp["answers"].(map[string]any)
	for name, q := range req.Questions {
		keys := objectKeys(q.Criteria)
		var opts []string
		for _, k := range keys {
			if k != "none" {
				opts = append(opts, k)
			}
		}
		recAns, _ := answers[name].(map[string]any)
		if recAns == nil || len(opts) == 0 {
			return nil, false, nil
		}
		choice, _ := recAns["choice"].(string)
		if slices.Contains(keys, choice) {
			return nil, false, nil
		}
		probs, _ := recAns["probabilities"].(map[string]any)
		top, _ := probs[choice].(float64)
		none, _ := probs["none"].(float64)
		rest := 1 - top - none
		first := firstCandidate(req.State)
		if first == "" {
			return nil, false, errPromptLayout
		}
		chosen := opts[0]
		if slices.Contains(opts, first) {
			chosen = first
		}
		out := map[string]float64{chosen: top, "none": none}
		for _, k := range opts {
			if k != chosen {
				out[k] = rest / float64(len(opts)-1)
			}
		}
		recAns["choice"], recAns["probabilities"] = chosen, out
	}
	b, err := json.Marshal(resp)
	return b, err == nil, nil
}

// criteriaCount is the largest number of criteria in the request's questions,
// or -1 when the body has no question with criteria.
func criteriaCount(body []byte) int {
	var req struct {
		Questions map[string]struct {
			Criteria map[string]json.RawMessage `json:"criteria"`
		} `json:"questions"`
	}
	n := -1
	if json.Unmarshal(body, &req) != nil {
		return n
	}
	for _, q := range req.Questions {
		if q.Criteria != nil {
			n = max(n, len(q.Criteria))
		}
	}
	return n
}

// firstCandidate is the id a prompt lists as candidate "1." (the shortlist's
// top-ranked one), or "" when the prompt has no such line.
func firstCandidate(prompt string) string {
	for _, l := range strings.Split(prompt, "\n") {
		if id, ok := strings.CutPrefix(l, "  1. "); ok {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

// objectKeys returns the keys of a JSON object in document order.
func objectKeys(raw json.RawMessage) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var keys []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return keys
		}
		k, _ := t.(string)
		keys = append(keys, k)
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return keys
		}
	}
	return keys
}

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
// route: 404 "404 page not found". With SystemoneVerbatim set, /v1/systemone
// replays the recording unchanged even when its choice is not an option.
type FakeOllama struct {
	*httptest.Server
	SystemoneMissing  atomic.Bool
	SystemoneVerbatim atomic.Bool
	embedCalls        atomic.Int64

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
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		answer, err := chatAnswer(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"message": map[string]string{"role": "assistant", "content": answer},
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
		body, _ := io.ReadAll(r.Body)
		// Like the real service: a choice takes 2-16 options (autotrust-jev).
		if n := criteriaCount(body); n >= 0 && (n < 2 || n > 16) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"question 0: AutoTrust decision choice requires 2–16 options"}`))
			return
		}
		if !f.SystemoneVerbatim.Load() {
			out, ok, err := rekeySystemone(rec, body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if ok {
				rec = out
			}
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
