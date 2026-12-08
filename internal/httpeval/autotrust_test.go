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
			s := newChatServer(t, acceptAnyOptions(t))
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

// acceptAnyOptions accepts any count: this test inspects the request only.
func acceptAnyOptions(t *testing.T) func(w http.ResponseWriter, r *http.Request) {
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
	s := newChatServer(t, acceptAnyOptions(t))
	d := newAutotrust(s.URL)
	d.Decide(context.Background(), manyCandidates(20))
	d.Decide(context.Background(), manyCandidates(3))
	d.Decide(context.Background(), manyCandidates(0)) // no request, not a question asked
	if st := d.CapStats(); st != (CapStats{Asked: 2, Capped: 1, Candidates: 15, Limit: 16}) {
		t.Errorf("stats %+v", st)
	}
}

// TestAutotrustFitGolden: a question under the limit sends the bytes the
// decider sent before fitting existed (spec 007 SC-002).
func TestAutotrustFitGolden(t *testing.T) {
	s := newChatServer(t, replay(recording(t, "systemone_choice_response.json"), http.StatusOK))
	q := recordedQuestion()
	if a := newAutotrust(s.URL).Decide(context.Background(), q); a.Err != nil {
		t.Fatalf("Decide: %v", a.Err)
	}
	if want := recording(t, "autotrust_fit_golden.json"); string(s.body) != string(want) {
		t.Errorf("request differs from the golden:\n got %s\nwant %s", s.body, want)
	}
}

