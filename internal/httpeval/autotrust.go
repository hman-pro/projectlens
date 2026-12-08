package httpeval

import (
	"context"
	"encoding/json"
	"errors"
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

// autotrustDefaultLimit applies to an unknown model: the smallest measured
// limit, since a too-low cap costs a candidate and a too-high one every case.
const autotrustDefaultLimit = 16

// optionLimit is the most options (candidates plus none) model accepts.
func optionLimit(model string) int {
	base, _, _ := strings.Cut(strings.ToLower(model), ":")
	// New models must also be added to TestOptionLimitFitsOracleSlots.
	// autotrust-jev: measured (HTTP 400 above 16); nimble and tev1: model pages.
	switch base {
	case "autotrust-jev":
		return 16
	case "nimble":
		return 26
	case "tev1":
		return 24
	}
	return autotrustDefaultLimit
}

// autotrustTokenLimit is the input limit in tokens of every model: nimble's
// measured 8192 (HTTP 400 above it), and the default for the others.
const autotrustTokenLimit = 8192

// inputTokenLimit is the most input tokens model accepts for one question.
func inputTokenLimit(model string) int {
	base, _, _ := strings.Cut(strings.ToLower(model), ":")
	switch base {
	case "nimble":
		return 8192
	}
	return autotrustTokenLimit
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
	// InputTokens overrides the model's input limit in tokens when > 0.
	InputTokens int

	gone, answered atomic.Bool
	capped         atomic.Int64
	fit            FitStats
}

// FitStats reports how often questions were trimmed, resent or too large.
func (d *Autotrust) FitStats() FitSnapshot { return d.fit.Snapshot() }

// inputLimit is the input limit in tokens: InputTokens, else the model's.
func (d *Autotrust) inputLimit() int {
	if d.InputTokens > 0 {
		return d.InputTokens
	}
	return inputTokenLimit(d.Model)
}

// build returns the request body of q and the byte size of the text the
// model reads: state, instructions, and every criteria key and value.
func (d *Autotrust) build(q Question) (map[string]any, int) {
	// criteria is a JSON object: the request lists the options in sorted key
	// order, not shortlist order (research R8).
	criteria := make(map[string]string, len(q.Candidates)+1)
	for _, e := range q.Candidates {
		criteria[e.ID()] = fmt.Sprintf("%s %s, handler %s", methodText(e.Method, "any method"), e.ShownTemplate, shownHandler(e))
	}
	criteria[NoneChoice] = autotrustNone
	state := PromptMaterial(q)
	n := len(state) + len(autotrustInstructions)
	for k, v := range criteria {
		n += len(k) + len(v)
	}
	return map[string]any{
		"model": d.Model,
		"state": state,
		"questions": map[string]any{
			autotrustQuestion: map[string]any{
				"type":         "choice",
				"instructions": autotrustInstructions,
				"criteria":     criteria,
			},
		},
	}, n
}

// fitter returns the fits predicate for the given limits: the estimated
// tokens of the text read and the marshalled body both within bounds.
func (d *Autotrust) fitter(tokens, bytes int) func(Question) bool {
	return func(q Question) bool {
		body, n := d.build(q)
		if estimateTokens(n) > tokens {
			return false
		}
		raw, err := json.Marshal(body)
		return err == nil && len(raw) <= bytes
	}
}

// retryLimits derives the limits of the one retry from a size rejection
// (research R5): the rejected request's size scaled to the service's limit,
// with 10% margin. A 400 counts tokens, a 413 bytes (90% of the smaller of
// the sent body and the limit).
func (d *Autotrust) retryLimits(q Question, sr *sizeRejected, tokens, bytes int) (int, int) {
	if sr.Measured <= 0 {
		return 0, 0
	}
	body, n := d.build(q)
	if sr.Bytes {
		// Measured is the body length itself, so scaling by Limit/Measured
		// would give a constant: take 90% of the smaller of the two.
		raw, _ := json.Marshal(body)
		return tokens, int(float64(min(len(raw), sr.Limit)) * 0.9)
	}
	return int(float64(estimateTokens(n)) * float64(sr.Limit) / float64(sr.Measured) * 0.9), bytes
}

// CapStats reports how many questions the option limit shortened so far.
func (d *Autotrust) CapStats() CapStats {
	l := optionLimit(d.Model)
	return CapStats{Asked: int(d.fit.asked.Load()), Capped: int(d.capped.Load()), Candidates: l - 1, Limit: l}
}

// Settings reports the model, its limits and the fit and cap counts so far.
func (d *Autotrust) Settings() DeciderSettings {
	f, c := d.fit.Snapshot(), d.CapStats()
	return DeciderSettings{
		Model: d.Model, OptionLimit: optionLimit(d.Model), InputTokens: d.inputLimit(), InputBytes: bodyLimitBytes,
		Asked: f.Asked, Fitted: f.Fitted, Refitted: f.Refitted, TooLarge: f.TooLarge, Capped: c.Capped,
	}
}

// Name returns the decider name used in --deciders and reports.
func (*Autotrust) Name() string { return "autotrust" }

// ConfidenceKind marks the confidence as an option probability.
func (*Autotrust) ConfidenceKind() string { return "probability" }

// Decide asks the model once, and once more after a size rejection (research
// R5) with the question refit to the size the service reported; a question
// that cannot fit the limits is too large and is not sent. Malformed output, a choice outside the options,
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
	if keep := optionLimit(d.Model) - 1; len(q.Candidates) > keep {
		d.capped.Add(1)
		q.Candidates = q.Candidates[:keep]
	}
	opts := options(q)
	tokens, bytes := d.inputLimit(), bodyLimitBytes
	sent, res := d.fit.fit(q, d.fitter(tokens, bytes))
	if res == fitTooLarge {
		return Answer{Err: reasonf(reasonTooLarge, "autotrust: question does not fit %d tokens or %d bytes", tokens, bytes)}
	}
	call := modelCall{client: d.HTTP, url: endpointURL(d.Endpoint, "/v1/systemone"), model: d.Model, timeout: d.Timeout, gone: &d.gone, answered: &d.answered}
	body, _ := d.build(sent)
	raw, err := call.post(ctx, body)
	var sr *sizeRejected
	if errors.As(err, &sr) {
		// One retry (research R5): refit the original question to the size the
		// service reported, and never ask a third time.
		tokens, bytes = d.retryLimits(sent, sr, tokens, bytes)
		again, res := fitConfig(q, d.fitter(tokens, bytes))
		sentRaw, _ := json.Marshal(body)
		againBody, _ := d.build(again)
		againRaw, _ := json.Marshal(againBody)
		// A refit that is not strictly smaller would repeat the rejection.
		if res == fitTooLarge || len(againRaw) >= len(sentRaw) {
			d.fit.tooLarge.Add(1)
			return Answer{Err: reasonf(reasonTooLarge, "autotrust: question does not fit after a size rejection: %w", err)}
		}
		d.fit.refitted.Add(1)
		raw, err = call.post(ctx, againBody)
		if errors.As(err, &sr) {
			d.fit.tooLarge.Add(1)
			return Answer{Err: reasonf(reasonTooLarge, "autotrust: rejected as too large after a refit: %w", err)}
		}
	}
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
