package httpeval

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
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

// Option limits of the decision model's choice question, by model base name.
// autotrust-jev: measured (HTTP 400 above 16); nimble and tev1: model pages.
var autotrustLimits = map[string]int{"autotrust-jev": 16, "nimble": 26, "tev1": 24}

// autotrustDefaultLimit applies to an unknown model: the smallest measured
// limit, since a too-low cap costs a candidate and a too-high one every case.
const autotrustDefaultLimit = 16

// optionLimit is the most options (candidates plus none) model accepts.
func optionLimit(model string) int {
	base, _, _ := strings.Cut(strings.ToLower(model), ":")
	if n, ok := autotrustLimits[base]; ok {
		return n
	}
	return autotrustDefaultLimit
}

// CapStats says how often the option limit removed candidates: Asked is the
// questions sent to the model, Capped those that lost candidates, Candidates
// the most candidates one question keeps, Limit the model's option limit.
type CapStats struct{ Asked, Capped, Candidates, Limit int }

// Autotrust asks Ollama's systemone choice endpoint (research R8): POST
// /v1/systemone with one choice question whose options are the candidate ids
// plus none; its probabilities are calibrated per option. It cites no
// evidence. HTTP nil means a plain client; Timeout 0 means none.
type Autotrust struct {
	Endpoint, Model string
	HTTP            *http.Client
	Timeout         time.Duration

	gone, answered atomic.Bool
	asked, capped  atomic.Int64
}

// CapStats reports how many questions the option limit shortened so far.
func (d *Autotrust) CapStats() CapStats {
	l := optionLimit(d.Model)
	return CapStats{Asked: int(d.asked.Load()), Capped: int(d.capped.Load()), Candidates: l - 1, Limit: l}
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
	// The model accepts a limited number of options (none included): keep the
	// first candidates, the shortlist being ranked best-first. A dropped one
	// is not in the request, so it cannot be chosen.
	d.asked.Add(1)
	if keep := optionLimit(d.Model) - 1; len(q.Candidates) > keep {
		d.capped.Add(1)
		q.Candidates = q.Candidates[:keep]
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
