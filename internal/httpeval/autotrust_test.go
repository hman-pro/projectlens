package httpeval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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

// manyCandidates has n candidates with ids m:f.go:1 .. m:f.go:n, in shortlist order.
func manyCandidates(n int) Question {
	q := promptQuestion()
	q.Candidates = nil
	for i := 1; i <= n; i++ {
		q.Candidates = append(q.Candidates, Endpoint{
			Ref: Ref{Member: "m", File: "f.go", Line: i}, Method: "GET", Template: "/r/{}", Handler: "h",
			ShownTemplate: "/r/{}", ShownHandler: "h"})
	}
	return q
}

// limitedSystemone answers like the real service for a model with 2-16
// options: HTTP 400 outside that range, else the recorded reply.
func limitedSystemone(t *testing.T) func(w http.ResponseWriter, r *http.Request) {
	rec := recording(t, "systemone_choice_response.json")
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Questions map[string]struct {
				Criteria map[string]string `json:"criteria"`
			} `json:"questions"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &req)
		for _, q := range req.Questions {
			if n := len(q.Criteria); n < 2 || n > 16 {
				replay([]byte(`{"error":"question 0: AutoTrust decision choice requires 2–16 options"}`), http.StatusBadRequest)(w, r)
				return
			}
		}
		replay(rec, http.StatusOK)(w, r)
	}
}

// criteriaOf returns the request's criteria keys.
func criteriaOf(t *testing.T, body []byte) map[string]string {
	t.Helper()
	var req struct {
		Questions map[string]struct {
			Criteria map[string]string `json:"criteria"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	return req.Questions[autotrustQuestion].Criteria
}

func TestAutotrustCapsOptionsAtModelLimit(t *testing.T) {
	cases := []struct {
		model      string
		candidates int
		wantOpts   int // criteria sent, none included
		wantCapped bool
	}{
		{"autotrust-jev:9b", 20, 16, true},
		{"autotrust-jev:9b", 15, 16, false},
		{"nimble:9b", 25, 26, false},
		{"nimble:9b", 26, 26, true},
		{"nimble:9b", 20, 21, false},
		{"foo:1b", 20, 16, true},
		{"Nimble:latest", 30, 26, true},
		{"TEV1", 30, 24, true},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s/%d", c.model, c.candidates), func(t *testing.T) {
			s := newChatServer(t, limitedLikeModel(t))
			d := newAutotrust(s.URL)
			d.Model = c.model
			q := manyCandidates(c.candidates)
			d.Decide(context.Background(), q)
			crit := criteriaOf(t, s.body)
			if len(crit) != c.wantOpts {
				t.Fatalf("%d criteria, want %d", len(crit), c.wantOpts)
			}
			if _, ok := crit[NoneChoice]; !ok {
				t.Error("none option missing")
			}
			// the kept candidates are the first ones, in shortlist order
			for i, e := range q.Candidates {
				_, in := crit[e.ID()]
				if want := i < c.wantOpts-1; in != want {
					t.Errorf("candidate %d (%s) present=%v, want %v", i+1, e.ID(), in, want)
				}
			}
			st := d.CapStats()
			if (st.Capped == 1) != c.wantCapped || st.Asked != 1 {
				t.Errorf("stats %+v, wantCapped %v", st, c.wantCapped)
			}
		})
	}
}

// limitedLikeModel accepts any count: this test inspects the request only.
func limitedLikeModel(t *testing.T) func(w http.ResponseWriter, r *http.Request) {
	return replay(recording(t, "systemone_choice_response.json"), http.StatusOK)
}

// TestAutotrustFakeRefusesTooManyOptions: the fake guards the limit, so an
// uncapped request would fail like the real service did.
func TestAutotrustFakeRefusesTooManyOptions(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(limitedSystemone(t)))
	t.Cleanup(s.Close)
	q := manyCandidates(20)
	if a := newAutotrust(s.URL).Decide(context.Background(), q); a.Err != nil && strings.Contains(a.Err.Error(), "requires 2–16") {
		t.Fatalf("capped request refused: %v", a.Err)
	}
	// raw 17 criteria
	crit := map[string]string{}
	for i := 0; i < 17; i++ {
		crit[fmt.Sprint(i)] = "x"
	}
	body, _ := json.Marshal(map[string]any{"questions": map[string]any{"endpoint": map[string]any{"criteria": crit}}})
	resp, err := http.Post(s.URL+"/v1/systemone", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status %d, want 400", resp.StatusCode)
	}
}

func TestAutotrustCapStatsCountQuestions(t *testing.T) {
	s := newChatServer(t, limitedLikeModel(t))
	d := newAutotrust(s.URL)
	d.Decide(context.Background(), manyCandidates(20))
	d.Decide(context.Background(), manyCandidates(3))
	d.Decide(context.Background(), manyCandidates(0)) // no request, not a question asked
	if st := d.CapStats(); st != (CapStats{Asked: 2, Capped: 1, Candidates: 15, Limit: 16}) {
		t.Errorf("stats %+v", st)
	}
}
