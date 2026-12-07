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

// DefaultQwenModel is the qwen decider's model unless overridden.
const DefaultQwenModel = "qwen3-coder:30b"

// qwenSystem is the qwen decider's instruction; the question itself is
// PromptMaterial.
const qwenSystem = "You link an HTTP client call to the server endpoint it reaches in a workspace of " +
	"services. Read the caller, the wrapper it passes its URL through (if any), the config values of " +
	"the caller's service and the numbered candidates. Choose exactly one candidate id, or none when " +
	"no listed endpoint matches. Reply in JSON: choice (a candidate id or none), confidence (the " +
	"probability, from 0 to 1, that your choice is right) and evidence (the source line ranges you " +
	"relied on: file is the file path as shown, without the member, and line_start/line_end are the " +
	"numbers of the excerpt lines)."

// Qwen asks an Ollama chat model (research R8): POST /api/chat, no
// streaming, temperature 0, and a JSON schema for the reply. Its confidence is
// self-reported. HTTP nil means a plain client; Timeout 0 means none.
type Qwen struct {
	Endpoint, Model string
	HTTP            *http.Client
	Timeout         time.Duration

	gone, answered atomic.Bool
}

// Name returns the decider name used in --deciders and reports.
func (*Qwen) Name() string { return "qwen" }

// ConfidenceKind marks the confidence as the model's own estimate.
func (*Qwen) ConfidenceKind() string { return "self_reported" }

type qwenEvidence struct {
	File      string `json:"file"`
	LineStart int    `json:"line_start"`
	LineEnd   int    `json:"line_end"`
}

type qwenReply struct {
	Choice     *string        `json:"choice"`
	Confidence *float64       `json:"confidence"`
	Evidence   []qwenEvidence `json:"evidence"`
}

// qwenFormat is the structured-output schema; choice is limited to opts.
func qwenFormat(opts []string) map[string]any {
	str := map[string]any{"type": "string"}
	integer := map[string]any{"type": "integer"}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"choice":     map[string]any{"type": "string", "enum": opts},
			"confidence": map[string]any{"type": "number"},
			"evidence": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":       "object",
					"properties": map[string]any{"file": str, "line_start": integer, "line_end": integer},
					"required":   []string{"file", "line_start", "line_end"},
				},
			},
		},
		"required": []string{"choice", "confidence", "evidence"},
	}
}

// Decide asks the model once. Malformed output, a choice outside the
// options, a confidence outside [0, 1] or a timeout is Answer.Err; a service
// that does not answer (modelCall.post) is ErrUnavailable.
func (d *Qwen) Decide(ctx context.Context, q Question) Answer {
	opts := options(q)
	body := map[string]any{
		"model":  d.Model,
		"stream": false,
		"format": qwenFormat(opts),
		"options": map[string]any{
			"temperature": 0,
		},
		"messages": []map[string]string{
			{"role": "system", "content": qwenSystem},
			{"role": "user", "content": PromptMaterial(q)},
		},
	}
	call := modelCall{client: d.HTTP, url: endpointURL(d.Endpoint, "/api/chat"), model: d.Model, timeout: d.Timeout, gone: &d.gone, answered: &d.answered}
	raw, err := call.post(ctx, body)
	if err != nil {
		return Answer{Err: fmt.Errorf("qwen: %w", err)}
	}
	var resp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return Answer{Err: reasonf("cannot decode the reply", "qwen: decode chat reply: %w", err)}
	}
	var r qwenReply
	if err := json.Unmarshal([]byte(resp.Message.Content), &r); err != nil {
		return Answer{Err: reasonf("answer is not valid JSON", "qwen: decode answer %q: %w", clip([]byte(resp.Message.Content), 200), err)}
	}
	switch {
	case r.Choice == nil:
		return Answer{Err: reasonf("answer has no choice", "qwen: answer has no choice")}
	case !slices.Contains(opts, *r.Choice):
		return Answer{Err: reasonf("choice is not a listed option", "qwen: choice %q is not a listed option", *r.Choice)}
	case r.Confidence == nil:
		return Answer{Err: reasonf("answer has no confidence", "qwen: answer has no confidence")}
	case !validProb(*r.Confidence):
		return Answer{Err: reasonf("confidence is outside [0, 1]", "qwen: confidence %v is outside [0, 1]", *r.Confidence)}
	}
	a := Answer{Choice: *r.Choice, Probs: map[string]float64{*r.Choice: *r.Confidence}}
	for _, e := range r.Evidence {
		a.Evidence = append(a.Evidence, LineRef{File: e.File, Start: e.LineStart, End: e.LineEnd})
	}
	return a
}
