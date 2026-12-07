package httpeval

import (
	"context"
	"errors"
)

// ErrUnavailable marks a decider that cannot run (for example no endpoint).
var ErrUnavailable = errors.New("decider unavailable")

// Decider picks the endpoint a caller reaches, or "none".
type Decider interface {
	Name() string
	Decide(ctx context.Context, q Question) Answer
}
