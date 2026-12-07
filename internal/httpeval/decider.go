package httpeval

import (
	"context"
	"errors"
)

// ErrUnavailable marks a decider that cannot run (for example a model
// endpoint without the route it needs).
var ErrUnavailable = errors.New("unavailable")

// Decider picks the endpoint a caller reaches, or "none".
type Decider interface {
	Name() string
	Decide(ctx context.Context, q Question) Answer
}
