package httpeval

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func recording(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// recordedQuestion has the two candidates of the recorded exchange.
func recordedQuestion() Question {
	q := promptQuestion()
	q.Candidates = []Endpoint{
		{Ref: Ref{Member: "billing-api", File: "Controllers/InvoicesController.cs", Line: 31},
			Method: "POST", Template: "/api/Invoices/{}/pay?sig=RAWSIG", Handler: "Pay",
			ShownTemplate: "/api/Invoices/{}/pay", ShownHandler: "Pay"},
		{Ref: Ref{Member: "catalog-api", File: "main.go", Line: 20},
			Method: "GET", Template: "/items/{}", Handler: "getItem",
			ShownTemplate: "/items/{}", ShownHandler: "getItem"},
	}
	return q
}

func newAutotrust(url string) *Autotrust {
	return &Autotrust{Endpoint: url, Model: "autotrust-jev:9b", HTTP: &http.Client{}, Timeout: 5 * time.Second}
}

func replay(body []byte, status int) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}
}

// TestAutotrustRequestMatchesRecording: apart from state (PromptMaterial),
// the request is the recorded one.
func TestAutotrustRequestMatchesRecording(t *testing.T) {
	s := newChatServer(t, replay(recording(t, "systemone_choice_response.json"), http.StatusOK))
	q := recordedQuestion()
	if a := newAutotrust(s.URL).Decide(context.Background(), q); a.Err != nil {
		t.Fatalf("Decide: %v", a.Err)
	}
	if s.path != "POST /v1/systemone" {
		t.Errorf("request %q, want POST /v1/systemone", s.path)
	}
	if strings.Contains(string(s.body), "RAWSIG") {
		t.Errorf("request shows a raw template instead of its display form:\n%s", s.body)
	}
	var got, want map[string]any
	if err := json.Unmarshal(s.body, &got); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if err := json.Unmarshal(recording(t, "systemone_choice_request.json"), &want); err != nil {
		t.Fatal(err)
	}
	if got["state"] != PromptMaterial(q) {
		t.Errorf("state is not PromptMaterial(q):\n%v", got["state"])
	}
	got["state"], want["state"] = nil, nil
	if !reflect.DeepEqual(got, want) {
		g, _ := json.MarshalIndent(got, "", " ")
		w, _ := json.MarshalIndent(want, "", " ")
		t.Errorf("request\n%s\nwant (recording)\n%s", g, w)
	}
}

func TestAutotrustReplyMapping(t *testing.T) {
	s := newChatServer(t, replay(recording(t, "systemone_choice_response.json"), http.StatusOK))
	at := newAutotrust(s.URL)
	a := at.Decide(context.Background(), recordedQuestion())
	if a.Err != nil {
		t.Fatalf("Decide: %v", a.Err)
	}
	want := map[string]float64{
		"billing-api:Controllers/InvoicesController.cs:31": 0.9682350407518616,
		"catalog-api:main.go:20":                           7.98986695478265e-05,
		"none":                                             0.03168506057859045,
	}
	if !reflect.DeepEqual(a.Probs, want) {
		t.Errorf("probs %v, want every option %v", a.Probs, want)
	}
	best := ""
	for id, p := range a.Probs {
		if best == "" || p > a.Probs[best] {
			best = id
		}
	}
	if a.Choice != best {
		t.Errorf("choice %q, want the highest-probability option %q", a.Choice, best)
	}
	if a.Evidence != nil {
		t.Errorf("evidence %v, want none", a.Evidence)
	}
	if at.Name() != "autotrust" || at.ConfidenceKind() != "probability" {
		t.Errorf("name %q kind %q", at.Name(), at.ConfidenceKind())
	}
}

func TestAutotrustRouteMissingIsUnavailable(t *testing.T) {
	s := newChatServer(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	at := newAutotrust(s.URL)
	for i := 0; i < 3; i++ {
		a := at.Decide(context.Background(), recordedQuestion())
		if !errors.Is(a.Err, ErrUnavailable) {
			t.Errorf("call %d: %v, want ErrUnavailable", i, a.Err)
		}
	}
	if n := s.calls.Load(); n != 1 {
		t.Errorf("requests = %d, want 1 (none after the 404)", n)
	}
}

func TestAutotrustErrors(t *testing.T) {
	resp := string(recording(t, "systemone_choice_response.json"))
	const best = `"choice": "billing-api:Controllers/InvoicesController.cs:31"`
	for name, tc := range map[string]struct {
		body   string
		status int
	}{
		"recorded error":      {string(recording(t, "systemone_error_response.json")), http.StatusBadRequest},
		"model not found":     {`{"error":"model 'autotrust-jev:9b' not found"}`, http.StatusNotFound},
		"malformed":           {`{"answers": {"endpoint": `, http.StatusOK},
		"no endpoint answer":  {`{"answers": {}}`, http.StatusOK},
		"choice outside list": {strings.Replace(resp, best, `"choice": "orders:x.go:1"`, 1), http.StatusOK},
		"probability above 1": {strings.Replace(resp, "0.9682350407518616", "1.2", 1), http.StatusOK},
		"probability below 0": {strings.Replace(resp, "7.98986695478265e-05", "-0.01", 1), http.StatusOK},
		"choice without probability": {strings.Replace(resp,
			`"billing-api:Controllers/InvoicesController.cs:31": 0.9682350407518616,`, "", 1), http.StatusOK},
		"probability for an unknown option": {strings.Replace(resp, `"none": 0.03168506057859045`,
			`"none": 0.03168506057859045, "orders:x.go:1": 0.0`, 1), http.StatusOK},
		"listed option without probability": {strings.Replace(resp,
			`"catalog-api:main.go:20": 7.98986695478265e-05,`, "", 1), http.StatusOK},
		"server error": {`{"error":"internal"}`, http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			s := newChatServer(t, replay([]byte(tc.body), tc.status))
			a := newAutotrust(s.URL).Decide(context.Background(), recordedQuestion())
			if a.Err == nil || errors.Is(a.Err, ErrUnavailable) {
				t.Errorf("answer %+v, want an error (not unavailable)", a)
			}
		})
	}
}

func TestAutotrustTimeout(t *testing.T) {
	s := newChatServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	at := newAutotrust(s.URL)
	at.Timeout = 50 * time.Millisecond
	if a := at.Decide(context.Background(), recordedQuestion()); a.Err == nil || errors.Is(a.Err, ErrUnavailable) {
		t.Errorf("answer %+v, want a timeout error", a)
	}
}

// With no candidate the only option is none, and systemone rejects a choice
// with one option: the decider answers none without a request and without a
// probability (none was not asked, so none is fabricated).
func TestAutotrustNoCandidates(t *testing.T) {
	s := newChatServer(t, replay(recording(t, "systemone_choice_response.json"), http.StatusOK))
	q := recordedQuestion()
	q.Candidates = nil
	a := newAutotrust(s.URL).Decide(context.Background(), q)
	if a.Err != nil || a.Choice != NoneChoice || a.Probs != nil {
		t.Errorf("answer %+v, want none with nil Probs", a)
	}
	if n := s.calls.Load(); n != 0 {
		t.Errorf("requests = %d, want 0", n)
	}
}