// bodyText is the text the model reads in a recorded request: state,
// instructions and every criteria key and value (data-model.md "Input limit").
func bodyText(t *testing.T, raw []byte) (bytes int, state string, criteria int) {
	t.Helper()
	var b struct {
		State     string `json:"state"`
		Questions map[string]struct {
			Instructions string            `json:"instructions"`
			Criteria     map[string]string `json:"criteria"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	q := b.Questions["endpoint"]
	n := len(b.State) + len(q.Instructions)
	for k, v := range q.Criteria {
		n += len(k) + len(v)
	}
	return n, b.State, len(q.Criteria)
}

func configQuestion(n, valueLen int) Question {
	q := recordedQuestion()
	q.Config = nil
	for i := 0; i < n; i++ {
		key := fmt.Sprintf("unrelated.k%02d.x", i)
		if i == 2 {
			key = "services.billing.base_url"
		}
		q.Config = append(q.Config, ConfigValue{Member: "storefront", File: "config.yaml", Line: i + 1,
			Key: key, Value: strings.Repeat("v", valueLen)})
	}
	return q
}

func TestAutotrustFitsConfigToTokenLimit(t *testing.T) {
	s := newChatServer(t, replay(recording(t, "systemone_choice_response.json"), http.StatusOK))
	d := newAutotrust(s.URL)
	d.InputTokens = 900
	if a := d.Decide(context.Background(), configQuestion(6, 300)); a.Err != nil {
		t.Fatalf("Decide: %v", a.Err)
	}
	n, state, _ := bodyText(t, s.body)
	if est := estimateTokens(n); est > 900 || len(s.body) > bodyLimitBytes {
		t.Errorf("estimate %d tokens, %d bytes: over the limits", est, len(s.body))
	}
	if !strings.Contains(state, "services.billing.base_url") {
		t.Errorf("related config value dropped:\n%s", state)
	}
	kept := strings.Count(state, "unrelated.k")
	if kept == 0 || kept >= 5 {
		t.Errorf("kept %d unrelated values, want some but not all", kept)
	}
	last := -1
	for i := 0; i < 6; i++ {
		key := fmt.Sprintf("unrelated.k%02d.x", i)
		if i == 2 {
			key = "services.billing.base_url"
		}
		at := strings.Index(state, key)
		if at < 0 {
			continue
		}
		if at < last {
			t.Errorf("config values out of order at %s", key)
		}
		last = at
	}
	if got := d.FitStats(); got.Asked != 1 || got.Fitted != 1 || got.Refitted != 0 || got.TooLarge != 0 {
		t.Errorf("stats = %+v", got)
	}
}

func TestAutotrustTooLargeWithoutConfigSendsNothing(t *testing.T) {
	s := newChatServer(t, replay(recording(t, "systemone_choice_response.json"), http.StatusOK))
	d := newAutotrust(s.URL)
	d.InputTokens = 10
	a := d.Decide(context.Background(), configQuestion(3, 50))
	if a.Err == nil || ErrorReason(a.Err) != "question too large for the model" {
		t.Fatalf("err = %v, reason %q", a.Err, ErrorReason(a.Err))
	}
	if s.calls.Load() != 0 {
		t.Errorf("requests = %d, want 0", s.calls.Load())
	}
	if got := d.FitStats(); got.Asked != 1 || got.TooLarge != 1 {
		t.Errorf("stats = %+v", got)
	}
}

// sequence answers each request with the next handler, repeating the last.
func sequence(t *testing.T, hs ...func(w http.ResponseWriter, r *http.Request)) (*chatServer, *[][]byte) {
	t.Helper()
	var bodies [][]byte
	var s *chatServer
	s = newChatServer(t, func(w http.ResponseWriter, r *http.Request) {
		bodies = append(bodies, s.body)
		i := len(bodies) - 1
		if i >= len(hs) {
			i = len(hs) - 1
		}
		hs[i](w, r)
	})
	return s, &bodies
}

func TestAutotrustRetriesOnceAfterTokenRejection(t *testing.T) {
	s, bodies := sequence(t,
		replay(recording(t, "systemone_token_limit_response.json"), http.StatusBadRequest),
		replay(recording(t, "systemone_choice_response.json"), http.StatusOK))
	d := newAutotrust(s.URL)
	a := d.Decide(context.Background(), configQuestion(20, 300))
	if a.Err != nil {
		t.Fatalf("Decide: %v", a.Err)
	}
	if s.calls.Load() != 2 || len(*bodies) != 2 {
		t.Fatalf("requests = %d, want 2", s.calls.Load())
	}
	if len((*bodies)[1]) >= len((*bodies)[0]) {
		t.Errorf("second request %d bytes, not smaller than first %d", len((*bodies)[1]), len((*bodies)[0]))
	}
	first, _, _ := bodyText(t, (*bodies)[0])
	second, _, _ := bodyText(t, (*bodies)[1])
	if limit := estimateTokens(first) * 8192 / 12157 * 9 / 10; estimateTokens(second) > limit+1 {
		t.Errorf("second estimate %d tokens, want about <= %d", estimateTokens(second), limit)
	}
	if got := d.FitStats(); got.Asked != 1 || got.Fitted != 0 || got.Refitted != 1 || got.TooLarge != 0 {
		t.Errorf("stats = %+v", got)
	}
}

func TestAutotrustSecondRejectionIsTooLarge(t *testing.T) {
	s, bodies := sequence(t, replay(recording(t, "systemone_body_limit_response.json"), http.StatusRequestEntityTooLarge))
	d := newAutotrust(s.URL)
	a := d.Decide(context.Background(), configQuestion(20, 300))
	if a.Err == nil || ErrorReason(a.Err) != "question too large for the model" {
		t.Fatalf("err = %v, reason %q", a.Err, ErrorReason(a.Err))
	}
	if s.calls.Load() != 2 {
		t.Errorf("requests = %d, want exactly 2", s.calls.Load())
	}
	if len(*bodies) == 2 && len((*bodies)[1]) >= len((*bodies)[0]) {
		t.Errorf("second body %d bytes, not smaller than first %d", len((*bodies)[1]), len((*bodies)[0]))
	}
	if got := d.FitStats(); got.Asked != 1 || got.Refitted != 1 || got.TooLarge != 1 {
		t.Errorf("stats = %+v", got)
	}
}

func TestAutotrustOptionCapBeforeFitting(t *testing.T) {
	q := configQuestion(3, 40)
	for i := 0; i < 30; i++ {
		q.Candidates = append(q.Candidates, Endpoint{Ref: Ref{Member: "catalog-api", File: "main.go", Line: 100 + i},
			Method: "GET", Template: fmt.Sprintf("/r%d", i), ShownTemplate: fmt.Sprintf("/r%d", i)})
	}
	run := func(tokens int) (*Autotrust, []byte) {
		s := newChatServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "stop", http.StatusInternalServerError)
		})
		d := newAutotrust(s.URL)
		d.Model, d.InputTokens = "nimble:9b", tokens
		d.Decide(context.Background(), q)
		return d, s.body
	}
	_, body := run(0)
	n, state, options := bodyText(t, body)
	if options != 26 {
		t.Fatalf("options = %d, want 26 (25 candidates and none)", options)
	}
	// The limit is exactly the capped question: nothing may be trimmed.
	d, body := run(estimateTokens(n))
	_, state2, _ := bodyText(t, body)
	if state2 != state || d.FitStats().Fitted != 0 {
		t.Errorf("config trimmed although the capped question fits; stats %+v", d.FitStats())
	}
	if c := d.CapStats(); c.Capped != 1 {
		t.Errorf("cap stats %+v", c)
	}
}

func TestInputTokenLimit(t *testing.T) {
	if got := inputTokenLimit("nimble:9b"); got != 8192 {
		t.Errorf("nimble = %d, want 8192", got)
	}
	if got := inputTokenLimit("some-other:1b"); got != 8192 {
		t.Errorf("unknown = %d, want 8192", got)
	}
	d := &Autotrust{Model: "nimble:9b", InputTokens: 4000}
	if got := d.inputLimit(); got != 4000 {
		t.Errorf("override = %d, want 4000", got)
	}
	if got := (&Autotrust{Model: "nimble:9b"}).inputLimit(); got != 8192 {
		t.Errorf("default = %d, want 8192", got)
	}
	if bodyLimitBytes != 65536 {
		t.Errorf("bodyLimitBytes = %d", bodyLimitBytes)
	}
}

// A rejection the refit cannot act on sends no second request.
func TestAutotrustNoSecondRequestWhenRefitCannotShrink(t *testing.T) {
	cases := map[string]struct {
		status int
		reply  string
		q      Question
	}{
		"refit does not fit":   {400, `{"error":"prompt 0 has 12157 tokens; expected 1-8192"}`, configQuestion(0, 0)},
		"measured below limit": {400, `{"error":"prompt 0 has 100 tokens; expected 1-8192"}`, configQuestion(3, 50)},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s, _ := sequence(t, replay([]byte(c.reply), c.status))
			d := newAutotrust(s.URL)
			a := d.Decide(context.Background(), c.q)
			if a.Err == nil || ErrorReason(a.Err) != "question too large for the model" {
				t.Fatalf("err = %v, reason %q", a.Err, ErrorReason(a.Err))
			}
			if s.calls.Load() != 1 {
				t.Errorf("requests = %d, want 1", s.calls.Load())
			}
			if got := d.FitStats(); got.Asked != 1 || got.Refitted != 0 || got.TooLarge != 1 {
				t.Errorf("stats = %+v", got)
			}
		})
	}
}

// The oracle placement needs OracleSlots candidates plus "none" in every
// question (spec 008 FR-012). List every model named in optionLimit's switch
// here when adding one.
func TestOptionLimitFitsOracleSlots(t *testing.T) {
	for _, m := range []string{"autotrust-jev", "nimble", "tev1", "unknown-model"} {
		if l := optionLimit(m); l < OracleSlots+1 {
			t.Errorf("optionLimit(%q) = %d, want >= %d", m, l, OracleSlots+1)
		}
	}
	if autotrustDefaultLimit < OracleSlots+1 {
		t.Errorf("autotrustDefaultLimit = %d, want >= %d", autotrustDefaultLimit, OracleSlots+1)
	}
}
