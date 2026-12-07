package httpeval

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"time"
)

// DefaultAutotrustModel is the autotrust decider's model unless overridden.
const DefaultAutotrustModel = "autotrust-jev:9b"

// The systemone choice question (testdata/systemone_NOTES.md).
const (
	autotrustQuestion     = "endpoint"
	autotrustInstructions = "Which HTTP endpoint in this workspace does the client call in the state reach? " +
		"Choose none if no listed endpoint matches."
	autotrustNone = "No endpoint in this workspace"
)

// Autotrust asks Ollama's systemone choice endpoint (research R8): POST
// /v1/systemone with one choice question whose options are the candidate ids
// plus none; its probabilities are calibrated per option. It cites no
// evidence. HTTP nil means a plain client; Timeout 0 means none.
type Autotrust struct {
	Endpoint, Model string
	HTTP            *http.Client
	Timeout         time.Duration

	gone, answered atomic.Bool
}

// Name returns the decider name used in --deciders and reports.
func (*Autotrust) Name() string { return "autotrust" }

// ConfidenceKind marks the confidence as an option probability.
func (*Autotrust) ConfidenceKind() string { return "probability" }

// Decide asks the model once. Malformed output, a choice outside the options,
// a probability outside [0, 1], a probability for an unknown option, a listed
// option without probability or a timeout is Answer.Err; a service that
// does not answer (modelCall.post: a missing /v1/systemone route or model, no
// connection) is ErrUnavailable, and no request follows it. With no candidate, none is the only option and
// systemone rejects a choice with one option, so the answer is none without a
// request and without a probability.
func (d *Autotrust) Decide(ctx context.Context, q Question) Answer {
	if len(q.Candidates) == 0 {
		return Answer{Choice: NoneChoice}
	}
	opts := options(q)
	// criteria is a JSON object: the request lists the options in sorted key
	// order, not shortlist order (research R8).
	criteria := make(map[string]string, len(opts))
	for _, e := range q.Candidates {
		criteria[e.ID()] = fmt.Sprintf("%s %s, handler %s", methodText(e.Method, "any method"), e.ShownTemplate, shownHandler(e))
	}
	criteria[NoneChoice] = autotrustNone
	body := map[string]any{
		"model": d.Model,
		"state": PromptMaterial(q),
		"questions": map[string]any{
			autotrustQuestion: map[string]any{
				"type":         "choice",
				"instructions": autotrustInstructions,
				"criteria":     criteria,
			},
		},
	}
	call := modelCall{client: d.HTTP, url: endpointURL(d.Endpoint, "/v1/systemone"), model: d.Model, timeout: d.Timeout, gone: &d.gone, answered: &d.answered}
	raw, err := call.post(ctx, body)
	if err != nil {
		return Answer{Err: fmt.Errorf("autotrust: %w", err)}
	}
	var resp struct {
		Answers map[string]struct {
			Choice        *string            `json:"choice"`
			Probabilities map[string]float64 `json:"probabilities"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return Answer{Err: reasonf("cannot decode the reply", "autotrust: decode reply: %w", err)}
	}
	ans, ok := resp.Answers[autotrustQuestion]
	switch {
	case !ok || ans.Choice == nil:
		return Answer{Err: reasonf("reply has no choice", "autotrust: reply has no %s choice", autotrustQuestion)}
	case !slices.Contains(opts, *ans.Choice):
		return Answer{Err: reasonf("choice is not a listed option", "autotrust: choice %q is not a listed option", *ans.Choice)}
	}
	for id, p := range ans.Probabilities {
		if !slices.Contains(opts, id) {
			return Answer{Err: reasonf("probability for an option that is not listed", "autotrust: probability for %q, which is not a listed option", id)}
		}
		if !validProb(p) {
			return Answer{Err: reasonf("probability is outside [0, 1]", "autotrust: probability %v of %q is outside [0, 1]", p, id)}
		}
	}
	for _, id := range opts {
		if _, ok := ans.Probabilities[id]; !ok {
			return Answer{Err: reasonf("a listed option has no probability", "autotrust: no probability for the option %q", id)}
		}
	}
	return Answer{Choice: *ans.Choice, Probs: ans.Probabilities}
}
