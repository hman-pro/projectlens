package httpeval

import (
	"context"
	"errors"
	"fmt"
)

// ErrUnavailable marks a decider that cannot run: its model service does not
// answer (no route or no model there, or no connection to it).
var ErrUnavailable = errors.New("unavailable")

// Decider picks the endpoint a caller reaches, or "none".
type Decider interface {
	Name() string
	Decide(ctx context.Context, q Question) Answer
}

// ReasonCount is one distinct printable decision-error reason and how many
// answers had it.
type ReasonCount struct {
	Reason string
	N      int
}

// reasonError gives a decision error a printable reason: fixed text of this
// package that holds no prompt or reply text, unlike the error message (a
// non-200 reply's body, a malformed answer). Only the reason is printed.
type reasonError struct {
	reason string
	err    error
}

func (e *reasonError) Error() string { return e.err.Error() }
func (e *reasonError) Unwrap() error { return e.err }

// withReason attaches a printable reason to err.
func withReason(reason string, err error) error { return &reasonError{reason: reason, err: err} }

// reasonf is withReason over a formatted error.
func reasonf(reason, format string, a ...any) error {
	return withReason(reason, fmt.Errorf(format, a...))
}

// Printable reasons shared with the link step, which treats ReasonTimeout and
// ReasonCannotConnect as an outage of the model service.
const (
	// ReasonNoRoute is the reason of a service without the systemone route: a
	// stock Ollama answers its plain-text "404 page not found". Like a missing
	// model it is not an outage; the operator must point the decider at an
	// Ollama build that serves /v1/systemone.
	ReasonNoRoute = "no /v1/systemone route"
	// reasonNoChatRoute is the qwen baseline's missing-route reason.
	reasonNoChatRoute = "no /api/chat route"
	// ReasonTimeout is the reason of a decision that ran out of time.
	ReasonTimeout = "no answer within the time limit"
	// ReasonCannotConnect is the reason of a failed connection to the model
	// service after it had answered.
	ReasonCannotConnect = "cannot connect"
	// ReasonModelNotFound is the reason of a missing model after the service
	// had answered.
	ReasonModelNotFound = "model not found"
)

// ErrorReason is the printable reason of a decision error: the reason this
// package attached to it, else "no answer within the time limit" for a
// deadline, else "other error". It never returns the error's message, which
// may quote the model's reply.
func ErrorReason(err error) string {
	var r *reasonError
	switch {
	case errors.As(err, &r):
		return r.reason
	case errors.Is(err, context.DeadlineExceeded):
		return ReasonTimeout
	default:
		return "other error"
	}
}

// DeciderSettings are the run settings and fit counts of one model decider,
// as reported in the JSON and text reports. A decider without them reports the
// zero value.
type DeciderSettings struct {
	Model                                        string
	OptionLimit, InputTokens, InputBytes, NumCtx int
	Asked, Fitted, Refitted, TooLarge, Capped    int
}

// settingsReporter is a decider that can report its run settings after a run.
type settingsReporter interface{ Settings() DeciderSettings }
